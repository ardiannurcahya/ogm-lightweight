package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/config"
	serverruntime "github.com/ardiannurcahya/ogm-lightweight/internal/runtime"
)

const usage = `Usage:
  memory-server [serve] [-config path]
  memory-server migrate [-config path]
  memory-server bootstrap [-config path]
  memory-server mcp [-config path]
	  memory-server backup -out path [-config path]
	  memory-server restore -from path -apply [-config path]
	  memory-server integrity|checkpoint|fts-rebuild [-config path]
	  memory-server vacuum -apply [-config path]
	  memory-server export -project id -out path [-config path]
	  memory-server import -in path -owner email [-project new-id] [-apply] [-config path]
	  memory-server retention -older-than duration [-apply] [-config path]
	  memory-server hold-create -project id -owner email -resource-type type -resource-id id -reason text [-config path]
	  memory-server hold-list -project id -owner email [-config path]
	  memory-server hold-release -project id -owner email -hold id [-config path]
  memory-server -migrate [-config path]

Commands:
  serve    start the server (default)
  migrate  apply database migrations and exit
  bootstrap  create the initial administrator from protected environment input
  mcp        serve MCP over stdio using protected environment credentials
	  backup     create an online-safe standalone SQLite backup
	  restore    stopped-only validated restore; requires -apply and preserves .pre-restore database
	  integrity  validate SQLite pages and foreign keys
	  checkpoint truncate the WAL online
	  fts-rebuild rebuild derived full-text and exact indexes
	  vacuum     compact the database; requires -apply and a maintenance window
	  export     export one project without credential secrets
	  import     validate transactionally; use -apply to persist
	  retention  preview eligible inactive data; use -apply to purge

Options:
  -config path  path to a JSON configuration file
  -h, -help     show this help
`

type dependencies struct {
	load        func(string) (config.Config, error)
	serve       func(context.Context, config.Config, *slog.Logger) error
	migrate     func(context.Context, config.Config, *slog.Logger) error
	bootstrap   func(context.Context, config.Config, string, string, *slog.Logger) error
	mcp         func(context.Context, config.Config, io.Reader, io.Writer, string, string, *slog.Logger) error
	maintenance func(context.Context, config.Config, serverruntime.MaintenanceOptions, io.Writer, *slog.Logger) error
}

type command struct {
	name         string
	configFile   string
	path         string
	projectID    string
	ownerEmail   string
	olderThan    time.Duration
	apply        bool
	resourceType string
	resourceID   string
	reason       string
	holdID       string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr, dependencies{
		load:        config.Load,
		serve:       serverruntime.Run,
		migrate:     serverruntime.Migrate,
		bootstrap:   serverruntime.Bootstrap,
		mcp:         serverruntime.MCP,
		maintenance: serverruntime.Maintenance,
	}))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, deps dependencies) int {
	cmd, help, valid := parseCommand(args)
	if help {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if !valid {
		fmt.Fprintln(stderr, "invalid usage")
		fmt.Fprint(stderr, usage)
		return 2
	}

	cfg, err := deps.load(cmd.configFile)
	if err != nil {
		fmt.Fprintf(stderr, "configuration error: %v\n", err)
		return 1
	}
	logOutput := stderr
	if cmd.name == "serve" {
		logOutput = stdout
	}
	logger := slog.New(slog.NewJSONHandler(logOutput, &slog.HandlerOptions{
		Level: config.SlogLevel(cfg.Log.Level),
	}))

	switch cmd.name {
	case "migrate":
		if err := deps.migrate(ctx, cfg, logger); err != nil {
			logger.Error("database migration failed", "operation", "database.migrate", "result", "internal")
			return 1
		}
	case "bootstrap":
		email, emailSet := os.LookupEnv("MEMORY_BOOTSTRAP_EMAIL")
		password, passwordSet := os.LookupEnv("MEMORY_BOOTSTRAP_PASSWORD")
		if !emailSet || !passwordSet || email == "" || password == "" {
			fmt.Fprintln(stderr, "bootstrap error: MEMORY_BOOTSTRAP_EMAIL and MEMORY_BOOTSTRAP_PASSWORD are required")
			return 1
		}
		if err := deps.bootstrap(ctx, cfg, email, password, logger); err != nil {
			logger.Error("administrator bootstrap failed", "operation", "security.bootstrap", "result", "failed")
			return 1
		}
	case "serve":
		if err := deps.serve(ctx, cfg, logger); err != nil {
			logger.Error("server stopped", "operation", "server.run", "result", "internal")
			return 1
		}
	case "mcp":
		credential := os.Getenv("MEMORY_MCP_CREDENTIAL")
		projectID := os.Getenv("MEMORY_MCP_PROJECT_ID")
		if credential == "" || projectID == "" {
			fmt.Fprintln(stderr, "MCP error: MEMORY_MCP_CREDENTIAL and MEMORY_MCP_PROJECT_ID are required")
			return 1
		}
		if err := deps.mcp(ctx, cfg, os.Stdin, stdout, credential, projectID, logger); err != nil {
			logger.Error("MCP stdio stopped", "operation", "mcp.stdio", "result", "failed")
			return 1
		}
	default:
		options := serverruntime.MaintenanceOptions{Operation: cmd.name, Path: cmd.path, ProjectID: cmd.projectID, OwnerEmail: cmd.ownerEmail, OlderThan: cmd.olderThan, Apply: cmd.apply, ResourceType: cmd.resourceType, ResourceID: cmd.resourceID, Reason: cmd.reason, HoldID: cmd.holdID}
		if err := deps.maintenance(ctx, cfg, options, stdout, logger); err != nil {
			logger.Error("maintenance failed", "operation", "database."+cmd.name, "result", "failed")
			return 1
		}
	}
	return 0
}

func parseCommand(args []string) (command, bool, bool) {
	if len(args) > 0 {
		if args[0] == "" {
			return command{}, false, false
		}
		switch args[0] {
		case "help", "-h", "--help", "-help":
			return command{}, true, true
		case "serve", "migrate", "bootstrap", "mcp", "backup", "restore", "integrity", "checkpoint", "fts-rebuild", "vacuum", "export", "import", "retention", "hold-create", "hold-list", "hold-release":
			return parseFlags(args[0], args[1:], false)
		default:
			if args[0][0] != '-' {
				return command{}, false, false
			}
		}
	}
	return parseFlags("serve", args, true)
}

func parseFlags(name string, args []string, legacy bool) (command, bool, bool) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configFile := flags.String("config", "", "")
	path := flags.String("out", "", "")
	from := flags.String("from", "", "")
	in := flags.String("in", "", "")
	projectID := flags.String("project", "", "")
	ownerEmail := flags.String("owner", "", "")
	olderThan := flags.Duration("older-than", 0, "")
	apply := flags.Bool("apply", false, "")
	resourceType := flags.String("resource-type", "", "")
	resourceID := flags.String("resource-id", "", "")
	reason := flags.String("reason", "", "")
	holdID := flags.String("hold", "", "")
	var migrateOnly *bool
	if legacy {
		migrateOnly = flags.Bool("migrate", false, "")
	}
	if err := flags.Parse(args); err != nil {
		return command{}, errors.Is(err, flag.ErrHelp), errors.Is(err, flag.ErrHelp)
	}
	if flags.NArg() != 0 {
		return command{}, false, false
	}
	allowed := map[string]map[string]bool{
		"serve": {"config": true}, "migrate": {"config": true}, "bootstrap": {"config": true}, "mcp": {"config": true},
		"backup": {"config": true, "out": true}, "restore": {"config": true, "from": true, "apply": true},
		"integrity": {"config": true}, "checkpoint": {"config": true}, "fts-rebuild": {"config": true}, "vacuum": {"config": true, "apply": true},
		"export": {"config": true, "out": true, "project": true}, "import": {"config": true, "in": true, "owner": true, "project": true, "apply": true},
		"retention":    {"config": true, "older-than": true, "apply": true},
		"hold-create":  {"config": true, "project": true, "owner": true, "resource-type": true, "resource-id": true, "reason": true},
		"hold-list":    {"config": true, "project": true, "owner": true},
		"hold-release": {"config": true, "project": true, "owner": true, "hold": true},
	}
	meaningful := true
	flags.Visit(func(flag *flag.Flag) {
		if !allowed[name][flag.Name] && !(legacy && flag.Name == "migrate") {
			meaningful = false
		}
	})
	if !meaningful {
		return command{}, false, false
	}
	if migrateOnly != nil && *migrateOnly {
		name = "migrate"
	}
	selectedPath := *path
	if name == "restore" {
		selectedPath = *from
	}
	if name == "import" {
		selectedPath = *in
	}
	needsPath := name == "backup" || name == "restore" || name == "export" || name == "import"
	if needsPath && selectedPath == "" || name == "export" && *projectID == "" || name == "import" && *ownerEmail == "" || name == "retention" && *olderThan <= 0 || strings.HasPrefix(name, "hold-") && (*projectID == "" || *ownerEmail == "") || name == "hold-create" && (*resourceType == "" || *resourceID == "" || *reason == "") || name == "hold-release" && *holdID == "" {
		return command{}, false, false
	}
	if (name == "restore" || name == "vacuum") && !*apply {
		return command{}, false, false
	}
	if legacy && (selectedPath != "" || *projectID != "" || *ownerEmail != "" || *olderThan != 0 || *apply) {
		return command{}, false, false
	}
	return command{name: name, configFile: *configFile, path: selectedPath, projectID: *projectID, ownerEmail: *ownerEmail, olderThan: *olderThan, apply: *apply, resourceType: *resourceType, resourceID: *resourceID, reason: *reason, holdID: *holdID}, false, true
}

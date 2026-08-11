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
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/config"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
	serverruntime "github.com/ardiannurcahya/ogm-lightweight/internal/runtime"
)

const usage = `Usage:
  ogm-lw [serve] [-config path]
  ogm-lw migrate [-config path]
  ogm-lw bootstrap [-config path]
  ogm-lw mcp [-config path]
  ogm-lw index [-project id] [-out dir] [-config path]
	  ogm-lw --h harness [--dry-run|--print|--apply] [-config path]
	  ogm-lw harness install --harness name [--engine binary|docker|script|http] [--dry-run|--print|--apply] [-config path]
	  ogm-lw harness print --harness name [--engine binary|docker|script|http] [-config path]
	  ogm-lw harness doctor --harness name [--engine binary|docker|script|http] [-config path]
	  ogm-lw backup -out path [-config path]
	  ogm-lw restore -from path -apply [-config path]
	  ogm-lw integrity|checkpoint|fts-rebuild [-config path]
	  ogm-lw vacuum -apply [-config path]
	  ogm-lw export -project id -out path [-config path]
	  ogm-lw import -in path -owner email [-project new-id] [-apply] [-config path]
	  ogm-lw retention -older-than duration [-apply] [-config path]
	  ogm-lw hold-create -project id -owner email -resource-type type -resource-id id -reason text [-config path]
	  ogm-lw hold-list -project id -owner email [-config path]
	  ogm-lw hold-release -project id -owner email -hold id [-config path]
  ogm-lw -migrate [-config path]

Commands:
  serve    start the server (default)
  migrate  apply database migrations and exit
  bootstrap  create the initial administrator from protected environment input
  mcp        serve MCP over stdio using protected environment credentials
  index      scan and index codebase symbols into the persistent knowledge graph
	  harness    install, print, or diagnose local agent harness MCP configuration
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
	harness     func(context.Context, config.Config, serverruntime.HarnessOptions, io.Writer, *slog.Logger) error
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
	harness      string
	engine       string
	endpoint     string
	engineCmd    string
	harnessMode  serverruntime.HarnessMode
	scope        string
	dryRun       bool
	printOnly    bool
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
		harness:     serverruntime.Harness,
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

	if cmd.name == "harness" && cmd.configFile == "" {
		cmd.configFile = defaultHarnessConfigPath()
	}
	harnessCommand := cmd.name == "harness"
	cfg := config.Default()
	loadHarnessConfig := harnessCommand && (cmd.apply || cmd.harnessMode == serverruntime.HarnessModeDoctor)
	if !harnessCommand || loadHarnessConfig {
		var err error
		cfg, err = deps.load(cmd.configFile)
		if err != nil {
			fmt.Fprintf(stderr, "configuration error: %v\n", err)
			return 1
		}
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
			if errors.Is(err, storesqlite.ErrDatabaseInUse) {
				fmt.Fprintln(stderr, "server error: database is used by another OGM process; stop stale MCP/service processes before restarting the migration-owning HTTP service")
			}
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
			if errors.Is(err, storesqlite.ErrDatabaseInUse) {
				fmt.Fprintln(stderr, "MCP error: database is used by the HTTP service; use a separate MCP config with database.auto_migrate=false and the same database.path")
			}
			logger.Error("MCP stdio stopped", "operation", "mcp.stdio", "result", "failed")
			return 1
		}
	case "index":
		stats, err := serverruntime.IndexCodebase(ctx, cfg, cmd.projectID, cmd.path, nil, logger)
		if err != nil {
			logger.Error("codebase indexing failed", "operation", "codebase.index", "result", "failed", "error", err)
			return 1
		}
		fmt.Fprintf(stdout, "Codebase indexing completed: %d files indexed, %d symbols extracted in %v\n", stats.FilesIndexed, stats.SymbolsCount, stats.Duration)
	case "harness":
		options := serverruntime.HarnessOptions{Mode: cmd.harnessMode, Harness: normalizeHarnessCLI(cmd.harness), Engine: normalizeHarnessEngineCLI(cmd.engine), Endpoint: cmd.endpoint, Command: cmd.engineCmd, Scope: cmd.scope, Project: cmd.projectID, ConfigPath: cmd.configFile, Apply: cmd.apply, DryRun: cmd.dryRun, BinaryName: "ogm-lw"}
		if cmd.printOnly {
			options.Mode = serverruntime.HarnessModePrint
		}
		if err := deps.harness(ctx, cfg, options, stdout, logger); err != nil {
			fmt.Fprintf(stderr, "harness error: %v\n", err)
			logger.Error("harness setup failed", "operation", "harness."+string(options.Mode), "result", "failed")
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
	if len(args) > 0 && args[0] == "--h" {
		return parseHarnessShortcut(args[1:])
	}
	if len(args) > 0 {
		if args[0] == "" {
			return command{}, false, false
		}
		switch args[0] {
		case "help", "-h", "--help", "-help":
			return command{}, true, true
		case "serve", "migrate", "bootstrap", "mcp", "index", "backup", "restore", "integrity", "checkpoint", "fts-rebuild", "vacuum", "export", "import", "retention", "hold-create", "hold-list", "hold-release":
			return parseFlags(args[0], args[1:], false)
		case "harness":
			return parseHarnessCommand(args[1:])
		default:
			if args[0][0] != '-' {
				return command{}, false, false
			}
		}
	}
	return parseFlags("serve", args, true)
}

func parseHarnessShortcut(args []string) (command, bool, bool) {
	if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return command{}, false, false
	}
	cmd, help, valid := parseHarnessFlags("install", args[1:])
	cmd.harness = args[0]
	return cmd, help, valid
}

func parseHarnessCommand(args []string) (command, bool, bool) {
	if len(args) == 0 {
		return command{}, false, false
	}
	subcommand := args[0]
	if subcommand == "help" || subcommand == "-h" || subcommand == "--help" || subcommand == "-help" {
		return command{}, true, true
	}
	switch subcommand {
	case "install", "print", "doctor":
		return parseHarnessFlags(subcommand, args[1:])
	default:
		return command{}, false, false
	}
}

func parseHarnessFlags(subcommand string, args []string) (command, bool, bool) {
	flags := flag.NewFlagSet("harness "+subcommand, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configFile := flags.String("config", "", "")
	harness := flags.String("harness", "", "")
	engine := flags.String("engine", "binary", "")
	endpoint := flags.String("endpoint", "", "")
	engineCommand := flags.String("command", "", "")
	scope := flags.String("scope", "user", "")
	project := flags.String("project", "default", "")
	dryRun := flags.Bool("dry-run", false, "")
	printOnly := flags.Bool("print", false, "")
	apply := flags.Bool("apply", false, "")
	if err := flags.Parse(args); err != nil {
		return command{}, errors.Is(err, flag.ErrHelp), errors.Is(err, flag.ErrHelp)
	}
	if flags.NArg() != 0 || *scope != "user" {
		return command{}, false, false
	}
	mode := serverruntime.HarnessMode(subcommand)
	if mode == "install" {
		mode = serverruntime.HarnessModeInstall
	}
	if mode == "print" {
		mode = serverruntime.HarnessModePrint
	}
	if mode == "doctor" {
		mode = serverruntime.HarnessModeDoctor
	}
	if *harness == "" && subcommand != "install" {
		return command{}, false, false
	}
	if *dryRun && *apply || *printOnly && *apply || *printOnly && *dryRun {
		return command{}, false, false
	}
	return command{name: "harness", configFile: *configFile, harness: *harness, engine: *engine, endpoint: *endpoint, engineCmd: *engineCommand, harnessMode: mode, scope: *scope, projectID: *project, apply: *apply, dryRun: *dryRun, printOnly: *printOnly}, false, true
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
		"serve": {"config": true}, "migrate": {"config": true}, "bootstrap": {"config": true}, "mcp": {"config": true}, "index": {"config": true, "project": true, "out": true},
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

func defaultHarnessConfigPath() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "ogm-lightweight", "config.json")
	}
	return filepath.Join(".", "ogm-lightweight", "config.json")
}

func normalizeHarnessCLI(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "claude", "claudecode", "claude_code":
		return "claude-code"
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

func normalizeHarnessEngineCLI(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "local":
		return "binary"
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

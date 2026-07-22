package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/ardiannurcahya/ogm-lightweight/internal/config"
	serverruntime "github.com/ardiannurcahya/ogm-lightweight/internal/runtime"
)

func main() {
	os.Exit(run())
}

func run() int {
	flags := flag.NewFlagSet("memory-server", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	configFile := flags.String("config", "", "path to a JSON configuration file")
	migrateOnly := flags.Bool("migrate", false, "apply database migrations and exit")
	if err := flags.Parse(os.Args[1:]); err != nil {
		return 2
	}

	cfg, err := config.Load(*configFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "configuration error: %v\n", err)
		return 1
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: config.SlogLevel(cfg.Log.Level),
	}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *migrateOnly {
		if err := serverruntime.Migrate(ctx, cfg, logger); err != nil {
			logger.Error("database migration failed", "operation", "database.migrate", "result", "internal")
			return 1
		}
		return 0
	}

	if err := serverruntime.Run(ctx, cfg, logger); err != nil {
		logger.Error("server stopped", "operation", "server.run", "result", "internal")
		return 1
	}
	return 0
}

// Package runtime owns the process lifecycle and composes transport adapters.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/config"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

// Run keeps the single-binary process alive until cancellation. HTTP and
// database components are attached here by their dedicated foundation slices.
func Run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	database, err := storesqlite.Open(ctx, cfg.Database.Path)
	if err != nil {
		return err
	}
	defer database.Close()
	if err := database.Initialize(ctx, cfg.Database.AutoMigrate); err != nil && !errors.Is(err, storesqlite.ErrMigrationNeeded) {
		return err
	}

	httpRuntime := httpruntime.New(httpruntime.Options{
		MaxBodyBytes:   int64(cfg.Server.MaxBodyBytes),
		RequestTimeout: cfg.Server.RequestTimeout,
	}, database, logger)
	server := newHTTPServer(cfg, httpRuntime)
	listener, err := net.Listen("tcp", cfg.Server.Address)
	if err != nil {
		return errors.New("listen for HTTP requests")
	}
	defer listener.Close()

	logger.Info("server started",
		"operation", "server.run",
		"extraction_enabled", cfg.Extraction.Enabled,
		"result", "started",
	)
	if err := serveHTTP(ctx, server, listener, httpRuntime.SetDraining, cfg.Server.ShutdownTimeout); err != nil {
		return err
	}
	logger.Info("server stopped", "operation", "server.run", "result", "cancelled")
	return nil
}

func newHTTPServer(cfg config.Config, handler http.Handler) *http.Server {
	return &http.Server{
		Handler:                      handler,
		ReadHeaderTimeout:            cfg.Server.ReadHeaderTimeout,
		ReadTimeout:                  cfg.Server.ReadTimeout,
		WriteTimeout:                 cfg.Server.WriteTimeout,
		IdleTimeout:                  cfg.Server.IdleTimeout,
		MaxHeaderBytes:               cfg.Server.MaxHeaderBytes,
		ErrorLog:                     log.New(io.Discard, "", 0),
		DisableGeneralOptionsHandler: true,
	}
}

func serveHTTP(ctx context.Context, server *http.Server, listener net.Listener, setDraining func(), shutdownTimeout time.Duration) error {
	serveResult := make(chan error, 1)
	go func() { serveResult <- server.Serve(listener) }()
	select {
	case err := <-serveResult:
		if !errors.Is(err, http.ErrServerClosed) {
			return errors.New("serve HTTP requests")
		}
		return nil
	case <-ctx.Done():
		setDraining()
		shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			_ = server.Close()
			return fmt.Errorf("drain HTTP server: %w", err)
		}
		if err := <-serveResult; !errors.Is(err, http.ErrServerClosed) {
			return errors.New("serve HTTP requests")
		}
		return nil
	}
}

// Migrate applies all pending migrations and validates database integrity
// without starting a transport listener.
func Migrate(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	database, err := storesqlite.Open(ctx, cfg.Database.Path)
	if err != nil {
		return err
	}
	defer database.Close()
	if err := database.Initialize(ctx, true); err != nil {
		return err
	}
	logger.Info("database migrated", "operation", "database.migrate", "result", "success")
	return nil
}

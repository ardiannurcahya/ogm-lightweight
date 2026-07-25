// Package runtime owns the process lifecycle and composes transport adapters.
package runtime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	"github.com/ardiannurcahya/ogm-lightweight/internal/config"
	"github.com/ardiannurcahya/ogm-lightweight/internal/extraction"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/mcp"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/rest"
)

// Run keeps the single-binary process alive until cancellation. HTTP and
// database components are attached here by their dedicated foundation slices.
func Run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	var operationLock *storesqlite.OperationLock
	var err error
	if cfg.Database.AutoMigrate {
		operationLock, err = storesqlite.AcquireOperationLock(ctx, cfg.Database.Path)
	} else {
		operationLock, err = storesqlite.AcquireServiceLock(ctx, cfg.Database.Path)
	}
	if err != nil {
		return err
	}
	defer operationLock.Close()
	database, err := storesqlite.Open(ctx, cfg.Database.Path)
	if err != nil {
		return err
	}
	defer database.Close()
	if err := database.Initialize(ctx, cfg.Database.AutoMigrate); err != nil && !errors.Is(err, storesqlite.ErrMigrationNeeded) {
		return err
	}
	if cfg.Database.AutoMigrate {
		if err := operationLock.Downgrade(); err != nil {
			return err
		}
	}

	httpRuntime := httpruntime.New(httpruntime.Options{
		MaxBodyBytes:   int64(cfg.Server.MaxBodyBytes),
		RequestTimeout: cfg.Server.RequestTimeout,
	}, database, logger)
	signingKey := cfg.Token.SigningKey
	if signingKey == "" {
		value := make([]byte, 32)
		if _, err := rand.Read(value); err != nil {
			return errors.New("generate access token signing key")
		}
		signingKey = string(value)
	}
	tokenManager, err := auth.NewTokenManager(cfg.Token.Issuer, signingKey, cfg.Token.AccessTTL)
	if err != nil {
		return err
	}
	security := application.NewSecurity(database, tokenManager, cfg.Token.RefreshTTL, cfg.RateLimit.RequestsPerMinute, cfg.RateLimit.Burst)
	memory := application.NewMemory(database, security)
	graph := application.NewGraph(database, security)
	securityHandler := rest.NewSecurityHandler(security)
	securityHandler.Register(httpRuntime)
	rest.NewMemoryHandler(memory, securityHandler).Register(httpRuntime)
	rest.NewGraphHandler(graph, securityHandler).Register(httpRuntime)
	var provider extraction.Provider
	if cfg.Extraction.Enabled {
		provider = extraction.NewOpenAICompatible(cfg.Extraction)
	}
	rest.NewKnowledgeHandler(application.NewKnowledge(database, database, security, provider, cfg.Extraction.Enabled), securityHandler).Register(httpRuntime)
	rest.NewAdminHandler(security, rest.AdminOptions{Memory: memory, SecureCookies: cfg.Admin.SecureCookies}).Register(httpRuntime)
	mcpServer := mcp.NewWithOptions(mcp.Services{Memory: memory, Graph: graph, Security: security}, mcpOptions(cfg))
	mcpServer.Register(httpRuntime)
	defer mcpServer.Close()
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

// MCP runs the stdio transport without opening a network listener or daemon.
func MCP(ctx context.Context, cfg config.Config, input io.Reader, output io.Writer, credential, projectID string, logger *slog.Logger) error {
	var operationLock *storesqlite.OperationLock
	var err error
	if cfg.Database.AutoMigrate {
		operationLock, err = storesqlite.AcquireOperationLock(ctx, cfg.Database.Path)
	} else {
		operationLock, err = storesqlite.AcquireServiceLock(ctx, cfg.Database.Path)
	}
	if err != nil {
		return err
	}
	defer operationLock.Close()
	database, err := storesqlite.Open(ctx, cfg.Database.Path)
	if err != nil {
		return err
	}
	defer database.Close()
	if err := database.Initialize(ctx, cfg.Database.AutoMigrate); err != nil {
		return err
	}
	if cfg.Database.AutoMigrate {
		if err := operationLock.Downgrade(); err != nil {
			return err
		}
	}
	signingKey := cfg.Token.SigningKey
	if signingKey == "" {
		value := make([]byte, 32)
		if _, err := rand.Read(value); err != nil {
			return errors.New("generate access token signing key")
		}
		signingKey = string(value)
	}
	manager, err := auth.NewTokenManager(cfg.Token.Issuer, signingKey, cfg.Token.AccessTTL)
	if err != nil {
		return err
	}
	security := application.NewSecurity(database, manager, cfg.Token.RefreshTTL, cfg.RateLimit.RequestsPerMinute, cfg.RateLimit.Burst)
	server := mcp.NewWithOptions(mcp.Services{Memory: application.NewMemory(database, security), Graph: application.NewGraph(database, security), Security: security}, mcpOptions(cfg))
	logger.Info("MCP stdio started", "operation", "mcp.stdio", "result", "started")
	if err := server.ServeStdio(ctx, input, output, credential, projectID); err != nil {
		return err
	}
	logger.Info("MCP stdio stopped", "operation", "mcp.stdio", "result", "stopped")
	return nil
}

func mcpOptions(cfg config.Config) mcp.Options {
	return mcp.Options{
		AllowedOrigins: cfg.MCP.AllowedOrigins,
		SessionTTL:     cfg.MCP.SessionTTL,
		MaxSessions:    cfg.MCP.MaxSessions,
		MaxBatchSize:   cfg.MCP.MaxBatchSize,
	}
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
			return fmt.Errorf("serve HTTP requests: %w", err)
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
			return fmt.Errorf("serve HTTP requests: %w", err)
		}
		return nil
	}
}

// Migrate applies all pending migrations and validates database integrity
// without starting a transport listener.
func Migrate(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	operationLock, err := storesqlite.AcquireOperationLock(ctx, cfg.Database.Path)
	if err != nil {
		return err
	}
	defer operationLock.Close()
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

// Bootstrap creates the one initial administrator without exposing setup over HTTP.
func Bootstrap(ctx context.Context, cfg config.Config, email, password string, logger *slog.Logger) error {
	operationLock, err := storesqlite.AcquireOperationLock(ctx, cfg.Database.Path)
	if err != nil {
		return err
	}
	defer operationLock.Close()
	database, err := storesqlite.Open(ctx, cfg.Database.Path)
	if err != nil {
		return err
	}
	defer database.Close()
	if err := database.Initialize(ctx, true); err != nil {
		return err
	}
	manager, err := auth.NewTokenManager(cfg.Token.Issuer, "offline-bootstrap-signing-key-000000", cfg.Token.AccessTTL)
	if err != nil {
		return err
	}
	security := application.NewSecurity(database, manager, cfg.Token.RefreshTTL, cfg.RateLimit.RequestsPerMinute, cfg.RateLimit.Burst)
	if _, err := security.BootstrapAdmin(ctx, email, password); err != nil {
		return err
	}
	logger.Info("initial administrator created", "operation", "security.bootstrap", "result", "success")
	return nil
}

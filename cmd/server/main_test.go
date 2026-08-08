package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ardiannurcahya/ogm-lightweight/internal/config"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
	serverruntime "github.com/ardiannurcahya/ogm-lightweight/internal/runtime"
)

func TestRunHelp(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"-h"}, {"serve", "-help"}, {"migrate", "--help"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			called := false
			deps := stubDependencies()
			deps.load = func(string) (config.Config, error) {
				called = true
				return config.Config{}, nil
			}

			if code := run(context.Background(), args, &stdout, &stderr, deps); code != 0 {
				t.Fatalf("run() code = %d, want 0", code)
			}
			if stdout.String() != usage || stderr.Len() != 0 {
				t.Fatalf("output = stdout %q stderr %q", stdout.String(), stderr.String())
			}
			if called {
				t.Fatal("help loaded configuration")
			}
		})
	}
}

func TestRunInvalidUsage(t *testing.T) {
	secret := "positional-secret-that-must-not-be-printed"
	for _, args := range [][]string{{""}, {"unknown"}, {"serve", secret}, {"serve", "-migrate"}, {"migrate", "-unknown-secret-flag"}, {"-config"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(context.Background(), args, &stdout, &stderr, stubDependencies()); code != 2 {
				t.Fatalf("run() code = %d, want 2", code)
			}
			if stdout.Len() != 0 || !strings.Contains(stderr.String(), "invalid usage") || !strings.Contains(stderr.String(), usage) {
				t.Fatalf("output = stdout %q stderr %q", stdout.String(), stderr.String())
			}
			if strings.Contains(stderr.String(), secret) || strings.Contains(stderr.String(), "unknown-secret-flag") {
				t.Fatalf("invalid usage exposed input: %q", stderr.String())
			}
		})
	}
}

func TestRunPropagatesExplicitConfig(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
	}{
		{"explicit serve", []string{"serve", "-config", "serve.json"}},
		{"explicit migrate", []string{"migrate", "-config=migrate.json"}},
		{"legacy serve", []string{"-config", "legacy-serve.json"}},
		{"legacy migrate", []string{"-config", "legacy-migrate.json", "-migrate"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var loaded string
			var served, migrated bool
			deps := stubDependencies()
			deps.load = func(path string) (config.Config, error) {
				loaded = path
				return config.Default(), nil
			}
			deps.serve = func(context.Context, config.Config, *slog.Logger) error { served = true; return nil }
			deps.migrate = func(context.Context, config.Config, *slog.Logger) error { migrated = true; return nil }

			if code := run(context.Background(), test.args, &bytes.Buffer{}, &bytes.Buffer{}, deps); code != 0 {
				t.Fatalf("run() code = %d, want 0", code)
			}
			wantPath := strings.TrimPrefix(test.args[len(test.args)-1], "-config=")
			if test.name == "legacy migrate" {
				wantPath = "legacy-migrate.json"
			}
			if loaded != wantPath {
				t.Fatalf("loaded path = %q, want %q", loaded, wantPath)
			}
			wantMigrate := strings.Contains(test.name, "migrate")
			if served == wantMigrate || migrated != wantMigrate {
				t.Fatalf("dispatch = serve %t migrate %t", served, migrated)
			}
		})
	}
}

func TestRunConfigPrecedenceAndPropagation(t *testing.T) {
	directory := t.TempDir()
	environmentFile := filepath.Join(directory, "environment.json")
	commandFile := filepath.Join(directory, "command.json")
	if err := os.WriteFile(environmentFile, []byte(`{"server":{"address":"127.0.0.1:1001"}}`), 0o600); err != nil {
		t.Fatalf("write environment config: %v", err)
	}
	if err := os.WriteFile(commandFile, []byte(`{"server":{"address":"127.0.0.1:1002"}}`), 0o600); err != nil {
		t.Fatalf("write command config: %v", err)
	}
	t.Setenv("MEMORY_CONFIG_FILE", environmentFile)
	t.Setenv("MEMORY_SERVER_ADDRESS", "127.0.0.1:1003")

	deps := stubDependencies()
	deps.load = config.Load
	deps.serve = func(_ context.Context, got config.Config, _ *slog.Logger) error {
		if got.Server.Address != "127.0.0.1:1003" {
			t.Fatalf("serve address = %q, want individual environment override", got.Server.Address)
		}
		return nil
	}
	if code := run(context.Background(), []string{"serve", "-config", commandFile}, &bytes.Buffer{}, &bytes.Buffer{}, deps); code != 0 {
		t.Fatalf("run() code = %d, want 0", code)
	}

	if err := os.Unsetenv("MEMORY_SERVER_ADDRESS"); err != nil {
		t.Fatalf("unset server address: %v", err)
	}
	deps.serve = func(_ context.Context, got config.Config, _ *slog.Logger) error {
		if got.Server.Address != "127.0.0.1:1002" {
			t.Fatalf("serve address = %q, want explicit command file", got.Server.Address)
		}
		return nil
	}
	if code := run(context.Background(), []string{"serve", "-config", commandFile}, &bytes.Buffer{}, &bytes.Buffer{}, deps); code != 0 {
		t.Fatalf("run() code = %d, want 0", code)
	}
}

func TestRunUsesLoaderConfiguration(t *testing.T) {
	want := config.Default()
	want.Server.Address = "127.0.0.1:4321"
	deps := stubDependencies()
	deps.load = func(path string) (config.Config, error) {
		if path != "command.json" {
			t.Fatalf("load path = %q", path)
		}
		return want, nil
	}
	deps.serve = func(_ context.Context, got config.Config, _ *slog.Logger) error {
		if got.Server.Address != want.Server.Address {
			t.Fatalf("serve config address = %q", got.Server.Address)
		}
		return nil
	}

	if code := run(context.Background(), []string{"serve", "-config", "command.json"}, &bytes.Buffer{}, &bytes.Buffer{}, deps); code != 0 {
		t.Fatalf("run() code = %d, want 0", code)
	}
}

func TestRunPropagatesCancellationToServe(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	deps := stubDependencies()
	deps.serve = func(got context.Context, _ config.Config, _ *slog.Logger) error {
		called = true
		if !errors.Is(got.Err(), context.Canceled) {
			t.Fatalf("serve context error = %v, want canceled", got.Err())
		}
		return nil
	}

	if code := run(ctx, []string{"serve"}, &bytes.Buffer{}, &bytes.Buffer{}, deps); code != 0 {
		t.Fatalf("run() code = %d, want 0", code)
	}
	if !called {
		t.Fatal("serve was not called")
	}
}

func TestRunExitCodesAndSecretSafeErrors(t *testing.T) {
	secret := "dependency-secret-that-must-not-be-printed"
	for _, test := range []struct {
		name       string
		args       []string
		configure  func(*dependencies)
		wantOutput string
	}{
		{"configuration", []string{"serve"}, func(deps *dependencies) {
			deps.load = func(string) (config.Config, error) { return config.Config{}, errors.New("invalid token.signing_key") }
		}, "configuration error: invalid token.signing_key"},
		{"serve", []string{"serve"}, func(deps *dependencies) {
			deps.serve = func(context.Context, config.Config, *slog.Logger) error { return errors.New(secret) }
		}, "server stopped"},
		{"migrate", []string{"migrate"}, func(deps *dependencies) {
			deps.migrate = func(context.Context, config.Config, *slog.Logger) error { return errors.New(secret) }
		}, "database migration failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			deps := stubDependencies()
			test.configure(&deps)
			var stdout, stderr bytes.Buffer
			if code := run(context.Background(), test.args, &stdout, &stderr, deps); code != 1 {
				t.Fatalf("run() code = %d, want 1", code)
			}
			output := stdout.String() + stderr.String()
			if !strings.Contains(output, test.wantOutput) {
				t.Fatalf("output %q does not contain %q", output, test.wantOutput)
			}
			if strings.Contains(output, secret) {
				t.Fatalf("output exposed dependency error: %q", output)
			}
		})
	}
}

func TestBootstrapUsesEnvironmentWithoutExposingSecrets(t *testing.T) {
	secret := "bootstrap-secret-that-must-not-be-printed"
	t.Setenv("MEMORY_BOOTSTRAP_EMAIL", "owner@example.com")
	t.Setenv("MEMORY_BOOTSTRAP_PASSWORD", secret)
	deps := stubDependencies()
	called := false
	deps.bootstrap = func(_ context.Context, _ config.Config, email, password string, _ *slog.Logger) error {
		called = true
		if email != "owner@example.com" || password != secret {
			t.Fatal("bootstrap input mismatch")
		}
		return errors.New(secret)
	}
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"bootstrap"}, &stdout, &stderr, deps); code != 1 {
		t.Fatalf("run code = %d", code)
	}
	if !called || strings.Contains(stdout.String()+stderr.String(), secret) {
		t.Fatal("bootstrap failed to call dependency or leaked secret")
	}
}

func TestMCPUsesProtectedEnvironmentAndKeepsProtocolOnStdout(t *testing.T) {
	secret := "mcp-secret-that-must-not-be-printed"
	t.Setenv("MEMORY_MCP_CREDENTIAL", secret)
	t.Setenv("MEMORY_MCP_PROJECT_ID", "project-id")
	deps := stubDependencies()
	called := false
	deps.mcp = func(_ context.Context, _ config.Config, _ io.Reader, output io.Writer, credential, projectID string, logger *slog.Logger) error {
		called = true
		if credential != secret || projectID != "project-id" {
			t.Fatal("MCP environment mapping mismatch")
		}
		_, _ = output.Write([]byte("protocol\n"))
		logger.Info("transport log")
		return nil
	}
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"mcp"}, &stdout, &stderr, deps); code != 0 {
		t.Fatalf("run code = %d", code)
	}
	if !called || stdout.String() != "protocol\n" || !strings.Contains(stderr.String(), "transport log") {
		t.Fatalf("MCP output = stdout %q stderr %q", stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String()+stderr.String(), secret) {
		t.Fatal("MCP output exposed credential")
	}
}

func TestMCPReportsActionableDatabaseLockConflict(t *testing.T) {
	t.Setenv("MEMORY_MCP_CREDENTIAL", "protected-key")
	t.Setenv("MEMORY_MCP_PROJECT_ID", "project-id")
	deps := stubDependencies()
	deps.mcp = func(context.Context, config.Config, io.Reader, io.Writer, string, string, *slog.Logger) error {
		return storesqlite.ErrDatabaseInUse
	}
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"mcp"}, &stdout, &stderr, deps); code != 1 {
		t.Fatalf("run code = %d", code)
	}
	if !strings.Contains(stderr.String(), "database.auto_migrate=false") || strings.Contains(stderr.String(), "protected-key") {
		t.Fatalf("MCP diagnostic = %q", stderr.String())
	}
}

func TestServeReportsActionableDatabaseLockConflict(t *testing.T) {
	deps := stubDependencies()
	deps.serve = func(context.Context, config.Config, *slog.Logger) error {
		return storesqlite.ErrDatabaseInUse
	}
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"serve"}, &stdout, &stderr, deps); code != 1 {
		t.Fatalf("run code = %d", code)
	}
	if !strings.Contains(stderr.String(), "stop stale MCP/service processes") {
		t.Fatalf("server diagnostic = %q", stderr.String())
	}
}

func TestHarnessShortcutPrintKeepsPreviewSideEffectFree(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", directory)
	deps := stubDependencies()
	loaded := false
	deps.load = func(string) (config.Config, error) {
		loaded = true
		return config.Default(), nil
	}
	called := false
	deps.harness = func(_ context.Context, _ config.Config, options serverruntime.HarnessOptions, output io.Writer, _ *slog.Logger) error {
		called = true
		if options.Harness != "opencode" || options.Mode != serverruntime.HarnessModePrint || options.Apply {
			t.Fatalf("harness options = %+v", options)
		}
		_, _ = output.Write([]byte("snippet\n"))
		return nil
	}
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"--h", "opencode", "--print"}, &stdout, &stderr, deps); code != 0 {
		t.Fatalf("run code = %d stderr = %q", code, stderr.String())
	}
	if !called || loaded || stdout.String() != "snippet\n" {
		t.Fatalf("called=%t loaded=%t stdout=%q", called, loaded, stdout.String())
	}
	if _, err := os.Stat(filepath.Join(directory, "ogm-lightweight", "config.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview created config: %v", err)
	}
}

func TestHarnessApplyDispatchesWithoutProvisioningEngine(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", directory)
	deps := stubDependencies()
	loaded := false
	deps.load = func(path string) (config.Config, error) {
		loaded = true
		if path != filepath.Join(directory, "ogm-lightweight", "config.json") {
			t.Fatalf("loaded path = %q", path)
		}
		cfg := config.Default()
		cfg.Database.Path = "/var/lib/ogm/memory.db"
		return cfg, nil
	}
	called := false
	deps.harness = func(_ context.Context, got config.Config, options serverruntime.HarnessOptions, _ io.Writer, _ *slog.Logger) error {
		called = true
		if options.Harness != "claude-code" || options.Engine != "docker" || options.Mode != serverruntime.HarnessModeInstall || !options.Apply || options.Project != "default" {
			t.Fatalf("harness options = %+v", options)
		}
		if got.Database.Path != "/var/lib/ogm/memory.db" {
			t.Fatalf("database config = %+v", got.Database)
		}
		return nil
	}
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"harness", "install", "--harness", "claude", "--engine", "docker", "--apply"}, &stdout, &stderr, deps); code != 0 {
		t.Fatalf("run code = %d stderr = %q", code, stderr.String())
	}
	if !called || !loaded {
		t.Fatalf("called=%t loaded=%t", called, loaded)
	}
	if _, err := os.Stat(filepath.Join(directory, "ogm-lightweight", "config.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("harness install provisioned engine config: %v", err)
	}
}

func TestHarnessRejectsConflictingModes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"--h", "opencode", "--dry-run", "--apply"}, &stdout, &stderr, stubDependencies()); code != 2 {
		t.Fatalf("run code = %d, want 2", code)
	}
}

func TestMaintenanceKeepsMachineOutputSeparateFromLogs(t *testing.T) {
	deps := stubDependencies()
	deps.maintenance = func(_ context.Context, _ config.Config, _ serverruntime.MaintenanceOptions, output io.Writer, logger *slog.Logger) error {
		_, _ = output.Write([]byte("{\"eligible\":1}\n"))
		logger.Info("maintenance log")
		return nil
	}
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"retention", "-older-than", "1h"}, &stdout, &stderr, deps); code != 0 {
		t.Fatalf("run code = %d", code)
	}
	if stdout.String() != "{\"eligible\":1}\n" || !strings.Contains(stderr.String(), "maintenance log") {
		t.Fatalf("maintenance output = stdout %q stderr %q", stdout.String(), stderr.String())
	}
}

func stubDependencies() dependencies {
	return dependencies{
		load:      func(string) (config.Config, error) { return config.Default(), nil },
		serve:     func(context.Context, config.Config, *slog.Logger) error { return nil },
		migrate:   func(context.Context, config.Config, *slog.Logger) error { return nil },
		bootstrap: func(context.Context, config.Config, string, string, *slog.Logger) error { return nil },
		mcp: func(context.Context, config.Config, io.Reader, io.Writer, string, string, *slog.Logger) error {
			return nil
		},
		harness: func(context.Context, config.Config, serverruntime.HarnessOptions, io.Writer, *slog.Logger) error {
			return nil
		},
		maintenance: func(context.Context, config.Config, serverruntime.MaintenanceOptions, io.Writer, *slog.Logger) error {
			return nil
		},
	}
}

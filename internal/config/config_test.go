package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultIsValidAndExtractionIsOptional(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate() error = %v", err)
	}
	if cfg.Extraction.Enabled {
		t.Fatal("extraction must be disabled by default")
	}
	if cfg.Database.Path == "" || cfg.Server.Address == "" {
		t.Fatal("local SQLite and server defaults must be present")
	}
	if !cfg.Database.AutoMigrate {
		t.Fatal("development database must auto-migrate by default")
	}
	if cfg.Server.MaxHeaderBytes <= 0 || cfg.Server.MaxBodyBytes <= 0 ||
		cfg.Server.RequestTimeout <= 0 || cfg.Server.ShutdownTimeout <= 0 {
		t.Fatal("HTTP safety defaults must be positive")
	}
}

func TestLoadPrecedence(t *testing.T) {
	clearEnvironment(t)
	path := writeConfig(t, `{
  "server": {"address": "127.0.0.1:9000"},
  "database": {"path": "from-file.db", "auto_migrate": false},
  "log": {"level": "warn"},
  "token": {"access_ttl": "20m", "refresh_ttl": "48h"},
  "rate_limit": {"requests_per_minute": 90, "burst": 15}
}`)
	t.Setenv("MEMORY_SERVER_ADDRESS", "127.0.0.1:9100")
	t.Setenv("MEMORY_LOG_LEVEL", "debug")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Server.Address != "127.0.0.1:9100" {
		t.Fatalf("server address = %q, want environment value", cfg.Server.Address)
	}
	if cfg.Database.Path != "from-file.db" {
		t.Fatalf("database path = %q, want file value", cfg.Database.Path)
	}
	if cfg.Database.AutoMigrate {
		t.Fatal("database auto-migrate = true, want file value false")
	}
	if cfg.Log.Level != "debug" {
		t.Fatalf("log level = %q, want environment value", cfg.Log.Level)
	}
	if cfg.Token.AccessTTL != 20*time.Minute || cfg.Token.RefreshTTL != 48*time.Hour {
		t.Fatal("token duration values were not parsed from the file")
	}
}

func TestLoadServerLimitsAndTimeouts(t *testing.T) {
	clearEnvironment(t)
	path := writeConfig(t, `{
  "server": {
    "max_header_bytes": 2048,
    "max_body_bytes": 4096,
    "read_header_timeout": "1s",
    "read_timeout": "2s",
    "write_timeout": "9s",
    "idle_timeout": "4s",
    "request_timeout": "5s",
    "shutdown_timeout": "6s"
  }
}`)
	t.Setenv("MEMORY_SERVER_MAX_BODY_BYTES", "8192")
	t.Setenv("MEMORY_SERVER_REQUEST_TIMEOUT", "7s")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Server.MaxHeaderBytes != 2048 || cfg.Server.MaxBodyBytes != 8192 {
		t.Fatalf("server limits = (%d, %d), want (2048, 8192)", cfg.Server.MaxHeaderBytes, cfg.Server.MaxBodyBytes)
	}
	if cfg.Server.ReadHeaderTimeout != time.Second || cfg.Server.ReadTimeout != 2*time.Second ||
		cfg.Server.WriteTimeout != 9*time.Second || cfg.Server.IdleTimeout != 4*time.Second ||
		cfg.Server.RequestTimeout != 7*time.Second || cfg.Server.ShutdownTimeout != 6*time.Second {
		t.Fatal("server timeouts did not follow file/environment precedence")
	}
}

func TestValidateRejectsInvalidHTTPSetting(t *testing.T) {
	cfg := Default()
	cfg.Server.MaxBodyBytes = 0
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "server.max_body_bytes") {
		t.Fatalf("Validate() error = %v, want max body validation", err)
	}
	cfg = Default()
	cfg.Server.ShutdownTimeout = 0
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "server.shutdown_timeout") {
		t.Fatalf("Validate() error = %v, want shutdown timeout validation", err)
	}
	cfg = Default()
	cfg.Server.WriteTimeout = cfg.Server.RequestTimeout
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "server.write_timeout") {
		t.Fatalf("Validate() error = %v, want write/request timeout relationship validation", err)
	}
}

func TestLoadUsesEnvironmentConfigFile(t *testing.T) {
	clearEnvironment(t)
	path := writeConfig(t, `{"server":{"address":"127.0.0.1:9200"}}`)
	t.Setenv("MEMORY_CONFIG_FILE", path)

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Server.Address != "127.0.0.1:9200" {
		t.Fatalf("server address = %q, want environment-selected file value", cfg.Server.Address)
	}
}

func TestDatabaseAutoMigrateEnvironmentOverridesFile(t *testing.T) {
	clearEnvironment(t)
	path := writeConfig(t, `{"database":{"auto_migrate":false}}`)
	t.Setenv("MEMORY_DATABASE_AUTO_MIGRATE", "true")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Database.AutoMigrate {
		t.Fatal("database auto-migrate = false, want environment value true")
	}
}

func TestExplicitConfigFileOverridesEnvironmentConfigFile(t *testing.T) {
	clearEnvironment(t)
	environmentPath := writeNamedConfig(t, "environment.json", `{"server":{"address":"127.0.0.1:9200"}}`)
	explicitPath := writeNamedConfig(t, "explicit.json", `{"server":{"address":"127.0.0.1:9300"}}`)
	t.Setenv("MEMORY_CONFIG_FILE", environmentPath)

	cfg, err := Load(explicitPath)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Server.Address != "127.0.0.1:9300" {
		t.Fatalf("server address = %q, want explicit file value", cfg.Server.Address)
	}
}

func TestLoadRejectsUnknownFileField(t *testing.T) {
	clearEnvironment(t)
	path := writeConfig(t, `{"database":{"secret_path":"do-not-print-this"}}`)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() error = nil, want unknown field error")
	}
	if strings.Contains(err.Error(), "do-not-print-this") {
		t.Fatalf("error exposed configured value: %v", err)
	}
}

func TestLoadRejectsNonObjectFile(t *testing.T) {
	clearEnvironment(t)
	path := writeConfig(t, `null`)

	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "JSON object") {
		t.Fatalf("Load() error = %v, want non-object JSON error", err)
	}
}

func TestLoadRejectsNestedNull(t *testing.T) {
	clearEnvironment(t)
	path := writeConfig(t, `{"server":{"address":null}}`)

	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "null") {
		t.Fatalf("Load() error = %v, want nested null error", err)
	}
}

func TestLoadRejectsInvalidListenAddressFromFileAndEnvironment(t *testing.T) {
	tests := []struct {
		name string
		load func(*testing.T) error
	}{
		{
			name: "file",
			load: func(t *testing.T) error {
				path := writeConfig(t, `{"server":{"address":"not a listen address"}}`)
				_, err := Load(path)
				return err
			},
		},
		{
			name: "environment",
			load: func(t *testing.T) error {
				t.Setenv("MEMORY_SERVER_ADDRESS", "not a listen address")
				_, err := Load("")
				return err
			},
		},
		{
			name: "invalid hostname",
			load: func(t *testing.T) error {
				t.Setenv("MEMORY_SERVER_ADDRESS", "invalid host name:8080")
				_, err := Load("")
				return err
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clearEnvironment(t)
			err := test.load(t)
			if err == nil || !strings.Contains(err.Error(), "server.address") {
				t.Fatalf("Load() error = %v, want listen-address error", err)
			}
			if strings.Contains(err.Error(), "not a listen address") || strings.Contains(err.Error(), "invalid host name") {
				t.Fatalf("error exposed configured value: %v", err)
			}
		})
	}
}

func TestValidateRejectsOutOfRangeListenPort(t *testing.T) {
	cfg := Default()
	cfg.Server.Address = "127.0.0.1:70000"

	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "server.address port") {
		t.Fatalf("Validate() error = %v, want port range error", err)
	}
}

func TestLoadRejectsInvalidEnvironmentWithoutValue(t *testing.T) {
	clearEnvironment(t)
	secret := "provider-secret-that-must-not-appear"
	t.Setenv("MEMORY_EXTRACTION_ENABLED", "true")
	t.Setenv("MEMORY_EXTRACTION_BASE_URL", "https://provider.example/v1")
	t.Setenv("MEMORY_EXTRACTION_API_KEY", secret)
	t.Setenv("MEMORY_EXTRACTION_MODEL", "")

	_, err := Load("")
	if err == nil {
		t.Fatal("Load() error = nil, want extraction validation error")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "provider.example") {
		t.Fatalf("error exposed configured value: %v", err)
	}
	if !strings.Contains(err.Error(), "extraction.model") {
		t.Fatalf("error = %q, want actionable setting name", err)
	}
}

func TestLoadRejectsMalformedEnvironmentWithoutValue(t *testing.T) {
	clearEnvironment(t)
	value := "not-a-number-private-value"
	t.Setenv("MEMORY_RATE_LIMIT_BURST", value)

	_, err := Load("")
	if err == nil {
		t.Fatal("Load() error = nil, want parse error")
	}
	if strings.Contains(err.Error(), value) {
		t.Fatalf("error exposed configured value: %v", err)
	}
	if !strings.Contains(err.Error(), "MEMORY_RATE_LIMIT_BURST") {
		t.Fatalf("error = %q, want actionable environment name", err)
	}
}

func TestValidateRejectsIncompatibleSettings(t *testing.T) {
	cfg := Default()
	cfg.Token.AccessTTL = 2 * time.Hour
	cfg.Token.RefreshTTL = time.Hour

	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "token.refresh_ttl") {
		t.Fatalf("Validate() error = %v, want refresh/access incompatibility", err)
	}
}

func TestEnvironmentKeysAreUnique(t *testing.T) {
	seen := make(map[string]struct{})
	for _, key := range EnvironmentKeys() {
		if _, exists := seen[key]; exists {
			t.Fatalf("duplicate environment key %q", key)
		}
		seen[key] = struct{}{}
	}
}

func clearEnvironment(t *testing.T) {
	t.Helper()
	for _, key := range EnvironmentKeys() {
		if _, exists := os.LookupEnv(key); exists {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatalf("Unsetenv(%q): %v", key, err)
			}
		}
	}
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	return writeNamedConfig(t, "config.json", content)
}

func writeNamedConfig(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(): %v", err)
	}
	return path
}

// Package config loads and validates deployment configuration without exposing
// configured values in errors.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultServerAddress = "127.0.0.1:8080"
	defaultDatabasePath  = "memory.db"
)

var environmentKeys = []string{
	"MEMORY_CONFIG_FILE",
	"MEMORY_SERVER_ADDRESS",
	"MEMORY_SERVER_MAX_HEADER_BYTES",
	"MEMORY_SERVER_MAX_BODY_BYTES",
	"MEMORY_SERVER_READ_HEADER_TIMEOUT",
	"MEMORY_SERVER_READ_TIMEOUT",
	"MEMORY_SERVER_WRITE_TIMEOUT",
	"MEMORY_SERVER_IDLE_TIMEOUT",
	"MEMORY_SERVER_REQUEST_TIMEOUT",
	"MEMORY_SERVER_SHUTDOWN_TIMEOUT",
	"MEMORY_ADMIN_SECURE_COOKIES",
	"MEMORY_MCP_ALLOWED_ORIGINS",
	"MEMORY_MCP_SESSION_TTL",
	"MEMORY_MCP_MAX_SESSIONS",
	"MEMORY_MCP_MAX_BATCH_SIZE",
	"MEMORY_DATABASE_PATH",
	"MEMORY_DATABASE_AUTO_MIGRATE",
	"MEMORY_LOG_LEVEL",
	"MEMORY_TOKEN_ISSUER",
	"MEMORY_TOKEN_SIGNING_KEY",
	"MEMORY_TOKEN_ACCESS_TTL",
	"MEMORY_TOKEN_REFRESH_TTL",
	"MEMORY_RATE_LIMIT_REQUESTS_PER_MINUTE",
	"MEMORY_RATE_LIMIT_BURST",
	"MEMORY_EXTRACTION_ENABLED",
	"MEMORY_EXTRACTION_PROVIDER",
	"MEMORY_EXTRACTION_BASE_URL",
	"MEMORY_EXTRACTION_API_KEY",
	"MEMORY_EXTRACTION_MODEL",
	"MEMORY_EXTRACTION_TIMEOUT",
	"MEMORY_EXTRACTION_RETRIES",
	"MEMORY_EXTRACTION_CONCURRENCY",
	"MEMORY_EXTRACTION_ALLOW_PRIVATE_HTTP",
	"MEMORY_CODEBASE_ENABLED",
	"MEMORY_CODEBASE_ROOT_DIR",
	"MEMORY_CODEBASE_AUTO_SYNC",
	"MEMORY_CODEBASE_DEBOUNCE_MS",
}

// Config is the validated deployment configuration.
type Config struct {
	Server     ServerConfig
	MCP        MCPConfig
	Database   DatabaseConfig
	Log        LogConfig
	Token      TokenConfig
	RateLimit  RateLimitConfig
	Extraction ExtractionConfig
	Admin      AdminConfig
	Codebase   CodebaseConfig
}

type MCPConfig struct {
	AllowedOrigins []string
	SessionTTL     time.Duration
	MaxSessions    int
	MaxBatchSize   int
}

type ServerConfig struct {
	Address           string
	MaxHeaderBytes    int
	MaxBodyBytes      int
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	RequestTimeout    time.Duration
	ShutdownTimeout   time.Duration
}

type DatabaseConfig struct {
	Path        string
	AutoMigrate bool
}

type AdminConfig struct {
	SecureCookies bool
}

type LogConfig struct {
	Level string
}

type TokenConfig struct {
	Issuer     string
	SigningKey string
	AccessTTL  time.Duration
	RefreshTTL time.Duration
}

type RateLimitConfig struct {
	RequestsPerMinute int
	Burst             int
}

type ExtractionConfig struct {
	Enabled          bool
	Provider         string
	BaseURL          string
	APIKey           string
	Model            string
	Timeout          time.Duration
	Retries          int
	Concurrency      int
	AllowPrivateHTTP bool
}

type CodebaseConfig struct {
	Enabled        bool
	RootDir        string
	AutoSync       bool
	DebounceMs     int
	IgnorePatterns []string
}

// Default returns a local, SQLite-first configuration. Extraction remains off.
func Default() Config {
	return Config{
		Server: ServerConfig{
			Address:           defaultServerAddress,
			MaxHeaderBytes:    1 << 20,
			MaxBodyBytes:      1 << 20,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      35 * time.Second,
			IdleTimeout:       60 * time.Second,
			RequestTimeout:    30 * time.Second,
			ShutdownTimeout:   15 * time.Second,
		},
		MCP:      MCPConfig{SessionTTL: 30 * time.Minute, MaxSessions: 1000, MaxBatchSize: 20},
		Database: DatabaseConfig{Path: defaultDatabasePath, AutoMigrate: true},
		Log:      LogConfig{Level: "info"},
		Token: TokenConfig{
			Issuer:     "memory-server",
			AccessTTL:  15 * time.Minute,
			RefreshTTL: 30 * 24 * time.Hour,
		},
		RateLimit: RateLimitConfig{
			RequestsPerMinute: 120,
			Burst:             20,
		},
		Extraction: ExtractionConfig{
			Enabled:     false,
			Provider:    "openai-compatible",
			Timeout:     30 * time.Second,
			Retries:     2,
			Concurrency: 2,
		},
		Admin: AdminConfig{SecureCookies: false},
		Codebase: CodebaseConfig{
			Enabled:    true,
			RootDir:    ".",
			AutoSync:   true,
			DebounceMs: 400,
		},
	}
}

// Load applies defaults, then a JSON file, then MEMORY_* environment values.
// An explicit file path takes precedence over MEMORY_CONFIG_FILE.
func Load(filePath string) (Config, error) {
	cfg := Default()
	if filePath == "" {
		filePath = os.Getenv("MEMORY_CONFIG_FILE")
	}
	if filePath != "" {
		if err := applyFile(&cfg, filePath); err != nil {
			return Config{}, err
		}
	}
	if err := applyEnvironment(&cfg, os.LookupEnv); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// EnvironmentKeys returns the complete supported environment surface.
func EnvironmentKeys() []string {
	return append([]string(nil), environmentKeys...)
}

// Validate checks required and incompatible settings without including values
// in returned errors.
func (c Config) Validate() error {
	if strings.TrimSpace(c.Server.Address) == "" {
		return errors.New("server.address is required")
	}
	_, port, err := net.SplitHostPort(c.Server.Address)
	if err != nil {
		return errors.New("server.address must be a host:port listen address")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return errors.New("server.address port must be between 1 and 65535")
	}
	host, _, _ := net.SplitHostPort(c.Server.Address)
	if !validListenHost(host) {
		return errors.New("server.address host must be empty, an IP address, or a valid hostname")
	}
	if !c.Admin.SecureCookies && !isLoopbackHost(host) {
		return errors.New("admin.secure_cookies must be true when server.address is not loopback")
	}
	if c.Server.MaxHeaderBytes <= 0 {
		return errors.New("server.max_header_bytes must be greater than zero")
	}
	if c.Server.MaxBodyBytes <= 0 {
		return errors.New("server.max_body_bytes must be greater than zero")
	}
	for _, setting := range []struct {
		name     string
		duration time.Duration
	}{
		{"server.read_header_timeout", c.Server.ReadHeaderTimeout},
		{"server.read_timeout", c.Server.ReadTimeout},
		{"server.write_timeout", c.Server.WriteTimeout},
		{"server.idle_timeout", c.Server.IdleTimeout},
		{"server.request_timeout", c.Server.RequestTimeout},
		{"server.shutdown_timeout", c.Server.ShutdownTimeout},
	} {
		if setting.duration <= 0 {
			return fmt.Errorf("%s must be greater than zero", setting.name)
		}
	}
	if c.Server.WriteTimeout-c.Server.RequestTimeout < time.Second {
		return errors.New("server.write_timeout must exceed server.request_timeout by at least one second")
	}
	if c.MCP.SessionTTL <= 0 || c.MCP.SessionTTL > 24*time.Hour {
		return errors.New("mcp.session_ttl must be between zero and 24 hours")
	}
	if c.MCP.MaxSessions <= 0 || c.MCP.MaxSessions > 100000 {
		return errors.New("mcp.max_sessions is out of range")
	}
	if c.MCP.MaxBatchSize <= 0 || c.MCP.MaxBatchSize > 100 {
		return errors.New("mcp.max_batch_size is out of range")
	}
	for _, origin := range c.MCP.AllowedOrigins {
		if !validOrigin(origin) {
			return errors.New("mcp.allowed_origins must contain exact origins")
		}
	}
	if strings.TrimSpace(c.Database.Path) == "" {
		return errors.New("database.path is required")
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("log.level must be one of debug, info, warn, or error")
	}
	if strings.TrimSpace(c.Token.Issuer) == "" {
		return errors.New("token.issuer is required")
	}
	if c.Token.SigningKey != "" && len(c.Token.SigningKey) < 32 {
		return errors.New("token.signing_key must be at least 32 bytes when set")
	}
	if c.Token.AccessTTL <= 0 {
		return errors.New("token.access_ttl must be greater than zero")
	}
	if c.Token.RefreshTTL <= c.Token.AccessTTL {
		return errors.New("token.refresh_ttl must be greater than token.access_ttl")
	}
	if c.RateLimit.RequestsPerMinute <= 0 {
		return errors.New("rate_limit.requests_per_minute must be greater than zero")
	}
	if c.RateLimit.Burst <= 0 {
		return errors.New("rate_limit.burst must be greater than zero")
	}
	if c.RateLimit.Burst > c.RateLimit.RequestsPerMinute {
		return errors.New("rate_limit.burst must not exceed rate_limit.requests_per_minute")
	}
	if !c.Extraction.Enabled {
		return nil
	}
	if c.Extraction.Provider != "openai-compatible" {
		return errors.New("extraction.provider must be openai-compatible when extraction is enabled")
	}
	if strings.TrimSpace(c.Extraction.BaseURL) == "" {
		return errors.New("extraction.base_url is required when extraction is enabled")
	}
	parsedURL, err := url.Parse(c.Extraction.BaseURL)
	if err != nil || parsedURL.Host == "" || parsedURL.User != nil || parsedURL.RawQuery != "" || parsedURL.Fragment != "" || parsedURL.Path != "" && parsedURL.Path != "/" {
		return errors.New("extraction.base_url must be an origin without userinfo, path, query, or fragment")
	}
	if parsedURL.Scheme != "https" && !(parsedURL.Scheme == "http" && c.Extraction.AllowPrivateHTTP) {
		return errors.New("extraction.base_url must use HTTPS unless private HTTP development is explicitly enabled")
	}
	if strings.TrimSpace(c.Extraction.APIKey) == "" {
		return errors.New("extraction.api_key is required when extraction is enabled")
	}
	if strings.TrimSpace(c.Extraction.Model) == "" {
		return errors.New("extraction.model is required when extraction is enabled")
	}
	if c.Extraction.Timeout <= 0 {
		return errors.New("extraction.timeout must be greater than zero")
	}
	if c.Extraction.Retries < 0 || c.Extraction.Retries > 3 {
		return errors.New("extraction.retries must be between zero and three")
	}
	if c.Extraction.Concurrency <= 0 {
		return errors.New("extraction.concurrency must be greater than zero")
	}
	if c.Extraction.Concurrency > 32 {
		return errors.New("extraction.concurrency must not exceed 32")
	}
	if c.Extraction.Timeout > 5*time.Minute {
		return errors.New("extraction.timeout must not exceed five minutes")
	}
	return nil
}

// SlogLevel maps the already validated textual log level to slog.
func SlogLevel(level string) slog.Level {
	switch level {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

type fileConfig struct {
	Server     *fileServerConfig     `json:"server"`
	MCP        *fileMCPConfig        `json:"mcp"`
	Database   *fileDatabaseConfig   `json:"database"`
	Log        *fileLogConfig        `json:"log"`
	Token      *fileTokenConfig      `json:"token"`
	RateLimit  *fileRateLimitConfig  `json:"rate_limit"`
	Extraction *fileExtractionConfig `json:"extraction"`
	Admin      *fileAdminConfig      `json:"admin"`
	Codebase   *fileCodebaseConfig   `json:"codebase"`
}

type fileCodebaseConfig struct {
	Enabled        *bool     `json:"enabled"`
	RootDir        *string   `json:"root_dir"`
	AutoSync       *bool     `json:"auto_sync"`
	DebounceMs     *int      `json:"debounce_ms"`
	IgnorePatterns *[]string `json:"ignore_patterns"`
}

type fileAdminConfig struct {
	SecureCookies *bool `json:"secure_cookies"`
}

type fileMCPConfig struct {
	AllowedOrigins *[]string `json:"allowed_origins"`
	SessionTTL     *string   `json:"session_ttl"`
	MaxSessions    *int      `json:"max_sessions"`
	MaxBatchSize   *int      `json:"max_batch_size"`
}

type fileServerConfig struct {
	Address           *string `json:"address"`
	MaxHeaderBytes    *int    `json:"max_header_bytes"`
	MaxBodyBytes      *int    `json:"max_body_bytes"`
	ReadHeaderTimeout *string `json:"read_header_timeout"`
	ReadTimeout       *string `json:"read_timeout"`
	WriteTimeout      *string `json:"write_timeout"`
	IdleTimeout       *string `json:"idle_timeout"`
	RequestTimeout    *string `json:"request_timeout"`
	ShutdownTimeout   *string `json:"shutdown_timeout"`
}

type fileDatabaseConfig struct {
	Path        *string `json:"path"`
	AutoMigrate *bool   `json:"auto_migrate"`
}

type fileLogConfig struct {
	Level *string `json:"level"`
}

type fileTokenConfig struct {
	Issuer     *string `json:"issuer"`
	SigningKey *string `json:"signing_key"`
	AccessTTL  *string `json:"access_ttl"`
	RefreshTTL *string `json:"refresh_ttl"`
}

type fileRateLimitConfig struct {
	RequestsPerMinute *int `json:"requests_per_minute"`
	Burst             *int `json:"burst"`
}

type fileExtractionConfig struct {
	Enabled          *bool   `json:"enabled"`
	Provider         *string `json:"provider"`
	BaseURL          *string `json:"base_url"`
	APIKey           *string `json:"api_key"`
	Model            *string `json:"model"`
	Timeout          *string `json:"timeout"`
	Retries          *int    `json:"retries"`
	Concurrency      *int    `json:"concurrency"`
	AllowPrivateHTTP *bool   `json:"allow_private_http"`
}

func applyFile(cfg *Config, filePath string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return errors.New("configuration file cannot be opened")
	}
	defer file.Close()

	content, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return errors.New("configuration file cannot be read")
	}
	if len(content) > 1<<20 {
		return errors.New("configuration file must not exceed 1 MiB")
	}

	var structure any
	structureDecoder := json.NewDecoder(bytes.NewReader(content))
	structureDecoder.UseNumber()
	if err := structureDecoder.Decode(&structure); err != nil {
		return errors.New("configuration file must contain valid JSON with known fields")
	}
	if _, ok := structure.(map[string]any); !ok {
		return errors.New("configuration file must contain one JSON object")
	}
	if containsNull(structure) {
		return errors.New("configuration file must not contain null values")
	}
	if err := ensureEOF(structureDecoder); err != nil {
		return err
	}

	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	var parsed *fileConfig
	if err := decoder.Decode(&parsed); err != nil || parsed == nil {
		return errors.New("configuration file must contain valid JSON with known fields")
	}
	if err := ensureEOF(decoder); err != nil {
		return err
	}
	return parsed.apply(cfg)
}

func containsNull(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case map[string]any:
		for _, child := range typed {
			if containsNull(child) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if containsNull(child) {
				return true
			}
		}
	}
	return false
}

func validListenHost(host string) bool {
	if host == "" || net.ParseIP(host) != nil {
		return true
	}
	if address, zone, found := strings.Cut(host, "%"); found {
		return zone != "" && !strings.ContainsAny(zone, " 	\r\n") && net.ParseIP(address) != nil
	}
	if len(host) > 253 || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, character := range label {
			if (character < 'a' || character > 'z') &&
				(character < 'A' || character > 'Z') &&
				(character < '0' || character > '9') && character != '-' {
				return false
			}
		}
	}
	return true
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func ensureEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("configuration file must contain one JSON object")
	}
	return nil
}

func (f fileConfig) apply(cfg *Config) error {
	if f.Admin != nil && f.Admin.SecureCookies != nil {
		cfg.Admin.SecureCookies = *f.Admin.SecureCookies
	}
	if f.MCP != nil {
		if f.MCP.AllowedOrigins != nil {
			cfg.MCP.AllowedOrigins = append([]string(nil), (*f.MCP.AllowedOrigins)...)
		}
		if f.MCP.SessionTTL != nil {
			value, err := parseDuration("mcp.session_ttl", *f.MCP.SessionTTL)
			if err != nil {
				return err
			}
			cfg.MCP.SessionTTL = value
		}
		if f.MCP.MaxSessions != nil {
			cfg.MCP.MaxSessions = *f.MCP.MaxSessions
		}
		if f.MCP.MaxBatchSize != nil {
			cfg.MCP.MaxBatchSize = *f.MCP.MaxBatchSize
		}
	}
	if f.Server != nil {
		if f.Server.Address != nil {
			cfg.Server.Address = *f.Server.Address
		}
		if f.Server.MaxHeaderBytes != nil {
			cfg.Server.MaxHeaderBytes = *f.Server.MaxHeaderBytes
		}
		if f.Server.MaxBodyBytes != nil {
			cfg.Server.MaxBodyBytes = *f.Server.MaxBodyBytes
		}
		for _, setting := range []struct {
			name   string
			value  *string
			target *time.Duration
		}{
			{"server.read_header_timeout", f.Server.ReadHeaderTimeout, &cfg.Server.ReadHeaderTimeout},
			{"server.read_timeout", f.Server.ReadTimeout, &cfg.Server.ReadTimeout},
			{"server.write_timeout", f.Server.WriteTimeout, &cfg.Server.WriteTimeout},
			{"server.idle_timeout", f.Server.IdleTimeout, &cfg.Server.IdleTimeout},
			{"server.request_timeout", f.Server.RequestTimeout, &cfg.Server.RequestTimeout},
			{"server.shutdown_timeout", f.Server.ShutdownTimeout, &cfg.Server.ShutdownTimeout},
		} {
			if setting.value == nil {
				continue
			}
			duration, err := parseDuration(setting.name, *setting.value)
			if err != nil {
				return err
			}
			*setting.target = duration
		}
	}
	if f.Database != nil && f.Database.Path != nil {
		cfg.Database.Path = *f.Database.Path
	}
	if f.Database != nil && f.Database.AutoMigrate != nil {
		cfg.Database.AutoMigrate = *f.Database.AutoMigrate
	}
	if f.Log != nil && f.Log.Level != nil {
		cfg.Log.Level = *f.Log.Level
	}
	if f.Token != nil {
		if f.Token.Issuer != nil {
			cfg.Token.Issuer = *f.Token.Issuer
		}
		if f.Token.SigningKey != nil {
			cfg.Token.SigningKey = *f.Token.SigningKey
		}
		if f.Token.AccessTTL != nil {
			duration, err := parseDuration("token.access_ttl", *f.Token.AccessTTL)
			if err != nil {
				return err
			}
			cfg.Token.AccessTTL = duration
		}
		if f.Token.RefreshTTL != nil {
			duration, err := parseDuration("token.refresh_ttl", *f.Token.RefreshTTL)
			if err != nil {
				return err
			}
			cfg.Token.RefreshTTL = duration
		}
	}
	if f.RateLimit != nil {
		if f.RateLimit.RequestsPerMinute != nil {
			cfg.RateLimit.RequestsPerMinute = *f.RateLimit.RequestsPerMinute
		}
		if f.RateLimit.Burst != nil {
			cfg.RateLimit.Burst = *f.RateLimit.Burst
		}
	}
	if f.Extraction != nil {
		if f.Extraction.Enabled != nil {
			cfg.Extraction.Enabled = *f.Extraction.Enabled
		}
		if f.Extraction.Provider != nil {
			cfg.Extraction.Provider = *f.Extraction.Provider
		}
		if f.Extraction.BaseURL != nil {
			cfg.Extraction.BaseURL = *f.Extraction.BaseURL
		}
		if f.Extraction.APIKey != nil {
			cfg.Extraction.APIKey = *f.Extraction.APIKey
		}
		if f.Extraction.Model != nil {
			cfg.Extraction.Model = *f.Extraction.Model
		}
		if f.Extraction.Timeout != nil {
			duration, err := parseDuration("extraction.timeout", *f.Extraction.Timeout)
			if err != nil {
				return err
			}
			cfg.Extraction.Timeout = duration
		}
		if f.Extraction.Retries != nil {
			cfg.Extraction.Retries = *f.Extraction.Retries
		}
		if f.Extraction.Concurrency != nil {
			cfg.Extraction.Concurrency = *f.Extraction.Concurrency
		}
		if f.Extraction.AllowPrivateHTTP != nil {
			cfg.Extraction.AllowPrivateHTTP = *f.Extraction.AllowPrivateHTTP
		}
	}
	if f.Codebase != nil {
		if f.Codebase.Enabled != nil {
			cfg.Codebase.Enabled = *f.Codebase.Enabled
		}
		if f.Codebase.RootDir != nil {
			cfg.Codebase.RootDir = *f.Codebase.RootDir
		}
		if f.Codebase.AutoSync != nil {
			cfg.Codebase.AutoSync = *f.Codebase.AutoSync
		}
		if f.Codebase.DebounceMs != nil {
			cfg.Codebase.DebounceMs = *f.Codebase.DebounceMs
		}
		if f.Codebase.IgnorePatterns != nil {
			cfg.Codebase.IgnorePatterns = append([]string(nil), (*f.Codebase.IgnorePatterns)...)
		}
	}
	return nil
}

func applyEnvironment(cfg *Config, lookup func(string) (string, bool)) error {
	applyString(lookup, "MEMORY_SERVER_ADDRESS", &cfg.Server.Address)
	applyString(lookup, "MEMORY_DATABASE_PATH", &cfg.Database.Path)
	applyString(lookup, "MEMORY_LOG_LEVEL", &cfg.Log.Level)
	applyString(lookup, "MEMORY_TOKEN_ISSUER", &cfg.Token.Issuer)
	applyString(lookup, "MEMORY_TOKEN_SIGNING_KEY", &cfg.Token.SigningKey)
	applyString(lookup, "MEMORY_EXTRACTION_PROVIDER", &cfg.Extraction.Provider)
	applyString(lookup, "MEMORY_EXTRACTION_BASE_URL", &cfg.Extraction.BaseURL)
	applyString(lookup, "MEMORY_EXTRACTION_API_KEY", &cfg.Extraction.APIKey)
	applyString(lookup, "MEMORY_EXTRACTION_MODEL", &cfg.Extraction.Model)
	if value, ok := lookup("MEMORY_MCP_ALLOWED_ORIGINS"); ok {
		cfg.MCP.AllowedOrigins = nil
		for _, origin := range strings.Split(value, ",") {
			if origin = strings.TrimSpace(origin); origin != "" {
				cfg.MCP.AllowedOrigins = append(cfg.MCP.AllowedOrigins, origin)
			}
		}
	}
	if err := applyDuration(lookup, "MEMORY_MCP_SESSION_TTL", &cfg.MCP.SessionTTL); err != nil {
		return err
	}
	if err := applyInt(lookup, "MEMORY_MCP_MAX_SESSIONS", &cfg.MCP.MaxSessions); err != nil {
		return err
	}
	if err := applyInt(lookup, "MEMORY_MCP_MAX_BATCH_SIZE", &cfg.MCP.MaxBatchSize); err != nil {
		return err
	}
	if err := applyInt(lookup, "MEMORY_SERVER_MAX_HEADER_BYTES", &cfg.Server.MaxHeaderBytes); err != nil {
		return err
	}
	if err := applyInt(lookup, "MEMORY_SERVER_MAX_BODY_BYTES", &cfg.Server.MaxBodyBytes); err != nil {
		return err
	}
	if err := applyDuration(lookup, "MEMORY_SERVER_READ_HEADER_TIMEOUT", &cfg.Server.ReadHeaderTimeout); err != nil {
		return err
	}
	if err := applyDuration(lookup, "MEMORY_SERVER_READ_TIMEOUT", &cfg.Server.ReadTimeout); err != nil {
		return err
	}
	if err := applyDuration(lookup, "MEMORY_SERVER_WRITE_TIMEOUT", &cfg.Server.WriteTimeout); err != nil {
		return err
	}
	if err := applyDuration(lookup, "MEMORY_SERVER_IDLE_TIMEOUT", &cfg.Server.IdleTimeout); err != nil {
		return err
	}
	if err := applyDuration(lookup, "MEMORY_SERVER_REQUEST_TIMEOUT", &cfg.Server.RequestTimeout); err != nil {
		return err
	}
	if err := applyDuration(lookup, "MEMORY_SERVER_SHUTDOWN_TIMEOUT", &cfg.Server.ShutdownTimeout); err != nil {
		return err
	}

	if err := applyDuration(lookup, "MEMORY_TOKEN_ACCESS_TTL", &cfg.Token.AccessTTL); err != nil {
		return err
	}
	if err := applyDuration(lookup, "MEMORY_TOKEN_REFRESH_TTL", &cfg.Token.RefreshTTL); err != nil {
		return err
	}
	if err := applyBool(lookup, "MEMORY_DATABASE_AUTO_MIGRATE", &cfg.Database.AutoMigrate); err != nil {
		return err
	}
	if err := applyBool(lookup, "MEMORY_ADMIN_SECURE_COOKIES", &cfg.Admin.SecureCookies); err != nil {
		return err
	}
	if err := applyInt(lookup, "MEMORY_RATE_LIMIT_REQUESTS_PER_MINUTE", &cfg.RateLimit.RequestsPerMinute); err != nil {
		return err
	}
	if err := applyInt(lookup, "MEMORY_RATE_LIMIT_BURST", &cfg.RateLimit.Burst); err != nil {
		return err
	}
	if err := applyBool(lookup, "MEMORY_EXTRACTION_ENABLED", &cfg.Extraction.Enabled); err != nil {
		return err
	}
	if err := applyDuration(lookup, "MEMORY_EXTRACTION_TIMEOUT", &cfg.Extraction.Timeout); err != nil {
		return err
	}
	if err := applyBool(lookup, "MEMORY_EXTRACTION_ALLOW_PRIVATE_HTTP", &cfg.Extraction.AllowPrivateHTTP); err != nil {
		return err
	}
	if err := applyInt(lookup, "MEMORY_EXTRACTION_RETRIES", &cfg.Extraction.Retries); err != nil {
		return err
	}
	if err := applyInt(lookup, "MEMORY_EXTRACTION_CONCURRENCY", &cfg.Extraction.Concurrency); err != nil {
		return err
	}
	applyBool(lookup, "MEMORY_CODEBASE_ENABLED", &cfg.Codebase.Enabled)
	applyString(lookup, "MEMORY_CODEBASE_ROOT_DIR", &cfg.Codebase.RootDir)
	applyBool(lookup, "MEMORY_CODEBASE_AUTO_SYNC", &cfg.Codebase.AutoSync)
	return applyInt(lookup, "MEMORY_CODEBASE_DEBOUNCE_MS", &cfg.Codebase.DebounceMs)
}

func validOrigin(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		return false
	}
	if parsed.Port() == "" {
		return true
	}
	port, err := strconv.Atoi(parsed.Port())
	return err == nil && port > 0 && port <= 65535
}

func applyString(lookup func(string) (string, bool), key string, target *string) {
	if value, ok := lookup(key); ok {
		*target = value
	}
}

func applyDuration(lookup func(string) (string, bool), key string, target *time.Duration) error {
	value, ok := lookup(key)
	if !ok {
		return nil
	}
	duration, err := parseDuration(key, value)
	if err != nil {
		return err
	}
	*target = duration
	return nil
}

func parseDuration(name, value string) (time.Duration, error) {
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration such as 15m or 24h", name)
	}
	return duration, nil
}

func applyInt(lookup func(string) (string, bool), key string, target *int) error {
	value, ok := lookup(key)
	if !ok {
		return nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fmt.Errorf("%s must be an integer", key)
	}
	*target = parsed
	return nil
}

func applyBool(lookup func(string) (string, bool), key string, target *bool) error {
	value, ok := lookup(key)
	if !ok {
		return nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fmt.Errorf("%s must be true or false", key)
	}
	*target = parsed
	return nil
}

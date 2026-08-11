package runtime

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/config"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

func TestRunStopsOnCancellationWithoutLoggingSecrets(t *testing.T) {
	cfg := config.Default()
	cfg.Server.Address = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(t.TempDir(), "runtime.db")
	cfg.Token.SigningKey = "token-secret-that-must-not-be-logged"
	cfg.Extraction.APIKey = "provider-secret-that-must-not-be-logged"
	ctx, cancel := context.WithCancel(context.Background())

	var output synchronizedBuffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	result := make(chan error, 1)
	go func() { result <- Run(ctx, cfg, logger) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(cfg.Database.Path); err == nil && strings.Contains(output.String(), "server started") {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("Run() did not initialize the database and start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	for _, secret := range []string{cfg.Server.Address, cfg.Token.SigningKey, cfg.Extraction.APIKey, cfg.Database.Path} {
		if strings.Contains(output.String(), secret) {
			t.Fatalf("runtime log exposed protected configuration: %s", output.String())
		}
	}
}

func TestMigrateInitializesDatabaseWhenAutomaticMigrationIsDisabled(t *testing.T) {
	cfg := config.Default()
	cfg.Database.Path = filepath.Join(t.TempDir(), "migrate.db")
	cfg.Database.AutoMigrate = false
	var output synchronizedBuffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))

	if err := Migrate(context.Background(), cfg, logger); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if !strings.Contains(output.String(), `"operation":"database.migrate"`) ||
		!strings.Contains(output.String(), `"result":"success"`) {
		t.Fatalf("Migrate() log = %s, want safe success event", output.String())
	}
}

func TestRunServesNotReadyAndRefusesMigrationWhileActive(t *testing.T) {
	address := unusedLocalAddress(t)
	cfg := config.Default()
	cfg.Server.Address = address
	cfg.Database.Path = filepath.Join(t.TempDir(), "pending.db")
	cfg.Database.AutoMigrate = false
	var output synchronizedBuffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- Run(ctx, cfg, logger) }()
	waitForLog(t, &output, "server started")
	waitForLog(t, &output, "migrations are pending")

	response, err := http.Get("http://" + address + "/ready")
	if err != nil {
		cancel()
		t.Fatalf("GET /ready error = %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		cancel()
		t.Fatalf("GET /ready status = %d, want 503", response.StatusCode)
	}
	healthResponse, err := http.Get("http://" + address + "/health")
	if err != nil {
		cancel()
		t.Fatalf("GET /health error = %v", err)
	}
	healthResponse.Body.Close()
	if healthResponse.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("GET /health status = %d, want 200", healthResponse.StatusCode)
	}
	if err := Migrate(context.Background(), cfg, logger); err == nil {
		cancel()
		t.Fatal("Migrate() succeeded while service held a shared lock")
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatalf("Run() error = %v", err)
	}
}

func TestHTTPServerRoutesGeneralOptionsThroughRuntime(t *testing.T) {
	var logs bytes.Buffer
	httpRuntime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 1024, RequestTimeout: time.Second}, readyStub{}, slog.New(slog.NewJSONHandler(&logs, nil)))
	cfg := config.Default()
	server := newHTTPServer(cfg, httpRuntime)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	defer server.Close()
	go server.Serve(listener)

	connection, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer connection.Close()
	if _, err := connection.Write([]byte("OPTIONS * HTTP/1.1\r\nHost: " + listener.Addr().String() + "\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatalf("write request: %v", err)
	}
	response, err := http.ReadResponse(bufio.NewReader(connection), &http.Request{Method: http.MethodOptions})
	if err != nil {
		t.Fatalf("ReadResponse() error = %v", err)
	}
	response.Body.Close()
	requestID := response.Header.Get(httpruntime.RequestIDHeader)
	if response.StatusCode != http.StatusNotFound || requestID == "" {
		t.Fatalf("OPTIONS * response = status %d request ID %q", response.StatusCode, requestID)
	}
	if !strings.Contains(logs.String(), requestID) {
		t.Fatalf("access log does not contain request ID %q: %s", requestID, logs.String())
	}
}

func TestNetworkRequestTimeoutReachesClient(t *testing.T) {
	var logs bytes.Buffer
	httpRuntime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 1024, RequestTimeout: 10 * time.Millisecond}, readyStub{}, slog.New(slog.NewJSONHandler(&logs, nil)))
	httpRuntime.Handle(http.MethodGet, "/slow", http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		<-request.Context().Done()
	}))
	cfg := config.Default()
	cfg.Server.WriteTimeout = time.Second
	server := newHTTPServer(cfg, httpRuntime)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	defer server.Close()
	go server.Serve(listener)

	response, err := http.Get("http://" + listener.Addr().String() + "/slow")
	if err != nil {
		t.Fatalf("GET /slow error = %v", err)
	}
	defer response.Body.Close()
	requestID := response.Header.Get(httpruntime.RequestIDHeader)
	if response.StatusCode != http.StatusGatewayTimeout || requestID == "" {
		t.Fatalf("GET /slow response = status %d request ID %q", response.StatusCode, requestID)
	}
	if !strings.Contains(logs.String(), requestID) || !strings.Contains(logs.String(), `"status":504`) {
		t.Fatalf("timeout access log does not match response: %s", logs.String())
	}
}

func TestServeHTTPGracefullyDrainsInFlightRequest(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		close(started)
		<-release
		writer.WriteHeader(http.StatusNoContent)
	})
	server := &http.Server{Handler: handler}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	draining := make(chan struct{})
	go func() {
		result <- serveHTTP(ctx, server, listener, func() { close(draining) }, time.Second)
	}()

	responseResult := make(chan error, 1)
	go func() {
		response, err := http.Get("http://" + listener.Addr().String())
		if err == nil {
			response.Body.Close()
			if response.StatusCode != http.StatusNoContent {
				err = errors.New("unexpected response status")
			}
		}
		responseResult <- err
	}()
	<-started
	cancel()
	<-draining
	acceptDeadline := time.Now().Add(time.Second)
	for {
		connection, err := net.DialTimeout("tcp", listener.Addr().String(), 25*time.Millisecond)
		if err != nil {
			break
		}
		connection.Close()
		if time.Now().After(acceptDeadline) {
			t.Fatal("listener continued accepting connections while draining")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	if err := <-responseResult; err != nil {
		t.Fatalf("in-flight request did not complete: %v", err)
	}
	if err := <-result; err != nil {
		t.Fatalf("serveHTTP() error = %v", err)
	}
}

func TestServeHTTPForcesCloseAfterShutdownTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	started := make(chan struct{})
	handler := http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(started)
		<-request.Context().Done()
	})
	server := &http.Server{Handler: handler}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- serveHTTP(ctx, server, listener, func() {}, 25*time.Millisecond) }()
	go func() {
		response, _ := http.Get("http://" + listener.Addr().String())
		if response != nil {
			response.Body.Close()
		}
	}()
	<-started
	cancel()
	if err := <-result; err == nil || !strings.Contains(err.Error(), "drain HTTP server") {
		t.Fatalf("serveHTTP() error = %v, want bounded drain error", err)
	}
}

func TestMaintenanceRequiresApplyForDestructiveOperations(t *testing.T) {
	for _, operation := range []string{"restore", "vacuum"} {
		t.Run(operation, func(t *testing.T) {
			cfg := config.Default()
			cfg.Database.Path = filepath.Join(t.TempDir(), "maintenance.db")
			logger := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
			err := Maintenance(context.Background(), cfg, MaintenanceOptions{Operation: operation}, &bytes.Buffer{}, logger)
			if err == nil || !strings.Contains(err.Error(), "requires -apply") {
				t.Fatalf("Maintenance(%s, apply=false) error = %v, want requires -apply", operation, err)
			}
		})
	}
}

func TestMCPOptionsFollowConfiguration(t *testing.T) {
	cfg := config.Default()
	cfg.MCP.AllowedOrigins = []string{"https://agent.example"}
	cfg.MCP.SessionTTL = 7 * time.Minute
	cfg.MCP.MaxSessions = 17
	cfg.MCP.MaxBatchSize = 41
	options := mcpOptions(cfg)
	if len(options.AllowedOrigins) != 1 || options.AllowedOrigins[0] != "https://agent.example" || options.SessionTTL != 7*time.Minute || options.MaxSessions != 17 || options.MaxBatchSize != 41 {
		t.Fatalf("MCP options = %+v", options)
	}
}

func TestHarnessInstallWritesSelfContainedOpenCodeConnectorAndSkill(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", directory)
	t.Setenv("OGM_API_KEY", "key-with-'quote")
	t.Setenv("OGM_PROJECT_ID", "project-id")
	cfg := config.Default()
	cfg.Database.Path = filepath.Join(directory, "engine", "memory.db")
	options := HarnessOptions{Harness: "opencode", Engine: "binary", Apply: true, ConfigPath: filepath.Join(directory, "engine.json"), BinaryName: "/usr/local/bin/ogm-lw"}
	result, err := RunHarness(context.Background(), cfg, options, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if !result.WroteEnv || !result.WroteHarness || !result.WroteSkill || result.MCPConfigPath == "" {
		t.Fatalf("harness result = %+v", result)
	}
	connector, err := os.ReadFile(result.MCPConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(connector, []byte(`"auto_migrate": false`)) || !bytes.Contains(connector, []byte(cfg.Database.Path)) {
		t.Fatalf("connector config = %s", connector)
	}
	harnessConfig, err := os.ReadFile(result.HarnessPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{result.EnvPath, result.MCPConfigPath, "MEMORY_MCP_CREDENTIAL"} {
		if !bytes.Contains(harnessConfig, []byte(marker)) {
			t.Fatalf("harness config missing %q: %s", marker, harnessConfig)
		}
	}
	skill, err := os.ReadFile(result.SkillPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"name: ogm-memory", "Typed Content", "memory_recall", "memory_forget"} {
		if !bytes.Contains(skill, []byte(marker)) {
			t.Fatalf("skill missing %q: %s", marker, skill)
		}
	}
	for _, path := range []string{result.EnvPath, result.MCPConfigPath, result.HarnessPath, result.SkillPath} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode for %s = %v", path, info.Mode().Perm())
		}
	}
}

func TestHarnessHTTPSnippetMatchesHarnessShape(t *testing.T) {
	opencode := harnessSnippet(normalizeHarnessOptions(HarnessOptions{Harness: "opencode", Engine: "http"}))
	if !strings.Contains(opencode, `"mcp"`) || !strings.Contains(opencode, `"type": "remote"`) || !strings.Contains(opencode, `{env:OGM_API_KEY}`) {
		t.Fatalf("OpenCode HTTP snippet = %s", opencode)
	}
	claude := harnessSnippet(normalizeHarnessOptions(HarnessOptions{Harness: "claude-code", Engine: "http"}))
	if !strings.Contains(claude, `"mcpServers"`) || !strings.Contains(claude, `"type": "http"`) {
		t.Fatalf("Claude HTTP snippet = %s", claude)
	}
}

type synchronizedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

type readyStub struct{}

func (readyStub) Ready(context.Context) error { return nil }

func unusedLocalAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	return address
}

func waitForLog(t *testing.T, output *synchronizedBuffer, marker string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(output.String(), marker) {
		if time.Now().After(deadline) {
			t.Fatalf("runtime log did not contain %q: %s", marker, output.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (b *synchronizedBuffer) Write(content []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(content)
}

func (b *synchronizedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

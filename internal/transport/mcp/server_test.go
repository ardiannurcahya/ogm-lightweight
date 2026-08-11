package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

type fixture struct {
	server    *Server
	actor     application.Principal
	projectID string
	key       string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	manager, err := auth.NewTokenManager("mcp-test", strings.Repeat("m", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	security := application.NewSecurity(database, manager, time.Hour, 1000, 100)
	user, err := security.BootstrapAdmin(ctx, "owner@example.com", "long-enough-test-password")
	if err != nil {
		t.Fatal(err)
	}
	actor := application.Principal{Kind: "user", ID: user.ID, UserID: user.ID, Admin: true}
	project, err := security.CreateProject(ctx, actor, "MCP test")
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := security.CreateAPIKey(ctx, actor, project.ID, "mcp", []string{"read", "write"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{server: New(Services{Memory: application.NewMemory(database, security), Graph: application.NewGraph(database, security), Security: security}), actor: actor, projectID: project.ID, key: key}
}

func TestProtocolMethodsAndStrictCatalog(t *testing.T) {
	fixture := newFixture(t)
	var malformedOutput bytes.Buffer
	if err := fixture.server.ServeStdio(context.Background(), strings.NewReader("{malformed}\n"), &malformedOutput, fixture.key, fixture.projectID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(malformedOutput.String(), `"code":-32700`) {
		t.Fatalf("malformed wire response = %s", malformedOutput.String())
	}
	state := &session{projectID: fixture.projectID, active: make(map[string]context.CancelFunc)}
	initialize := fixture.server.handle(context.Background(), state, fixture.actor, rpcRequest(1, "initialize", `{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}`))
	if initialize.Error != nil {
		t.Fatalf("initialize error = %+v", initialize.Error)
	}
	fixture.server.handle(context.Background(), state, fixture.actor, rpcNotification("notifications/initialized", `{}`))

	listed := fixture.server.handle(context.Background(), state, fixture.actor, rpcRequest(2, "tools/list", `{}`))
	encoded, _ := json.Marshal(listed.Result)
	for _, name := range []string{"memory_recall", "memory_observe", "memory_commit", "memory_feedback", "memory_forget", "memory_inspect", "codebase_find_symbol", "codebase_call_graph", "codebase_impact_analysis", "codebase_file_summary", "codebase_index"} {
		if !bytes.Contains(encoded, []byte(name)) {
			t.Errorf("tools/list missing %s", name)
		}
	}
	var catalog struct {
		Tools []tool `json:"tools"`
	}
	_ = json.Unmarshal(encoded, &catalog)
	if len(catalog.Tools) != 11 {
		t.Fatalf("tools/list count = %d, want 11", len(catalog.Tools))
	}

	resourcesResponse := fixture.server.handle(context.Background(), state, fixture.actor, rpcRequest(3, "resources/list", `{}`))
	resourcesJSON, _ := json.Marshal(resourcesResponse.Result)
	if !bytes.Contains(resourcesJSON, []byte("ogm://project/profile")) || !bytes.Contains(resourcesJSON, []byte("memories/recent")) {
		t.Fatalf("resources/list = %s", resourcesJSON)
	}
	profile := fixture.server.handle(context.Background(), state, fixture.actor, rpcRequest(4, "resources/read", `{"uri":"ogm://project/profile"}`))
	if profile.Error != nil {
		t.Fatalf("resources/read error = %+v", profile.Error)
	}

	malformed := fixture.server.handle(context.Background(), state, fixture.actor, request{JSONRPC: "1.0", ID: json.RawMessage(`5`), Method: "tools/list"})
	if malformed.Error == nil || malformed.Error.Code != -32600 {
		t.Fatalf("malformed response = %+v", malformed)
	}
	unknownArgument := fixture.server.handle(context.Background(), state, fixture.actor, rpcRequest(6, "tools/call", `{"name":"memory_inspect","arguments":{"memory_id":"x","project_id":"override"}}`))
	if unknownArgument.Error == nil || unknownArgument.Error.Code != -32602 {
		t.Fatalf("project override response = %+v", unknownArgument)
	}

	cancelled := false
	state.add(`7`, func() { cancelled = true })
	fixture.server.handle(context.Background(), state, fixture.actor, rpcNotification("notifications/cancelled", `{"requestId":7,"reason":"stop"}`))
	if !cancelled {
		t.Fatal("cancellation did not cancel the matching request")
	}
	shutdown := fixture.server.handle(context.Background(), state, fixture.actor, rpcRequest(8, "shutdown", `{}`))
	if shutdown.Error != nil || !state.isClosed() {
		t.Fatalf("shutdown response = %+v closed=%t", shutdown, state.isClosed())
	}
}

func TestStdioPersistsBugfixAcrossProtocolSessions(t *testing.T) {
	fixture := newFixture(t)
	first := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_observe","arguments":{"kind":"error","observation":{"error":"SQLITE_BUSY in checkout"},"metadata":{"repository":"shop"},"idempotency_key":"cross-observe"}}}`,
	}, "\n") + "\n"
	var output bytes.Buffer
	if err := fixture.server.ServeStdio(context.Background(), strings.NewReader(first), &output, fixture.key, fixture.projectID); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	var observed struct {
		Result struct {
			Structured struct {
				Episode domain.Episode `json:"episode"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &observed); err != nil || observed.Result.Structured.Episode.ID == "" {
		t.Fatalf("observe output = %s, error = %v", output.String(), err)
	}
	second := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_commit","arguments":{"type":"bugfix","content":{"summary":"retry checkout transaction","root_cause":"SQLITE_BUSY","fix":"bounded retry","verified":false},"confidence":0.8,"episodes":[{"episode_id":"` + observed.Result.Structured.Episode.ID + `","purpose":"evidence"}],"idempotency_key":"cross-commit"}}}`,
	}, "\n") + "\n"
	output.Reset()
	if err := fixture.server.ServeStdio(context.Background(), strings.NewReader(second), &output, fixture.key, fixture.projectID); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), `"error"`) {
		t.Fatalf("commit failed: %s", output.String())
	}
	third := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_recall","arguments":{"text":"SQLITE_BUSY checkout","limit":10}}}`,
	}, "\n") + "\n"
	output.Reset()
	if err := fixture.server.ServeStdio(context.Background(), strings.NewReader(third), &output, fixture.key, fixture.projectID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "retry checkout transaction") {
		t.Fatalf("fresh session did not recall persisted bugfix: %s", output.String())
	}
}

func TestStreamableHTTPAuthenticationSessionsAndRequestIDs(t *testing.T) {
	fixture := newFixture(t)
	runtime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 1 << 20, RequestTimeout: time.Second}, nil, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))
	fixture.server.Register(runtime)

	unauthorized := httptest.NewRecorder()
	runtime.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`)))
	if unauthorized.Code != http.StatusUnauthorized || unauthorized.Header().Get(httpruntime.RequestIDHeader) == "" {
		t.Fatalf("unauthorized response = %d request ID %q", unauthorized.Code, unauthorized.Header().Get(httpruntime.RequestIDHeader))
	}
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`))
	request.Header.Set("Authorization", "Bearer "+fixture.key)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Project-ID", fixture.projectID)
	response := httptest.NewRecorder()
	runtime.ServeHTTP(response, request)
	sessionID := response.Header().Get("Mcp-Session-Id")
	if response.Code != http.StatusOK || sessionID == "" || response.Header().Get(httpruntime.RequestIDHeader) == "" {
		t.Fatalf("initialize response = %d session %q request ID %q body %s", response.Code, sessionID, response.Header().Get(httpruntime.RequestIDHeader), response.Body.String())
	}
	missingSession := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
	missingSession.Header.Set("Authorization", "Bearer "+fixture.key)
	missingSession.Header.Set("Content-Type", "application/json")
	missing := httptest.NewRecorder()
	runtime.ServeHTTP(missing, missingSession)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing session status = %d", missing.Code)
	}
}

func TestStdioNegotiatesOpenCodeProtocolVersion(t *testing.T) {
	fixture := newFixture(t)
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"roots":{}},"clientInfo":{"name":"opencode","version":"1.18.15"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`,
	}, "\n") + "\n"
	var output bytes.Buffer
	if err := fixture.server.ServeStdio(context.Background(), strings.NewReader(input), &output, fixture.key, fixture.projectID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"protocolVersion":"2025-03-26"`) || !strings.Contains(output.String(), `"name":"memory_recall"`) {
		t.Fatalf("OpenCode negotiation output = %s", output.String())
	}
}

func TestStdioAcceptsOpenCodeToolMetadata(t *testing.T) {
	fixture := newFixture(t)
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"roots":{}},"clientInfo":{"name":"opencode","version":"1.18.15"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"memory_recall","arguments":{"text":"integration verification","limit":1},"_meta":{"progressToken":1}}}`,
	}, "\n") + "\n"
	var output bytes.Buffer
	if err := fixture.server.ServeStdio(context.Background(), strings.NewReader(input), &output, fixture.key, fixture.projectID); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), `"code":-32602`) || !strings.Contains(output.String(), `"isError":false`) || !strings.Contains(output.String(), `"structuredContent":{"result":[]}`) {
		t.Fatalf("OpenCode tool metadata output = %s", output.String())
	}
}

func TestStdioBatchMixedMessagesAndNullID(t *testing.T) {
	fixture := newFixture(t)
	input := strings.Join([]string{
		`[{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}},{"jsonrpc":"2.0","method":"notifications/initialized","params":{}},{"jsonrpc":"2.0","id":"list","method":"tools/list","params":{}},{"jsonrpc":"2.0","method":"ping","params":{}}]`,
		`{"jsonrpc":"2.0","id":null,"method":"ping","params":{}}`,
	}, "\n") + "\n"
	var output bytes.Buffer
	if err := fixture.server.ServeStdio(context.Background(), strings.NewReader(input), &output, fixture.key, fixture.projectID); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "[") || strings.Count(lines[0], `"jsonrpc"`) != 2 || !strings.Contains(lines[1], `"code":-32600`) {
		t.Fatalf("batch/null output = %s", output.String())
	}
}

func TestHTTPBatchOriginAcceptAndInvalidInitialize(t *testing.T) {
	fixture := newFixture(t)
	fixture.server = NewWithOptions(fixture.server.services, Options{AllowedOrigins: []string{"https://Example.com"}, MaxBatchSize: 3})
	runtime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 1 << 20, RequestTimeout: time.Second}, nil, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))
	fixture.server.Register(runtime)

	request := mcpHTTPRequest(fixture, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"old","capabilities":{},"clientInfo":{}}}`)
	invalid := httptest.NewRecorder()
	runtime.ServeHTTP(invalid, request)
	if invalid.Code != http.StatusOK || !strings.Contains(invalid.Body.String(), `"code":-32602`) || invalid.Header().Get("Mcp-Session-Id") != "" || fixture.server.sessionCount() != 0 {
		t.Fatalf("invalid initialize = %d session=%q count=%d body=%s", invalid.Code, invalid.Header().Get("Mcp-Session-Id"), fixture.server.sessionCount(), invalid.Body.String())
	}

	request = mcpHTTPRequest(fixture, `[{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}},{"jsonrpc":"2.0","method":"notifications/initialized","params":{}},{"jsonrpc":"2.0","id":2,"method":"ping","params":{}}]`)
	request.Header.Set("Origin", "https://example.com:443")
	accepted := httptest.NewRecorder()
	runtime.ServeHTTP(accepted, request)
	if accepted.Code != http.StatusOK || accepted.Header().Get("Mcp-Session-Id") == "" || strings.Count(accepted.Body.String(), `"jsonrpc"`) != 2 {
		t.Fatalf("HTTP batch = %d headers=%v body=%s", accepted.Code, accepted.Header(), accepted.Body.String())
	}

	wrongOrigin := mcpHTTPRequest(fixture, `{}`)
	wrongOrigin.Header.Set("Origin", "http://example.com")
	denied := httptest.NewRecorder()
	runtime.ServeHTTP(denied, wrongOrigin)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("wrong origin status = %d", denied.Code)
	}

	badAccept := mcpHTTPRequest(fixture, `{}`)
	badAccept.Header.Set("Accept", "text/event-stream")
	notAcceptable := httptest.NewRecorder()
	runtime.ServeHTTP(notAcceptable, badAccept)
	if notAcceptable.Code != http.StatusNotAcceptable {
		t.Fatalf("bad Accept status = %d", notAcceptable.Code)
	}

	oversized := mcpHTTPRequest(fixture, `[{},{},{},{}]`)
	tooMany := httptest.NewRecorder()
	runtime.ServeHTTP(tooMany, oversized)
	if tooMany.Code != http.StatusOK || !strings.Contains(tooMany.Body.String(), `"code":-32600`) {
		t.Fatalf("oversized batch = %d %s", tooMany.Code, tooMany.Body.String())
	}
}

func TestSessionCapacityTTLBindingDuplicatesAndClose(t *testing.T) {
	fixture := newFixture(t)
	now := time.Unix(100, 0)
	server := NewWithOptions(fixture.server.services, Options{SessionTTL: time.Minute, MaxSessions: 1})
	server.now = func() time.Time { return now }
	actor := application.Principal{Kind: "user", ID: "user", SessionID: "credential-a"}
	state := newSession(fixture.projectID, actor, now.Add(time.Minute))
	id, ok := server.storeSession(state)
	if !ok {
		t.Fatal("first session was rejected")
	}
	if _, ok := server.storeSession(newSession(fixture.projectID, actor, now.Add(time.Minute))); ok {
		t.Fatal("capacity did not reject second session")
	}
	if server.loadSession(id, application.Principal{Kind: "user", ID: "user", SessionID: "credential-b"}, fixture.projectID) != nil {
		t.Fatal("session accepted another credential session")
	}

	state.markInitialized()
	first := server.handle(context.Background(), state, actor, rpcRequest(7, "ping", `{}`))
	if first.Error != nil {
		t.Fatalf("first response = %+v", first)
	}
	// A completed request releases its ID, so a later reuse in the session is
	// accepted (JSON-RPC 2.0 requires uniqueness only per outstanding request).
	reused := server.handle(context.Background(), state, actor, rpcRequest(7, "ping", `{}`))
	if reused.Error != nil {
		t.Fatalf("reused request id response = %+v", reused)
	}

	// An ID that is still outstanding (in flight) is rejected as a duplicate.
	if !state.reserve("outstanding-1") {
		t.Fatal("first reservation was rejected")
	}
	if state.reserve("outstanding-1") {
		t.Fatal("outstanding duplicate request id was accepted")
	}
	state.remove("outstanding-1")
	if !state.reserve("outstanding-1") {
		t.Fatal("released request id was rejected on reuse")
	}
	state.remove("outstanding-1")

	now = now.Add(2 * time.Minute)
	if server.loadSession(id, actor, fixture.projectID) != nil || !state.isClosed() {
		t.Fatal("expired session was retained")
	}
	state = newSession(fixture.projectID, actor, time.Time{})
	_, _ = server.storeSession(state)
	server.Close()
	if server.sessionCount() != 0 || !state.isClosed() {
		t.Fatal("Close did not remove and cancel sessions")
	}
}

func TestConcurrentReserveSameOutstandingIDIsExclusive(t *testing.T) {
	state := newSession("project", application.Principal{}, time.Time{})
	const workers = 16
	start := make(chan struct{})
	release := make(chan struct{})
	var attempted sync.WaitGroup
	var wg sync.WaitGroup
	var wins atomic.Int32
	for w := 0; w < workers; w++ {
		attempted.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ok := state.reserve("contended")
			if ok {
				wins.Add(1)
			}
			attempted.Done()
			if ok {
				<-release
				state.remove("contended")
			}
		}()
	}
	close(start)
	attempted.Wait()
	// Every worker has attempted and no one has released yet; exactly one
	// concurrent holder must own the outstanding ID.
	if wins.Load() != 1 {
		t.Fatalf("concurrent holders of one outstanding id = %d, want 1", wins.Load())
	}
	close(release)
	wg.Wait()
	// Once released, the ID is reusable by a later request.
	if !state.reserve("contended") {
		t.Fatal("released contended id was not reusable")
	}
	state.remove("contended")
}

// TestActivateAfterCloseCancelsCallerContext covers the race where reserve()
// runs before close() snapshots the active map, so close() skips the
// not-yet-activated ID and its context would never be cancelled. activate()
// must cancel the caller's context itself in that case.
func TestActivateAfterCloseCancelsCallerContext(t *testing.T) {
	state := newSession("project", application.Principal{}, time.Time{})
	if !state.reserve("late") {
		t.Fatal("first reservation was rejected")
	}
	cancelled := false
	ctx, cancel := context.WithCancel(context.Background())
	state.close()
	state.activate("late", func() { cancelled = true; cancel() })
	defer cancel()
	if !cancelled {
		t.Fatal("activate after close did not invoke the cancel function")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("caller context was not cancelled after activate")
	}
}

func TestToolRuntimeBoundsErrorsAndStrictResourceURI(t *testing.T) {
	fixture := newFixture(t)
	state := newSession(fixture.projectID, fixture.actor, time.Time{})
	state.markInitialized()
	tooLong := fixture.server.handle(context.Background(), state, fixture.actor, request{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "tools/call", Params: json.RawMessage(`{"name":"memory_recall","arguments":{"text":"` + strings.Repeat("x", 4097) + `"}}`)})
	if tooLong.Error == nil || tooLong.Error.Code != -32602 {
		t.Fatalf("tool bound response = %+v", tooLong)
	}
	execution := fixture.server.handle(context.Background(), state, fixture.actor, rpcRequest(2, "tools/call", `{"name":"memory_inspect","arguments":{"memory_id":"missing"}}`))
	encoded, _ := json.Marshal(execution.Result)
	if execution.Error != nil || !bytes.Contains(encoded, []byte(`"isError":true`)) {
		t.Fatalf("tool execution response = %+v", execution)
	}
	for index, uri := range []string{"ogm://project/profile?limit=1", "ogm://project/memories/recent?limit=1&limit=2", "ogm://project/memories/%2F", "ogm://project/memories/x#fragment"} {
		result := fixture.server.handle(context.Background(), state, fixture.actor, request{JSONRPC: "2.0", ID: json.RawMessage(strconv.Itoa(index + 10)), Method: "resources/read", Params: json.RawMessage(`{"uri":` + strconv.Quote(uri) + `}`)})
		if result.Error == nil || result.Error.Code != -32602 {
			t.Errorf("URI %q response = %+v", uri, result)
		}
	}
}

func TestMemoryCommitSchemaDocumentsTypedContent(t *testing.T) {
	for _, candidate := range tools() {
		if candidate.Name != "memory_commit" {
			continue
		}
		encoded, err := json.Marshal(candidate.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		for _, marker := range []string{"bugfix={summary,root_cause,fix,verification}", "fact={subject,value,unit}", "Do not add undeclared top-level fields"} {
			if !bytes.Contains(encoded, []byte(marker)) {
				t.Fatalf("memory_commit schema missing %q: %s", marker, encoded)
			}
		}
		return
	}
	t.Fatal("memory_commit tool is missing")
}

func mcpHTTPRequest(fixture fixture, body string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+fixture.key)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Project-ID", fixture.projectID)
	return request
}

func (s *Server) sessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

func rpcRequest(id int, method, params string) request {
	return request{JSONRPC: "2.0", ID: json.RawMessage(strconv.Itoa(id)), Method: method, Params: json.RawMessage(params)}
}

func rpcNotification(method, params string) request {
	return request{JSONRPC: "2.0", Method: method, Params: json.RawMessage(params)}
}

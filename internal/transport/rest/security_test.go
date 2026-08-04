package rest

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

func TestSecurityMiddlewareLeavesHealthPublicAndProtectsAdministration(t *testing.T) {
	database, err := storesqlite.Open(context.Background(), filepath.Join(t.TempDir(), "rest.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Initialize(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.NewTokenManager("test", strings.Repeat("k", 32), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	service := application.NewSecurity(database, tokens, time.Hour, 60, 10)
	runtime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 4096, RequestTimeout: time.Second}, database, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	NewSecurityHandler(service).Register(runtime)

	health := httptest.NewRecorder()
	runtime.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/health", nil))
	if health.Code != http.StatusOK {
		t.Fatalf("GET /health status = %d", health.Code)
	}

	protected := httptest.NewRecorder()
	runtime.ServeHTTP(protected, httptest.NewRequest(http.MethodPost, "/v1/projects", strings.NewReader(`{"name":"secret"}`)))
	if protected.Code != http.StatusUnauthorized || !strings.Contains(protected.Body.String(), `"code":"unauthenticated"`) {
		t.Fatalf("unauthenticated project response = %d %s", protected.Code, protected.Body.String())
	}

	memory := httptest.NewRecorder()
	runtime.ServeHTTP(memory, httptest.NewRequest(http.MethodPost, "/v1/memories", strings.NewReader(`{}`)))
	if memory.Code != http.StatusNotFound {
		t.Fatalf("memory endpoint status = %d, want 404", memory.Code)
	}
}

func TestLoginEndpointRateLimitsAndDoesNotLeakAccountExistence(t *testing.T) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "login-limit-rest.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.NewTokenManager("test", strings.Repeat("l", 32), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	service := application.NewSecurity(database, tokens, time.Hour, 60, 1)
	if _, err := service.BootstrapAdmin(ctx, "admin@example.com", "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	runtime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 4096, RequestTimeout: time.Second}, database, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	NewSecurityHandler(service).Register(runtime)
	attempt := func(email string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(`{"email":"`+email+`","password":"wrong password"}`))
		recorder := httptest.NewRecorder()
		runtime.ServeHTTP(recorder, request)
		return recorder
	}
	if response := attempt("admin@example.com"); response.Code != http.StatusUnauthorized {
		t.Fatalf("first login status = %d", response.Code)
	}
	if response := attempt("admin@example.com"); response.Code != http.StatusTooManyRequests || !strings.Contains(response.Body.String(), `"code":"rate_limited"`) {
		t.Fatalf("exhausted login = %d %s", response.Code, response.Body.String())
	}
	if response := attempt("unknown@example.com"); response.Code != http.StatusTooManyRequests {
		t.Fatalf("unknown email login = %d (account existence leaked)", response.Code)
	}
}

func TestBearerCredentialParsing(t *testing.T) {
	for _, value := range []string{"Bearer token", "bearer token", "BEARER token"} {
		if got, ok := bearerCredential([]string{value}); !ok || got != "token" {
			t.Fatalf("bearerCredential(%q) = (%q, %v)", value, got, ok)
		}
	}
	for _, headers := range [][]string{nil, {"Bearer"}, {"Bearer  token"}, {"Bearer\ttoken"}, {"Bearer token extra"}, {"Basic token"}, {"Bearer token", "Bearer other"}} {
		if _, ok := bearerCredential(headers); ok {
			t.Fatalf("bearerCredential(%q) accepted malformed input", headers)
		}
	}
}

func TestRESTWriteJSONMarshalFailureReturnsSafeErrorBeforeHeaders(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeJSON(recorder, http.StatusOK, map[string]any{"value": make(chan int)})
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("encode failure status = %d, want 500", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, `"code":"internal"`) || !strings.Contains(body, `"message":"internal server error"`) {
		t.Fatalf("generic error envelope missing: %s", body)
	}
	if strings.Contains(body, "chan int") {
		t.Fatalf("unserializable value leaked into error body: %s", body)
	}
}

func TestRESTWriteJSONWriteFailureIsLoggedAtWarn(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	writer := &restFailingResponseWriter{header: make(http.Header), writeErr: errors.New("write failed")}
	writer.header.Set(httpruntime.RequestIDHeader, "request-42")
	writeJSON(writer, http.StatusOK, map[string]string{"status": "ok"})
	if !strings.Contains(logs.String(), `"msg":"write JSON response failed"`) ||
		!strings.Contains(logs.String(), `"request_id":"request-42"`) ||
		!strings.Contains(logs.String(), `"error":"write failed"`) {
		t.Fatalf("write failure was not logged at warn with request id: %s", logs.String())
	}
	if !writer.wroteHeader {
		t.Fatal("headers were not committed before the write failure")
	}
}

// restFailingResponseWriter commits headers but fails every Write, simulating
// a client that disconnected mid-response.
type restFailingResponseWriter struct {
	header      http.Header
	writeErr    error
	wroteHeader bool
}

func (w *restFailingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *restFailingResponseWriter) WriteHeader(int) { w.wroteHeader = true }

// Write commits an implicit 200 (as net/http does) before failing, so callers
// observe a committed header plus a mid-body write error.
func (w *restFailingResponseWriter) Write([]byte) (int, error) {
	w.wroteHeader = true
	return 0, w.writeErr
}

func TestHTTPBootstrapEndpointIsAbsent(t *testing.T) {
	database, err := storesqlite.Open(context.Background(), filepath.Join(t.TempDir(), "bootstrap.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Initialize(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	tokens, _ := auth.NewTokenManager("test", strings.Repeat("k", 32), time.Minute)
	runtime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 4096, RequestTimeout: time.Second}, database, slog.Default())
	NewSecurityHandler(application.NewSecurity(database, tokens, time.Hour, 60, 10)).Register(runtime)
	response := httptest.NewRecorder()
	runtime.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/v1/auth/bootstrap", strings.NewReader(`{"email":"x","password":"secret"}`)))
	if response.Code != http.StatusNotFound {
		t.Fatalf("bootstrap status = %d, want 404", response.Code)
	}
}

package httpruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
)

func TestHealthAndReadiness(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		readyError error
		wantStatus int
		wantBody   string
	}{
		{name: "health", path: "/health", wantStatus: http.StatusOK, wantBody: `"status":"ok"`},
		{name: "ready", path: "/ready", wantStatus: http.StatusOK, wantBody: `"status":"ready"`},
		{name: "not ready", path: "/ready", readyError: errors.New("private database failure"), wantStatus: http.StatusServiceUnavailable, wantBody: `"code":"not_ready"`},
		{name: "not found", path: "/private-query-value", wantStatus: http.StatusNotFound, wantBody: `"code":"not_found"`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			runtime := newTestRuntime(&logs, &readinessStub{err: test.readyError}, time.Second, 1024)
			response := performRequest(runtime, http.MethodGet, test.path, nil)
			assertResponse(t, response, test.wantStatus, test.wantBody)
			requestID := response.Header().Get(RequestIDHeader)
			if requestID == "" || !strings.Contains(logs.String(), `"request_id":"`+requestID+`"`) {
				t.Fatalf("request ID header/log mismatch: header=%q log=%s", requestID, logs.String())
			}
			if strings.Contains(logs.String(), "private-query-value") || strings.Contains(logs.String(), "private database failure") {
				t.Fatalf("access log exposed private value: %s", logs.String())
			}
		})
	}
}

func TestDrainingFailsReadiness(t *testing.T) {
	runtime := newTestRuntime(&bytes.Buffer{}, &readinessStub{}, time.Second, 1024)
	runtime.SetDraining()
	response := performRequest(runtime, http.MethodGet, "/ready", nil)
	assertResponse(t, response, http.StatusServiceUnavailable, `"not_ready"`)
}

func TestReadinessUsesRealSQLiteMigrationState(t *testing.T) {
	database, err := storesqlite.Open(context.Background(), filepath.Join(t.TempDir(), "readiness.db"))
	if err != nil {
		t.Fatalf("sqlite.Open() error = %v", err)
	}
	defer database.Close()
	runtime := newTestRuntime(&bytes.Buffer{}, database, time.Second, 1024)

	response := performRequest(runtime, http.MethodGet, "/ready", nil)
	assertResponse(t, response, http.StatusServiceUnavailable, `"code":"not_ready"`)
	if err := database.Initialize(context.Background(), true); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	response = performRequest(runtime, http.MethodGet, "/ready", nil)
	assertResponse(t, response, http.StatusOK, `"status":"ready"`)
}

func TestPanicRecoveryIsStructuredAndSafe(t *testing.T) {
	privatePanic := "private panic value"
	var logs bytes.Buffer
	runtime := newTestRuntime(&logs, &readinessStub{}, time.Second, 1024)
	runtime.Handle(http.MethodGet, "/panic", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(privatePanic)
	}))
	response := performRequest(runtime, http.MethodGet, "/panic", nil)
	assertResponse(t, response, http.StatusInternalServerError, `"code":"internal"`)
	if strings.Contains(response.Body.String(), privatePanic) {
		t.Fatal("panic value was exposed in the response body")
	}
	if !strings.Contains(logs.String(), privatePanic) {
		t.Fatal("panic value was not logged for diagnosis")
	}
}

func TestPanicAfterHeadersWrittenClosesConnection(t *testing.T) {
	privatePanic := "boom after headers"
	var logs bytes.Buffer
	runtime := newTestRuntime(&logs, &readinessStub{}, time.Second, 1024)
	runtime.Handle(http.MethodGet, "/panic-after-write", http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte("partial"))
		_ = http.NewResponseController(writer).Flush()
		panic(privatePanic)
	}))
	server := httptest.NewServer(runtime)
	defer server.Close()

	address := strings.TrimPrefix(server.URL, "http://")
	connection, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer connection.Close()
	if _, err := fmt.Fprintf(connection, "GET /panic-after-write HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", address); err != nil {
		t.Fatalf("write request: %v", err)
	}
	response, err := http.ReadResponse(bufio.NewReader(connection), &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("ReadResponse() error = %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (headers were committed before the panic)", response.StatusCode)
	}
	content, err := io.ReadAll(response.Body)
	if err == nil {
		t.Fatalf("connection stayed open with truncated body %q; want premature close", string(content))
	}
	if !strings.Contains(logs.String(), privatePanic) {
		t.Fatalf("panic value was not logged: %s", logs.String())
	}
}

func TestInvalidHandlerStatusIsRecovered(t *testing.T) {
	runtime := newTestRuntime(&bytes.Buffer{}, &readinessStub{}, time.Second, 1024)
	runtime.Handle(http.MethodGet, "/invalid-status", http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(42)
	}))
	response := performRequest(runtime, http.MethodGet, "/invalid-status", nil)
	assertResponse(t, response, http.StatusInternalServerError, `"code":"internal"`)
}

func TestPanicAfterDeadlineBeforeCommitIsRecovered(t *testing.T) {
	runtime := newTestRuntime(&bytes.Buffer{}, &readinessStub{}, 10*time.Millisecond, 1024)
	runtime.Handle(http.MethodGet, "/late-panic", http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		<-request.Context().Done()
		panic("private late panic")
	}))
	response := performRequest(runtime, http.MethodGet, "/late-panic", nil)
	assertResponse(t, response, http.StatusInternalServerError, `"code":"internal"`)
}

func TestInformationalResponseDoesNotReplaceFinalStatusOrRequestID(t *testing.T) {
	var logs bytes.Buffer
	runtime := newTestRuntime(&logs, &readinessStub{}, time.Second, 1024)
	runtime.Handle(http.MethodGet, "/early-hints", http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusEarlyHints)
		writer.Header().Del(RequestIDHeader)
		writer.WriteHeader(http.StatusCreated)
	}))
	server := httptest.NewServer(runtime)
	defer server.Close()
	response, err := http.Get(server.URL + "/early-hints")
	if err != nil {
		t.Fatalf("GET /early-hints error = %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated || response.Header.Get(RequestIDHeader) == "" {
		t.Fatalf("final response = status %d request ID %q", response.StatusCode, response.Header.Get(RequestIDHeader))
	}
	if !strings.Contains(logs.String(), `"status":201`) {
		t.Fatalf("access log did not record final status: %s", logs.String())
	}
}

func TestDecodeJSONRejectsMalformedTrailingAndOversizedBodies(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}
	tests := []struct {
		name       string
		body       string
		limit      int64
		wantStatus int
		wantCode   string
	}{
		{name: "malformed", body: `{"name":`, limit: 1024, wantStatus: http.StatusBadRequest, wantCode: "invalid_argument"},
		{name: "empty", body: ``, limit: 1024, wantStatus: http.StatusBadRequest, wantCode: "invalid_argument"},
		{name: "unknown field", body: `{"unknown":true}`, limit: 1024, wantStatus: http.StatusBadRequest, wantCode: "invalid_argument"},
		{name: "trailing document", body: `{"name":"first"} {"name":"second"}`, limit: 1024, wantStatus: http.StatusBadRequest, wantCode: "invalid_argument"},
		{name: "oversized", body: `{"name":"private oversized body"}`, limit: 8, wantStatus: http.StatusRequestEntityTooLarge, wantCode: "resource_exhausted"},
		{name: "oversized trailing bytes", body: `{}         `, limit: 8, wantStatus: http.StatusRequestEntityTooLarge, wantCode: "resource_exhausted"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			runtime := newTestRuntime(&logs, &readinessStub{}, time.Second, test.limit)
			runtime.Handle(http.MethodPost, "/decode", http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				var decoded payload
				if !DecodeJSON(writer, request, &decoded) {
					return
				}
				writeJSON(writer, http.StatusOK, decoded)
			}))
			response := performRequest(runtime, http.MethodPost, "/decode", strings.NewReader(test.body))
			assertResponse(t, response, test.wantStatus, `"code":"`+test.wantCode+`"`)
			if strings.Contains(logs.String(), "private oversized body") {
				t.Fatalf("request body was logged: %s", logs.String())
			}
		})
	}
}

func TestCooperativeRequestTimeoutReturnsJSON(t *testing.T) {
	var logs bytes.Buffer
	runtime := newTestRuntime(&logs, &readinessStub{}, 10*time.Millisecond, 1024)
	runtime.Handle(http.MethodGet, "/slow", http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		<-request.Context().Done()
		writeJSON(writer, http.StatusOK, map[string]string{"private": "late value"})
	}))
	response := performRequest(runtime, http.MethodGet, "/slow", nil)
	assertResponse(t, response, http.StatusGatewayTimeout, `"code":"request_timeout"`)
	if strings.Contains(response.Body.String(), "late value") {
		t.Fatal("late handler response was exposed")
	}
}

func TestStreamingRouteFlushesAndOwnsSessionLifetime(t *testing.T) {
	runtime := newTestRuntime(&bytes.Buffer{}, &readinessStub{}, 10*time.Millisecond, 1024)
	release := make(chan struct{})
	runtime.HandleStreaming(http.MethodGet, "/stream", http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/plain")
		_, _ = writer.Write([]byte("first\n"))
		flusher, ok := writer.(http.Flusher)
		if !ok {
			t.Error("streaming writer does not implement http.Flusher")
			return
		}
		flusher.Flush()
		<-release
		_, _ = writer.Write([]byte("second\n"))
	}))
	server := httptest.NewUnstartedServer(runtime)
	server.Config.WriteTimeout = 10 * time.Millisecond
	server.Start()
	defer server.Close()
	response, err := http.Get(server.URL + "/stream")
	if err != nil {
		t.Fatalf("GET /stream error = %v", err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "first\n" {
		t.Fatalf("first streamed line = %q, error = %v", line, err)
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	line, err = reader.ReadString('\n')
	if err != nil || line != "second\n" {
		t.Fatalf("second streamed line = %q, error = %v", line, err)
	}
}

func TestHandlerCannotRemoveRequestID(t *testing.T) {
	runtime := newTestRuntime(&bytes.Buffer{}, &readinessStub{}, time.Second, 1024)
	runtime.Handle(http.MethodGet, "/delete-id", http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Del(RequestIDHeader)
		writer.WriteHeader(http.StatusNoContent)
	}))
	response := performRequest(runtime, http.MethodGet, "/delete-id", nil)
	if response.Header().Get(RequestIDHeader) == "" {
		t.Fatal("handler removed the server-generated request ID")
	}
}

func TestResponseWriterDoesNotExposeRawWriter(t *testing.T) {
	runtime := newTestRuntime(&bytes.Buffer{}, &readinessStub{}, time.Second, 1024)
	runtime.Handle(http.MethodGet, "/unwrap", http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		if _, ok := writer.(interface{ Unwrap() http.ResponseWriter }); ok {
			t.Error("response writer exposes raw writer")
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	response := performRequest(runtime, http.MethodGet, "/unwrap", nil)
	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", response.Code)
	}
}

func TestWriteJSONMarshalFailureReturnsSafeErrorBeforeHeaders(t *testing.T) {
	runtime := newTestRuntime(&bytes.Buffer{}, &readinessStub{}, time.Second, 1024)
	runtime.Handle(http.MethodGet, "/bad-json", http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(writer, http.StatusOK, map[string]any{"value": make(chan int)})
	}))
	response := performRequest(runtime, http.MethodGet, "/bad-json", nil)
	assertResponse(t, response, http.StatusInternalServerError, `"code":"internal"`)
}

func TestWriteJSONWriteFailureIsLoggedAtWarn(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	writer := &failingResponseWriter{header: make(http.Header), writeErr: errors.New("write failed")}
	writer.header.Set(RequestIDHeader, "request-42")
	writeJSON(writer, http.StatusOK, map[string]string{"status": "ok"})
	if !strings.Contains(logs.String(), `"msg":"write JSON response failed"`) ||
		!strings.Contains(logs.String(), `"request_id":"request-42"`) ||
		!strings.Contains(logs.String(), `"error":"write failed"`) {
		t.Fatalf("write failure was not logged at warn with request id: %s", logs.String())
	}
}

func TestWriteAndFlushFailuresAreLoggedAsTransportErrors(t *testing.T) {
	tests := []struct {
		name    string
		handler http.Handler
		writer  *failingResponseWriter
	}{
		{name: "write", handler: http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = writer.Write([]byte("response"))
		}), writer: &failingResponseWriter{writeErr: errors.New("write failed")}},
		{name: "flush", handler: http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			_ = http.NewResponseController(writer).Flush()
		}), writer: &failingResponseWriter{flushErr: errors.New("flush failed")}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			runtime := newTestRuntime(&logs, &readinessStub{}, time.Second, 1024)
			runtime.Handle(http.MethodGet, "/failure", test.handler)
			runtime.ServeHTTP(test.writer, httptest.NewRequest(http.MethodGet, "/failure", nil))
			if !strings.Contains(logs.String(), `"result":"transport_error"`) {
				t.Fatalf("access log did not record transport failure: %s", logs.String())
			}
		})
	}
}

func TestDomainErrorMapping(t *testing.T) {
	tests := []struct {
		code       domain.ErrorCode
		wantStatus int
	}{
		{domain.ErrorInvalidArgument, http.StatusBadRequest},
		{domain.ErrorUnauthenticated, http.StatusUnauthorized},
		{domain.ErrorPermissionDenied, http.StatusForbidden},
		{domain.ErrorNotFound, http.StatusNotFound},
		{domain.ErrorConflict, http.StatusConflict},
		{domain.ErrorFailedPrecondition, http.StatusPreconditionFailed},
		{domain.ErrorRateLimited, http.StatusTooManyRequests},
		{domain.ErrorResourceExhausted, http.StatusRequestEntityTooLarge},
		{domain.ErrorProviderUnavailable, http.StatusServiceUnavailable},
		{domain.ErrorInternal, http.StatusInternalServerError},
	}
	for _, test := range tests {
		t.Run(string(test.code), func(t *testing.T) {
			runtime := newTestRuntime(&bytes.Buffer{}, &readinessStub{}, time.Second, 1024)
			runtime.Handle(http.MethodGet, "/error", http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				WriteDomainError(writer, request, domain.NewError(test.code, errors.New("private cause")))
			}))
			response := performRequest(runtime, http.MethodGet, "/error", nil)
			assertResponse(t, response, test.wantStatus, `"code":"`+string(test.code)+`"`)
			if strings.Contains(response.Body.String(), "private cause") {
				t.Fatal("domain error cause was exposed")
			}
		})
	}
}

func TestUnknownDomainErrorIsNormalized(t *testing.T) {
	runtime := newTestRuntime(&bytes.Buffer{}, &readinessStub{}, time.Second, 1024)
	runtime.Handle(http.MethodGet, "/error", http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		WriteDomainError(writer, request, domain.NewError("private_unknown_code", errors.New("private cause")))
	}))
	response := performRequest(runtime, http.MethodGet, "/error", nil)
	assertResponse(t, response, http.StatusInternalServerError, `"code":"internal"`)
	if strings.Contains(response.Body.String(), "private_unknown_code") {
		t.Fatal("unknown domain code was exposed")
	}
}

func TestMethodNotAllowedIncludesAllowHeader(t *testing.T) {
	runtime := newTestRuntime(&bytes.Buffer{}, &readinessStub{}, time.Second, 1024)
	response := performRequest(runtime, http.MethodPost, "/health", nil)
	assertResponse(t, response, http.StatusMethodNotAllowed, `"code":"invalid_argument"`)
	if got := response.Header().Get("Allow"); got != http.MethodGet {
		t.Fatalf("Allow = %q, want %q", got, http.MethodGet)
	}
}

func TestAccessLogExcludesAuthorizationAndConfiguredSecrets(t *testing.T) {
	privateValues := []string{"Bearer private-auth", "private-signing-key", "private-provider-key", "private.db", "private-query"}
	var logs bytes.Buffer
	runtime := newTestRuntime(&logs, &readinessStub{}, time.Second, 1024)
	request := httptest.NewRequest(http.MethodGet, "/health?token=private-query", nil)
	request.Header.Set("Authorization", privateValues[0])
	request.Header.Set("X-Configured-Secret", privateValues[1]+privateValues[2]+privateValues[3])
	response := httptest.NewRecorder()
	runtime.ServeHTTP(response, request)
	for _, privateValue := range privateValues {
		if strings.Contains(logs.String(), privateValue) {
			t.Fatalf("access log exposed %q: %s", privateValue, logs.String())
		}
	}
}

type readinessStub struct{ err error }

func (r *readinessStub) Ready(context.Context) error { return r.err }

type failingResponseWriter struct {
	header   http.Header
	writeErr error
	flushErr error
}

func (w *failingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (*failingResponseWriter) WriteHeader(int) {}

func (w *failingResponseWriter) Write([]byte) (int, error) { return 0, w.writeErr }

func (w *failingResponseWriter) FlushError() error { return w.flushErr }

func newTestRuntime(logs *bytes.Buffer, readiness Readiness, timeout time.Duration, maxBodyBytes int64) *Runtime {
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	runtime := New(Options{MaxBodyBytes: maxBodyBytes, RequestTimeout: timeout}, readiness, logger)
	runtime.id = func() string { return "00000000000000000000000000000001" }
	return runtime
}

func performRequest(handler http.Handler, method, path string, body *strings.Reader) *httptest.ResponseRecorder {
	var requestBody interface{ Read([]byte) (int, error) }
	if body != nil {
		requestBody = body
	}
	request := httptest.NewRequest(method, path, requestBody)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func assertResponse(t *testing.T, response *httptest.ResponseRecorder, wantStatus int, wantBody string) {
	t.Helper()
	if response.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, wantStatus, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), wantBody) {
		t.Fatalf("body = %s, want %s", response.Body.String(), wantBody)
	}
	if response.Header().Get(RequestIDHeader) == "" {
		t.Fatal("response is missing request ID")
	}
	if !strings.Contains(response.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("content type = %q, want JSON", response.Header().Get("Content-Type"))
	}
	if strings.Contains(response.Body.String(), "private") {
		var envelope map[string]any
		if json.Unmarshal(response.Body.Bytes(), &envelope) != nil {
			t.Fatal("response is not valid JSON")
		}
	}
}

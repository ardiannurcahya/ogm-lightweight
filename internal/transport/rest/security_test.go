package rest

import (
	"bytes"
	"context"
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

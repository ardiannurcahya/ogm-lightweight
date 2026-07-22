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

func TestMemoryRoutesAreAuthenticatedAndNeverLogRequestSecrets(t *testing.T) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "rest-memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	tokens, _ := auth.NewTokenManager("test", strings.Repeat("r", 32), time.Hour)
	security := application.NewSecurity(database, tokens, time.Hour, 60, 10)
	var logs bytes.Buffer
	runtime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 4096, RequestTimeout: time.Second}, database, slog.New(slog.NewJSONHandler(&logs, nil)))
	securityHandler := NewSecurityHandler(security)
	securityHandler.Register(runtime)
	NewMemoryHandler(application.NewMemory(database, security), securityHandler).Register(runtime)
	secret := "log-secret-ARD19"
	request := httptest.NewRequest(http.MethodPost, "/v1/episodes", strings.NewReader(`{"project_id":"unknown","kind":"command","observation":{"password":"`+secret+`"}}`))
	response := httptest.NewRecorder()
	runtime.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", response.Code)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("request secret appeared in logs: %s", logs.String())
	}
}

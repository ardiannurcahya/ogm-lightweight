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

func TestKnowledgeHTTPProjectIsolation(t *testing.T) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "knowledge-isolation.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.NewTokenManager("test", strings.Repeat("i", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	security := application.NewSecurity(database, tokens, time.Hour, 60, 10)
	firstUser, err := security.BootstrapAdmin(ctx, "first@example.test", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	firstActor := application.Principal{Kind: "user", ID: firstUser.ID, UserID: firstUser.ID, Admin: true}
	secondUser, err := security.CreateUser(ctx, firstActor, "second@example.test", "correct horse battery staple", false)
	if err != nil {
		t.Fatal(err)
	}
	secondProject, err := security.CreateProject(ctx, application.Principal{Kind: "user", ID: secondUser.ID, UserID: secondUser.ID}, "private second project")
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := security.Login(ctx, firstUser.Email, "correct horse battery staple", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	runtime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 4096, RequestTimeout: time.Second}, database, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	securityHandler := NewSecurityHandler(security)
	securityHandler.Register(runtime)
	NewKnowledgeHandler(application.NewKnowledge(database, database, security, nil, false), securityHandler).Register(runtime)

	request := httptest.NewRequest(http.MethodGet, "/v1/ontology/types?project_id="+secondProject.ID, nil)
	request.Header.Set("Authorization", "Bearer "+credentials.AccessToken)
	response := httptest.NewRecorder()
	runtime.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), `"code":"not_found"`) {
		t.Fatalf("cross-project ontology response = %d %s", response.Code, response.Body.String())
	}
}

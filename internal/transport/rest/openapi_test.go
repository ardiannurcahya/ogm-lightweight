package rest

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/mcp"
)

type routeRecorder map[string]map[string]bool

func (r routeRecorder) Handle(method, path string, _ http.Handler) {
	if r[path] == nil {
		r[path] = make(map[string]bool)
	}
	r[path][strings.ToLower(method)] = true
}

func TestOpenAPIPathsMatchRegisteredPublicEndpoints(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "openapi.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(content, &document); err != nil {
		t.Fatalf("invalid OpenAPI JSON: %v", err)
	}
	routes := routeRecorder{"/health": {"get": true}, "/ready": {"get": true}}
	security := NewSecurityHandler(nil)
	security.Register(routes)
	NewMemoryHandler(nil, security).Register(routes)
	NewGraphHandler(nil, security).Register(routes)
	NewKnowledgeHandler(nil, security).Register(routes)
	mcp.New(mcp.Services{}).Register(routes)
	if len(document.Paths) != len(routes) {
		t.Fatalf("documented path count = %d, registered = %d", len(document.Paths), len(routes))
	}
	for path, methods := range routes {
		documented, ok := document.Paths[path]
		if !ok {
			t.Errorf("registered path %s is undocumented", path)
			continue
		}
		for method := range methods {
			if _, ok := documented[method]; !ok {
				t.Errorf("registered %s %s is undocumented", strings.ToUpper(method), path)
			}
		}
		for method := range documented {
			if !methods[method] {
				t.Errorf("documented %s %s is not registered", strings.ToUpper(method), path)
			}
		}
	}
}

func TestOpenAPIDocumentsMutationIdempotencyAndStrictInactiveFlag(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "openapi.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(content)
	for _, required := range []string{"/v1/memories/feedback", "/v1/memories/status", "IdempotencyKey", "include_inactive", `"type": "boolean"`, "FeedbackRequest", "StatusRequest"} {
		if !strings.Contains(text, required) {
			t.Fatalf("OpenAPI missing %q", required)
		}
	}
}

func TestOpenAPIDocumentsGraphAndRetrievalContracts(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "openapi.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(content)
	for _, required := range []string{"/v1/graph/entities", "/v1/graph/relations", "/v1/graph/query", "/v1/retrieval/recall", "/v1/retrieval/rebuild", "Vector providers are optional"} {
		if !strings.Contains(text, required) {
			t.Fatalf("OpenAPI missing %q", required)
		}
	}
}

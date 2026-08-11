package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	"github.com/ardiannurcahya/ogm-lightweight/internal/codebase"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
)

func TestMCPCodebaseTools(t *testing.T) {
	ctx := context.Background()
	dbDir := t.TempDir()
	database, err := storesqlite.Open(ctx, filepath.Join(dbDir, "mcp_codebase.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}

	tokens, _ := auth.NewTokenManager("mcp-codebase-test", strings.Repeat("m", 32), time.Hour)
	security := application.NewSecurity(database, tokens, time.Hour, 1000, 100)
	user, err := security.BootstrapAdmin(ctx, "admin@test.com", "valid-admin-password-123")
	if err != nil {
		t.Fatal(err)
	}
	actor := application.Principal{Kind: "user", ID: user.ID, UserID: user.ID, Admin: true}
	project, err := security.CreateProject(ctx, actor, "codebase-test")
	if err != nil {
		t.Fatal(err)
	}

	memory := application.NewMemory(database, security)
	graph := application.NewGraph(database, security)
	codebaseSvc := codebase.NewService(database, graph, memory, security)

	server := New(Services{
		Memory:   memory,
		Graph:    graph,
		Security: security,
		Codebase: codebaseSvc,
	})

	// Create workspace
	srcDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(srcDir, "math.go"), []byte(`package math

// Add adds two integers.
func Add(a, b int) int {
	return a + b
}

// Multiply multiplies two integers.
func Multiply(a, b int) int {
	res := 0
	for i := 0; i < b; i++ {
		res = Add(res, a)
	}
	return res
}
`), 0o644)

	state := &session{projectID: project.ID, active: make(map[string]context.CancelFunc), initialized: true}

	// 1. Tool Call: codebase_index
	indexArgs, _ := json.Marshal(map[string]any{"path": srcDir})
	indexResp := server.handle(ctx, state, actor, rpcRequest(1, "tools/call", string(mustJSON(map[string]any{
		"name":      "codebase_index",
		"arguments": json.RawMessage(indexArgs),
	}))))
	if indexResp.Error != nil {
		t.Fatalf("codebase_index call error: %+v", indexResp.Error)
	}

	// 2. Tool Call: codebase_find_symbol
	findArgs, _ := json.Marshal(map[string]any{"query": "Multiply"})
	findResp := server.handle(ctx, state, actor, rpcRequest(2, "tools/call", string(mustJSON(map[string]any{
		"name":      "codebase_find_symbol",
		"arguments": json.RawMessage(findArgs),
	}))))
	if findResp.Error != nil {
		t.Fatalf("codebase_find_symbol call error: %+v", findResp.Error)
	}
	resBytes, _ := json.Marshal(findResp.Result)
	if !strings.Contains(string(resBytes), "Multiply") {
		t.Errorf("expected Multiply in find_symbol result: %s", string(resBytes))
	}

	// 3. Tool Call: codebase_call_graph
	cgArgs, _ := json.Marshal(map[string]any{"symbol_key": "Add", "direction": "both", "depth": 1})
	cgResp := server.handle(ctx, state, actor, rpcRequest(3, "tools/call", string(mustJSON(map[string]any{
		"name":      "codebase_call_graph",
		"arguments": json.RawMessage(cgArgs),
	}))))
	if cgResp.Error != nil {
		t.Fatalf("codebase_call_graph call error: %+v", cgResp.Error)
	}

	// 4. Tool Call: codebase_file_summary
	sumArgs, _ := json.Marshal(map[string]any{"file": "math.go"})
	sumResp := server.handle(ctx, state, actor, rpcRequest(4, "tools/call", string(mustJSON(map[string]any{
		"name":      "codebase_file_summary",
		"arguments": json.RawMessage(sumArgs),
	}))))
	if sumResp.Error != nil {
		t.Fatalf("codebase_file_summary call error: %+v", sumResp.Error)
	}
	sumBytes, _ := json.Marshal(sumResp.Result)
	if !strings.Contains(string(sumBytes), "math") {
		t.Errorf("expected package math in file summary: %s", string(sumBytes))
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

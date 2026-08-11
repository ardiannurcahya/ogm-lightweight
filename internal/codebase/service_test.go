package codebase

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
)

func TestCodebaseServiceIndexAndQuery(t *testing.T) {
	ctx := context.Background()
	dbDir := t.TempDir()
	dbPath := filepath.Join(dbDir, "memory.db")

	database, err := storesqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer database.Close()

	if err := database.Initialize(ctx, true); err != nil {
		t.Fatalf("init database: %v", err)
	}

	tokens, _ := auth.NewTokenManager("test", strings.Repeat("m", 32), time.Hour)
	security := application.NewSecurity(database, tokens, time.Hour, 60, 10)
	user, err := security.BootstrapAdmin(ctx, "admin@example.com", "admin password is sufficiently secure")
	if err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}

	login, _ := security.Login(ctx, user.Email, "admin password is sufficiently secure", "127.0.0.1")
	adminActor, _ := security.AuthenticateAccess(ctx, login.AccessToken)
	proj, err := security.CreateProject(ctx, adminActor, "test-repo")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	memory := application.NewMemory(database, security)
	graph := application.NewGraph(database, security)
	service := NewService(database, graph, memory, security)

	// Create sample project workspace
	srcDir := t.TempDir()
	repoDir := filepath.Join(srcDir, "myrepo")
	_ = os.MkdirAll(filepath.Join(repoDir, "pkg"), 0o755)

	mainCode := `package main

import "myrepo/pkg"

func main() {
	pkg.ProcessData("hello")
}
`
	pkgCode := `package pkg

import "fmt"

type Handler struct {
	Name string
}

func ProcessData(val string) string {
	fmt.Println(val)
	return val
}
`
	_ = os.WriteFile(filepath.Join(repoDir, "main.go"), []byte(mainCode), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "pkg", "handler.go"), []byte(pkgCode), 0o644)

	// 1. Index Directory
	stats, err := service.IndexDirectory(ctx, adminActor, proj.ID, repoDir, nil)
	if err != nil {
		t.Fatalf("IndexDirectory failed: %v", err)
	}
	if stats.FilesIndexed < 2 {
		t.Errorf("expected at least 2 files indexed, got %d", stats.FilesIndexed)
	}
	if stats.SymbolsCount < 3 {
		t.Errorf("expected at least 3 symbols, got %d", stats.SymbolsCount)
	}

	// 2. Find Symbol
	symbols, err := service.FindSymbol(ctx, adminActor, proj.ID, "ProcessData", "function", "")
	if err != nil {
		t.Fatalf("FindSymbol failed: %v", err)
	}
	if len(symbols) == 0 {
		t.Fatalf("expected to find ProcessData symbol, got 0")
	}
	if symbols[0].Name != "ProcessData" || symbols[0].Kind != domain.SymbolKindFunction {
		t.Errorf("unexpected symbol details: %+v", symbols[0])
	}

	// 3. File Summary
	summary, err := service.GetFileSummary(ctx, adminActor, proj.ID, "pkg/handler.go")
	if err != nil {
		t.Fatalf("GetFileSummary failed: %v", err)
	}
	if summary.Package != "pkg" || len(summary.Symbols) < 2 {
		t.Errorf("unexpected summary: %+v", summary)
	}

	// 4. Impact Analysis
	impact, err := service.GetImpactAnalysis(ctx, adminActor, proj.ID, "ProcessData")
	if err != nil {
		t.Fatalf("GetImpactAnalysis failed: %v", err)
	}
	if impact.TargetSymbol != "ProcessData" {
		t.Errorf("expected target symbol ProcessData, got '%s'", impact.TargetSymbol)
	}
}

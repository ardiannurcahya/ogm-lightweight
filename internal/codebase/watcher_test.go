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
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
)

func TestWatcherAutoSyncAndJIT(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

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
	user, err := security.BootstrapAdmin(ctx, "watcher@example.com", "watcher password is secure enough")
	if err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}

	login, _ := security.Login(ctx, user.Email, "watcher password is secure enough", "127.0.0.1")
	adminActor, _ := security.AuthenticateAccess(ctx, login.AccessToken)
	proj, _ := security.CreateProject(ctx, adminActor, "watch-repo")

	memory := application.NewMemory(database, security)
	graph := application.NewGraph(database, security)
	service := NewService(database, graph, memory, security)

	srcDir := t.TempDir()
	testFile := filepath.Join(srcDir, "app.go")
	_ = os.WriteFile(testFile, []byte(`package app

func InitialFunc() string {
	return "initial"
}
`), 0o644)

	watcherCfg := WatcherConfig{
		Enabled:        true,
		RootDir:        srcDir,
		ProjectID:      proj.ID,
		DebouncePeriod: 100 * time.Millisecond,
		PollInterval:   200 * time.Millisecond,
	}
	watcher := NewWatcher(service, watcherCfg, adminActor, nil)

	// Test Initial Start
	if err := watcher.Start(ctx); err != nil {
		t.Fatalf("watcher start failed: %v", err)
	}
	defer watcher.Stop()

	symbols, _ := service.FindSymbol(ctx, adminActor, proj.ID, "InitialFunc", "", "")
	if len(symbols) == 0 {
		t.Fatalf("expected InitialFunc indexed on start")
	}

	// Modify file
	time.Sleep(50 * time.Millisecond)
	_ = os.WriteFile(testFile, []byte(`package app

func InitialFunc() string {
	return "modified"
}

func AddedFunc() int {
	return 42
}
`), 0o644)

	// Test JIT Sync (immediate)
	if err := watcher.CheckAndSyncJIT(ctx); err != nil {
		t.Fatalf("CheckAndSyncJIT failed: %v", err)
	}

	symbolsUpdated, _ := service.FindSymbol(ctx, adminActor, proj.ID, "AddedFunc", "", "")
	if len(symbolsUpdated) == 0 {
		t.Fatalf("expected AddedFunc immediately available after JIT sync")
	}
}

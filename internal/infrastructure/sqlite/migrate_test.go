package sqlite

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

func TestMigrationsAreIdempotent(t *testing.T) {
	database := openTestDatabase(t)
	ctx := context.Background()
	for attempt := 0; attempt < 2; attempt++ {
		if err := database.Initialize(ctx, true); err != nil {
			t.Fatalf("Initialize() attempt %d error = %v", attempt+1, err)
		}
	}
	assertMigrationCount(t, database, 11)
}

func TestInitializationWithoutAutoMigrationIsNotReady(t *testing.T) {
	database := openTestDatabase(t)
	err := database.Initialize(context.Background(), false)
	if !errors.Is(err, ErrMigrationNeeded) {
		t.Fatalf("Initialize(false) error = %v, want ErrMigrationNeeded", err)
	}
	if err := database.Ready(context.Background()); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Ready() error = %v, want ErrNotReady", err)
	}
}

func TestReadyFailsWhenAppliedMigrationNoLongerMatches(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.db.ExecContext(ctx, "UPDATE schema_migrations SET checksum = 'changed' WHERE version = 1"); err != nil {
		t.Fatalf("change migration checksum: %v", err)
	}
	if err := database.Ready(ctx); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Ready() error = %v, want ErrNotReady", err)
	}
}

func TestInitializationRejectsNonContiguousMigrationHistory(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.db.ExecContext(ctx, "DELETE FROM schema_migrations WHERE version = 1"); err != nil {
		t.Fatalf("delete migration history: %v", err)
	}
	if err := database.Initialize(ctx, true); err == nil || !strings.Contains(err.Error(), "not contiguous") {
		t.Fatalf("Initialize() error = %v, want non-contiguous history error", err)
	}
	if err := database.Ready(ctx); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Ready() error = %v, want ErrNotReady", err)
	}
}

func TestFailedMigrationRollsBackAndCanRecover(t *testing.T) {
	database := openTestDatabase(t)
	ctx := context.Background()
	firstMigration, err := fs.ReadFile(embeddedMigrations, "migrations/0001_instance_metadata.sql")
	if err != nil {
		t.Fatalf("read first embedded migration: %v", err)
	}
	failing := fstest.MapFS{
		"migrations/0001_instance_metadata.sql": &fstest.MapFile{Data: firstMigration},
		"migrations/0002_failure.sql":           &fstest.MapFile{Data: []byte("CREATE TABLE partial (id INTEGER PRIMARY KEY) STRICT; THIS IS INVALID;")},
	}
	if err := database.initialize(ctx, failing, true); err == nil {
		t.Fatal("initialize(failing) error = nil")
	}
	if err := database.Ready(ctx); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Ready() after failed migration = %v, want ErrNotReady", err)
	}
	for _, table := range []string{"schema_migrations", "instance_metadata", "partial"} {
		var count int
		if err := database.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&count); err != nil {
			t.Fatalf("inspect table %q: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("table %q survived failed migration", table)
		}
	}

	if err := database.Initialize(ctx, true); err != nil {
		t.Fatalf("initialize(recovered) error = %v", err)
	}
	if err := database.Ready(ctx); err != nil {
		t.Fatalf("Ready() after recovery error = %v", err)
	}
}

func TestCommitTimeMigrationFailureRollsBackAndCanRecover(t *testing.T) {
	database := openTestDatabase(t)
	ctx := context.Background()
	commitFailure := fstest.MapFS{
		"migrations/0001_commit_failure.sql": &fstest.MapFile{Data: []byte(`
CREATE TABLE commit_parent (id INTEGER PRIMARY KEY) STRICT;
CREATE TABLE commit_child (
    id INTEGER PRIMARY KEY,
    parent_id INTEGER NOT NULL REFERENCES commit_parent(id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
INSERT INTO commit_child(id, parent_id) VALUES (1, 999);
`)},
	}
	if err := database.initialize(ctx, commitFailure, true); err == nil || !strings.Contains(err.Error(), "commit SQLite migrations") {
		t.Fatalf("initialize(commit failure) error = %v, want commit error", err)
	}
	if err := database.Ready(ctx); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Ready() after commit failure = %v, want ErrNotReady", err)
	}
	for _, table := range []string{"schema_migrations", "commit_parent", "commit_child"} {
		var count int
		if err := database.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&count); err != nil {
			t.Fatalf("inspect table %q: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("table %q survived commit-time migration failure", table)
		}
	}
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatalf("Initialize() after commit failure error = %v", err)
	}
}

func TestUpgradeFromPreviousSchemaFixture(t *testing.T) {
	database := openTestDatabase(t)
	ctx := context.Background()
	previous := os.DirFS("testdata/previous")
	if err := database.initialize(ctx, previous, true); err != nil {
		t.Fatalf("initialize(previous) error = %v", err)
	}
	if _, err := database.db.ExecContext(ctx, "INSERT INTO instance_metadata(key, value) VALUES ('fixture', 'preserved')"); err != nil {
		t.Fatalf("seed previous schema: %v", err)
	}
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatalf("Initialize(current) error = %v", err)
	}
	assertMigrationCount(t, database, 11)
	var value, updatedAt string
	if err := database.db.QueryRowContext(ctx, "SELECT value, updated_at FROM instance_metadata WHERE key = 'fixture'").Scan(&value, &updatedAt); err != nil {
		t.Fatalf("query upgraded fixture: %v", err)
	}
	if value != "preserved" || updatedAt != "" {
		t.Fatalf("upgraded fixture = (%q, %q), want preserved empty timestamp", value, updatedAt)
	}
}

func TestConcurrentMigrationOfSameDatabaseIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.db")
	first := openDatabaseAt(t, path)
	second := openDatabaseAt(t, path)
	ctx := context.Background()
	start := make(chan struct{})
	errorsByWorker := make(chan error, 2)
	var workers sync.WaitGroup
	for _, database := range []*Database{first, second} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			errorsByWorker <- database.Initialize(ctx, true)
		}()
	}
	close(start)
	workers.Wait()
	close(errorsByWorker)
	for err := range errorsByWorker {
		if err != nil {
			t.Fatalf("concurrent Initialize() error = %v", err)
		}
	}
	assertMigrationCount(t, first, 11)
}

func TestMigrationAssetsAreValidAndPreviousFixtureIsExactPrefix(t *testing.T) {
	current, err := loadMigrations(embeddedMigrations)
	if err != nil {
		t.Fatalf("loadMigrations(current) error = %v", err)
	}
	previousFS := os.DirFS("testdata/previous")
	previous, err := loadMigrations(previousFS)
	if err != nil {
		t.Fatalf("loadMigrations(previous) error = %v", err)
	}
	if len(previous) != len(current)-1 {
		t.Fatalf("previous migration count = %d, current = %d", len(previous), len(current))
	}
	for index := range previous {
		if previous[index] != current[index] {
			t.Fatalf("previous migration %d differs from immutable current asset", index+1)
		}
	}
	if _, err := fs.Stat(previousFS, "migrations"); err != nil {
		t.Fatalf("previous fixture missing: %v", err)
	}
}

func assertMigrationCount(t *testing.T, database *Database, want int) {
	t.Helper()
	var count int
	if err := database.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatalf("query migration count: %v", err)
	}
	if count != want {
		t.Fatalf("migration count = %d, want %d", count, want)
	}
}

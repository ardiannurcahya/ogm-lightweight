package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	modernsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestFreshDatabaseInitializesWithConnectionSettings(t *testing.T) {
	database := openTestDatabase(t)
	ctx := context.Background()
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	if err := database.Ready(ctx); err != nil {
		t.Fatalf("Ready() error = %v", err)
	}

	connections := make([]*sql.Conn, 0, maxOpenConnections)
	for range maxOpenConnections {
		connection, err := database.db.Conn(ctx)
		if err != nil {
			t.Fatalf("Conn() error = %v", err)
		}
		connections = append(connections, connection)
	}
	defer func() {
		for _, connection := range connections {
			connection.Close()
		}
	}()

	for index, connection := range connections {
		for _, check := range []struct {
			query string
			want  string
		}{
			{"PRAGMA foreign_keys", "1"},
			{"PRAGMA journal_mode", "wal"},
			{"PRAGMA busy_timeout", strconv.Itoa(busyTimeoutMilliseconds)},
		} {
			var got string
			if err := connection.QueryRowContext(ctx, check.query).Scan(&got); err != nil {
				t.Fatalf("connection %d query %q: %v", index, check.query, err)
			}
			if !strings.EqualFold(got, check.want) {
				t.Fatalf("connection %d query %q = %q, want %q", index, check.query, got, check.want)
			}
		}
	}
}

func TestReadinessRecoversAfterTransientContextFailure(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := database.Ready(ctx); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Ready(cancelled) error = %v, want ErrNotReady", err)
	}
	if err := database.Ready(context.Background()); err != nil {
		t.Fatalf("Ready(recovered) error = %v", err)
	}
}

func TestForeignKeyViolationHasPredictableCode(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	statements := []string{
		"CREATE TABLE fk_parent (id INTEGER PRIMARY KEY) STRICT",
		"CREATE TABLE fk_child (id INTEGER PRIMARY KEY, parent_id INTEGER NOT NULL REFERENCES fk_parent(id)) STRICT",
	}
	for _, statement := range statements {
		if _, err := database.db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("ExecContext() error = %v", err)
		}
	}

	_, err := database.db.ExecContext(ctx, "INSERT INTO fk_child(id, parent_id) VALUES (1, 999)")
	if err == nil {
		t.Fatal("foreign-key violation error = nil")
	}
	var sqliteError *modernsqlite.Error
	if !errors.As(err, &sqliteError) {
		t.Fatalf("foreign-key error type = %T, want *sqlite.Error", err)
	}
	if sqliteError.Code() != sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY {
		t.Fatalf("foreign-key error code = %d, want %d", sqliteError.Code(), sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY)
	}
}

func TestWALAllowsWriterWhileReaderHoldsSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal.db")
	readerDatabase := openDatabaseAt(t, path)
	writerDatabase := openDatabaseAt(t, path)
	ctx := context.Background()
	if err := readerDatabase.Initialize(ctx, true); err != nil {
		t.Fatalf("reader Initialize() error = %v", err)
	}
	if err := writerDatabase.Initialize(ctx, true); err != nil {
		t.Fatalf("writer Initialize() error = %v", err)
	}
	if _, err := readerDatabase.db.ExecContext(ctx, "CREATE TABLE wal_probe (id INTEGER PRIMARY KEY) STRICT"); err != nil {
		t.Fatalf("create WAL probe: %v", err)
	}
	if _, err := readerDatabase.db.ExecContext(ctx, "INSERT INTO wal_probe(id) VALUES (1)"); err != nil {
		t.Fatalf("seed WAL probe: %v", err)
	}

	reader, err := readerDatabase.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx(reader) error = %v", err)
	}
	defer reader.Rollback()
	var count int
	if err := reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM wal_probe").Scan(&count); err != nil || count != 1 {
		t.Fatalf("initial reader count = %d, error = %v", count, err)
	}

	writeContext, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := writerDatabase.WithinTx(writeContext, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(writeContext, "INSERT INTO wal_probe(id) VALUES (2)")
		return err
	}); err != nil {
		t.Fatalf("writer transaction while reader active: %v", err)
	}
	if err := reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM wal_probe").Scan(&count); err != nil || count != 1 {
		t.Fatalf("reader snapshot count = %d, error = %v, want 1", count, err)
	}
	if err := reader.Commit(); err != nil {
		t.Fatalf("reader Commit() error = %v", err)
	}
	if err := readerDatabase.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM wal_probe").Scan(&count); err != nil || count != 2 {
		t.Fatalf("post-commit count = %d, error = %v, want 2", count, err)
	}
}

func TestPathValidationIsSecretSafe(t *testing.T) {
	secret := "private-database-path-value"
	tests := []string{"", ":memory:", "file:" + secret, filepath.Join(t.TempDir(), "missing", secret+".db"), t.TempDir(), "//" + secret + "/share/database.db"}
	for _, path := range tests {
		_, err := dataSourceName(path)
		if err == nil {
			t.Fatalf("dataSourceName(%q) error = nil", path)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), path) && path != "" {
			t.Fatalf("dataSourceName() error exposed path: %v", err)
		}
	}
}

func TestDatabaseFilePermissionsArePrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private.db")
	database := openDatabaseAt(t, path)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("database permissions = %04o, want 0600", info.Mode().Perm())
	}
	_ = database
}

func TestDatabasePathAndDSNReturnsValidatedAbsolutePath(t *testing.T) {
	relative := filepath.Join("relative", "database.db")
	parent := filepath.Join(t.TempDir(), "relative")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(filepath.Dir(parent)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	dsn, absolute, err := databasePathAndDSN(relative)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(parent, "database.db")
	if absolute != want || !strings.HasPrefix(dsn, "file:") {
		t.Fatalf("databasePathAndDSN() = (%q, %q), want absolute %q", dsn, absolute, want)
	}
}

func openTestDatabase(t *testing.T) *Database {
	t.Helper()
	return openDatabaseAt(t, filepath.Join(t.TempDir(), "memory.db"))
}

func initializedTestDatabase(t *testing.T) *Database {
	t.Helper()
	database := openTestDatabase(t)
	if err := database.Initialize(context.Background(), true); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	return database
}

func openDatabaseAt(t *testing.T, path string) *Database {
	t.Helper()
	database, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return database
}

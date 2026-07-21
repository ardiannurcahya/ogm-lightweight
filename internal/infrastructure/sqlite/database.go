// Package sqlite implements repository interfaces with the SQLite adapter.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"

	_ "modernc.org/sqlite"
)

const (
	busyTimeoutMilliseconds = 5000
	maxOpenConnections      = 4
)

var (
	ErrNotReady        = errors.New("database is not ready")
	ErrMigrationNeeded = errors.New("database migration is required")
)

// Database owns the SQLite connection pool and readiness state.
type Database struct {
	db    *sql.DB
	ready atomic.Bool
}

// Open validates a local database path and establishes a bounded pool. It does
// not report readiness until Initialize succeeds.
func Open(ctx context.Context, path string) (*Database, error) {
	dsn, err := dataSourceName(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, errors.New("open SQLite database")
	}
	db.SetMaxOpenConns(maxOpenConnections)
	db.SetMaxIdleConns(maxOpenConnections)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)

	database := &Database{db: db}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, errors.New("connect to SQLite database")
	}
	if err := database.validateConnection(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return database, nil
}

func (d *Database) Close() error {
	d.ready.Store(false)
	return d.db.Close()
}

// Initialize migrates when requested, validates the schema and database, then
// transitions the store to ready.
func (d *Database) Initialize(ctx context.Context, autoMigrate bool) error {
	return d.initialize(ctx, embeddedMigrations, autoMigrate)
}

// Ready performs the bounded operational check consumed by readiness
// transports.
func (d *Database) Ready(ctx context.Context) error {
	if err := d.db.PingContext(ctx); err != nil {
		return ErrNotReady
	}
	current, err := d.isCurrent(ctx, embeddedMigrations)
	if err != nil || !current {
		return ErrNotReady
	}
	if !d.ready.Load() {
		if err := d.IntegrityCheck(ctx); err != nil {
			return ErrNotReady
		}
		d.ready.Store(true)
	}
	return nil
}

// IntegrityCheck checks both SQLite page integrity and foreign-key integrity.
func (d *Database) IntegrityCheck(ctx context.Context) error {
	var result string
	if err := d.db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&result); err != nil || result != "ok" {
		return errors.New("SQLite integrity check failed")
	}
	rows, err := d.db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return errors.New("SQLite foreign-key integrity check failed")
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("SQLite foreign-key integrity check failed")
	}
	if err := rows.Err(); err != nil {
		return errors.New("SQLite foreign-key integrity check failed")
	}
	return nil
}

func (d *Database) validateConnection(ctx context.Context) error {
	connection, err := d.db.Conn(ctx)
	if err != nil {
		return errors.New("lease SQLite connection")
	}
	defer connection.Close()

	checks := []struct {
		query string
		want  string
	}{
		{"PRAGMA foreign_keys", "1"},
		{"PRAGMA journal_mode", "wal"},
		{"PRAGMA busy_timeout", strconv.Itoa(busyTimeoutMilliseconds)},
	}
	for _, check := range checks {
		var got string
		if err := connection.QueryRowContext(ctx, check.query).Scan(&got); err != nil || !strings.EqualFold(got, check.want) {
			return errors.New("SQLite connection settings are unavailable")
		}
	}
	return nil
}

func dataSourceName(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", errors.New("database.path is required")
	}
	if trimmed == ":memory:" || strings.HasPrefix(strings.ToLower(trimmed), "file:") {
		return "", errors.New("database.path must be a local filesystem path")
	}
	if runtime.GOOS == "windows" && (strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//")) {
		return "", errors.New("database.path must use a local filesystem")
	}
	absolute, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", errors.New("database.path is invalid")
	}
	parentInfo, err := os.Stat(filepath.Dir(absolute))
	if err != nil || !parentInfo.IsDir() {
		return "", errors.New("database.path parent directory must exist")
	}
	if err := validateLocalFilesystem(filepath.Dir(absolute)); err != nil {
		return "", err
	}
	if info, err := os.Stat(absolute); err == nil && info.IsDir() {
		return "", errors.New("database.path must identify a file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("database.path cannot be inspected")
	}

	urlPath := filepath.ToSlash(absolute)
	if runtime.GOOS == "windows" && !strings.HasPrefix(urlPath, "/") {
		urlPath = "/" + urlPath
	}
	databaseURL := &url.URL{Scheme: "file", Path: urlPath}
	query := databaseURL.Query()
	query.Set("mode", "rwc")
	query.Add("_pragma", "foreign_keys(ON)")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMilliseconds))
	query.Add("_pragma", "synchronous(FULL)")
	databaseURL.RawQuery = query.Encode()
	return databaseURL.String(), nil
}

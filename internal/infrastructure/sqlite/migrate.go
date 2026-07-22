package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed migrations/*.sql
var embeddedMigrations embed.FS

var migrationNamePattern = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)
var forbiddenMigrationStatement = regexp.MustCompile(`(?im)^\s*(?:BEGIN(?:\s+(?:DEFERRED|IMMEDIATE|EXCLUSIVE))?\s*;|COMMIT\b|ROLLBACK\b|VACUUM\b)`)

type migration struct {
	version  int
	name     string
	checksum string
	sql      string
}

func (d *Database) initialize(ctx context.Context, migrationFS fs.FS, autoMigrate bool) error {
	d.ready.Store(false)
	if autoMigrate {
		if err := d.migrate(ctx, migrationFS); err != nil {
			return err
		}
	}
	current, err := d.isCurrent(ctx, migrationFS)
	if err != nil {
		return err
	}
	if !current {
		return ErrMigrationNeeded
	}
	if err := d.IntegrityCheck(ctx); err != nil {
		return err
	}
	d.ready.Store(true)
	return nil
}

func (d *Database) migrate(ctx context.Context, migrationFS fs.FS) error {
	migrations, err := loadMigrations(migrationFS)
	if err != nil {
		return err
	}
	connection, err := d.db.Conn(ctx)
	if err != nil {
		return errors.New("lease SQLite migration connection")
	}
	defer connection.Close()

	if _, err := connection.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin SQLite migration: %w", err)
	}
	finished := false
	defer func() {
		if !finished {
			_, _ = connection.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	if _, err := connection.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
version INTEGER PRIMARY KEY,
name TEXT NOT NULL,
checksum TEXT NOT NULL,
applied_at TEXT NOT NULL
) STRICT`); err != nil {
		return errors.New("create SQLite migration state")
	}
	applied, err := readAppliedMigrations(ctx, connection)
	if err != nil {
		return err
	}
	if err := validateAppliedMigrations(applied, migrations); err != nil {
		return err
	}

	for _, migration := range migrations {
		if _, exists := applied[migration.version]; exists {
			continue
		}
		if _, err := connection.ExecContext(ctx, migration.sql); err != nil {
			return fmt.Errorf("apply SQLite migration %04d", migration.version)
		}
		if _, err := connection.ExecContext(ctx,
			"INSERT INTO schema_migrations(version, name, checksum, applied_at) VALUES (?, ?, ?, ?)",
			migration.version, migration.name, migration.checksum, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("record SQLite migration %04d", migration.version)
		}
	}

	if _, err := connection.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit SQLite migrations: %w", err)
	}
	finished = true
	return nil
}

func (d *Database) isCurrent(ctx context.Context, migrationFS fs.FS) (bool, error) {
	migrations, err := loadMigrations(migrationFS)
	if err != nil {
		return false, err
	}
	var exists int
	if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'").Scan(&exists); err != nil {
		return false, errors.New("inspect SQLite migration state")
	}
	if exists == 0 {
		return false, nil
	}
	applied, err := readAppliedMigrations(ctx, d.db)
	if err != nil {
		return false, err
	}
	if err := validateAppliedMigrations(applied, migrations); err != nil {
		return false, err
	}
	return len(applied) == len(migrations), nil
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type appliedMigration struct {
	name     string
	checksum string
}

func readAppliedMigrations(ctx context.Context, queryer queryer) (map[int]appliedMigration, error) {
	rows, err := queryer.QueryContext(ctx, "SELECT version, name, checksum FROM schema_migrations ORDER BY version")
	if err != nil {
		return nil, errors.New("read SQLite migration state")
	}
	defer rows.Close()
	applied := make(map[int]appliedMigration)
	for rows.Next() {
		var version int
		var item appliedMigration
		if err := rows.Scan(&version, &item.name, &item.checksum); err != nil {
			return nil, errors.New("read SQLite migration state")
		}
		applied[version] = item
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read SQLite migration state")
	}
	return applied, nil
}

func validateAppliedMigrations(applied map[int]appliedMigration, migrations []migration) error {
	known := make(map[int]migration, len(migrations))
	for _, migration := range migrations {
		known[migration.version] = migration
	}
	for version, item := range applied {
		migration, exists := known[version]
		if !exists {
			return errors.New("database schema is newer than this service")
		}
		if item.name != migration.name || item.checksum != migration.checksum {
			return fmt.Errorf("SQLite migration %04d does not match the service", version)
		}
	}
	for version := 1; version <= len(applied); version++ {
		if _, exists := applied[version]; !exists {
			return errors.New("database migration history is not contiguous")
		}
	}
	return nil
}

func loadMigrations(migrationFS fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, errors.New("read embedded SQLite migrations")
	}
	var migrations []migration
	seen := make(map[int]struct{})
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		matches := migrationNamePattern.FindStringSubmatch(entry.Name())
		if matches == nil {
			return nil, errors.New("SQLite migration filename is invalid")
		}
		version, _ := strconv.Atoi(matches[1])
		if version == 0 {
			return nil, errors.New("SQLite migration version must be positive")
		}
		if _, exists := seen[version]; exists {
			return nil, errors.New("SQLite migration version is duplicated")
		}
		seen[version] = struct{}{}
		content, err := fs.ReadFile(migrationFS, "migrations/"+entry.Name())
		if err != nil {
			return nil, errors.New("read embedded SQLite migration")
		}
		script := string(content)
		if strings.TrimSpace(script) == "" || forbiddenMigrationStatement.MatchString(script) {
			return nil, errors.New("SQLite migration contains an invalid transaction statement")
		}
		digest := sha256.Sum256(content)
		migrations = append(migrations, migration{
			version:  version,
			name:     matches[2],
			checksum: hex.EncodeToString(digest[:]),
			sql:      script,
		})
	}
	if len(migrations) == 0 {
		return nil, errors.New("no SQLite migrations are embedded")
	}
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].version < migrations[j].version })
	for index, migration := range migrations {
		if migration.version != index+1 {
			return nil, errors.New("SQLite migration versions must be contiguous")
		}
	}
	return migrations, nil
}

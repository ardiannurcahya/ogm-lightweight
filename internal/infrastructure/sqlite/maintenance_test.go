package sqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func TestOperationLockIsExclusiveAndStaleSafe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "database.db")
	first, err := AcquireOperationLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireOperationLock(context.Background(), path); !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("second lock error=%v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := AcquireOperationLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOperationLockModesAndSymlinkRefusal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "database.db")
	service, err := AcquireServiceLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := AcquireSharedOperationLock(context.Background(), path)
	if err != nil {
		t.Fatalf("shared operation did not coexist with service: %v", err)
	}
	if _, err := AcquireOperationLock(context.Background(), path); !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("exclusive operation error=%v", err)
	}
	_ = shared.Close()
	_ = service.Close()
	if err := os.Remove(path + ".operation.lock"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "lock-target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path+".operation.lock"); err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireOperationLock(context.Background(), path); err == nil {
		t.Fatal("symlink lock file accepted")
	}
}

func TestAtomicWriteFileNoClobberAndRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	destination := filepath.Join(dir, "archive.json")
	if err := AtomicWriteFile(filepath.Join(dir, "database.db"), destination, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(filepath.Join(dir, "database.db"), destination, []byte("two")); err == nil {
		t.Fatal("second atomic output overwrote destination")
	}
	if err := os.Symlink(destination, filepath.Join(dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(filepath.Join(dir, "database.db"), filepath.Join(dir, "link.json"), []byte("bad")); err == nil {
		t.Fatal("symlink output accepted")
	}
}

func TestOnlineBackupIsStandaloneAndReady(t *testing.T) {
	ctx := context.Background()
	database := initializedTestDatabase(t)
	backup := filepath.Join(t.TempDir(), "backup.db")
	if err := database.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(backup)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode=%o", info.Mode().Perm())
	}
	copy, err := Open(ctx, backup)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	if err := copy.Initialize(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := copy.Ready(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRestorePreservesSafetyCopyAndData(t *testing.T) {
	ctx := context.Background()
	source := initializedTestDatabase(t)
	seedMaintenanceProject(t, source)
	backup := filepath.Join(t.TempDir(), "backup.db")
	if err := source.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "destination.db")
	current, err := Open(ctx, destination)
	if err != nil {
		t.Fatal(err)
	}
	if err := current.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := current.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.WriteFile(destination+suffix, []byte("sidecar"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Restore(ctx, destination, backup, false); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{destination + ".pre-restore", destination + ".pre-restore-wal", destination + ".pre-restore-shm"} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing safety copy %s: %v", path, err)
		}
	}
	restored, err := Open(ctx, destination)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err := restored.Initialize(ctx, false); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := restored.db.QueryRow(`SELECT count(*) FROM projects WHERE id='p'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("restored project count=%d error=%v", count, err)
	}
}

func TestRestoreRollsBackDatabaseAndSidecarsOnInstallFailure(t *testing.T) {
	ctx := context.Background()
	source := initializedTestDatabase(t)
	backup := filepath.Join(t.TempDir(), "source.db")
	if err := source.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "destination.db")
	if err := os.WriteFile(destination, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.WriteFile(destination+suffix, []byte(suffix), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	original := restoreFilesystem
	restoreFilesystem.rename = func(old, next string) error {
		if strings.Contains(filepath.Base(old), ".ogm-restore-") && next == destination {
			return errors.New("injected install failure")
		}
		return os.Rename(old, next)
	}
	t.Cleanup(func() { restoreFilesystem = original })
	if err := Restore(ctx, destination, backup, false); err == nil || !strings.Contains(err.Error(), "install restored database") {
		t.Fatalf("Restore() error=%v", err)
	}
	data, err := os.ReadFile(destination)
	if err != nil || string(data) != "original" {
		t.Fatalf("destination rollback data=%q error=%v", data, err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		data, err := os.ReadFile(destination + suffix)
		if err != nil || string(data) != suffix {
			t.Fatalf("sidecar %s rollback data=%q error=%v", suffix, data, err)
		}
	}
}

func TestRetentionDryRunRollsBack(t *testing.T) {
	database := initializedTestDatabase(t)
	result, err := database.ApplyRetention(context.Background(), time.Now().UTC().Add(24*time.Hour), true)
	if err != nil {
		t.Fatal(err)
	}
	if !result.DryRun {
		t.Fatal("retention was not dry run")
	}
}

func TestAppliedRetentionPurgesMemoryAndDependencies(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	seedMaintenanceProject(t, database)
	old := timestamp(time.Now().Add(-48 * time.Hour))
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('purge','p','fact','{}',?,1,'archived',1,'purge',?,?,'system')`, strings.Repeat("1", 64), old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memory_history(project_id,memory_id,action,occurred_at,actor_type) VALUES ('p','purge','archive',?,'system')`, old); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memory_mutations(project_id,idempotency_key,operation,payload_hash,memory_id,created_at) VALUES ('p','purge-key','status',?,'purge',?)`, strings.Repeat("2", 64), old); err != nil {
		t.Fatal(err)
	}
	result, err := database.ApplyRetention(ctx, time.Now().Add(-24*time.Hour), false)
	if err != nil || result.Eligible["memories"] != 1 {
		t.Fatalf("ApplyRetention() result=%+v error=%v", result, err)
	}
	for _, table := range []string{"memories", "memory_history", "memory_mutations"} {
		var count int
		if err := database.db.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE project_id='p'`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s remaining=%d error=%v", table, count, err)
		}
	}
}

func TestRetentionPurgesAgedStaleMemoryKeepsFreshAndHeld(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	seedMaintenanceProject(t, database)
	old, fresh := timestamp(time.Now().Add(-48*time.Hour)), timestamp(time.Now())
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('aged-stale','p','fact','{}',?,1,'stale',1,'aged-stale',?,?,'system')`, []any{strings.Repeat("1", 64), old, old}},
		{`INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('fresh-stale','p','fact','{}',?,1,'stale',1,'fresh-stale',?,?,'system')`, []any{strings.Repeat("2", 64), fresh, fresh}},
		{`INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('held-stale','p','fact','{}',?,1,'stale',1,'held-stale',?,?,'system')`, []any{strings.Repeat("3", 64), old, old}},
	} {
		if _, err := database.db.ExecContext(ctx, statement.query, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.CreateLegalHold(ctx, "p", "memory", "held-stale", "litigation", "u"); err != nil {
		t.Fatal(err)
	}
	result, err := database.ApplyRetention(ctx, time.Now().Add(-24*time.Hour), false)
	if err != nil || result.Eligible["memories"] != 1 {
		t.Fatalf("ApplyRetention() result=%+v error=%v", result, err)
	}
	for _, id := range []string{"aged-stale", "fresh-stale", "held-stale"} {
		var count int
		if err := database.db.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE project_id='p' AND id=?`, id).Scan(&count); err != nil {
			t.Fatal(err)
		}
		want := 1
		if id == "aged-stale" {
			want = 0
		}
		if count != want {
			t.Fatalf("memory %s count=%d, want %d", id, count, want)
		}
	}
}

func TestRetentionExcludesEntityLinkedToActiveMemory(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	seedMaintenanceProject(t, database)
	now, old := timestamp(time.Now()), timestamp(time.Now().Add(-48*time.Hour))
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('active','p','fact','{}',?,1,'active',1,'active',?,?,'system')`, strings.Repeat("3", 64), now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO entities(project_id,id,type,canonical_key,normalized_key,display_name,status,valid_from,valid_until,created_at) VALUES ('p','linked','entity','linked','linked','Linked','stale',?,?,?)`, timestamp(time.Now().Add(-72*time.Hour)), old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memory_entity_links(project_id,memory_id,entity_id,role) VALUES ('p','active','linked','subject')`); err != nil {
		t.Fatal(err)
	}
	result, err := database.ApplyRetention(ctx, time.Now().Add(-24*time.Hour), false)
	if err != nil || result.Eligible["entities"] != 0 {
		t.Fatalf("ApplyRetention() result=%+v error=%v", result, err)
	}
	var count int
	if err := database.db.QueryRowContext(ctx, `SELECT count(*) FROM entities WHERE project_id='p' AND id='linked'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("linked entity count=%d error=%v", count, err)
	}
}

func seedMaintenanceProject(t *testing.T, database *Database) {
	t.Helper()
	now := timestamp(time.Now())
	if _, err := database.db.Exec(`INSERT INTO users(id,email,password_hash,is_admin,created_at) VALUES ('u','maintenance@example.test','x',1,?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.Exec(`INSERT INTO projects(id,name,created_by,created_at) VALUES ('p','maintenance','u',?)`, now); err != nil {
		t.Fatal(err)
	}
}

func TestLegalHoldExcludesMemoryFromAppliedRetention(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := timestamp(time.Now())
	if _, err := database.db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,is_admin,created_at) VALUES ('u','hold@example.test','x',1,?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO projects(id,name,created_by,created_at) VALUES ('p','held','u',?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('m','p','fact','{}',?,1,'archived',1,'m',?,?, 'system')`, strings.Repeat("a", 64), timestamp(time.Now().Add(-48*time.Hour)), timestamp(time.Now().Add(-48*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateLegalHold(ctx, "p", "memory", "m", "litigation", "u"); err != nil {
		t.Fatal(err)
	}
	result, err := database.ApplyRetention(ctx, time.Now().Add(-24*time.Hour), false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Eligible["memories"] != 0 {
		t.Fatalf("held memory eligible=%d", result.Eligible["memories"])
	}
	var count int
	if err := database.db.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE id='m'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("held memory count=%d err=%v", count, err)
	}
}

func TestLegalHoldValidatesProjectAndBlocksHardDelete(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := timestamp(time.Now())
	_, _ = database.db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,is_admin,created_at) VALUES ('u','hold2@example.test','x',1,?)`, now)
	_, _ = database.db.ExecContext(ctx, `INSERT INTO projects(id,name,created_by,created_at) VALUES ('p','held','u',?)`, now)
	_, _ = database.db.ExecContext(ctx, `INSERT INTO projects(id,name,created_by,created_at) VALUES ('q','other','u',?)`, now)
	_, _ = database.db.ExecContext(ctx, `INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('m','p','fact','{}',?,1,'active',1,'m',?,?, 'system')`, strings.Repeat("b", 64), now, now)
	if _, err := database.CreateLegalHold(ctx, "q", "memory", "m", "wrong project", "u"); err == nil {
		t.Fatal("cross-project hold accepted")
	}
	if _, err := database.CreateLegalHold(ctx, "p", "memory", "m", "preserve", "u"); err != nil {
		t.Fatal(err)
	}
	holds, err := database.ListLegalHolds(ctx, "p")
	if err != nil || len(holds) != 1 {
		t.Fatalf("holds = %+v, error = %v", holds, err)
	}
	if err := database.ReleaseLegalHold(ctx, "p", holds[0].ID, "u"); err != nil {
		t.Fatal(err)
	}
	if err := database.ReleaseLegalHold(ctx, "p", holds[0].ID, "u"); repositoryErrorCode(err) != domain.ErrorNotFound {
		t.Fatalf("repeated release error = %v", err)
	}
	if _, err := database.CreateLegalHold(ctx, "p", "memory", "m", "preserve again", "u"); err != nil {
		t.Fatal(err)
	}
	err = database.HardDeleteMemory(ctx, "p", "m", domain.AuditEvent{ProjectID: "p", ActorType: "user", ActorID: "u", Action: "memory.hard_delete", TargetType: "memory", TargetID: "m", OccurredAt: time.Now()})
	if err == nil {
		t.Fatal("held memory hard deleted")
	}
}

func TestArchiveV1RequiresExactKnownTables(t *testing.T) {
	archive := ProjectExport{Format: "ogm-project", Version: 1, ProjectID: "p"}
	if err := validateArchive(archive); err == nil || !strings.Contains(err.Error(), "missing export table") {
		t.Fatalf("missing table error=%v", err)
	}
	for _, name := range projectExportTables {
		archive.Tables = append(archive.Tables, ExportTable{Name: name, Columns: []string{"project_id"}, Rows: []json.RawMessage{}})
	}
	archive.Tables = append(archive.Tables, ExportTable{Name: "unknown", Columns: []string{"project_id"}})
	if err := validateArchive(archive); err == nil || !strings.Contains(err.Error(), "unknown export table") {
		t.Fatalf("unknown table error=%v", err)
	}
}

func TestArchiveValidationRejectsNonObjectMemoryAndEpisodePayloads(t *testing.T) {
	ctx := context.Background()
	database := initializedTestDatabase(t)
	seedExportProject(t, database)
	now := timestamp(time.Now())
	if _, err := database.db.ExecContext(ctx, `INSERT INTO episodes(id,project_id,kind,observation_json,metadata_json,content_hash,observed_at,created_at,created_by_type) VALUES ('ev','p','observation','{"result":"ok"}','{}',?,?,?,'system')`, strings.Repeat("9", 64), now, now); err != nil {
		t.Fatal(err)
	}
	exported, err := database.ExportProject(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateArchive(exported); err != nil {
		t.Fatalf("pristine archive rejected: %v", err)
	}
	tests := []struct {
		name       string
		table      string
		column     string
		value      string
		wantSubstr string
	}{
		{name: "memory array content", table: "memories", column: "content_json", value: `[]`, wantSubstr: "content_json must be a JSON object"},
		{name: "memory scalar content", table: "memories", column: "content_json", value: `"scalar"`, wantSubstr: "content_json must be a JSON object"},
		{name: "memory corrupt content", table: "memories", column: "content_json", value: `not-json`, wantSubstr: "content_json contains invalid JSON"},
		{name: "episode array observation", table: "episodes", column: "observation_json", value: `[1]`, wantSubstr: "observation_json must be a JSON object"},
		{name: "trait object steps", table: "scoped_memory_traits", column: "steps_json", value: `{}`, wantSubstr: "steps_json must be a JSON array"},
		{name: "trait corrupt evidence", table: "scoped_memory_traits", column: "evidence_json", value: `not-json`, wantSubstr: "evidence_json contains invalid JSON"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			corrupted := corruptArchiveCell(exported, test.table, test.column, test.value)
			if err := validateArchive(corrupted); err == nil || !strings.Contains(err.Error(), test.wantSubstr) {
				t.Fatalf("validateArchive() error = %v, want substring %q", err, test.wantSubstr)
			}
		})
	}
}

func corruptArchiveCell(archive ProjectExport, tableName, column, value string) ProjectExport {
	clone := archive
	clone.Tables = make([]ExportTable, len(archive.Tables))
	copy(clone.Tables, archive.Tables)
	for i, table := range clone.Tables {
		if table.Name != tableName {
			continue
		}
		index := columnIndex(table.Columns, column)
		rows := make([]json.RawMessage, len(table.Rows))
		for rowIndex, raw := range table.Rows {
			var row []any
			if json.Unmarshal(raw, &row) != nil {
				continue
			}
			copied := append([]any(nil), row...)
			copied[index] = value
			encoded, _ := json.Marshal(copied)
			rows[rowIndex] = encoded
		}
		clone.Tables[i] = ExportTable{Name: table.Name, Columns: table.Columns, Rows: rows}
	}
	return clone
}

func TestSeededProjectExportImportRoundTripDryRunReplayAndIntegrity(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	seedExportProject(t, database)
	exported, err := database.ExportProject(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := EncodeProjectExport(exported)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeProjectExport(encoded)
	if err != nil {
		t.Fatal(err)
	}
	target := "target-project-id-0001"
	if err := database.ImportProject(ctx, decoded, target, "maintenance@example.test", true); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := database.db.QueryRow(`SELECT count(*) FROM projects WHERE id=?`, target).Scan(&count); err != nil || count != 0 {
		t.Fatalf("dry-run project count=%d error=%v", count, err)
	}
	if err := database.ImportProject(ctx, decoded, target, "maintenance@example.test", false); err != nil {
		t.Fatal(err)
	}
	if err := database.ImportProject(ctx, decoded, target, "maintenance@example.test", false); err != nil {
		t.Fatalf("replay import: %v", err)
	}
	for _, table := range []string{"memories", "entities", "graph_relations", "ontology_types", "scoped_memory_traits", "audit_events"} {
		if err := database.db.QueryRow(`SELECT count(*) FROM `+table+` WHERE project_id=?`, target).Scan(&count); err != nil || count == 0 {
			t.Fatalf("imported %s count=%d error=%v", table, count, err)
		}
	}
	if err := database.IntegrityCheck(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentExportUsesConsistentSnapshots(t *testing.T) {
	database := initializedTestDatabase(t)
	seedExportProject(t, database)
	ctx := context.Background()
	var wg sync.WaitGroup
	errorsFound := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if _, err := database.db.ExecContext(ctx, `INSERT INTO audit_events(project_id,actor_type,action,target_type,occurred_at) VALUES ('p','system','concurrent','project',?)`, timestamp(time.Now())); err != nil {
				errorsFound <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			value, err := database.ExportProject(ctx, "p")
			if err != nil {
				errorsFound <- err
				return
			}
			if err := validateArchive(value); err != nil {
				errorsFound <- err
				return
			}
		}
	}()
	wg.Wait()
	close(errorsFound)
	for err := range errorsFound {
		t.Fatal(err)
	}
}

// TestExportToleratesLegacyCorruptMemoryRowButImportRejectsIt proves the
// export path survives one legacy row whose JSON payload is valid JSON but not
// the required shape (e.g. memories.content_json as an array). The row is
// still exported and a warning naming only the row identity is logged, while
// the import path keeps rejecting such archives.
func TestExportToleratesLegacyCorruptMemoryRowButImportRejectsIt(t *testing.T) {
	ctx := context.Background()
	database := initializedTestDatabase(t)
	seedExportProject(t, database)
	now := timestamp(time.Now())
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('legacy','p','fact','[1]',?,1,'active',1,'legacy',?,?,'system')`, strings.Repeat("5", 64), now, now); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	exported, err := database.ExportProject(ctx, "p")
	if err != nil {
		t.Fatalf("ExportProject() with corrupt row error = %v", err)
	}
	index := -1
	var rows []json.RawMessage
	for _, table := range exported.Tables {
		if table.Name == "memories" {
			index = columnIndex(table.Columns, "id")
			rows = table.Rows
		}
	}
	found := false
	for _, raw := range rows {
		var row []any
		if json.Unmarshal(raw, &row) != nil {
			continue
		}
		if row[index] == "legacy" {
			found = true
		}
	}
	if !found {
		t.Fatal("corrupt row missing from export output")
	}
	output := logs.String()
	if !strings.Contains(output, "legacy corrupt json column") || !strings.Contains(output, "row_id=legacy") {
		t.Fatalf("export warn log missing corruption context: %s", output)
	}
	if strings.Contains(output, "[1]") {
		t.Fatal("export warn log leaked the corrupt row content")
	}
	encoded, err := EncodeProjectExport(exported)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeProjectExport(encoded); err == nil {
		t.Fatal("DecodeProjectExport accepted a corrupt archive")
	}
	if err := database.ImportProject(ctx, exported, "target-project-id-0002", "maintenance@example.test", true); err == nil {
		t.Fatal("ImportProject accepted a corrupt archive")
	}
}

func seedExportProject(t *testing.T, database *Database) {
	t.Helper()
	seedMaintenanceProject(t, database)
	now := timestamp(time.Now())
	statements := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO project_memberships(project_id,user_id,role,created_at) VALUES ('p','u','owner',?)`, []any{now}},
		{`INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('m','p','fact','{"repository":"ogm"}',?,1,'active',1,'m',?,?,'system')`, []any{strings.Repeat("4", 64), now, now}},
		{`INSERT INTO entities(project_id,id,type,canonical_key,normalized_key,display_name,status,valid_from,created_at) VALUES ('p','e1','entity','one','one','One','active',?,?)`, []any{now, now}},
		{`INSERT INTO entities(project_id,id,type,canonical_key,normalized_key,display_name,status,valid_from,created_at) VALUES ('p','e2','entity','two','two','Two','active',?,?)`, []any{now, now}},
		{`INSERT INTO graph_relations(project_id,id,source_entity_id,target_entity_id,predicate,status,confidence,valid_from,created_at) VALUES ('p','r','e1','e2','related_to','active',1,?,?)`, []any{now, now}},
		{`INSERT INTO memory_entity_links(project_id,memory_id,entity_id,role) VALUES ('p','m','e1','subject')`, nil},
		{`INSERT INTO ontology_types(project_id,kind,name,description,schema_json,status,built_in,created_at,created_by_type) VALUES ('p','entity','custom','Custom','{}','active',0,?,'system')`, []any{now}},
		{`INSERT INTO scoped_memory_traits(project_id,id,memory_id,kind,state,created_at,updated_at,statement_text) VALUES ('p','t','m','preference','verified',?,?,'Prefer SQLite')`, []any{now, now}},
		{`INSERT INTO audit_events(project_id,actor_type,actor_id,action,target_type,target_id,occurred_at) VALUES ('p','user','u','seed','memory','m',?)`, []any{now}},
	}
	for _, statement := range statements {
		if _, err := database.db.Exec(statement.query, statement.args...); err != nil {
			t.Fatalf("seed export: %v", err)
		}
	}
}

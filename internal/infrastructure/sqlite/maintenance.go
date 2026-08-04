package sqlite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

const ProjectExportVersion = 1

var restoreFilesystem = struct {
	rename        func(string, string) error
	remove        func(string) error
	syncDirectory func(string) error
}{os.Rename, os.Remove, syncDirectory}

var projectExportTables = []string{
	"ontology_types", "ontology_versions", "ontology_audit", "episodes", "memories", "memory_episode_references", "memory_feedback", "memory_history", "memory_relationships",
	"entities", "entity_aliases", "entity_versions", "entity_version_aliases", "graph_relations", "graph_evidence", "relation_evidence", "memory_entity_links",
	"extraction_runs", "entity_resolution_events", "entity_resolution_rewrites", "memory_entity_link_history", "scoped_memory_traits", "trait_history", "memory_mutations", "audit_events",
}

type ExportMember struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

type ExportAPIKey struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Scopes    string  `json:"scopes"`
	ExpiresAt *string `json:"expires_at"`
	RevokedAt *string `json:"revoked_at"`
	CreatedAt string  `json:"created_at"`
}

type ExportTable struct {
	Name    string            `json:"name"`
	Columns []string          `json:"columns"`
	Rows    []json.RawMessage `json:"rows"`
}

type ProjectExport struct {
	Format    string         `json:"format"`
	Version   int            `json:"version"`
	ProjectID string         `json:"project_id"`
	Name      string         `json:"name"`
	CreatedAt string         `json:"created_at"`
	Members   []ExportMember `json:"members"`
	APIKeys   []ExportAPIKey `json:"api_keys"`
	Tables    []ExportTable  `json:"tables"`
}

type RetentionResult struct {
	Cutoff   time.Time      `json:"cutoff"`
	DryRun   bool           `json:"dry_run"`
	Eligible map[string]int `json:"eligible"`
}

type LegalHold = domain.LegalHold

type exportQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Backup creates a consistent online snapshot. VACUUM INTO reads a stable
// transaction and produces a standalone database without WAL sidecars.
func (d *Database) Backup(ctx context.Context, destination string) error {
	destination, err := safeDestination(destination)
	if err != nil {
		return err
	}
	if err := rejectActiveDataPath(d.path, destination); err != nil {
		return err
	}
	if _, err := os.Lstat(destination); err == nil {
		return errors.New("backup destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("inspect backup destination")
	}
	temporary, err := reserveTemporaryPath(filepath.Dir(destination), ".ogm-backup-*.db")
	if err != nil {
		return errors.New("reserve backup temporary file")
	}
	defer os.Remove(temporary)
	quoted := strings.ReplaceAll(filepath.ToSlash(temporary), "'", "''")
	if _, err := d.db.ExecContext(ctx, "VACUUM INTO '"+quoted+"'"); err != nil {
		return errors.New("create SQLite online backup")
	}
	if err := os.Chmod(temporary, 0o600); err != nil {
		return errors.New("secure backup permissions")
	}
	if err := syncFile(temporary); err != nil {
		return errors.New("sync backup")
	}
	return installNoClobber(temporary, destination)
}

// Restore validates a standalone source before replacing destination. The
// caller must stop all service processes first; SQLite cannot make that
// operational decision for an external process.
func Restore(ctx context.Context, destination, source string, autoMigrate bool) error {
	destination, err := safeDestination(destination)
	if err != nil {
		return err
	}
	source, err = safeDestination(source)
	if err != nil {
		return err
	}
	sourceInfo, err := os.Lstat(source)
	if err != nil || !sourceInfo.Mode().IsRegular() {
		return errors.New("restore source does not exist")
	}
	if filepath.Clean(source) == filepath.Clean(destination) {
		return errors.New("restore source and destination must differ")
	}
	if err := rejectActiveDataPath(destination, source); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(destination), ".ogm-restore-*.db")
	if err != nil {
		return errors.New("create restore validation file")
	}
	temporaryPath := temporary.Name()
	if err := temporary.Close(); err != nil {
		return errors.New("close restore validation file")
	}
	if err := os.Remove(temporaryPath); err != nil {
		return errors.New("prepare restore validation file")
	}
	defer os.Remove(temporaryPath)
	if err := copyFile(source, temporaryPath); err != nil {
		return errors.New("copy restore source for validation")
	}
	if err := os.Chmod(temporaryPath, 0o600); err != nil {
		return errors.New("secure restore file")
	}
	probe, err := Open(ctx, temporaryPath)
	if err != nil {
		return errors.New("open restore source")
	}
	if err := probe.Initialize(ctx, autoMigrate); err != nil {
		probe.Close()
		return errors.New("restore source failed migration or integrity validation")
	}
	if err := probe.Ready(ctx); err != nil {
		probe.Close()
		return errors.New("restore source is not ready")
	}
	if err := probe.Close(); err != nil {
		return errors.New("close restore source")
	}
	destinationInfo, destinationErr := os.Lstat(destination)
	if destinationErr == nil && !destinationInfo.Mode().IsRegular() {
		return errors.New("restore destination must be a regular file")
	}
	if destinationErr != nil && !errors.Is(destinationErr, os.ErrNotExist) {
		return errors.New("inspect restore destination")
	}
	backup := destination + ".pre-restore"
	if _, statErr := os.Lstat(backup); statErr == nil {
		return errors.New("restore safety file already exists")
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return errors.New("inspect restore safety file")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, statErr := os.Lstat(backup + suffix); statErr == nil {
			return errors.New("restore safety sidecar already exists")
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return errors.New("inspect restore safety sidecar")
		}
	}
	if err := syncFile(temporaryPath); err != nil {
		return errors.New("sync restored database")
	}
	if err := syncDirectory(filepath.Dir(destination)); err != nil {
		return errors.New("sync restore directory")
	}
	if destinationErr == nil {
		if err := restoreFilesystem.rename(destination, backup); err != nil {
			return errors.New("preserve current database before restore")
		}
	}
	movedSidecars := []string{}
	for _, suffix := range []string{"-wal", "-shm"} {
		sidecar := destination + suffix
		if info, err := os.Lstat(sidecar); err == nil {
			if !info.Mode().IsRegular() {
				return errors.Join(errors.New("SQLite sidecar must be a regular file"), rollbackRestore(destination, backup, destinationErr == nil, movedSidecars))
			}
			if _, err := os.Lstat(destination + ".pre-restore" + suffix); err == nil {
				return errors.Join(errors.New("restore safety sidecar already exists"), rollbackRestore(destination, backup, destinationErr == nil, movedSidecars))
			} else if !errors.Is(err, os.ErrNotExist) {
				return errors.Join(errors.New("inspect restore safety sidecar"), rollbackRestore(destination, backup, destinationErr == nil, movedSidecars))
			}
			if err := restoreFilesystem.rename(sidecar, destination+".pre-restore"+suffix); err != nil {
				return errors.Join(errors.New("preserve SQLite sidecars before restore"), rollbackRestore(destination, backup, destinationErr == nil, movedSidecars))
			}
			movedSidecars = append(movedSidecars, suffix)
		} else if !errors.Is(err, os.ErrNotExist) {
			return errors.Join(errors.New("inspect SQLite sidecars before restore"), rollbackRestore(destination, backup, destinationErr == nil, movedSidecars))
		}
	}
	if err := restoreFilesystem.rename(temporaryPath, destination); err != nil {
		return errors.Join(errors.New("install restored database"), rollbackRestore(destination, backup, destinationErr == nil, movedSidecars))
	}
	if err := restoreFilesystem.syncDirectory(filepath.Dir(destination)); err != nil {
		_ = restoreFilesystem.remove(destination)
		return errors.Join(errors.New("sync restored database replacement"), rollbackRestore(destination, backup, destinationErr == nil, movedSidecars))
	}
	return nil
}

func rollbackRestore(destination, backup string, hadDestination bool, moved []string) error {
	var result error
	if err := restoreFilesystem.remove(destination); err != nil && !errors.Is(err, os.ErrNotExist) {
		result = errors.Join(result, fmt.Errorf("remove failed restored database: %w", err))
	}
	for _, suffix := range moved {
		if err := restoreFilesystem.rename(destination+".pre-restore"+suffix, destination+suffix); err != nil {
			result = errors.Join(result, fmt.Errorf("restore safety sidecar %s: %w", suffix, err))
		}
	}
	if hadDestination {
		if err := restoreFilesystem.rename(backup, destination); err != nil {
			result = errors.Join(result, fmt.Errorf("restore original database: %w", err))
		}
	}
	return result
}

func syncFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}
func syncDirectory(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

func rejectActiveDataPath(database, candidate string) error {
	for _, active := range []string{database, database + "-wal", database + "-shm", database + ".operation.lock"} {
		if filepath.Clean(candidate) == filepath.Clean(active) {
			return errors.New("path is an active database file")
		}
	}
	return nil
}

func copyFile(source, destination string) error {
	in, err := openRegularNoFollow(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func reserveTemporaryPath(parent, pattern string) (string, error) {
	file, err := os.CreateTemp(parent, pattern)
	if err != nil {
		return "", err
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return path, nil
}

func AtomicWriteFile(databasePath, destination string, data []byte) error {
	destination, err := safeDestination(destination)
	if err != nil {
		return err
	}
	if err := rejectActiveDataPath(databasePath, destination); err != nil {
		return err
	}
	if _, err := os.Lstat(destination); err == nil {
		return errors.New("output destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("inspect output destination")
	}
	file, err := os.CreateTemp(filepath.Dir(destination), ".ogm-output-*")
	if err != nil {
		return errors.New("create output temporary file")
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	failed := true
	defer func() {
		if failed {
			file.Close()
		}
	}()
	if err := file.Chmod(0o600); err != nil {
		return errors.New("secure output file")
	}
	if _, err := file.Write(data); err != nil {
		return errors.New("write output file")
	}
	if err := file.Sync(); err != nil {
		return errors.New("sync output file")
	}
	if err := file.Close(); err != nil {
		return errors.New("close output file")
	}
	failed = false
	return installNoClobber(temporary, destination)
}

func installNoClobber(temporary, destination string) error {
	if err := os.Link(temporary, destination); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("output destination already exists")
		}
		return errors.New("install output file")
	}
	if err := syncDirectory(filepath.Dir(destination)); err != nil {
		_ = os.Remove(destination)
		return errors.New("sync output directory")
	}
	return os.Remove(temporary)
}

func safeDestination(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("destination path is required")
	}
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", errors.New("destination path is invalid")
	}
	parent := filepath.Dir(absolute)
	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() {
		return "", errors.New("destination parent directory must exist")
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("destination parent directory must not be a symlink")
	}
	canonicalParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", errors.New("destination parent directory is invalid")
	}
	return filepath.Join(canonicalParent, filepath.Base(absolute)), nil
}

func (d *Database) Checkpoint(ctx context.Context) error {
	var busy, logPages, checkpointed int
	if err := d.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logPages, &checkpointed); err != nil || busy != 0 {
		return errors.New("checkpoint SQLite WAL")
	}
	return nil
}

func (d *Database) Vacuum(ctx context.Context) error {
	if _, err := d.db.ExecContext(ctx, "VACUUM"); err != nil {
		return errors.New("vacuum SQLite database")
	}
	return nil
}

func (d *Database) RebuildAllSearch(ctx context.Context) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		for _, statement := range []string{
			"DELETE FROM memory_fts", "DELETE FROM episode_fts", "DELETE FROM exact_search_terms",
			"INSERT INTO memory_fts(project_id,memory_id,body) SELECT project_id,id,type||' '||content_json FROM memories WHERE status='active'",
			"INSERT INTO episode_fts(project_id,episode_id,body) SELECT project_id,id,kind||' '||observation_json||' '||metadata_json FROM episodes",
		} {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return errors.New("rebuild search indexes")
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT id FROM projects ORDER BY id`)
		if err != nil {
			return errors.New("list projects for exact index rebuild")
		}
		var projects []string
		for rows.Next() {
			var projectID string
			if err := rows.Scan(&projectID); err != nil {
				rows.Close()
				return err
			}
			projects = append(projects, projectID)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, projectID := range projects {
			if err := rebuildExactTerms(ctx, tx, projectID); err != nil {
				return errors.New("rebuild exact search index")
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE exact_search_index_state SET normalization_version=1 WHERE singleton=1`); err != nil {
			return err
		}
		return nil
	})
}

// ApplyRetention only purges content already placed in a terminal state,
// including memories marked stale. Audit rows are deliberately retained as the
// policy and legal record.
func (d *Database) ApplyRetention(ctx context.Context, cutoff time.Time, dryRun bool) (RetentionResult, error) {
	result := RetentionResult{Cutoff: cutoff.UTC(), DryRun: dryRun, Eligible: map[string]int{}}
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		queries := []struct{ name, count, remove string }{
			{"memories", `SELECT count(*) FROM memories m WHERE status IN ('archived','invalidated','superseded','stale') AND updated_at < ?
AND NOT EXISTS (SELECT 1 FROM legal_holds h WHERE h.project_id=m.project_id AND h.released_at IS NULL AND (h.resource_type='project' OR h.resource_type='memory' AND h.resource_id=m.id))
AND NOT EXISTS (SELECT 1 FROM legal_holds h JOIN memory_entity_links l ON l.project_id=h.project_id AND l.entity_id=h.resource_id WHERE h.project_id=m.project_id AND h.released_at IS NULL AND h.resource_type='entity' AND l.memory_id=m.id)
AND NOT EXISTS (SELECT 1 FROM memories child WHERE child.project_id=m.project_id AND child.supersedes_id=m.id AND NOT (child.status IN ('archived','invalidated','superseded','stale') AND child.updated_at < ?))`, ""},
			{"entities", `SELECT count(*) FROM entities e WHERE status IN ('stale','invalidated') AND COALESCE(valid_until,created_at) < ?
			AND NOT EXISTS (SELECT 1 FROM memory_entity_links l JOIN memories m ON m.project_id=l.project_id AND m.id=l.memory_id WHERE l.project_id=e.project_id AND l.entity_id=e.id AND m.status='active')
			AND NOT EXISTS (SELECT 1 FROM legal_holds h WHERE h.project_id=e.project_id AND h.released_at IS NULL AND (h.resource_type='project' OR h.resource_type='entity' AND (h.resource_id=e.id OR h.resource_id IN (SELECT CASE WHEN source_entity_id=e.id THEN target_entity_id ELSE source_entity_id END FROM graph_relations WHERE project_id=e.project_id AND (source_entity_id=e.id OR target_entity_id=e.id))) OR h.resource_type='memory' AND h.resource_id IN (SELECT memory_id FROM memory_entity_links WHERE project_id=e.project_id AND entity_id=e.id)))`, ""},
		}
		for _, query := range queries {
			var count int
			args := []any{timestamp(cutoff)}
			if query.name == "memories" {
				args = append(args, timestamp(cutoff))
			}
			if err := tx.QueryRowContext(ctx, query.count, args...).Scan(&count); err != nil {
				return err
			}
			result.Eligible[query.name] = count
			if !dryRun {
				if query.name == "memories" {
					if err := purgeMemories(ctx, tx, cutoff); err != nil {
						return err
					}
				} else {
					if err := purgeEntities(ctx, tx, cutoff); err != nil {
						return err
					}
				}
			}
		}
		if dryRun {
			return errDryRun
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO audit_events(actor_type,action,target_type,occurred_at) VALUES ('system','retention.apply','retention',?)`, timestamp(time.Now()))
		return err
	})
	if dryRun && errors.Is(err, errDryRun) {
		err = nil
	}
	return result, err
}

func purgeMemories(ctx context.Context, tx *sql.Tx, cutoff time.Time) error {
	cut := timestamp(cutoff)
	selection := `SELECT m.project_id,m.id FROM memories m WHERE m.status IN ('archived','invalidated','superseded','stale') AND m.updated_at < ?
AND NOT EXISTS (SELECT 1 FROM legal_holds h WHERE h.project_id=m.project_id AND h.released_at IS NULL AND (h.resource_type='project' OR h.resource_type='memory' AND h.resource_id=m.id))
AND NOT EXISTS (SELECT 1 FROM legal_holds h JOIN memory_entity_links l ON l.project_id=h.project_id AND l.entity_id=h.resource_id WHERE h.project_id=m.project_id AND h.released_at IS NULL AND h.resource_type='entity' AND l.memory_id=m.id)
AND NOT EXISTS (SELECT 1 FROM memories child WHERE child.project_id=m.project_id AND child.supersedes_id=m.id AND NOT (child.status IN ('archived','invalidated','superseded','stale') AND child.updated_at < ?))`
	for _, statement := range []string{
		`DELETE FROM entity_resolution_rewrites WHERE (project_id,event_id) IN (SELECT project_id,id FROM entity_resolution_events WHERE provenance_type='memory' AND (project_id,provenance_id) IN (` + selection + `))`,
		`DELETE FROM entity_resolution_events WHERE provenance_type='memory' AND (project_id,provenance_id) IN (` + selection + `)`,
		`DELETE FROM memory_entity_link_history WHERE (project_id,memory_id) IN (` + selection + `)`,
		`DELETE FROM memory_history WHERE (project_id,memory_id) IN (` + selection + `)`,
		`DELETE FROM memory_mutations WHERE (project_id,memory_id) IN (` + selection + `) OR (project_id,successor_id) IN (` + selection + `)`,
		`DELETE FROM memories WHERE (project_id,id) IN (` + selection + `)`,
	} {
		args := make([]any, 0, 2*strings.Count(statement, selection))
		for i := 0; i < strings.Count(statement, selection); i++ {
			args = append(args, cut, cut)
		}
		if _, err := tx.ExecContext(ctx, statement, args...); err != nil {
			return fmt.Errorf("purge memory dependencies: %w", err)
		}
	}
	return nil
}

func purgeEntities(ctx context.Context, tx *sql.Tx, cutoff time.Time) error {
	selection := `SELECT e.project_id,e.id FROM entities e WHERE e.status IN ('stale','invalidated') AND COALESCE(e.valid_until,e.created_at) < ? AND NOT EXISTS (SELECT 1 FROM memory_entity_links l JOIN memories m ON m.project_id=l.project_id AND m.id=l.memory_id WHERE l.project_id=e.project_id AND l.entity_id=e.id AND m.status='active') AND NOT EXISTS (SELECT 1 FROM legal_holds h WHERE h.project_id=e.project_id AND h.released_at IS NULL AND (h.resource_type='project' OR h.resource_type='entity' AND (h.resource_id=e.id OR h.resource_id IN (SELECT CASE WHEN source_entity_id=e.id THEN target_entity_id ELSE source_entity_id END FROM graph_relations WHERE project_id=e.project_id AND (source_entity_id=e.id OR target_entity_id=e.id))) OR h.resource_type='memory' AND h.resource_id IN (SELECT memory_id FROM memory_entity_links WHERE project_id=e.project_id AND entity_id=e.id)))`
	for _, statement := range []string{
		`DELETE FROM entity_resolution_rewrites WHERE (project_id,event_id) IN (SELECT project_id,id FROM entity_resolution_events WHERE (project_id,source_entity_id) IN (` + selection + `) OR (project_id,target_entity_id) IN (` + selection + `))`,
		`DELETE FROM entity_resolution_events WHERE (project_id,source_entity_id) IN (` + selection + `) OR (project_id,target_entity_id) IN (` + selection + `)`,
		`DELETE FROM entities WHERE (project_id,id) IN (` + selection + `)`,
	} {
		count := strings.Count(statement, "?")
		args := make([]any, count)
		for i := range args {
			args[i] = timestamp(cutoff)
		}
		if _, err := tx.ExecContext(ctx, statement, args...); err != nil {
			return fmt.Errorf("purge entity dependencies: %w", err)
		}
	}
	return nil
}

func (d *Database) CreateLegalHold(ctx context.Context, projectID, resourceType, resourceID, reason, actorID string) (LegalHold, error) {
	if resourceType != "project" && resourceType != "memory" && resourceType != "entity" || strings.TrimSpace(reason) == "" {
		return LegalHold{}, errors.New("invalid legal hold")
	}
	hold := LegalHold{ID: randomArchiveID(), ProjectID: projectID, ResourceType: resourceType, ResourceID: resourceID, Reason: strings.TrimSpace(reason), CreatedBy: actorID, CreatedAt: timestamp(time.Now())}
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		var exists int
		switch resourceType {
		case "project":
			if resourceID != projectID {
				return domain.NewError(domain.ErrorInvalidArgument, errors.New("project hold resource must equal project ID"))
			}
			err := tx.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE id=?`, projectID).Scan(&exists)
			if err != nil {
				return err
			}
		case "memory":
			err := tx.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE project_id=? AND id=?`, projectID, resourceID).Scan(&exists)
			if err != nil {
				return err
			}
		case "entity":
			err := tx.QueryRowContext(ctx, `SELECT count(*) FROM entities WHERE project_id=? AND id=?`, projectID, resourceID).Scan(&exists)
			if err != nil {
				return err
			}
		}
		if exists != 1 {
			return domain.NewError(domain.ErrorNotFound, errors.New("legal hold resource not found in project"))
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO legal_holds(id,project_id,resource_type,resource_id,reason,created_by,created_at) VALUES (?,?,?,?,?,?,?)`, hold.ID, projectID, resourceType, resourceID, hold.Reason, actorID, hold.CreatedAt); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO audit_events(project_id,actor_type,actor_id,action,target_type,target_id,occurred_at) VALUES (?,'user',?,'legal_hold.create','legal_hold',?,?)`, projectID, actorID, hold.ID, hold.CreatedAt)
		return err
	})
	return hold, err
}

func rejectHeldMutation(ctx context.Context, tx *sql.Tx, projectID string, memories, entities []string) error {
	var held int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM legal_holds WHERE project_id=? AND released_at IS NULL AND resource_type='project'`, projectID).Scan(&held); err != nil {
		return err
	}
	if held != 0 {
		return domain.NewError(domain.ErrorFailedPrecondition, errors.New("project is under legal hold"))
	}
	for _, memoryID := range memories {
		if memoryID == "" {
			continue
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM legal_holds h WHERE h.project_id=? AND h.released_at IS NULL AND (
			(h.resource_type='memory' AND (h.resource_id=? OR h.resource_id IN (SELECT id FROM memories WHERE project_id=? AND root_id=(SELECT root_id FROM memories WHERE project_id=? AND id=?)))) OR
			(h.resource_type='entity' AND h.resource_id IN (SELECT entity_id FROM memory_entity_links WHERE project_id=? AND memory_id IN (SELECT id FROM memories WHERE project_id=? AND root_id=(SELECT root_id FROM memories WHERE project_id=? AND id=?))))
		)`, projectID, memoryID, projectID, projectID, memoryID, projectID, projectID, projectID, memoryID).Scan(&held); err != nil {
			return err
		}
		if held != 0 {
			return domain.NewError(domain.ErrorFailedPrecondition, errors.New("memory lineage or linked graph context is under legal hold"))
		}
	}
	for _, entityID := range entities {
		if entityID == "" {
			continue
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM legal_holds h WHERE h.project_id=? AND h.released_at IS NULL AND (
			(h.resource_type='entity' AND h.resource_id=?) OR
			(h.resource_type='memory' AND h.resource_id IN (SELECT memory_id FROM memory_entity_links WHERE project_id=? AND entity_id=?))
		)`, projectID, entityID, projectID, entityID).Scan(&held); err != nil {
			return err
		}
		if held != 0 {
			return domain.NewError(domain.ErrorFailedPrecondition, errors.New("entity or linked memory evidence is under legal hold"))
		}
	}
	return nil
}

func (d *Database) CheckLegalHold(ctx context.Context, projectID string, memories, entities []string) error {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return rejectHeldMutation(ctx, tx, projectID, memories, entities)
}

func (d *Database) CheckTraitLegalHold(ctx context.Context, projectID, traitID string) error {
	var memoryID string
	if err := d.db.QueryRowContext(ctx, `SELECT memory_id FROM scoped_memory_traits WHERE project_id=? AND id=?`, projectID, traitID).Scan(&memoryID); err != nil {
		return notFound(err, "trait")
	}
	return d.CheckLegalHold(ctx, projectID, []string{memoryID}, nil)
}

func (d *Database) ReleaseLegalHold(ctx context.Context, projectID, holdID, actorID string) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		now := timestamp(time.Now())
		result, err := tx.ExecContext(ctx, `UPDATE legal_holds SET released_by=?,released_at=? WHERE id=? AND project_id=? AND released_at IS NULL`, actorID, now, holdID, projectID)
		if err != nil {
			return err
		}
		changed, _ := result.RowsAffected()
		if changed != 1 {
			return domain.NewError(domain.ErrorNotFound, errors.New("active legal hold not found"))
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_events(project_id,actor_type,actor_id,action,target_type,target_id,occurred_at) VALUES (?,'user',?,'legal_hold.release','legal_hold',?,?)`, projectID, actorID, holdID, now)
		return err
	})
}

func (d *Database) ListLegalHolds(ctx context.Context, projectID string) ([]LegalHold, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT id,project_id,resource_type,resource_id,reason,created_by,created_at,released_by,released_at FROM legal_holds WHERE project_id=? ORDER BY created_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []LegalHold
	for rows.Next() {
		var h LegalHold
		var rb, ra sql.NullString
		if err := rows.Scan(&h.ID, &h.ProjectID, &h.ResourceType, &h.ResourceID, &h.Reason, &h.CreatedBy, &h.CreatedAt, &rb, &ra); err != nil {
			return nil, err
		}
		if rb.Valid {
			h.ReleasedBy = &rb.String
		}
		if ra.Valid {
			h.ReleasedAt = &ra.String
		}
		result = append(result, h)
	}
	return result, rows.Err()
}

func (d *Database) LegalHoldActor(ctx context.Context, projectID, email string) (string, error) {
	var userID string
	err := d.db.QueryRowContext(ctx, `SELECT u.id FROM users u JOIN project_memberships m ON m.user_id=u.id WHERE u.email=? COLLATE NOCASE AND u.is_admin=1 AND u.disabled_at IS NULL AND m.project_id=? AND m.role='owner'`, strings.TrimSpace(email), projectID).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.NewError(domain.ErrorPermissionDenied, errors.New("legal hold requires a global administrator who owns the project"))
	}
	return userID, err
}

var errDryRun = errors.New("dry run rollback")

func (d *Database) ExportProject(ctx context.Context, projectID string) (ProjectExport, error) {
	var out ProjectExport
	out.Format, out.Version, out.ProjectID = "ogm-project", ProjectExportVersion, projectID
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, errors.New("begin project export transaction")
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `SELECT name, created_at FROM projects WHERE id=?`, projectID).Scan(&out.Name, &out.CreatedAt); err != nil {
		return out, errors.New("project not found")
	}
	rows, err := tx.QueryContext(ctx, `SELECT u.email,m.role FROM project_memberships m JOIN users u ON u.id=m.user_id WHERE m.project_id=? ORDER BY u.email`, projectID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var item ExportMember
		if err := rows.Scan(&item.Email, &item.Role); err != nil {
			rows.Close()
			return out, err
		}
		out.Members = append(out.Members, item)
	}
	rows.Close()
	rows, err = tx.QueryContext(ctx, `SELECT id,name,scopes,expires_at,revoked_at,created_at FROM project_api_keys WHERE project_id=? ORDER BY id`, projectID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var item ExportAPIKey
		var expires, revoked sql.NullString
		if err := rows.Scan(&item.ID, &item.Name, &item.Scopes, &expires, &revoked, &item.CreatedAt); err != nil {
			rows.Close()
			return out, err
		}
		if expires.Valid {
			item.ExpiresAt = &expires.String
		}
		if revoked.Valid {
			item.RevokedAt = &revoked.String
		}
		out.APIKeys = append(out.APIKeys, item)
	}
	rows.Close()
	for _, table := range projectExportTables {
		exported, err := exportTable(ctx, tx, table, projectID)
		if err != nil {
			return out, err
		}
		if exported.Name != "" {
			out.Tables = append(out.Tables, exported)
		}
	}
	if err := validateArchiveLenient(out); err != nil {
		return out, err
	}
	if err := tx.Commit(); err != nil {
		return out, errors.New("commit project export transaction")
	}
	return out, nil
}

func exportTable(ctx context.Context, db exportQueryer, table, projectID string) (ExportTable, error) {
	var exists int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name=?`, table).Scan(&exists); err != nil || exists == 0 {
		return ExportTable{}, err
	}
	columns, err := tableColumns(ctx, db, table)
	if err != nil {
		return ExportTable{}, err
	}
	query := "SELECT " + quoteColumns(columns) + " FROM " + quoteIdentifier(table) + " WHERE project_id=? ORDER BY " + quoteColumns(columns)
	rows, err := db.QueryContext(ctx, query, projectID)
	if err != nil {
		return ExportTable{}, err
	}
	defer rows.Close()
	out := ExportTable{Name: table, Columns: columns, Rows: []json.RawMessage{}}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return out, err
		}
		for i, value := range values {
			if bytes, ok := value.([]byte); ok {
				values[i] = string(bytes)
			}
		}
		encoded, err := json.Marshal(values)
		if err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, encoded)
	}
	return out, rows.Err()
}

func tableColumns(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+quoteIdentifier(table)+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var cid, notnull, pk int
		var name, kind string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &kind, &notnull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		columns = append(columns, name)
	}
	return columns, rows.Err()
}

func quoteIdentifier(value string) string { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }
func quoteColumns(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = quoteIdentifier(v)
	}
	return strings.Join(quoted, ",")
}

func EncodeProjectExport(value ProjectExport) ([]byte, error) {
	return json.MarshalIndent(value, "", "  ")
}

func DecodeProjectExport(data []byte) (ProjectExport, error) {
	var value ProjectExport
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, errors.New("invalid project export")
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return value, errors.New("project export must contain exactly one JSON value")
	}
	if value.Format != "ogm-project" || value.Version != ProjectExportVersion || value.ProjectID == "" {
		return value, errors.New("unsupported project export")
	}
	if err := validateArchive(value); err != nil {
		return value, err
	}
	return value, nil
}

// ImportProject imports into a fresh project ID. Memberships are restored only
// for matching local users; API key metadata remains informational because no
// secret or hash is exported.
func (d *Database) ImportProject(ctx context.Context, value ProjectExport, projectID, ownerEmail string, dryRun bool) error {
	if err := validateArchive(value); err != nil {
		return err
	}
	encoded, err := EncodeProjectExport(value)
	if err != nil {
		return errors.New("encode import checksum")
	}
	sum := sha256.Sum256(encoded)
	checksum := hex.EncodeToString(sum[:])
	explicitProjectID := projectID != ""
	if !explicitProjectID {
		var prior string
		if err := d.db.QueryRowContext(ctx, `SELECT target_project_id FROM project_imports WHERE archive_checksum=?`, checksum).Scan(&prior); err == nil {
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		projectID = randomArchiveID()
	}
	if !validArchiveID(projectID) {
		return errors.New("invalid target project ID")
	}
	err = d.WithinTx(ctx, func(tx *sql.Tx) error {
		var prior string
		if err := tx.QueryRowContext(ctx, `SELECT target_project_id FROM project_imports WHERE archive_checksum=?`, checksum).Scan(&prior); err == nil {
			if projectID == prior || !explicitProjectID {
				return nil
			}
			return errors.New("archive was already imported into another project")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var ownerID string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE email=? COLLATE NOCASE AND disabled_at IS NULL`, ownerEmail).Scan(&ownerID); err != nil {
			return errors.New("import owner must be an active local user")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO projects(id,name,created_by,created_at) VALUES (?,?,?,?)`, projectID, value.Name, ownerID, value.CreatedAt); err != nil {
			return errors.New("import project already exists")
		}
		for _, member := range value.Members {
			var userID string
			if tx.QueryRowContext(ctx, `SELECT id FROM users WHERE email=? COLLATE NOCASE`, member.Email).Scan(&userID) == nil {
				role := member.Role
				if strings.EqualFold(member.Email, ownerEmail) {
					role = "owner"
				} else if role == "owner" {
					role = "admin"
				}
				if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO project_memberships(project_id,user_id,role,created_at) VALUES (?,?,?,?)`, projectID, userID, role, value.CreatedAt); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO project_memberships(project_id,user_id,role,created_at) VALUES (?,?, 'owner',?)`, projectID, ownerID, value.CreatedAt); err != nil {
			return err
		}
		allowed := make(map[string]bool)
		for _, name := range projectExportTables {
			allowed[name] = true
		}
		for _, table := range value.Tables {
			if !allowed[table.Name] {
				return fmt.Errorf("unknown export table %s", table.Name)
			}
			columns, err := tableColumns(ctx, tx, table.Name)
			if err != nil {
				return err
			}
			if strings.Join(columns, "\x00") != strings.Join(table.Columns, "\x00") {
				return fmt.Errorf("table %s schema mismatch", table.Name)
			}
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",")
			statement := "INSERT INTO " + quoteIdentifier(table.Name) + "(" + quoteColumns(columns) + ") VALUES (" + placeholders + ")"
			for _, raw := range table.Rows {
				var values []any
				if err := json.Unmarshal(raw, &values); err != nil || len(values) != len(columns) {
					return errors.New("invalid export row")
				}
				for i, column := range columns {
					if column == "project_id" {
						values[i] = projectID
					}
					if isIntegerIdentity(table.Name, column) {
						values[i] = nil
					}
					if shouldRemapID(table.Name, column) && column != "source_id" && column != "provenance_id" {
						values[i] = remapArchiveValue(projectID, table.Name, column, values[i])
					}
					if column == "actor_id" || column == "created_by_id" {
						values[i] = remapKind(projectID, "actor", values[i])
					}
					if column == "idempotency_key" {
						values[i] = resetIdempotencyKey(checksum, values[i])
					}
				}
				remapPolymorphicReferences(projectID, columns, values)
				if _, err := tx.ExecContext(ctx, statement, values...); err != nil {
					return fmt.Errorf("import %s: %w", table.Name, err)
				}
			}
		}
		if err := rebuildExactTerms(ctx, tx, projectID); err != nil {
			return errors.New("rebuild imported exact search index")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit_events(project_id,actor_type,actor_id,action,target_type,target_id,occurred_at) VALUES (?,'system',NULL,'project.import','project',?,?)`, projectID, projectID, timestamp(time.Now())); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_imports(archive_checksum,source_project_id,target_project_id,imported_at) VALUES (?,?,?,?)`, checksum, value.ProjectID, projectID, timestamp(time.Now())); err != nil {
			return err
		}
		if dryRun {
			return errDryRun
		}
		return nil
	})
	if dryRun && errors.Is(err, errDryRun) {
		return nil
	}
	return err
}

func randomArchiveID() string {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		panic("cryptographic randomness unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(value)
}

func validArchiveID(value string) bool {
	return len(value) == 22 && !strings.ContainsAny(value, " /\\\t\r\n")
}

var archiveReferences = map[string]map[string]string{
	"ontology_types":            {"created_by_id": "actor"},
	"ontology_versions":         {"actor_id": "actor"},
	"ontology_audit":            {"actor_id": "actor"},
	"memories":                  {"id": "memory", "root_id": "memory", "supersedes_id": "memory"},
	"episodes":                  {"id": "episode", "created_by_id": "actor"},
	"memory_episode_references": {"memory_id": "memory", "episode_id": "episode"},
	"memory_feedback":           {"id": "feedback", "memory_id": "memory"},
	"memory_history":            {"memory_id": "memory"},
	"memory_relationships":      {"predecessor_id": "memory", "successor_id": "memory"},
	"entities":                  {"id": "entity"}, "entity_aliases": {"entity_id": "entity"}, "entity_versions": {"entity_id": "entity"}, "entity_version_aliases": {"entity_id": "entity"},
	"graph_relations": {"id": "relation", "source_entity_id": "entity", "target_entity_id": "entity"},
	"graph_evidence":  {"id": "evidence", "source_id": "evidence_source"}, "relation_evidence": {"relation_id": "relation", "evidence_id": "evidence"},
	"memory_entity_links":        {"memory_id": "memory", "entity_id": "entity", "evidence_id": "evidence"},
	"extraction_runs":            {"id": "extraction", "memory_id": "memory"},
	"entity_resolution_events":   {"id": "resolution", "source_entity_id": "entity", "target_entity_id": "entity", "provenance_id": "provenance"},
	"entity_resolution_rewrites": {"event_id": "resolution", "predecessor_id": "rewrite", "successor_id": "rewrite"},
	"memory_entity_link_history": {"event_id": "resolution", "memory_id": "memory", "entity_id": "entity", "evidence_id": "evidence"},
	"scoped_memory_traits":       {"id": "trait", "memory_id": "memory", "superseded_by_id": "trait"}, "trait_history": {"trait_id": "trait", "superseded_by_id": "trait", "actor_id": "actor"},
	"memory_mutations": {"memory_id": "memory", "successor_id": "memory"},
	"audit_events":     {"actor_id": "actor"},
}

func shouldRemapID(table, column string) bool { return archiveReferences[table][column] != "" }
func remapArchiveValue(projectID, table, column string, value any) any {
	text, ok := value.(string)
	if !ok || text == "" {
		return value
	}
	kind := archiveReferences[table][column]
	if kind == "evidence_source" || kind == "provenance" {
		return deterministicArchiveID(projectID, "source", text)
	}
	return deterministicArchiveID(projectID, kind, text)
}
func resetIdempotencyKey(checksum string, value any) any {
	text, ok := value.(string)
	if !ok || text == "" {
		return value
	}
	return deterministicArchiveID(checksum, "idempotency", text)
}
func remapPolymorphicReferences(projectID string, columns []string, values []any) {
	index := map[string]int{}
	for i, column := range columns {
		index[column] = i
	}
	if source, ok := index["source_id"]; ok {
		kind, _ := values[index["source_type"]].(string)
		if kind == "memory" || kind == "episode" {
			values[source] = remapKind(projectID, kind, values[source])
		}
	}
	if provenance, ok := index["provenance_id"]; ok {
		kind, _ := values[index["provenance_type"]].(string)
		if kind == "memory" || kind == "episode" || kind == "feedback" {
			values[provenance] = remapKind(projectID, kind, values[provenance])
		}
	}
	if target, ok := index["target_id"]; ok {
		if kindIndex, exists := index["target_type"]; exists {
			kind, _ := values[kindIndex].(string)
			if kind == "project" {
				values[target] = projectID
			} else if kind == "memory" || kind == "episode" || kind == "entity" || kind == "relation" || kind == "feedback" || kind == "trait" || kind == "api_key" || kind == "evidence" || kind == "legal_hold" {
				values[target] = remapKind(projectID, kind, values[target])
			}
		}
	}
	if predecessor, ok := index["predecessor_id"]; ok {
		if kindIndex, exists := index["object_type"]; exists {
			kind, _ := values[kindIndex].(string)
			kind = strings.TrimSuffix(kind, "_version")
			kind = strings.TrimSuffix(kind, "_link")
			if kind == "alias" {
				kind = "entity"
			}
			values[predecessor] = remapCompositeKind(projectID, kind, values[predecessor])
			if successor, exists := index["successor_id"]; exists {
				values[successor] = remapCompositeKind(projectID, kind, values[successor])
			}
		}
	}
}
func remapCompositeKind(projectID, kind string, value any) any {
	text, ok := value.(string)
	if !ok || text == "" {
		return value
	}
	parts := strings.Split(text, ":")
	for i := range parts {
		if i == 0 || len(parts[i]) == 22 {
			parts[i], _ = remapKind(projectID, kind, parts[i]).(string)
		}
	}
	return strings.Join(parts, ":")
}
func remapKind(projectID, kind string, value any) any {
	text, ok := value.(string)
	if !ok || text == "" {
		return value
	}
	return deterministicArchiveID(projectID, kind, text)
}
func deterministicArchiveID(projectID, kind, old string) string {
	sum := sha256.Sum256([]byte(projectID + "\x00" + kind + "\x00" + old))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}
func isIntegerIdentity(table, column string) bool {
	return column == "id" && (table == "audit_events" || table == "ontology_audit" || table == "memory_history")
}

// validateArchive enforces the strict archive rules of the import path
// (DecodeProjectExport and ImportProject): every JSON payload column must be
// well formed and match its required shape.
func validateArchive(value ProjectExport) error {
	return validateArchiveMode(value, false)
}

// validateArchiveLenient is the export-path variant. Structural rules are
// identical, but a legacy row whose JSON payload column is corrupt is logged
// as a warning (identity only, never content) and exported as-is, so one bad
// row cannot block backing up an otherwise healthy project.
func validateArchiveLenient(value ProjectExport) error {
	return validateArchiveMode(value, true)
}

func validateArchiveMode(value ProjectExport, lenient bool) error {
	seen := map[string]bool{}
	allowed := make(map[string]bool, len(projectExportTables))
	for _, table := range projectExportTables {
		allowed[table] = true
	}
	for _, table := range value.Tables {
		if !allowed[table.Name] {
			return fmt.Errorf("unknown export table %s", table.Name)
		}
		if seen[table.Name] {
			return errors.New("duplicate export table")
		}
		seen[table.Name] = true
		columnSeen := map[string]bool{}
		projectIndex := -1
		for i, column := range table.Columns {
			if columnSeen[column] {
				return fmt.Errorf("duplicate column in export table %s", table.Name)
			}
			columnSeen[column] = true
			if column == "project_id" {
				projectIndex = i
			}
		}
		if projectIndex < 0 {
			return fmt.Errorf("export table %s is not project isolated", table.Name)
		}
		for _, raw := range table.Rows {
			var row []any
			if json.Unmarshal(raw, &row) != nil || len(row) != len(table.Columns) {
				return errors.New("invalid export row")
			}
			if project, ok := row[projectIndex].(string); !ok || project != value.ProjectID {
				return errors.New("export contains cross-project row")
			}
			for i, column := range table.Columns {
				if strings.Contains(column, "secret") || strings.Contains(column, "password") || strings.Contains(column, "token_hash") {
					return errors.New("export contains credential material")
				}
				if strings.HasSuffix(column, "_json") && containsSecretJSON(row[i]) {
					return errors.New("export contains unsanitized secret")
				}
				if err := validateArchiveJSONColumn(table.Name, column, row[i]); err != nil {
					if !lenient {
						return err
					}
					slog.Default().Warn("project export contains legacy corrupt json column", "table", table.Name, "column", column, "row_id", archiveRowID(table, row))
				}
			}
		}
	}
	for _, table := range projectExportTables {
		if !seen[table] {
			return fmt.Errorf("missing export table %s", table)
		}
	}
	return validateArchiveReferences(value)
}

// validateArchiveJSONColumn rejects corrupt JSON payloads that import would
// otherwise store silently. Memories and episodes require top-level objects so
// recall summaries and exact-search extraction can read them; trait payload
// columns must match the schema CHECK that requires JSON arrays.
func validateArchiveJSONColumn(table, column string, value any) error {
	switch {
	case table == "memories" && column == "content_json",
		table == "episodes" && column == "observation_json":
		return requireArchiveJSON(table, column, value, "object")
	case table == "scoped_memory_traits" && (column == "steps_json" || column == "prerequisites_json" || column == "evidence_json"):
		return requireArchiveJSON(table, column, value, "array")
	}
	return nil
}

func requireArchiveJSON(table, column string, value any, kind string) error {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	var decoded any
	if json.Unmarshal([]byte(text), &decoded) != nil {
		return fmt.Errorf("archive %s.%s contains invalid JSON", table, column)
	}
	if kind == "object" {
		if _, ok := decoded.(map[string]any); !ok {
			return fmt.Errorf("archive %s.%s must be a JSON object", table, column)
		}
		return nil
	}
	if _, ok := decoded.([]any); !ok {
		return fmt.Errorf("archive %s.%s must be a JSON array", table, column)
	}
	return nil
}

func validateArchiveReferences(value ProjectExport) error {
	ids := map[string]map[string]bool{}
	for _, table := range value.Tables {
		for column, kind := range archiveReferences[table.Name] {
			if column != "id" || kind == "actor" {
				continue
			}
			index := columnIndex(table.Columns, column)
			if index < 0 {
				return fmt.Errorf("archive table %s is missing column %s", table.Name, column)
			}
			for _, raw := range table.Rows {
				var row []any
				_ = json.Unmarshal(raw, &row)
				if text, ok := row[index].(string); ok && text != "" {
					if ids[kind] == nil {
						ids[kind] = map[string]bool{}
					}
					ids[kind][text] = true
				}
			}
		}
	}
	for _, table := range value.Tables {
		for _, raw := range table.Rows {
			var row []any
			_ = json.Unmarshal(raw, &row)
			for column, kind := range archiveReferences[table.Name] {
				if column == "id" || kind == "actor" || kind == "evidence_source" || kind == "provenance" || kind == "rewrite" {
					continue
				}
				reference, _ := row[columnIndex(table.Columns, column)].(string)
				if reference != "" && !ids[kind][reference] {
					return fmt.Errorf("archive %s.%s references missing %s", table.Name, column, kind)
				}
			}
			if err := validatePolymorphicArchiveRow(table, row, ids, value.ProjectID); err != nil {
				return err
			}
		}
	}
	return nil
}

func columnIndex(columns []string, name string) int {
	for i, column := range columns {
		if column == name {
			return i
		}
	}
	return -1
}

// archiveRowID returns the identity of a row for diagnostics without exposing
// its content. Rows without an id column yield an empty identity.
func archiveRowID(table ExportTable, row []any) string {
	if index := columnIndex(table.Columns, "id"); index >= 0 {
		if text, ok := row[index].(string); ok {
			return text
		}
	}
	return ""
}

func validatePolymorphicArchiveRow(table ExportTable, row []any, ids map[string]map[string]bool, projectID string) error {
	index := func(name string) int { return columnIndex(table.Columns, name) }
	check := func(typeColumn, idColumn string, allowed map[string]bool) error {
		typeIndex, idIndex := index(typeColumn), index(idColumn)
		if typeIndex < 0 || idIndex < 0 {
			return nil
		}
		kind, _ := row[typeIndex].(string)
		id, _ := row[idIndex].(string)
		if id == "" || !allowed[kind] {
			return nil
		}
		if kind == "project" && id == projectID || ids[kind][id] {
			return nil
		}
		return fmt.Errorf("archive %s.%s references missing %s", table.Name, idColumn, kind)
	}
	if err := check("source_type", "source_id", map[string]bool{"memory": true, "episode": true}); err != nil {
		return err
	}
	if err := check("provenance_type", "provenance_id", map[string]bool{"memory": true, "episode": true, "feedback": true}); err != nil {
		return err
	}
	return check("target_type", "target_id", map[string]bool{"project": true, "memory": true, "episode": true, "entity": true, "relation": true, "feedback": true, "trait": true, "evidence": true})
}
func containsSecretJSON(value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	var decoded any
	if json.Unmarshal([]byte(text), &decoded) != nil {
		return false
	}
	var inspect func(any) bool
	inspect = func(v any) bool {
		switch item := v.(type) {
		case map[string]any:
			for key, child := range item {
				normalized := strings.ToLower(key)
				if strings.Contains(normalized, "password") || strings.Contains(normalized, "secret") || strings.Contains(normalized, "token") || strings.Contains(normalized, "api_key") {
					if text, ok := child.(string); !ok || text != "[REDACTED]" {
						return true
					}
				}
				if inspect(child) {
					return true
				}
			}
		case []any:
			for _, child := range item {
				if inspect(child) {
					return true
				}
			}
		}
		return false
	}
	return inspect(decoded)
}

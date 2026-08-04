package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	modernsqlite "modernc.org/sqlite"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func (d *Database) CreateEpisode(ctx context.Context, authorizedProjectID string, episode domain.Episode, event domain.AuditEvent) (domain.Episode, bool, error) {
	if authorizedProjectID != episode.ProjectID {
		return domain.Episode{}, false, domain.NewError(domain.ErrorPermissionDenied, errors.New("project authorization mismatch"))
	}
	var duplicate domain.Episode
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO episodes(id, project_id, kind, observation_json, metadata_json, content_hash, idempotency_key, observed_at, created_at, created_by_type, created_by_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, episode.ID, episode.ProjectID, episode.Kind, string(episode.Observation), mustJSON(episode.Metadata), episode.ContentHash, episode.IdempotencyKey, timestamp(episode.ObservedAt), timestamp(episode.CreatedAt), episode.CreatedByType, nullString(episode.CreatedByID))
		if err != nil {
			if !isConstraint(err) {
				return err
			}
			if scanEpisode(tx.QueryRowContext(ctx, `SELECT id, project_id, kind, observation_json, metadata_json, content_hash, idempotency_key, observed_at, created_at, created_by_type, COALESCE(created_by_id, '') FROM episodes WHERE project_id = ? AND idempotency_key = ?`, authorizedProjectID, episode.IdempotencyKey), &duplicate) == nil {
				if duplicate.ContentHash == episode.ContentHash {
					return nil
				}
				return domain.NewError(domain.ErrorConflict, errors.New("idempotency key was already used"))
			}
			return fmt.Errorf("insert episode: %w", err)
		}
		if duplicate.ID != "" {
			return nil
		}
		if err := replaceExactTerms(ctx, tx, episode.ProjectID, "episode", episode.ID, exactTermsForEpisode(episode)); err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
	if err != nil {
		return domain.Episode{}, false, err
	}
	if duplicate.ID != "" {
		return duplicate, true, nil
	}
	return episode, false, nil
}

func (d *Database) CreateMemory(ctx context.Context, authorizedProjectID string, memory domain.Memory, references []domain.EpisodeReference, event domain.AuditEvent) (domain.Memory, bool, error) {
	if authorizedProjectID != memory.ProjectID {
		return domain.Memory{}, false, domain.NewError(domain.ErrorPermissionDenied, errors.New("project authorization mismatch"))
	}
	var duplicate domain.Memory
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, supersedes_id, idempotency_key, created_at, updated_at, created_by_type, created_by_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, memory.ID, memory.ProjectID, memory.Type, string(memory.Content), memory.ContentHash, memory.Confidence, memory.Status, memory.Version, memory.RootID, nullString(memory.SupersedesID), memory.IdempotencyKey, timestamp(memory.CreatedAt), timestamp(memory.UpdatedAt), memory.CreatedByType, nullString(memory.CreatedByID))
		if err != nil {
			if !isConstraint(err) {
				return err
			}
			if scanMemory(tx.QueryRowContext(ctx, `SELECT id, project_id, type, content_json, content_hash, confidence, status, version, root_id, COALESCE(supersedes_id, ''), idempotency_key, created_at, updated_at, created_by_type, COALESCE(created_by_id, '') FROM memories WHERE project_id = ? AND idempotency_key = ?`, authorizedProjectID, memory.IdempotencyKey), &duplicate) == nil {
				if duplicate.ContentHash == memory.ContentHash {
					return nil
				}
				return domain.NewError(domain.ErrorConflict, errors.New("idempotency key was already used"))
			}
			return fmt.Errorf("insert memory: %w", err)
		}
		if duplicate.ID != "" {
			return nil
		}
		if err := insertReferences(ctx, tx, authorizedProjectID, memory.ID, references); err != nil {
			return err
		}
		if err := replaceExactTerms(ctx, tx, memory.ProjectID, "memory", memory.ID, exactTermsForMemory(memory)); err != nil {
			return err
		}
		if err := insertHistory(ctx, tx, memory, "commit", memory.CreatedAt, event); err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
	if err != nil {
		return domain.Memory{}, false, err
	}
	if duplicate.ID != "" {
		duplicate.References = references
		return duplicate, true, nil
	}
	memory.References = references
	return memory, false, nil
}

func (d *Database) MemoryDetail(ctx context.Context, authorizedProjectID, memoryID string, includeInactive bool) (domain.MemoryDetail, error) {
	var detail domain.MemoryDetail
	query := `SELECT id, project_id, type, content_json, content_hash, confidence, status, version, root_id, COALESCE(supersedes_id, ''), COALESCE(idempotency_key, ''), created_at, updated_at, created_by_type, COALESCE(created_by_id, '') FROM memories WHERE project_id = ? AND id = ?`
	if !includeInactive {
		query += ` AND status = 'active'`
	}
	if err := scanMemory(d.db.QueryRowContext(ctx, query, authorizedProjectID, memoryID), &detail.Memory); err != nil {
		return domain.MemoryDetail{}, err
	}
	rows, err := d.db.QueryContext(ctx, `SELECT episode_id, purpose FROM memory_episode_references WHERE project_id = ? AND memory_id = ?`, authorizedProjectID, memoryID)
	if err != nil {
		return detail, err
	}
	defer rows.Close()
	for rows.Next() {
		var ref domain.EpisodeReference
		if err := rows.Scan(&ref.EpisodeID, &ref.Purpose); err != nil {
			return detail, err
		}
		detail.Memory.References = append(detail.Memory.References, ref)
		episode, err := d.episodeByID(ctx, authorizedProjectID, ref.EpisodeID)
		if err != nil {
			return detail, err
		}
		detail.Episodes = append(detail.Episodes, episode)
		if ref.Purpose == "evidence" || ref.Purpose == "verification" {
			detail.Evidence = append(detail.Evidence, episode)
		}
	}
	if err := rows.Err(); err != nil {
		return detail, err
	}
	feedbackRows, err := d.db.QueryContext(ctx, `SELECT id, memory_id, kind, detail_json, created_at, actor_type, COALESCE(actor_id, '') FROM memory_feedback WHERE project_id = ? AND memory_id = ? ORDER BY created_at`, authorizedProjectID, memoryID)
	if err != nil {
		return detail, err
	}
	defer feedbackRows.Close()
	for feedbackRows.Next() {
		var item domain.MemoryFeedback
		var created, detailJSON string
		if err := feedbackRows.Scan(&item.ID, &item.MemoryID, &item.Kind, &detailJSON, &created, &item.ActorType, &item.ActorID); err != nil {
			return detail, err
		}
		item.Detail = json.RawMessage(detailJSON)
		item.CreatedAt = parseTime(created)
		detail.Feedback = append(detail.Feedback, item)
	}
	if err := feedbackRows.Err(); err != nil {
		return detail, err
	}
	historyRows, err := d.db.QueryContext(ctx, `SELECT action, occurred_at, actor_type, COALESCE(actor_id, '') FROM memory_history WHERE project_id = ? AND memory_id = ? ORDER BY occurred_at`, authorizedProjectID, memoryID)
	if err != nil {
		return detail, err
	}
	defer historyRows.Close()
	for historyRows.Next() {
		var item domain.MemoryHistory
		var occurred string
		if err := historyRows.Scan(&item.Action, &occurred, &item.ActorType, &item.ActorID); err != nil {
			return detail, err
		}
		item.OccurredAt = parseTime(occurred)
		detail.History = append(detail.History, item)
	}
	if err := historyRows.Err(); err != nil {
		return detail, err
	}
	relationshipRows, err := d.db.QueryContext(ctx, `SELECT predecessor_id FROM memory_relationships WHERE project_id = ? AND successor_id = ? ORDER BY predecessor_id`, authorizedProjectID, memoryID)
	if err != nil {
		return detail, err
	}
	defer relationshipRows.Close()
	for relationshipRows.Next() {
		var origin string
		if err := relationshipRows.Scan(&origin); err != nil {
			return detail, err
		}
		detail.Memory.OriginIDs = append(detail.Memory.OriginIDs, origin)
	}
	if err := relationshipRows.Err(); err != nil {
		return detail, err
	}
	return detail, nil
}

func (d *Database) ProjectProfile(ctx context.Context, authorizedProjectID string) (domain.ProjectProfile, error) {
	var profile domain.ProjectProfile
	var created string
	err := d.db.QueryRowContext(ctx, `SELECT p.id, p.name, p.created_at,
		(SELECT COUNT(*) FROM memories m WHERE m.project_id = p.id AND m.status = 'active'),
		(SELECT COUNT(*) FROM episodes e WHERE e.project_id = p.id),
		(SELECT COUNT(*) FROM entities n WHERE n.project_id = p.id AND n.status = 'active')
		FROM projects p WHERE p.id = ?`, authorizedProjectID).Scan(&profile.ID, &profile.Name, &created, &profile.MemoryCount, &profile.EpisodeCount, &profile.EntityCount)
	if err != nil {
		return domain.ProjectProfile{}, notFound(err, "project")
	}
	profile.CreatedAt = parseTime(created)
	return profile, nil
}

func (d *Database) RecentMemories(ctx context.Context, authorizedProjectID string, limit int) ([]domain.Memory, error) {
	return d.MemoryPage(ctx, authorizedProjectID, limit, 0)
}

func (d *Database) MemoryPage(ctx context.Context, authorizedProjectID string, limit, offset int) ([]domain.Memory, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT id, project_id, type, content_json, content_hash, confidence, status, version, root_id, COALESCE(supersedes_id, ''), COALESCE(idempotency_key, ''), created_at, updated_at, created_by_type, COALESCE(created_by_id, '') FROM memories WHERE project_id = ? AND status = 'active' ORDER BY created_at DESC, id LIMIT ? OFFSET ?`, authorizedProjectID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var memories []domain.Memory
	for rows.Next() {
		var memory domain.Memory
		if err := scanMemory(rows, &memory); err != nil {
			return nil, err
		}
		memories = append(memories, memory)
	}
	return memories, rows.Err()
}

func (d *Database) EntityDetail(ctx context.Context, authorizedProjectID, entityID string) (domain.Entity, error) {
	return d.entityAt(ctx, authorizedProjectID, entityID, time.Now().UTC())
}

func (d *Database) ApplyMemoryFeedback(ctx context.Context, authorizedProjectID string, feedback domain.MemoryFeedback, current domain.Memory, replacement *domain.Memory, references []domain.EpisodeReference, event domain.AuditEvent) (domain.MemoryDetail, bool, error) {
	if event.ProjectID != authorizedProjectID {
		return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorPermissionDenied, errors.New("project authorization mismatch"))
	}
	replayed := false
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		var existingHash string
		var successorID sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT payload_hash, successor_id FROM memory_mutations WHERE project_id = ? AND idempotency_key = ?`, authorizedProjectID, feedback.IdempotencyKey).Scan(&existingHash, &successorID); err == nil {
			if existingHash != feedback.PayloadHash {
				return domain.NewError(domain.ErrorConflict, errors.New("idempotency key was already used"))
			}
			if replacement != nil && successorID.Valid {
				replacement.ID = successorID.String
			}
			replayed = true
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT status FROM memories WHERE project_id = ? AND id = ?`, authorizedProjectID, feedback.MemoryID).Scan(&current.Status); err != nil {
			return err
		}
		if current.Status != "active" {
			return domain.NewError(domain.ErrorFailedPrecondition, errors.New("memory is missing or not active"))
		}
		if feedback.Kind == "reject" || feedback.Kind == "stale" || feedback.Kind == "correct" || feedback.Kind == "merge" || feedback.Kind == "supersede" {
			if err := rejectHeldMutation(ctx, tx, authorizedProjectID, []string{feedback.MemoryID, feedback.TargetID}, nil); err != nil {
				return err
			}
		}
		if replacement != nil {
			result, err := tx.ExecContext(ctx, `UPDATE memories SET status = 'superseded', updated_at = ? WHERE project_id = ? AND id = ? AND status = 'active'`, timestamp(replacement.CreatedAt), authorizedProjectID, replacement.SupersedesID)
			if err != nil {
				return err
			}
			if changed, err := result.RowsAffected(); err != nil || changed != 1 {
				return domain.NewError(domain.ErrorFailedPrecondition, errors.New("memory is missing or not active"))
			}
			if feedback.Kind == "merge" {
				result, err = tx.ExecContext(ctx, `UPDATE memories SET status = 'superseded', updated_at = ? WHERE project_id = ? AND id = ? AND status = 'active'`, timestamp(replacement.CreatedAt), authorizedProjectID, feedback.TargetID)
				if err != nil {
					return err
				}
				if changed, err := result.RowsAffected(); err != nil || changed != 1 {
					return domain.NewError(domain.ErrorFailedPrecondition, errors.New("merge target is missing or not active"))
				}
			}
			current.Status, current.UpdatedAt = "superseded", replacement.CreatedAt
			if _, err := tx.ExecContext(ctx, `INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, supersedes_id, created_at, updated_at, created_by_type, created_by_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, replacement.ID, replacement.ProjectID, replacement.Type, string(replacement.Content), replacement.ContentHash, replacement.Confidence, replacement.Status, replacement.Version, replacement.RootID, replacement.SupersedesID, timestamp(replacement.CreatedAt), timestamp(replacement.UpdatedAt), replacement.CreatedByType, nullString(replacement.CreatedByID)); err != nil {
				return err
			}
			if err := insertReferences(ctx, tx, authorizedProjectID, replacement.ID, references); err != nil {
				return err
			}
			if err := replaceExactTerms(ctx, tx, replacement.ProjectID, "memory", replacement.ID, exactTermsForMemory(*replacement)); err != nil {
				return err
			}
			if err := insertHistory(ctx, tx, *replacement, feedback.Kind, replacement.CreatedAt, event); err != nil {
				return err
			}
		}
		traitState := map[string]string{"reject": "rejected", "stale": "stale", "supersede": "superseded"}[feedback.Kind]
		if traitState != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE scoped_memory_traits SET state = ?, updated_at = ?, superseded_by_id = CASE WHEN ? = 'superseded' THEN ? ELSE superseded_by_id END WHERE project_id = ? AND memory_id = ? AND state NOT IN ('rejected', 'superseded')`, traitState, timestamp(feedback.CreatedAt), traitState, nullString(feedback.TargetID), authorizedProjectID, feedback.MemoryID); err != nil {
				return err
			}
		}
		if replacement != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE scoped_memory_traits SET state = 'superseded', updated_at = ? WHERE project_id = ? AND memory_id IN (?, ?) AND state NOT IN ('rejected', 'superseded')`, timestamp(feedback.CreatedAt), authorizedProjectID, feedback.MemoryID, feedback.TargetID); err != nil {
				return err
			}
		}
		if replacement == nil && feedback.Kind == "supersede" {
			var targetStatus string
			if err := tx.QueryRowContext(ctx, `SELECT status FROM memories WHERE project_id = ? AND id = ?`, authorizedProjectID, feedback.TargetID).Scan(&targetStatus); err != nil || targetStatus != "active" {
				return domain.NewError(domain.ErrorFailedPrecondition, errors.New("superseding memory is missing or not active"))
			}
			var cycle int
			if err := tx.QueryRowContext(ctx, `WITH RECURSIVE successors(id) AS (SELECT successor_id FROM memory_relationships WHERE project_id = ? AND predecessor_id = ? UNION SELECT r.successor_id FROM memory_relationships r JOIN successors s ON r.predecessor_id = s.id WHERE r.project_id = ?) SELECT COUNT(*) FROM successors WHERE id = ?`, authorizedProjectID, feedback.TargetID, authorizedProjectID, feedback.MemoryID).Scan(&cycle); err != nil {
				return err
			}
			if cycle != 0 {
				return domain.NewError(domain.ErrorFailedPrecondition, errors.New("supersession cycle"))
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO memory_relationships(project_id, predecessor_id, successor_id, relationship) VALUES (?, ?, ?, 'supersedes')`, authorizedProjectID, feedback.MemoryID, feedback.TargetID); err != nil {
				return err
			}
		}
		if replacement != nil {
			relationship := "supersedes"
			if feedback.Kind == "merge" {
				relationship = "merges"
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO memory_relationships(project_id, predecessor_id, successor_id, relationship) VALUES (?, ?, ?, ?)`, authorizedProjectID, feedback.MemoryID, replacement.ID, relationship); err != nil {
				return err
			}
			if feedback.Kind == "merge" {
				if _, err := tx.ExecContext(ctx, `INSERT INTO memory_relationships(project_id, predecessor_id, successor_id, relationship) VALUES (?, ?, ?, 'merges')`, authorizedProjectID, feedback.TargetID, replacement.ID); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_feedback(id, project_id, memory_id, kind, detail_json, created_at, actor_type, actor_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, feedback.ID, authorizedProjectID, feedback.MemoryID, feedback.Kind, string(feedback.Detail), timestamp(feedback.CreatedAt), feedback.ActorType, nullString(feedback.ActorID)); err != nil {
			return err
		}
		if replacement == nil {
			result, err := tx.ExecContext(ctx, `UPDATE memories SET confidence = CASE ? WHEN 'confirm' THEN min(1.0, confidence + 0.1) WHEN 'verified' THEN 1.0 WHEN 'reject' THEN 0.0 WHEN 'stale' THEN max(0.0, confidence - 0.2) ELSE confidence END, status = CASE ? WHEN 'reject' THEN 'invalidated' WHEN 'stale' THEN 'stale' WHEN 'supersede' THEN 'superseded' ELSE status END, updated_at = ? WHERE project_id = ? AND id = ? AND status = 'active'`, feedback.Kind, feedback.Kind, timestamp(feedback.CreatedAt), authorizedProjectID, feedback.MemoryID)
			if err != nil {
				return err
			}
			if changed, err := result.RowsAffected(); err != nil || changed != 1 {
				return domain.NewError(domain.ErrorFailedPrecondition, errors.New("memory is missing or not active"))
			}
			if err := insertReferences(ctx, tx, authorizedProjectID, current.ID, references); err != nil {
				return err
			}
		}
		if err := insertHistory(ctx, tx, current, "feedback."+feedback.Kind, feedback.CreatedAt, event); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_mutations(project_id, idempotency_key, operation, payload_hash, memory_id, successor_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, authorizedProjectID, feedback.IdempotencyKey, "feedback", feedback.PayloadHash, feedback.MemoryID, nullString(func() string {
			if replacement != nil {
				return replacement.ID
			}
			return ""
		}()), timestamp(feedback.CreatedAt)); err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
	if err != nil {
		return domain.MemoryDetail{}, false, err
	}
	if replacement != nil {
		detail, err := d.MemoryDetail(ctx, authorizedProjectID, replacement.ID, true)
		return detail, replayed, err
	}
	detail, err := d.MemoryDetail(ctx, authorizedProjectID, feedback.MemoryID, true)
	return detail, replayed, err
}

func (d *Database) SetMemoryStatus(ctx context.Context, authorizedProjectID, memoryID, status, idempotencyKey, payloadHash string, event domain.AuditEvent, now time.Time) (bool, error) {
	replayed := false
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		var storedHash string
		if err := tx.QueryRowContext(ctx, `SELECT payload_hash FROM memory_mutations WHERE project_id = ? AND idempotency_key = ?`, authorizedProjectID, idempotencyKey).Scan(&storedHash); err == nil {
			if storedHash != payloadHash {
				return domain.NewError(domain.ErrorConflict, errors.New("idempotency key was already used"))
			}
			replayed = true
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var memory domain.Memory
		if err := scanMemory(tx.QueryRowContext(ctx, `SELECT id, project_id, type, content_json, content_hash, confidence, status, version, root_id, COALESCE(supersedes_id, ''), COALESCE(idempotency_key, ''), created_at, updated_at, created_by_type, COALESCE(created_by_id, '') FROM memories WHERE project_id = ? AND id = ? AND status = 'active'`, authorizedProjectID, memoryID), &memory); err != nil {
			return domain.NewError(domain.ErrorFailedPrecondition, errors.New("memory is missing or not active"))
		}
		if err := rejectHeldMutation(ctx, tx, authorizedProjectID, []string{memoryID}, nil); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE memories SET status = ?, updated_at = ? WHERE project_id = ? AND id = ? AND status = 'active'`, status, timestamp(now), authorizedProjectID, memoryID)
		if err != nil {
			return err
		}
		changed, _ := result.RowsAffected()
		if changed != 1 {
			return domain.NewError(domain.ErrorFailedPrecondition, errors.New("memory is missing or not active"))
		}
		memory.Status, memory.UpdatedAt = status, now
		if err := insertHistory(ctx, tx, memory, status, now, event); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_mutations(project_id, idempotency_key, operation, payload_hash, memory_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`, authorizedProjectID, idempotencyKey, "status", payloadHash, memoryID, timestamp(now)); err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
	return replayed, err
}

func (d *Database) HardDeleteMemory(ctx context.Context, authorizedProjectID, memoryID string, event domain.AuditEvent) error {
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		var rootID string
		if err := tx.QueryRowContext(ctx, `SELECT root_id FROM memories WHERE project_id = ? AND id = ?`, authorizedProjectID, memoryID).Scan(&rootID); err != nil {
			return notFound(err, "memory")
		}
		if err := rejectHeldMutation(ctx, tx, authorizedProjectID, []string{memoryID}, nil); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_history WHERE project_id = ? AND memory_id IN (SELECT id FROM memories WHERE project_id = ? AND root_id = ?)`, authorizedProjectID, authorizedProjectID, rootID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_mutations WHERE project_id = ? AND memory_id IN (SELECT id FROM memories WHERE project_id = ? AND root_id = ?)`, authorizedProjectID, authorizedProjectID, rootID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM graph_evidence WHERE project_id = ? AND ((source_type = 'memory' AND source_id IN (SELECT id FROM memories WHERE project_id = ? AND root_id = ?)) OR (source_type = 'episode' AND source_id IN (SELECT r.episode_id FROM memory_episode_references r JOIN memories m ON m.project_id = r.project_id AND m.id = r.memory_id WHERE m.project_id = ? AND m.root_id = ? GROUP BY r.episode_id HAVING NOT EXISTS (SELECT 1 FROM memory_episode_references other JOIN memories survivor ON survivor.project_id = other.project_id AND survivor.id = other.memory_id WHERE other.project_id = ? AND other.episode_id = r.episode_id AND survivor.root_id <> ?))))`, authorizedProjectID, authorizedProjectID, rootID, authorizedProjectID, rootID, authorizedProjectID, rootID); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id FROM memories WHERE project_id = ? AND root_id = ? ORDER BY version DESC`, authorizedProjectID, rootID)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `DELETE FROM memories WHERE project_id = ? AND id = ?`, authorizedProjectID, id); err != nil {
				return err
			}
		}
		return insertAudit(ctx, tx, event)
	})
	if err != nil {
		return err
	}
	var busy, logPages, checkpointed int
	if err := d.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logPages, &checkpointed); err != nil || busy != 0 {
		// The delete is already durable; a busy or failing checkpoint only
		// means physical erasure of the WAL may be incomplete.
		slog.Default().Warn("memory hard delete checkpoint is incomplete; physical erasure may be delayed", "memory_id", memoryID, "busy", busy)
	}
	return nil
}

func insertReferences(ctx context.Context, tx *sql.Tx, projectID, memoryID string, references []domain.EpisodeReference) error {
	for _, reference := range references {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM episodes WHERE project_id = ? AND id = ?`, projectID, reference.EpisodeID).Scan(&exists); err != nil {
			return err
		}
		if exists != 1 {
			return domain.NewError(domain.ErrorNotFound, errors.New("episode not found"))
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO memory_episode_references(project_id, memory_id, episode_id, purpose) VALUES (?, ?, ?, ?)`, projectID, memoryID, reference.EpisodeID, reference.Purpose); err != nil {
			return err
		}
	}
	return nil
}

func insertHistory(ctx context.Context, tx *sql.Tx, memory domain.Memory, action string, now time.Time, event domain.AuditEvent) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO memory_history(project_id, memory_id, action, occurred_at, actor_type, actor_id) VALUES (?, ?, ?, ?, ?, ?)`, memory.ProjectID, memory.ID, action, timestamp(now), event.ActorType, nullString(event.ActorID))
	return err
}

func (d *Database) episodeByID(ctx context.Context, projectID, id string) (domain.Episode, error) {
	var episode domain.Episode
	if err := scanEpisode(d.db.QueryRowContext(ctx, `SELECT id, project_id, kind, observation_json, metadata_json, content_hash, COALESCE(idempotency_key, ''), observed_at, created_at, created_by_type, COALESCE(created_by_id, '') FROM episodes WHERE project_id = ? AND id = ?`, projectID, id), &episode); err != nil {
		return domain.Episode{}, err
	}
	return episode, nil
}

func scanEpisode(row *sql.Row, episode *domain.Episode) error {
	var observed, created, metadata, observation string
	if err := row.Scan(&episode.ID, &episode.ProjectID, &episode.Kind, &observation, &metadata, &episode.ContentHash, &episode.IdempotencyKey, &observed, &created, &episode.CreatedByType, &episode.CreatedByID); err != nil {
		return notFound(err, "episode")
	}
	episode.Observation = json.RawMessage(observation)
	if err := json.Unmarshal([]byte(metadata), &episode.Metadata); err != nil {
		return err
	}
	episode.ObservedAt, episode.CreatedAt = parseTime(observed), parseTime(created)
	return nil
}
func scanMemory(row interface{ Scan(...any) error }, memory *domain.Memory) error {
	var created, updated, content string
	if err := row.Scan(&memory.ID, &memory.ProjectID, &memory.Type, &content, &memory.ContentHash, &memory.Confidence, &memory.Status, &memory.Version, &memory.RootID, &memory.SupersedesID, &memory.IdempotencyKey, &created, &updated, &memory.CreatedByType, &memory.CreatedByID); err != nil {
		return notFound(err, "memory")
	}
	memory.Content = json.RawMessage(content)
	memory.CreatedAt, memory.UpdatedAt = parseTime(created), parseTime(updated)
	return nil
}
func notFound(err error, name string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return domain.NewError(domain.ErrorNotFound, fmt.Errorf("%s not found", name))
	}
	return err
}
func mustJSON(value any) string { encoded, _ := json.Marshal(value); return string(encoded) }
func isConstraint(err error) bool {
	var sqliteErr *modernsqlite.Error
	if errors.As(err, &sqliteErr) {
		return sqliteErr.Code()&0xFF == 19 // SQLITE_CONSTRAINT = 19
	}
	return false
}

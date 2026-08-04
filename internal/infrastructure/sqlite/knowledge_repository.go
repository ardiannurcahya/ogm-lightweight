package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func (d *Database) ListOntology(ctx context.Context, authorizedProjectID string) ([]domain.OntologyType, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT o.project_id, o.kind, o.name, o.description, o.schema_json, o.status, o.built_in, o.created_at, COALESCE(v.version, 0), COALESCE(v.schema_hash, '') FROM ontology_types o LEFT JOIN ontology_versions v ON v.project_id = o.project_id AND v.kind = o.kind AND v.name = o.name AND v.version = (SELECT max(latest.version) FROM ontology_versions latest WHERE latest.project_id = o.project_id AND latest.kind = o.kind AND latest.name = o.name) WHERE o.status = 'active' AND (o.project_id = '' OR o.project_id = ?) ORDER BY o.kind, o.name`, authorizedProjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []domain.OntologyType
	for rows.Next() {
		var item domain.OntologyType
		var schema, created string
		var builtIn int
		if err := rows.Scan(&item.ProjectID, &item.Kind, &item.Name, &item.Description, &schema, &item.Status, &builtIn, &created, &item.Version, &item.SchemaHash); err != nil {
			return nil, err
		}
		item.Schema, item.BuiltIn, item.CreatedAt = json.RawMessage(schema), builtIn == 1, parseTime(created)
		result = append(result, item)
	}
	return result, rows.Err()
}

func (d *Database) PutOntology(ctx context.Context, authorizedProjectID string, item domain.OntologyType, event domain.AuditEvent) error {
	if authorizedProjectID != item.ProjectID {
		return domain.NewError(domain.ErrorPermissionDenied, errors.New("project authorization mismatch"))
	}
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		var builtIn int
		if err := tx.QueryRowContext(ctx, `SELECT built_in FROM ontology_types WHERE project_id = '' AND kind = ? AND name = ?`, item.Kind, item.Name).Scan(&builtIn); err == nil {
			return domain.NewError(domain.ErrorConflict, errors.New("built-in ontology types cannot be overridden"))
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		digest := sha256.Sum256(item.Schema)
		item.SchemaHash = hex.EncodeToString(digest[:])
		var currentVersion int
		var currentHash string
		err := tx.QueryRowContext(ctx, `SELECT version, schema_hash FROM ontology_versions WHERE project_id = ? AND kind = ? AND name = ? ORDER BY version DESC LIMIT 1`, authorizedProjectID, item.Kind, item.Name).Scan(&currentVersion, &currentHash)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if currentHash == item.SchemaHash {
			return domain.NewError(domain.ErrorConflict, errors.New("ontology schema version already exists"))
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO ontology_types(project_id, kind, name, description, schema_json, status, built_in, created_at, created_by_type, created_by_id) VALUES (?, ?, ?, ?, ?, 'active', 0, ?, ?, ?) ON CONFLICT(project_id, kind, name) DO UPDATE SET description = excluded.description, schema_json = excluded.schema_json, status = 'active'`, authorizedProjectID, item.Kind, item.Name, item.Description, string(item.Schema), timestamp(item.CreatedAt), event.ActorType, nullString(event.ActorID))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ontology_versions(project_id, kind, name, version, description, schema_json, schema_hash, status, created_at, actor_type, actor_id) VALUES (?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?)`, authorizedProjectID, item.Kind, item.Name, currentVersion+1, item.Description, string(item.Schema), item.SchemaHash, timestamp(item.CreatedAt), event.ActorType, nullString(event.ActorID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ontology_audit(project_id, action, kind, name, occurred_at, actor_type, actor_id) VALUES (?, 'put', ?, ?, ?, ?, ?)`, authorizedProjectID, item.Kind, item.Name, timestamp(item.CreatedAt), event.ActorType, nullString(event.ActorID)); err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
}

func (d *Database) ResolutionCandidates(ctx context.Context, authorizedProjectID, kind, key string) ([]domain.Entity, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT DISTINCT e.id, COALESCE(e.ontology_type, e.type), e.canonical_key, e.display_name, e.attributes_json, e.status, e.valid_from, e.valid_until, e.created_at FROM entities e WHERE e.project_id = ? AND COALESCE(e.ontology_type, e.type) = ? AND e.status = 'active' ORDER BY CASE WHEN e.normalized_key = ? THEN 0 WHEN EXISTS (SELECT 1 FROM entity_aliases a WHERE a.project_id = e.project_id AND a.entity_id = e.id AND a.normalized_alias = ?) THEN 1 ELSE 2 END, e.id LIMIT 50`, authorizedProjectID, kind, normalizeSearchValue(key), normalizeSearchValue(key))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []domain.Entity
	for rows.Next() {
		var entity domain.Entity
		var attributes, from, created string
		var until sql.NullString
		if err := rows.Scan(&entity.ID, &entity.Type, &entity.CanonicalKey, &entity.DisplayName, &attributes, &entity.Status, &from, &until, &created); err != nil {
			return nil, err
		}
		entity.ProjectID, entity.Attributes, entity.ValidFrom, entity.CreatedAt = authorizedProjectID, json.RawMessage(attributes), parseTime(from), parseTime(created)
		aliasRows, err := d.db.QueryContext(ctx, `SELECT alias FROM entity_aliases WHERE project_id = ? AND entity_id = ? ORDER BY normalized_alias LIMIT 100`, authorizedProjectID, entity.ID)
		if err != nil {
			return nil, err
		}
		for aliasRows.Next() {
			var alias string
			if err := aliasRows.Scan(&alias); err != nil {
				aliasRows.Close()
				return nil, err
			}
			entity.Aliases = append(entity.Aliases, alias)
		}
		aliasRows.Close()
		result = append(result, entity)
	}
	return result, rows.Err()
}

func (d *Database) ApplyEntityFeedback(ctx context.Context, authorizedProjectID string, request domain.EntityFeedbackRequest, event domain.AuditEvent) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		if request.Action == "merge" || request.Action == "split" {
			entities := []string{request.SourceEntityID, request.TargetEntityID}
			if request.Split != nil {
				entities = append(entities, request.Split.EntityID)
			}
			if err := rejectHeldMutation(ctx, tx, authorizedProjectID, nil, entities); err != nil {
				return err
			}
		}
		var sourceType string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(ontology_type, type) FROM entities WHERE project_id = ? AND id = ? AND status = 'active'`, authorizedProjectID, request.SourceEntityID).Scan(&sourceType); err != nil {
			return domain.NewError(domain.ErrorNotFound, errors.New("entity not found"))
		}
		eventID := event.TargetID + "-" + strings.ReplaceAll(timestamp(event.OccurredAt), ":", "")
		targetID := request.TargetEntityID
		moved := 0
		if request.Action == "split" && request.Split != nil {
			targetID = request.Split.EntityID
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO entity_resolution_events(project_id, id, action, source_entity_id, target_entity_id, candidate_key, score, provenance_type, detail_json, created_at, actor_type, actor_id) VALUES (?, ?, ?, ?, ?, '', 1, 'feedback', '{}', ?, ?, ?)`, authorizedProjectID, eventID, request.Action, request.SourceEntityID, nullString(targetID), timestamp(event.OccurredAt), event.ActorType, nullString(event.ActorID)); err != nil {
			return err
		}
		switch request.Action {
		case "alias":
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO entity_aliases(project_id, entity_id, alias, normalized_alias) VALUES (?, ?, ?, ?)`, authorizedProjectID, request.SourceEntityID, request.Alias, normalizeSearchValue(request.Alias)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO entity_version_aliases(project_id, entity_id, version, alias, normalized_alias) SELECT ?, ?, max(version), ?, ? FROM entity_versions WHERE project_id = ? AND entity_id = ?`, authorizedProjectID, request.SourceEntityID, request.Alias, normalizeSearchValue(request.Alias), authorizedProjectID, request.SourceEntityID); err != nil {
				return err
			}
		case "split":
			var err error
			targetID, moved, err = splitEntity(ctx, tx, authorizedProjectID, eventID, request.SourceEntityID, sourceType, *request.Split, event)
			if err != nil {
				return err
			}
			if moved == 0 {
				return domain.NewError(domain.ErrorFailedPrecondition, errors.New("split selected no owned aliases, relations, or links"))
			}
		case "merge":
			var targetType string
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(ontology_type, type) FROM entities WHERE project_id = ? AND id = ? AND status = 'active'`, authorizedProjectID, targetID).Scan(&targetType); err != nil {
				return domain.NewError(domain.ErrorNotFound, errors.New("merge target not found"))
			}
			if targetType != sourceType {
				return domain.NewError(domain.ErrorInvalidArgument, errors.New("merge entities must have compatible ontology types"))
			}
			if err := mergeEntity(ctx, tx, authorizedProjectID, eventID, request.SourceEntityID, targetID, event); err != nil {
				return err
			}
		}
		if request.Action == "split" && request.Split.EntityID == "" {
			if _, err := tx.ExecContext(ctx, `UPDATE entity_resolution_events SET target_entity_id = ? WHERE project_id = ? AND id = ?`, targetID, authorizedProjectID, eventID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE entity_resolution_events SET candidate_key = ? WHERE project_id = ? AND id = ?`, request.Alias, authorizedProjectID, eventID); err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
}

type relationRewrite struct {
	id, source, target, predicate, ontology string
	confidence                              float64
}

func mergeEntity(ctx context.Context, tx *sql.Tx, projectID, eventID, sourceID, targetID string, event domain.AuditEvent) error {
	aliases, err := entityAliases(ctx, tx, projectID, sourceID)
	if err != nil {
		return err
	}
	var sourceKey string
	if err := tx.QueryRowContext(ctx, `SELECT canonical_key FROM entities WHERE project_id = ? AND id = ?`, projectID, sourceID).Scan(&sourceKey); err != nil {
		return err
	}
	aliases = append(aliases, sourceKey)
	for _, alias := range aliases {
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO entity_aliases(project_id, entity_id, alias, normalized_alias) VALUES (?, ?, ?, ?)`, projectID, targetID, alias, normalizeSearchValue(alias))
		if err != nil {
			return err
		}
		disposition := "copied"
		if changed, _ := result.RowsAffected(); changed == 0 {
			disposition = "duplicate"
		}
		if err := resolutionRewrite(ctx, tx, projectID, eventID, "alias", sourceID+":"+normalizeSearchValue(alias), targetID, disposition, `{}`); err != nil {
			return err
		}
	}
	if err := successorEntityVersion(ctx, tx, projectID, targetID, eventID, event); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entity_versions SET status = 'invalidated', valid_until = ? WHERE project_id = ? AND entity_id = ? AND valid_until IS NULL`, timestamp(event.OccurredAt), projectID, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entities SET status = 'invalidated', valid_until = ? WHERE project_id = ? AND id = ?`, timestamp(event.OccurredAt), projectID, sourceID); err != nil {
		return err
	}
	if err := resolutionRewrite(ctx, tx, projectID, eventID, "entity_version", sourceID, targetID, "closed", `{}`); err != nil {
		return err
	}
	if _, err := rewriteRelations(ctx, tx, projectID, eventID, sourceID, targetID, nil, event); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT memory_id, role, COALESCE(evidence_id, '') FROM memory_entity_links WHERE project_id = ? AND entity_id = ? ORDER BY memory_id, role`, projectID, sourceID)
	if err != nil {
		return err
	}
	type link struct{ memory, role, evidence string }
	var links []link
	for rows.Next() {
		var item link
		if err := rows.Scan(&item.memory, &item.role, &item.evidence); err != nil {
			rows.Close()
			return err
		}
		links = append(links, item)
	}
	rows.Close()
	for _, item := range links {
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_entity_link_history(project_id, event_id, memory_id, entity_id, role, evidence_id, action, occurred_at) VALUES (?, ?, ?, ?, ?, ?, 'closed', ?)`, projectID, eventID, item.memory, sourceID, item.role, nullString(item.evidence), timestamp(event.OccurredAt)); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO memory_entity_links(project_id, memory_id, entity_id, role, evidence_id) VALUES (?, ?, ?, ?, ?)`, projectID, item.memory, targetID, item.role, nullString(item.evidence))
		if err != nil {
			return err
		}
		disposition := "successor"
		if changed, _ := result.RowsAffected(); changed == 0 {
			disposition = "duplicate"
		} else if _, err := tx.ExecContext(ctx, `INSERT INTO memory_entity_link_history(project_id, event_id, memory_id, entity_id, role, evidence_id, action, occurred_at) VALUES (?, ?, ?, ?, ?, ?, 'created', ?)`, projectID, eventID, item.memory, targetID, item.role, nullString(item.evidence), timestamp(event.OccurredAt)); err != nil {
			return err
		}
		if err := resolutionRewrite(ctx, tx, projectID, eventID, "memory_link", item.memory+":"+sourceID+":"+item.role, item.memory+":"+targetID+":"+item.role, disposition, `{}`); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM memory_entity_links WHERE project_id = ? AND entity_id = ?`, projectID, sourceID)
	return err
}

func splitEntity(ctx context.Context, tx *sql.Tx, projectID, eventID, sourceID, sourceType string, split domain.EntitySplitRequest, event domain.AuditEvent) (string, int, error) {
	targetID := split.EntityID
	newTarget := targetID == ""
	if newTarget {
		targetID = eventID + "-split"
		if split.Type != sourceType {
			return "", 0, domain.NewError(domain.ErrorInvalidArgument, errors.New("split entity type must match source ontology type"))
		}
		attributes := split.Attributes
		if len(attributes) == 0 {
			attributes = json.RawMessage(`{}`)
		}
		legacy := split.Type
		if _, builtIn, err := ontologyAllowed(ctx, tx, projectID, "entity", split.Type); err != nil {
			return "", 0, err
		} else if !builtIn || split.Type == "dependency" {
			legacy = "entity"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO entities(project_id, id, type, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, created_at, ontology_type) VALUES (?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?)`, projectID, targetID, legacy, split.CanonicalKey, normalizeSearchValue(split.CanonicalKey), split.DisplayName, string(attributes), timestamp(event.OccurredAt), timestamp(event.OccurredAt), split.Type); err != nil {
			return "", 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO entity_versions(project_id, entity_id, version, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, created_at) VALUES (?, ?, 1, ?, ?, ?, ?, 'active', ?, ?)`, projectID, targetID, split.CanonicalKey, normalizeSearchValue(split.CanonicalKey), split.DisplayName, string(attributes), timestamp(event.OccurredAt), timestamp(event.OccurredAt)); err != nil {
			return "", 0, err
		}
	} else {
		var targetType string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(ontology_type, type) FROM entities WHERE project_id = ? AND id = ? AND status = 'active'`, projectID, targetID).Scan(&targetType); err != nil {
			return "", 0, domain.NewError(domain.ErrorNotFound, errors.New("split target not found"))
		}
		if targetType != sourceType {
			return "", 0, domain.NewError(domain.ErrorInvalidArgument, errors.New("split target has incompatible ontology type"))
		}
	}
	moved := 0
	for _, alias := range split.Aliases {
		normalized := normalizeSearchValue(alias)
		var stored string
		if err := tx.QueryRowContext(ctx, `SELECT alias FROM entity_aliases WHERE project_id = ? AND entity_id = ? AND normalized_alias = ?`, projectID, sourceID, normalized).Scan(&stored); err != nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM entity_aliases WHERE project_id = ? AND entity_id = ? AND normalized_alias = ?`, projectID, sourceID, normalized); err != nil {
			return "", 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO entity_aliases(project_id, entity_id, alias, normalized_alias) VALUES (?, ?, ?, ?)`, projectID, targetID, stored, normalized); err != nil {
			return "", 0, err
		}
		moved++
		if err := resolutionRewrite(ctx, tx, projectID, eventID, "alias", sourceID+":"+normalized, targetID+":"+normalized, "moved", `{}`); err != nil {
			return "", 0, err
		}
	}
	selected := make(map[string]bool, len(split.RelationIDs))
	for _, id := range split.RelationIDs {
		selected[id] = true
	}
	if len(selected) != 0 {
		count, err := rewriteRelations(ctx, tx, projectID, eventID, sourceID, targetID, selected, event)
		if err != nil {
			return "", 0, err
		}
		moved += count
	}
	for _, selectedLink := range split.MemoryLinks {
		var evidence sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT evidence_id FROM memory_entity_links WHERE project_id = ? AND memory_id = ? AND entity_id = ? AND role = ?`, projectID, selectedLink.MemoryID, sourceID, selectedLink.Role).Scan(&evidence); err != nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO memory_entity_links(project_id, memory_id, entity_id, role, evidence_id) VALUES (?, ?, ?, ?, ?)`, projectID, selectedLink.MemoryID, targetID, selectedLink.Role, evidence); err != nil {
			return "", 0, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_entity_links WHERE project_id = ? AND memory_id = ? AND entity_id = ? AND role = ?`, projectID, selectedLink.MemoryID, sourceID, selectedLink.Role); err != nil {
			return "", 0, err
		}
		for _, action := range []struct{ entity, action string }{{sourceID, "closed"}, {targetID, "created"}} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO memory_entity_link_history(project_id, event_id, memory_id, entity_id, role, evidence_id, action, occurred_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, projectID, eventID, selectedLink.MemoryID, action.entity, selectedLink.Role, evidence, action.action, timestamp(event.OccurredAt)); err != nil {
				return "", 0, err
			}
		}
		moved++
	}
	if moved != 0 {
		if err := successorEntityVersion(ctx, tx, projectID, sourceID, eventID, event); err != nil {
			return "", 0, err
		}
		if !newTarget {
			if err := successorEntityVersion(ctx, tx, projectID, targetID, eventID, event); err != nil {
				return "", 0, err
			}
		} else if err := copyCurrentAliasesToVersion(ctx, tx, projectID, targetID); err != nil {
			return "", 0, err
		}
	}
	return targetID, moved, nil
}

func successorEntityVersion(ctx context.Context, tx *sql.Tx, projectID, entityID, eventID string, event domain.AuditEvent) error {
	var version int
	var key, normalized, display, attributes, status string
	if err := tx.QueryRowContext(ctx, `SELECT version, canonical_key, normalized_key, display_name, attributes_json, status FROM entity_versions WHERE project_id = ? AND entity_id = ? AND valid_until IS NULL`, projectID, entityID).Scan(&version, &key, &normalized, &display, &attributes, &status); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entity_versions SET valid_until = ? WHERE project_id = ? AND entity_id = ? AND version = ?`, timestamp(event.OccurredAt), projectID, entityID, version); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO entity_versions(project_id, entity_id, version, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, projectID, entityID, version+1, key, normalized, display, attributes, status, timestamp(event.OccurredAt), timestamp(event.OccurredAt)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entities SET valid_from = ?, valid_until = NULL WHERE project_id = ? AND id = ?`, timestamp(event.OccurredAt), projectID, entityID); err != nil {
		return err
	}
	if err := copyCurrentAliasesToVersion(ctx, tx, projectID, entityID); err != nil {
		return err
	}
	return resolutionRewrite(ctx, tx, projectID, eventID, "entity_version", entityID+":"+fmt.Sprint(version), entityID+":"+fmt.Sprint(version+1), "successor", `{}`)
}

func copyCurrentAliasesToVersion(ctx context.Context, tx *sql.Tx, projectID, entityID string) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO entity_version_aliases(project_id, entity_id, version, alias, normalized_alias) SELECT a.project_id, a.entity_id, v.version, a.alias, a.normalized_alias FROM entity_aliases a JOIN entity_versions v ON v.project_id = a.project_id AND v.entity_id = a.entity_id AND v.valid_until IS NULL WHERE a.project_id = ? AND a.entity_id = ?`, projectID, entityID)
	return err
}

func rewriteRelations(ctx context.Context, tx *sql.Tx, projectID, eventID, sourceID, targetID string, selected map[string]bool, event domain.AuditEvent) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, source_entity_id, target_entity_id, predicate, COALESCE(ontology_predicate, ''), confidence FROM graph_relations WHERE project_id = ? AND (source_entity_id = ? OR target_entity_id = ?) AND status = 'active' AND valid_until IS NULL ORDER BY id`, projectID, sourceID, sourceID)
	if err != nil {
		return 0, err
	}
	var relations []relationRewrite
	for rows.Next() {
		var relation relationRewrite
		if err := rows.Scan(&relation.id, &relation.source, &relation.target, &relation.predicate, &relation.ontology, &relation.confidence); err != nil {
			rows.Close()
			return 0, err
		}
		if selected == nil || selected[relation.id] {
			relations = append(relations, relation)
		}
	}
	rows.Close()
	for index, relation := range relations {
		if _, err := tx.ExecContext(ctx, `UPDATE graph_relations SET status = 'invalidated', valid_until = ? WHERE project_id = ? AND id = ?`, timestamp(event.OccurredAt), projectID, relation.id); err != nil {
			return 0, err
		}
		newSource, newTarget := relation.source, relation.target
		if newSource == sourceID {
			newSource = targetID
		}
		if newTarget == sourceID {
			newTarget = targetID
		}
		if newSource == newTarget {
			if err := resolutionRewrite(ctx, tx, projectID, eventID, "relation", relation.id, "", "self_edge", `{}`); err != nil {
				return 0, err
			}
			continue
		}
		var duplicate string
		predicate := relation.ontology
		if predicate == "" {
			predicate = relation.predicate
		}
		err := tx.QueryRowContext(ctx, `SELECT id FROM graph_relations WHERE project_id = ? AND source_entity_id = ? AND target_entity_id = ? AND COALESCE(ontology_predicate, predicate) = ? AND status = 'active' AND valid_until IS NULL LIMIT 1`, projectID, newSource, newTarget, predicate).Scan(&duplicate)
		if err == nil {
			if err := resolutionRewrite(ctx, tx, projectID, eventID, "relation", relation.id, duplicate, "duplicate", `{}`); err != nil {
				return 0, err
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		newID := eventID + "-r-" + fmt.Sprint(index+1)
		if _, err := tx.ExecContext(ctx, `INSERT INTO graph_relations(project_id, id, source_entity_id, target_entity_id, predicate, ontology_predicate, status, confidence, valid_from, created_at) VALUES (?, ?, ?, ?, ?, ?, 'active', ?, ?, ?)`, projectID, newID, newSource, newTarget, relation.predicate, nullString(relation.ontology), relation.confidence, timestamp(event.OccurredAt), timestamp(event.OccurredAt)); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO relation_evidence(project_id, relation_id, evidence_id) SELECT project_id, ?, evidence_id FROM relation_evidence WHERE project_id = ? AND relation_id = ?`, newID, projectID, relation.id); err != nil {
			return 0, err
		}
		if err := resolutionRewrite(ctx, tx, projectID, eventID, "relation", relation.id, newID, "successor", `{}`); err != nil {
			return 0, err
		}
	}
	return len(relations), nil
}

func entityAliases(ctx context.Context, tx *sql.Tx, projectID, entityID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT alias FROM entity_aliases WHERE project_id = ? AND entity_id = ? ORDER BY normalized_alias`, projectID, entityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func resolutionRewrite(ctx context.Context, tx *sql.Tx, projectID, eventID, objectType, predecessorID, successorID, disposition, detail string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO entity_resolution_rewrites(project_id, event_id, object_type, predecessor_id, successor_id, disposition, detail_json) VALUES (?, ?, ?, ?, ?, ?, ?)`, projectID, eventID, objectType, predecessorID, nullString(successorID), disposition, detail)
	return err
}

func (d *Database) PersistExtraction(ctx context.Context, authorizedProjectID string, memory domain.Memory, record domain.ExtractionRecord, result domain.ExtractionResult, event domain.AuditEvent) error {
	if authorizedProjectID != memory.ProjectID || authorizedProjectID != record.ProjectID {
		return domain.NewError(domain.ErrorPermissionDenied, errors.New("project authorization mismatch"))
	}
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		var status string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM memories WHERE project_id = ? AND id = ?`, authorizedProjectID, memory.ID).Scan(&status); err != nil || status != "active" {
			return domain.NewError(domain.ErrorFailedPrecondition, errors.New("memory is missing or not committed"))
		}
		if err := rejectHeldMutation(ctx, tx, authorizedProjectID, []string{memory.ID}, nil); err != nil {
			return err
		}
		refs := make(map[string]string, len(result.Entities))
		for _, extracted := range result.Entities {
			allowed, builtIn, err := ontologyAllowed(ctx, tx, authorizedProjectID, "entity", extracted.Type)
			if err != nil {
				return err
			}
			if !allowed {
				return domain.NewError(domain.ErrorInvalidArgument, errors.New("extracted entity type is not governed"))
			}
			key := extractedKey(extracted)
			var entityID string
			err = tx.QueryRowContext(ctx, `SELECT id FROM entities WHERE project_id = ? AND COALESCE(ontology_type, type) = ? AND normalized_key = ?`, authorizedProjectID, extracted.Type, normalizeSearchValue(key)).Scan(&entityID)
			if errors.Is(err, sql.ErrNoRows) {
				entityID = record.ID + "-e-" + extracted.Ref
				legacy := extracted.Type
				if !builtIn || extracted.Type == "dependency" {
					legacy = "entity"
				}
				attributes := extracted.Attributes
				if len(attributes) == 0 {
					attributes = json.RawMessage(`{}`)
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO entities(project_id, id, type, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, created_at, ontology_type) VALUES (?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?)`, authorizedProjectID, entityID, legacy, key, normalizeSearchValue(key), extracted.Name, string(attributes), timestamp(record.CreatedAt), timestamp(record.CreatedAt), extracted.Type); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO entity_versions(project_id, entity_id, version, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, created_at) VALUES (?, ?, 1, ?, ?, ?, ?, 'active', ?, ?)`, authorizedProjectID, entityID, key, normalizeSearchValue(key), extracted.Name, string(attributes), timestamp(record.CreatedAt), timestamp(record.CreatedAt)); err != nil {
					return err
				}
			} else if err != nil {
				return err
			} else if err := rejectHeldMutation(ctx, tx, authorizedProjectID, nil, []string{entityID}); err != nil {
				return err
			}
			refs[extracted.Ref] = entityID
			for _, alias := range extracted.Aliases {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO entity_aliases(project_id, entity_id, alias, normalized_alias) VALUES (?, ?, ?, ?)`, authorizedProjectID, entityID, alias, normalizeSearchValue(alias)); err != nil {
					return err
				}
			}
			if err := copyCurrentAliasesToVersion(ctx, tx, authorizedProjectID, entityID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO memory_entity_links(project_id, memory_id, entity_id, role) VALUES (?, ?, ?, 'context')`, authorizedProjectID, memory.ID, entityID); err != nil {
				return err
			}
		}
		for index, relation := range result.Relations {
			allowed, builtIn, err := ontologyAllowed(ctx, tx, authorizedProjectID, "relation", relation.Predicate)
			if err != nil {
				return err
			}
			if !allowed {
				return domain.NewError(domain.ErrorInvalidArgument, errors.New("extracted relation type is not governed"))
			}
			legacy := relation.Predicate
			if !builtIn {
				legacy = "related_to"
			}
			var existingID string
			err = tx.QueryRowContext(ctx, `SELECT id FROM graph_relations WHERE project_id = ? AND source_entity_id = ? AND target_entity_id = ? AND COALESCE(ontology_predicate, predicate) = ? AND status = 'active' AND valid_until IS NULL LIMIT 1`, authorizedProjectID, refs[relation.SourceRef], refs[relation.TargetRef], relation.Predicate).Scan(&existingID)
			if err == nil {
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO graph_relations(project_id, id, source_entity_id, target_entity_id, predicate, status, confidence, valid_from, created_at, ontology_predicate) VALUES (?, ?, ?, ?, ?, 'active', ?, ?, ?, ?)`, authorizedProjectID, record.ID+"-r-"+string(rune('a'+index)), refs[relation.SourceRef], refs[relation.TargetRef], legacy, relation.Confidence, timestamp(record.CreatedAt), timestamp(record.CreatedAt), relation.Predicate); err != nil {
				return err
			}
		}
		for index, trait := range result.Traits {
			steps, _ := json.Marshal(trait.Steps)
			prerequisites, _ := json.Marshal(trait.Prerequisites)
			evidence, _ := json.Marshal(trait.Evidence)
			warning, penalty := trait.Warning, trait.Penalty
			if trait.Kind == "negative" && penalty == 0 {
				penalty = .5
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO scoped_memory_traits(project_id, id, memory_id, kind, state, trigger_text, steps_json, prerequisites_json, evidence_json, penalty, warning, created_at, statement_text, updated_at) VALUES (?, ?, ?, ?, 'tentative', ?, ?, ?, ?, ?, ?, ?, ?, ?)`, authorizedProjectID, record.ID+"-t-"+fmt.Sprint(index+1), memory.ID, trait.Kind, trait.Trigger, string(steps), string(prerequisites), string(evidence), penalty, warning, timestamp(record.CreatedAt), trait.Statement, timestamp(record.CreatedAt)); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO extraction_runs(project_id, id, memory_id, provider, model, prompt_version, schema_version, result_hash, created_at, memory_version, idempotency_key) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, authorizedProjectID, record.ID, memory.ID, record.Provider, record.Model, record.PromptVersion, record.SchemaVersion, record.ResultHash, timestamp(record.CreatedAt), record.MemoryVersion, record.IdempotencyKey); err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
}

func (d *Database) ExtractionByKey(ctx context.Context, projectID, memoryID string, memoryVersion int, provider, model, promptVersion, schemaVersion, key string) (domain.ExtractionRecord, error) {
	var record domain.ExtractionRecord
	var created string
	err := d.db.QueryRowContext(ctx, `SELECT id, result_hash, created_at FROM extraction_runs WHERE project_id = ? AND memory_id = ? AND memory_version = ? AND provider = ? AND model = ? AND prompt_version = ? AND schema_version = ? AND idempotency_key = ?`, projectID, memoryID, memoryVersion, provider, model, promptVersion, schemaVersion, key).Scan(&record.ID, &record.ResultHash, &created)
	if err != nil {
		return record, notFound(err, "extraction")
	}
	record.ProjectID, record.MemoryID, record.MemoryVersion = projectID, memoryID, memoryVersion
	record.Provider, record.Model, record.PromptVersion, record.SchemaVersion, record.IdempotencyKey = provider, model, promptVersion, schemaVersion, key
	record.CreatedAt = parseTime(created)
	return record, nil
}

func (d *Database) ListTraits(ctx context.Context, projectID, memoryID string) ([]domain.MemoryTrait, error) {
	query := `SELECT id, project_id, memory_id, kind, statement_text, state, scope_type, scope_key, trigger_text, steps_json, prerequisites_json, evidence_json, penalty, warning, COALESCE(superseded_by_id, ''), created_at, updated_at FROM scoped_memory_traits WHERE project_id = ?`
	args := []any{projectID}
	if memoryID != "" {
		query += ` AND memory_id = ?`
		args = append(args, memoryID)
	}
	query += ` ORDER BY CASE scope_type WHEN 'symbol' THEN 0 WHEN 'file' THEN 1 WHEN 'repository' THEN 2 ELSE 3 END, updated_at DESC, id`
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []domain.MemoryTrait
	for rows.Next() {
		var item domain.MemoryTrait
		var steps, prerequisites, evidence, created, updated string
		if err := rows.Scan(&item.ID, &item.ProjectID, &item.MemoryID, &item.Kind, &item.Statement, &item.State, &item.ScopeType, &item.ScopeKey, &item.Trigger, &steps, &prerequisites, &evidence, &item.Penalty, &item.Warning, &item.SupersededByID, &created, &updated); err != nil {
			return nil, err
		}
		// A corrupt trait payload must not fail the whole list; report and
		// continue with the current nil-empty values.
		if err := json.Unmarshal([]byte(steps), &item.Steps); err != nil {
			slog.Default().Warn("trait steps are not valid JSON; skipped", "project_id", projectID, "memory_id", item.MemoryID, "trait_id", item.ID)
		}
		if err := json.Unmarshal([]byte(prerequisites), &item.Prerequisites); err != nil {
			slog.Default().Warn("trait prerequisites are not valid JSON; skipped", "project_id", projectID, "memory_id", item.MemoryID, "trait_id", item.ID)
		}
		if err := json.Unmarshal([]byte(evidence), &item.Evidence); err != nil {
			slog.Default().Warn("trait evidence is not valid JSON; skipped", "project_id", projectID, "memory_id", item.MemoryID, "trait_id", item.ID)
		}
		item.CreatedAt, item.UpdatedAt = parseTime(created), parseTime(updated)
		result = append(result, item)
	}
	return result, rows.Err()
}

func (d *Database) TransitionTrait(ctx context.Context, projectID, traitID, action, successorID string, event domain.AuditEvent) (domain.MemoryTrait, error) {
	toState := map[string]string{"verify": "verified", "reject": "rejected", "stale": "stale", "supersede": "superseded"}[action]
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		var fromState, memoryID string
		if err := tx.QueryRowContext(ctx, `SELECT state, memory_id FROM scoped_memory_traits WHERE project_id = ? AND id = ?`, projectID, traitID).Scan(&fromState, &memoryID); err != nil {
			return notFound(err, "trait")
		}
		if action == "reject" || action == "stale" || action == "supersede" {
			if err := rejectHeldMutation(ctx, tx, projectID, []string{memoryID}, nil); err != nil {
				return err
			}
		}
		if fromState == "rejected" || fromState == "superseded" {
			return domain.NewError(domain.ErrorFailedPrecondition, errors.New("trait is terminal"))
		}
		if action == "supersede" {
			var successorState string
			if successorID == traitID || tx.QueryRowContext(ctx, `SELECT state FROM scoped_memory_traits WHERE project_id = ? AND id = ? AND state IN ('tentative', 'verified') AND superseded_by_id IS NULL`, projectID, successorID).Scan(&successorState) != nil {
				return domain.NewError(domain.ErrorInvalidArgument, errors.New("valid superseding trait is required"))
			}
			var successorOf int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scoped_memory_traits WHERE project_id = ? AND superseded_by_id = ?`, projectID, traitID).Scan(&successorOf); err != nil {
				return err
			}
			if successorOf != 0 {
				return domain.NewError(domain.ErrorFailedPrecondition, errors.New("trait supersession chains cannot be extended"))
			}
		}
		if action == "verify" {
			var conflicts int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scoped_memory_traits current JOIN scoped_memory_traits other ON other.project_id = current.project_id AND other.id <> current.id AND other.kind = current.kind AND other.scope_type = current.scope_type AND other.scope_key = current.scope_key AND lower(trim(other.statement_text)) <> lower(trim(current.statement_text)) AND other.state = 'verified' WHERE current.project_id = ? AND current.id = ?`, projectID, traitID).Scan(&conflicts); err != nil {
				return err
			}
			if conflicts != 0 {
				toState = "conflicted"
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE scoped_memory_traits SET state = ?, superseded_by_id = ?, updated_at = ? WHERE project_id = ? AND id = ?`, toState, nullString(successorID), timestamp(event.OccurredAt), projectID, traitID); err != nil {
			return err
		}
		var sequence int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(sequence), 0) + 1 FROM trait_history WHERE project_id = ? AND trait_id = ?`, projectID, traitID).Scan(&sequence); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO trait_history(project_id, trait_id, sequence, from_state, to_state, superseded_by_id, occurred_at, actor_type, actor_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, projectID, traitID, sequence, fromState, toState, nullString(successorID), timestamp(event.OccurredAt), event.ActorType, nullString(event.ActorID)); err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
	if err != nil {
		return domain.MemoryTrait{}, err
	}
	items, err := d.ListTraits(ctx, projectID, "")
	for _, item := range items {
		if item.ID == traitID {
			return item, err
		}
	}
	return domain.MemoryTrait{}, err
}

func ontologyAllowed(ctx context.Context, tx *sql.Tx, projectID, kind, name string) (bool, bool, error) {
	var builtIn int
	err := tx.QueryRowContext(ctx, `SELECT built_in FROM ontology_types WHERE kind = ? AND name = ? AND status = 'active' AND (project_id = '' OR project_id = ?) ORDER BY built_in DESC LIMIT 1`, kind, name, projectID).Scan(&builtIn)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	return err == nil, builtIn == 1, err
}

func extractedKey(value domain.ExtractedEntity) string {
	name := value.Name
	file := value.Path
	if value.Type == "symbol" {
		name = value.Symbol
	}
	if value.Type == "error" {
		name = value.Message
	}
	return domain.CanonicalEntityKey(value.Type, name, value.Repository, file, value.Version)
}

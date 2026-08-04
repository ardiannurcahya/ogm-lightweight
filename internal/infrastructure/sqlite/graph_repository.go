package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func (d *Database) UpsertEntity(ctx context.Context, authorizedProjectID string, entity domain.Entity) (domain.Entity, error) {
	if authorizedProjectID != entity.ProjectID {
		return domain.Entity{}, domain.NewError(domain.ErrorPermissionDenied, errors.New("project authorization mismatch"))
	}
	normalized := normalizeSearchValue(entity.CanonicalKey)
	legacyType := entity.Type
	if entity.OntologyType != "" {
		legacyType = entity.OntologyType
	}
	switch legacyType {
	case "entity", "repository", "file", "symbol", "error", "test":
	default:
		legacyType = "entity"
	}
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		var existingID string
		err := tx.QueryRowContext(ctx, `SELECT id FROM entities WHERE project_id = ? AND COALESCE(ontology_type, type) = ? AND normalized_key = ?`, authorizedProjectID, entity.Type, normalized).Scan(&existingID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if existingID != "" {
			entity.ID = existingID
			if err := rejectHeldMutation(ctx, tx, authorizedProjectID, nil, []string{entity.ID}); err != nil {
				return err
			}
			var version int
			var currentFrom string
			var currentUntil sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT version, valid_from, valid_until FROM entity_versions WHERE project_id = ? AND entity_id = ? ORDER BY version DESC LIMIT 1`, authorizedProjectID, entity.ID).Scan(&version, &currentFrom, &currentUntil); err != nil {
				return err
			}
			if !entity.ValidFrom.After(parseTime(currentFrom)) || currentUntil.Valid && entity.ValidFrom.Before(parseTime(currentUntil.String)) {
				return domain.NewError(domain.ErrorConflict, errors.New("entity version must start after the current version"))
			}
			if !currentUntil.Valid {
				if _, err := tx.ExecContext(ctx, `UPDATE entity_versions SET valid_until = ? WHERE project_id = ? AND entity_id = ? AND version = ?`, timestamp(entity.ValidFrom), authorizedProjectID, entity.ID, version); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE entities SET type = ?, ontology_type = ?, canonical_key = ?, normalized_key = ?, display_name = ?, attributes_json = ?, status = 'active', valid_from = ?, valid_until = NULL WHERE project_id = ? AND id = ?`, legacyType, entity.Type, entity.CanonicalKey, normalized, entity.DisplayName, string(entity.Attributes), timestamp(entity.ValidFrom), authorizedProjectID, entity.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO entity_versions(project_id, entity_id, version, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, valid_until, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?)`, authorizedProjectID, entity.ID, version+1, entity.CanonicalKey, normalized, entity.DisplayName, string(entity.Attributes), timestamp(entity.ValidFrom), nullableTime(entity.ValidUntil), timestamp(entity.CreatedAt)); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, `INSERT INTO entities(project_id, id, type, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, valid_until, created_at, ontology_type) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, authorizedProjectID, entity.ID, legacyType, entity.CanonicalKey, normalized, entity.DisplayName, string(entity.Attributes), entity.Status, timestamp(entity.ValidFrom), nullableTime(entity.ValidUntil), timestamp(entity.CreatedAt), entity.Type); err != nil {
			return err
		} else if _, err := tx.ExecContext(ctx, `INSERT INTO entity_versions(project_id, entity_id, version, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, valid_until, created_at) VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?)`, authorizedProjectID, entity.ID, entity.CanonicalKey, normalized, entity.DisplayName, string(entity.Attributes), entity.Status, timestamp(entity.ValidFrom), nullableTime(entity.ValidUntil), timestamp(entity.CreatedAt)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM entity_aliases WHERE project_id = ? AND entity_id = ?`, authorizedProjectID, entity.ID); err != nil {
			return err
		}
		for _, alias := range entity.Aliases {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO entity_aliases(project_id, entity_id, alias, normalized_alias) VALUES (?, ?, ?, ?)`, authorizedProjectID, entity.ID, alias, normalizeSearchValue(alias)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO entity_version_aliases(project_id, entity_id, version, alias, normalized_alias) SELECT ?, ?, max(version), ?, ? FROM entity_versions WHERE project_id = ? AND entity_id = ?`, authorizedProjectID, entity.ID, alias, normalizeSearchValue(alias), authorizedProjectID, entity.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return entity, err
}

func (d *Database) CreateRelation(ctx context.Context, authorizedProjectID string, relation domain.Relation, evidence []domain.Evidence) (domain.Relation, error) {
	if authorizedProjectID != relation.ProjectID {
		return domain.Relation{}, domain.NewError(domain.ErrorPermissionDenied, errors.New("project authorization mismatch"))
	}
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		for _, entityID := range []string{relation.SourceEntityID, relation.TargetEntityID} {
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM entities WHERE project_id = ? AND id = ?`, authorizedProjectID, entityID).Scan(&count); err != nil || count != 1 {
				return domain.NewError(domain.ErrorNotFound, errors.New("entity not found"))
			}
		}
		memoryEvidence := make([]string, 0, len(evidence))
		for _, item := range evidence {
			if item.SourceType == "memory" {
				memoryEvidence = append(memoryEvidence, item.SourceID)
			}
		}
		if err := rejectHeldMutation(ctx, tx, authorizedProjectID, memoryEvidence, []string{relation.SourceEntityID, relation.TargetEntityID}); err != nil {
			return err
		}
		legacy := relation.Predicate
		switch legacy {
		case "contains", "defines", "depends_on", "imports", "calls", "tests", "fails_with", "related_to":
		default:
			legacy = "related_to"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO graph_relations(project_id, id, source_entity_id, target_entity_id, predicate, status, confidence, valid_from, valid_until, created_at, ontology_predicate) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, authorizedProjectID, relation.ID, relation.SourceEntityID, relation.TargetEntityID, legacy, relation.Status, relation.Confidence, timestamp(relation.ValidFrom), nullableTime(relation.ValidUntil), timestamp(relation.CreatedAt), relation.Predicate); err != nil {
			return err
		}
		for _, item := range evidence {
			if item.SourceType != "external" {
				table := "episodes"
				if item.SourceType == "memory" {
					table = "memories"
				}
				var count int
				query := fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE project_id = ? AND id = ?`, table)
				if err := tx.QueryRowContext(ctx, query, authorizedProjectID, item.SourceID).Scan(&count); err != nil || count != 1 {
					return domain.NewError(domain.ErrorNotFound, errors.New("evidence source not found"))
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO graph_evidence(project_id, id, source_type, source_id, locator, excerpt, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, authorizedProjectID, item.ID, item.SourceType, nullString(item.SourceID), item.Locator, item.Excerpt, timestamp(item.CreatedAt)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO relation_evidence(project_id, relation_id, evidence_id) VALUES (?, ?, ?)`, authorizedProjectID, relation.ID, item.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return relation, err
}

func (d *Database) LinkMemoryEntity(ctx context.Context, authorizedProjectID, memoryID, entityID, role, evidenceID string) error {
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		if err := rejectHeldMutation(ctx, tx, authorizedProjectID, []string{memoryID}, []string{entityID}); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO memory_entity_links(project_id, memory_id, entity_id, role, evidence_id) VALUES (?, ?, ?, ?, ?)`, authorizedProjectID, memoryID, entityID, role, nullString(evidenceID))
		return err
	})
	if err != nil {
		var domainError *domain.Error
		if errors.As(err, &domainError) {
			return err
		}
		if isConstraint(err) {
			return domain.NewError(domain.ErrorNotFound, errors.New("memory, entity, or evidence not found"))
		}
		return err
	}
	return nil
}

type traversalState struct {
	ids       []string
	entities  []domain.Entity
	relations []domain.Relation
}

type recallCandidate struct {
	exact, fts, graph float64
	exactMatches      int
}
type rankedRecallCandidate struct {
	id          string
	signals     *recallCandidate
	preliminary float64
}

func (d *Database) Traverse(ctx context.Context, query domain.GraphQuery) ([]domain.GraphPath, error) {
	if len(query.Predicates) > 8 {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("too many graph predicates"))
	}
	query = boundedGraphQuery(query)
	predicates := make(map[string]bool, len(query.Predicates))
	for _, predicate := range query.Predicates {
		predicates[predicate] = true
	}
	roots := append([]string(nil), query.EntityIDs...)
	sort.Strings(roots)
	var paths []domain.GraphPath
	for _, rootID := range roots {
		root, err := d.entityAt(ctx, query.ProjectID, rootID, query.AsOf)
		if err != nil {
			return nil, err
		}
		frontier := []traversalState{{ids: []string{rootID}, entities: []domain.Entity{root}}}
		for depth := 1; depth <= query.Depth && len(paths) < query.Limit; depth++ {
			var next []traversalState
			for _, state := range frontier {
				edges, err := d.edgesAt(ctx, query.ProjectID, state.ids[len(state.ids)-1], query.AsOf)
				if err != nil {
					return nil, err
				}
				for _, edge := range edges {
					if len(predicates) != 0 && !predicates[edge.Predicate] {
						continue
					}
					var nextID string
					if edge.SourceEntityID == state.ids[len(state.ids)-1] {
						nextID = edge.TargetEntityID
					} else {
						nextID = edge.SourceEntityID
					}
					if containsString(state.ids, nextID) {
						continue
					}
					entity, err := d.entityAt(ctx, query.ProjectID, nextID, query.AsOf)
					if err != nil {
						continue
					}
					candidate := traversalState{ids: appendCopy(state.ids, nextID), entities: appendEntity(state.entities, entity), relations: appendRelation(state.relations, edge)}
					paths = append(paths, domain.GraphPath{Entities: candidate.entities, Relations: candidate.relations})
					next = append(next, candidate)
					if len(paths) == query.Limit {
						break
					}
				}
				if len(paths) == query.Limit {
					break
				}
			}
			frontier = next
		}
	}
	return paths, nil
}

func (d *Database) Recall(ctx context.Context, query domain.RecallQuery) ([]domain.MemoryCapsule, error) {
	if len(query.Exact) > 6 {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("too many exact filters"))
	}
	query = boundedRecallQuery(query)
	candidates := make(map[string]*recallCandidate)
	for field, value := range query.Exact {
		value = normalizeSearchValue(value)
		rows, err := d.db.QueryContext(ctx, `SELECT id FROM (SELECT m.id FROM exact_search_terms t JOIN memories m ON m.project_id = t.project_id AND m.id = t.target_id WHERE t.project_id = ? AND t.target_type = 'memory' AND t.field = ? AND t.normalized_value = ? AND m.status = 'active' AND m.created_at <= ? UNION SELECT m.id FROM exact_search_terms t JOIN memory_episode_references r ON r.project_id = t.project_id AND r.episode_id = t.target_id JOIN memories m ON m.project_id = r.project_id AND m.id = r.memory_id WHERE t.project_id = ? AND t.target_type = 'episode' AND t.field = ? AND t.normalized_value = ? AND m.status = 'active' AND m.created_at <= ?) ORDER BY id LIMIT 200`, query.ProjectID, field, value, timestamp(query.AsOf), query.ProjectID, field, value, timestamp(query.AsOf))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			candidate := ensureCandidate(candidates, id)
			candidate.exact += 4
			candidate.exactMatches++
		}
		rows.Close()
	}
	if query.Text != "" {
		match := ftsMatch(query.Text)
		if match != "" {
			rows, err := d.db.QueryContext(ctx, `SELECT memory_id, bm25(memory_fts) FROM memory_fts WHERE memory_fts MATCH ? AND project_id = ? ORDER BY bm25(memory_fts), memory_id LIMIT 200`, match, query.ProjectID)
			if err != nil {
				return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid full-text query"))
			}
			for rows.Next() {
				var id string
				var rank float64
				if err := rows.Scan(&id, &rank); err != nil {
					rows.Close()
					return nil, err
				}
				ensureCandidate(candidates, id).fts = max(ensureCandidate(candidates, id).fts, bm25Score(rank))
			}
			rows.Close()
			rows, err = d.db.QueryContext(ctx, `SELECT DISTINCT r.memory_id FROM episode_fts f JOIN memory_episode_references r ON r.project_id = f.project_id AND r.episode_id = f.episode_id JOIN memories m ON m.project_id = r.project_id AND m.id = r.memory_id WHERE episode_fts MATCH ? AND f.project_id = ? AND m.status = 'active' AND m.created_at <= ? ORDER BY r.memory_id LIMIT 200`, match, query.ProjectID, timestamp(query.AsOf))
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return nil, err
				}
				ensureCandidate(candidates, id).fts = max(ensureCandidate(candidates, id).fts, 2.5)
			}
			rows.Close()
		}
	}
	if query.EntityKey != "" {
		rows, err := d.db.QueryContext(ctx, `SELECT DISTINCT l.memory_id FROM entity_versions v LEFT JOIN entity_version_aliases a ON a.project_id = v.project_id AND a.entity_id = v.entity_id AND a.version = v.version JOIN memory_entity_links l ON l.project_id = v.project_id AND l.entity_id = v.entity_id JOIN memories m ON m.project_id = l.project_id AND m.id = l.memory_id WHERE v.project_id = ? AND (v.normalized_key = ? OR a.normalized_alias = ?) AND v.status = 'active' AND v.valid_from <= ? AND (v.valid_until IS NULL OR v.valid_until > ?) AND m.status = 'active' AND m.created_at <= ? ORDER BY l.memory_id LIMIT 200`, query.ProjectID, normalizeSearchValue(query.EntityKey), normalizeSearchValue(query.EntityKey), timestamp(query.AsOf), timestamp(query.AsOf), timestamp(query.AsOf))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			ensureCandidate(candidates, id).graph = 2
		}
		rows.Close()
	}
	precap := make([]rankedRecallCandidate, 0, len(candidates))
	for id, signals := range candidates {
		if len(query.Exact) != 0 && signals.exactMatches != len(query.Exact) {
			continue
		}
		precap = append(precap, rankedRecallCandidate{id: id, signals: signals, preliminary: signals.exact + signals.fts + signals.graph})
	}
	sort.Slice(precap, func(i, j int) bool {
		if precap[i].preliminary != precap[j].preliminary {
			return precap[i].preliminary > precap[j].preliminary
		}
		return precap[i].id < precap[j].id
	})
	if capLimit := min(len(precap), max(query.Limit*4, 40)); len(precap) > capLimit {
		precap = precap[:capLimit]
	}
	result := make([]domain.MemoryCapsule, 0, min(len(precap), query.Limit))
	for _, candidate := range precap {
		id, signals := candidate.id, candidate.signals
		capsule, err := d.capsule(ctx, query.ProjectID, id, query.AsOf, signals.exact, signals.fts, signals.graph)
		if err == nil {
			result = append(result, capsule)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Score.Total != result[j].Score.Total {
			return result[i].Score.Total > result[j].Score.Total
		}
		if !result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].CreatedAt.After(result[j].CreatedAt)
		}
		return result[i].MemoryID < result[j].MemoryID
	})
	if len(result) > query.Limit {
		result = result[:query.Limit]
	}
	return result, nil
}

func (d *Database) RebuildSearch(ctx context.Context, authorizedProjectID string) (int, int, error) {
	memories, episodes := 0, 0
	err := d.WithinTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_fts WHERE project_id = ?`, authorizedProjectID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM episode_fts WHERE project_id = ?`, authorizedProjectID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM exact_search_terms WHERE project_id = ?`, authorizedProjectID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_fts(project_id, memory_id, body) SELECT project_id, id, type || ' ' || content_json FROM memories WHERE project_id = ? AND status = 'active'`, authorizedProjectID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO episode_fts(project_id, episode_id, body) SELECT project_id, id, kind || ' ' || observation_json || ' ' || metadata_json FROM episodes WHERE project_id = ?`, authorizedProjectID); err != nil {
			return err
		}
		if err := rebuildExactTerms(ctx, tx, authorizedProjectID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM memories WHERE project_id = ? AND status = 'active'`, authorizedProjectID).Scan(&memories); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM episodes WHERE project_id = ?`, authorizedProjectID).Scan(&episodes)
	})
	return memories, episodes, err
}

func (d *Database) capsule(ctx context.Context, projectID, id string, asOf time.Time, exact, fts, graph float64) (domain.MemoryCapsule, error) {
	var capsule domain.MemoryCapsule
	var content, created string
	if err := d.db.QueryRowContext(ctx, `SELECT id, type, content_json, confidence, status, created_at FROM memories WHERE project_id = ? AND id = ? AND status = 'active' AND created_at <= ?`, projectID, id, timestamp(asOf)).Scan(&capsule.MemoryID, &capsule.Type, &content, &capsule.Confidence, &capsule.Status, &created); err != nil {
		return capsule, err
	}
	capsule.Content, capsule.CreatedAt = json.RawMessage(content), parseTime(created)
	var object map[string]any
	if err := json.Unmarshal(capsule.Content, &object); err != nil {
		// One corrupt row must not 500 a whole recall list: report and
		// continue with the current nil-map empty values.
		slog.Default().Warn("memory content is not a JSON object; recall summary unavailable", "project_id", projectID, "memory_id", id)
	}
	capsule.Summary = firstString(object, "summary", "decision", "finding", "name", "subject")
	capsule.RootCause = firstString(object, "root_cause")
	capsule.Solution = firstString(object, "solution", "fix")
	capsule.FailedAttempts = object["failed_attempts"]
	if value, ok := object["verification"]; ok {
		capsule.Verification = value
	} else if value, ok := object["verified"]; ok {
		capsule.Verification = value
	}
	rows, err := d.db.QueryContext(ctx, `SELECT v.entity_id, COALESCE(e.ontology_type, e.type), v.canonical_key, v.display_name, v.attributes_json, v.status, v.valid_from, v.valid_until, v.created_at, COALESCE(l.evidence_id, '') FROM memory_entity_links l JOIN entities e ON e.project_id = l.project_id AND e.id = l.entity_id JOIN entity_versions v ON v.project_id = e.project_id AND v.entity_id = e.id WHERE l.project_id = ? AND l.memory_id = ? AND v.status = 'active' AND v.valid_from <= ? AND (v.valid_until IS NULL OR v.valid_until > ?) ORDER BY COALESCE(e.ontology_type, e.type), v.normalized_key, v.entity_id LIMIT 20`, projectID, id, timestamp(asOf), timestamp(asOf))
	if err != nil {
		return capsule, err
	}
	for rows.Next() {
		var entity domain.Entity
		var attributes, validFrom, createdAt string
		var validUntil sql.NullString
		var evidenceID string
		if err := rows.Scan(&entity.ID, &entity.Type, &entity.CanonicalKey, &entity.DisplayName, &attributes, &entity.Status, &validFrom, &validUntil, &createdAt, &evidenceID); err != nil {
			rows.Close()
			return capsule, err
		}
		entity.ProjectID, entity.Attributes, entity.ValidFrom, entity.CreatedAt = projectID, json.RawMessage(attributes), parseTime(validFrom), parseTime(createdAt)
		if validUntil.Valid {
			value := parseTime(validUntil.String)
			entity.ValidUntil = &value
		}
		capsule.Entities = append(capsule.Entities, entity)
		if evidenceID != "" {
			capsule.ProvenanceIDs = append(capsule.ProvenanceIDs, evidenceID)
		}
	}
	rows.Close()
	for _, entity := range capsule.Entities {
		paths, pathErr := d.Traverse(ctx, domain.GraphQuery{ProjectID: projectID, EntityIDs: []string{entity.ID}, Depth: 1, Limit: 5, AsOf: asOf})
		if pathErr == nil {
			capsule.Paths = append(capsule.Paths, paths...)
		}
		if len(capsule.Paths) >= 10 {
			capsule.Paths = capsule.Paths[:10]
			break
		}
	}
	rows, err = d.db.QueryContext(ctx, `SELECT episode_id FROM memory_episode_references WHERE project_id = ? AND memory_id = ? ORDER BY episode_id LIMIT 100`, projectID, id)
	if err != nil {
		return capsule, err
	}
	for rows.Next() {
		var evidenceID string
		if err := rows.Scan(&evidenceID); err != nil {
			rows.Close()
			return capsule, err
		}
		capsule.ProvenanceIDs = append(capsule.ProvenanceIDs, evidenceID)
	}
	rows.Close()
	sort.Strings(capsule.ProvenanceIDs)
	capsule.ProvenanceIDs = uniqueStrings(capsule.ProvenanceIDs)
	traitRows, err := d.db.QueryContext(ctx, `SELECT id, kind, statement_text, state, scope_type, scope_key, trigger_text, steps_json, prerequisites_json, evidence_json, penalty, warning, created_at, updated_at FROM scoped_memory_traits WHERE project_id = ? AND memory_id = ? AND state IN ('verified', 'tentative', 'conflicted') ORDER BY CASE scope_type WHEN 'symbol' THEN 0 WHEN 'file' THEN 1 WHEN 'repository' THEN 2 ELSE 3 END, CASE state WHEN 'verified' THEN 0 ELSE 1 END, updated_at DESC, id LIMIT 20`, projectID, id)
	if err != nil {
		return capsule, err
	}
	negativePenalty := 0.0
	for traitRows.Next() {
		var item domain.MemoryTrait
		var steps, prerequisites, evidence, createdAt, updatedAt string
		if err := traitRows.Scan(&item.ID, &item.Kind, &item.Statement, &item.State, &item.ScopeType, &item.ScopeKey, &item.Trigger, &steps, &prerequisites, &evidence, &item.Penalty, &item.Warning, &createdAt, &updatedAt); err != nil {
			traitRows.Close()
			return capsule, err
		}
		item.ProjectID, item.MemoryID = projectID, id
		item.CreatedAt, item.UpdatedAt = parseTime(createdAt), parseTime(updatedAt)
		if err := json.Unmarshal([]byte(steps), &item.Steps); err != nil {
			// Keep reads safe: one corrupt trait row must not fail the whole capsule.
			slog.Default().Warn("trait steps are not valid JSON; skipped", "project_id", projectID, "memory_id", id, "trait_id", item.ID)
		}
		if err := json.Unmarshal([]byte(prerequisites), &item.Prerequisites); err != nil {
			slog.Default().Warn("trait prerequisites are not valid JSON; skipped", "project_id", projectID, "memory_id", id, "trait_id", item.ID)
		}
		if err := json.Unmarshal([]byte(evidence), &item.Evidence); err != nil {
			slog.Default().Warn("trait evidence is not valid JSON; skipped", "project_id", projectID, "memory_id", id, "trait_id", item.ID)
		}
		if item.Kind == "negative" {
			capsule.Warnings = append(capsule.Warnings, item.Warning)
			negativePenalty += item.Penalty
			capsule.Solution = ""
		}
		capsule.Traits = append(capsule.Traits, item)
	}
	traitRows.Close()
	contextBoost := min(0.5, float64(len(capsule.Entities))*.1)
	capsule.Score = domain.ScoreExplanation{Exact: exact, FTS: fts, Graph: graph, Status: 1, Confidence: capsule.Confidence, Context: contextBoost, Invalid: min(2, negativePenalty)}
	capsule.Score.Total = exact + fts + graph + capsule.Score.Status + capsule.Score.Confidence + contextBoost - capsule.Score.Invalid
	return capsule, nil
}

func (d *Database) entityAt(ctx context.Context, projectID, id string, asOf time.Time) (domain.Entity, error) {
	var entity domain.Entity
	var attributes, validFrom, createdAt string
	var validUntil sql.NullString
	err := d.db.QueryRowContext(ctx, `SELECT v.entity_id, v.project_id, COALESCE(e.ontology_type, e.type), v.canonical_key, v.display_name, v.attributes_json, v.status, v.valid_from, v.valid_until, v.created_at FROM entity_versions v JOIN entities e ON e.project_id = v.project_id AND e.id = v.entity_id WHERE v.project_id = ? AND v.entity_id = ? AND v.status = 'active' AND v.valid_from <= ? AND (v.valid_until IS NULL OR v.valid_until > ?) ORDER BY v.version DESC LIMIT 1`, projectID, id, timestamp(asOf), timestamp(asOf)).Scan(&entity.ID, &entity.ProjectID, &entity.Type, &entity.CanonicalKey, &entity.DisplayName, &attributes, &entity.Status, &validFrom, &validUntil, &createdAt)
	if err != nil {
		return entity, notFound(err, "entity")
	}
	entity.Attributes, entity.ValidFrom, entity.CreatedAt = json.RawMessage(attributes), parseTime(validFrom), parseTime(createdAt)
	if validUntil.Valid {
		value := parseTime(validUntil.String)
		entity.ValidUntil = &value
	}
	aliasRows, aliasErr := d.db.QueryContext(ctx, `SELECT a.alias FROM entity_version_aliases a JOIN entity_versions v ON v.project_id = a.project_id AND v.entity_id = a.entity_id AND v.version = a.version WHERE a.project_id = ? AND a.entity_id = ? AND v.valid_from <= ? AND (v.valid_until IS NULL OR v.valid_until > ?) ORDER BY a.normalized_alias`, projectID, id, timestamp(asOf), timestamp(asOf))
	if aliasErr != nil {
		return entity, aliasErr
	}
	defer aliasRows.Close()
	for aliasRows.Next() {
		var alias string
		if err := aliasRows.Scan(&alias); err != nil {
			return entity, err
		}
		entity.Aliases = append(entity.Aliases, alias)
	}
	return entity, nil
}

func (d *Database) edgesAt(ctx context.Context, projectID, entityID string, asOf time.Time) ([]domain.Relation, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT id, source_entity_id, target_entity_id, COALESCE(ontology_predicate, predicate), status, confidence, valid_from, valid_until, created_at FROM graph_relations WHERE project_id = ? AND (source_entity_id = ? OR target_entity_id = ?) AND status = 'active' AND valid_from <= ? AND (valid_until IS NULL OR valid_until > ?) ORDER BY COALESCE(ontology_predicate, predicate), source_entity_id, target_entity_id, id`, projectID, entityID, entityID, timestamp(asOf), timestamp(asOf))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var relations []domain.Relation
	for rows.Next() {
		var relation domain.Relation
		var validFrom, createdAt string
		var validUntil sql.NullString
		if err := rows.Scan(&relation.ID, &relation.SourceEntityID, &relation.TargetEntityID, &relation.Predicate, &relation.Status, &relation.Confidence, &validFrom, &validUntil, &createdAt); err != nil {
			return nil, err
		}
		relation.ProjectID, relation.ValidFrom, relation.CreatedAt = projectID, parseTime(validFrom), parseTime(createdAt)
		if validUntil.Valid {
			value := parseTime(validUntil.String)
			relation.ValidUntil = &value
		}
		evidenceRows, err := d.db.QueryContext(ctx, `SELECT evidence_id FROM relation_evidence WHERE project_id = ? AND relation_id = ? ORDER BY evidence_id`, projectID, relation.ID)
		if err != nil {
			return nil, err
		}
		for evidenceRows.Next() {
			var id string
			if err := evidenceRows.Scan(&id); err != nil {
				evidenceRows.Close()
				return nil, err
			}
			relation.EvidenceIDs = append(relation.EvidenceIDs, id)
		}
		evidenceRows.Close()
		relations = append(relations, relation)
	}
	return relations, rows.Err()
}

func nullableTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return timestamp(*value)
}
func normalizeSearchValue(value string) string {
	// Deliberately no Unicode canonical normalization; callers and persisted
	// terms share Go case folding and Unicode whitespace collapsing exactly.
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
}

func bm25Score(rank float64) float64 {
	// FTS5 BM25 is lower-is-better and normally negative. This bounded mapping
	// preserves every distinct rank while making better ranks score higher.
	return 4 - math.Atan(rank)/math.Pi
}

func boundedGraphQuery(query domain.GraphQuery) domain.GraphQuery {
	query.Depth = min(max(query.Depth, 1), 2)
	query.Limit = min(max(query.Limit, 1), 100)
	if len(query.EntityIDs) > 20 {
		query.EntityIDs = query.EntityIDs[:20]
	}
	if query.AsOf.IsZero() {
		query.AsOf = time.Now().UTC()
	}
	return query
}

func boundedRecallQuery(query domain.RecallQuery) domain.RecallQuery {
	query.Limit = min(max(query.Limit, 1), 100)
	if query.AsOf.IsZero() {
		query.AsOf = time.Now().UTC()
	}
	return query
}
func containsString(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}
func appendCopy(values []string, value string) []string {
	result := append([]string(nil), values...)
	return append(result, value)
}
func appendEntity(values []domain.Entity, value domain.Entity) []domain.Entity {
	result := append([]domain.Entity(nil), values...)
	return append(result, value)
}
func appendRelation(values []domain.Relation, value domain.Relation) []domain.Relation {
	result := append([]domain.Relation(nil), values...)
	return append(result, value)
}
func ensureCandidate(values map[string]*recallCandidate, id string) *recallCandidate {
	if values[id] == nil {
		values[id] = &recallCandidate{}
	}
	return values[id]
}
func firstString(object map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := object[key].(string); ok {
			return value
		}
	}
	return ""
}
func uniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	result := values[:1]
	for _, value := range values[1:] {
		if value != result[len(result)-1] {
			result = append(result, value)
		}
	}
	return result
}
func ftsMatch(value string) string {
	fields := strings.Fields(value)
	result := make([]string, 0, min(len(fields), 20))
	for _, field := range fields {
		// Split on underscores to match FTS5 unicode61 tokenizer behavior
		parts := strings.Split(field, "_")
		for _, part := range parts {
			part = strings.ReplaceAll(part, `"`, `""`)
			if part != "" {
				result = append(result, `"`+part+`"`)
			}
			if len(result) == 20 {
				break
			}
		}
		if len(result) == 20 {
			break
		}
	}
	return strings.Join(result, " AND ")
}

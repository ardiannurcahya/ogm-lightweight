package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

type exactTerm struct {
	field string
	value string
}

func exactTermsForMemory(memory domain.Memory) []exactTerm {
	if memory.Status != "active" {
		return nil
	}
	var content map[string]any
	if json.Unmarshal(memory.Content, &content) != nil {
		return nil
	}
	terms := exactTermsFromObject(content, []string{"error", "repository", "file", "symbol", "dependency"})
	if tags, ok := content["tags"].([]any); ok {
		for _, item := range tags {
			if value, ok := item.(string); ok {
				terms = appendNormalizedTerm(terms, "tag", value)
			}
		}
	}
	return terms
}

func exactTermsForEpisode(episode domain.Episode) []exactTerm {
	terms := []exactTerm{}
	for field, value := range map[string]string{
		"repository": episode.Metadata.Repository,
		"file":       episode.Metadata.File,
		"symbol":     episode.Metadata.Symbol,
		"dependency": episode.Metadata.Dependency,
	} {
		terms = appendNormalizedTerm(terms, field, value)
	}
	var observation map[string]any
	if json.Unmarshal(episode.Observation, &observation) == nil {
		if value, ok := observation["error"].(string); ok {
			terms = appendNormalizedTerm(terms, "error", value)
		}
	}
	return terms
}

func exactTermsFromObject(object map[string]any, fields []string) []exactTerm {
	var terms []exactTerm
	for _, field := range fields {
		if value, ok := object[field].(string); ok {
			terms = appendNormalizedTerm(terms, field, value)
		}
	}
	return terms
}

func appendNormalizedTerm(terms []exactTerm, field, value string) []exactTerm {
	value = normalizeSearchValue(value)
	if value == "" {
		return terms
	}
	return append(terms, exactTerm{field: field, value: value})
}

func replaceExactTerms(ctx context.Context, tx *sql.Tx, projectID, targetType, targetID string, terms []exactTerm) error {
	if targetType != "memory" && targetType != "episode" || len(terms) > 100 {
		return domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid exact search terms"))
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM exact_search_terms WHERE project_id = ? AND target_type = ? AND target_id = ?`, projectID, targetType, targetID); err != nil {
		return err
	}
	for _, term := range terms {
		if len(term.value) > 2048 {
			return domain.NewError(domain.ErrorInvalidArgument, errors.New("exact search term is too large"))
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO exact_search_terms(project_id, target_type, target_id, field, normalized_value) VALUES (?, ?, ?, ?, ?)`, projectID, targetType, targetID, term.field, term.value); err != nil {
			return err
		}
	}
	return nil
}

func rebuildExactTerms(ctx context.Context, tx *sql.Tx, projectID string) error {
	memoryRows, err := tx.QueryContext(ctx, `SELECT id, content_json FROM memories WHERE project_id = ? AND status = 'active' ORDER BY id`, projectID)
	if err != nil {
		return err
	}
	for memoryRows.Next() {
		var memory domain.Memory
		var content string
		if err := memoryRows.Scan(&memory.ID, &content); err != nil {
			memoryRows.Close()
			return err
		}
		memory.ProjectID, memory.Status, memory.Content = projectID, "active", json.RawMessage(content)
		if err := replaceExactTerms(ctx, tx, projectID, "memory", memory.ID, exactTermsForMemory(memory)); err != nil {
			memoryRows.Close()
			return err
		}
	}
	if err := memoryRows.Close(); err != nil {
		return err
	}

	episodeRows, err := tx.QueryContext(ctx, `SELECT id, observation_json, metadata_json FROM episodes WHERE project_id = ? ORDER BY id`, projectID)
	if err != nil {
		return err
	}
	defer episodeRows.Close()
	for episodeRows.Next() {
		var episode domain.Episode
		var observation, metadata string
		if err := episodeRows.Scan(&episode.ID, &observation, &metadata); err != nil {
			return err
		}
		episode.Observation = json.RawMessage(observation)
		if err := json.Unmarshal([]byte(metadata), &episode.Metadata); err != nil {
			return err
		}
		if err := replaceExactTerms(ctx, tx, projectID, "episode", episode.ID, exactTermsForEpisode(episode)); err != nil {
			return err
		}
	}
	return episodeRows.Err()
}

func (d *Database) synchronizeExactTerms(ctx context.Context) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, `SELECT normalization_version FROM exact_search_index_state WHERE singleton = 1`).Scan(&version); err != nil {
			return err
		}
		if version >= 1 {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM exact_search_terms`); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id FROM projects ORDER BY id`)
		if err != nil {
			return err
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
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE exact_search_index_state SET normalization_version = 1 WHERE singleton = 1`)
		return err
	})
}

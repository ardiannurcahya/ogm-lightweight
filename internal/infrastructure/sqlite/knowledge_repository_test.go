package sqlite

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func TestExtractionPersistenceUsesAPICanonicalRepositoryKey(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := time.Date(2026, 7, 23, 12, 0, 0, 0, time.UTC)
	seedKnowledgeProject(t, database, "canonical-project", now)
	memory := domain.Memory{ID: "canonical-memory", ProjectID: "canonical-project"}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, created_at, updated_at, created_by_type) VALUES (?, ?, 'custom', '{}', ?, .5, 'active', 1, ?, ?, ?, 'test')`, memory.ID, memory.ProjectID, strings.Repeat("a", 64), memory.ID, timestamp(now), timestamp(now)); err != nil {
		t.Fatal(err)
	}
	record := domain.ExtractionRecord{ID: "canonical-run", ProjectID: memory.ProjectID, MemoryID: memory.ID, Provider: "test", Model: "test", PromptVersion: "1", SchemaVersion: "1", MemoryVersion: 1, IdempotencyKey: "canonical", ResultHash: strings.Repeat("b", 64), CreatedAt: now}
	remote := "repository:git@GitHub.com:Owner/Repo.git/"
	result := domain.ExtractionResult{Entities: []domain.ExtractedEntity{{Ref: "repo", Type: "repository", Name: remote}}, Relations: []domain.ExtractedRelation{}, Traits: []domain.ExtractedTrait{}}
	event := domain.AuditEvent{ProjectID: memory.ProjectID, ActorType: "system", Action: "memory.extract", TargetType: "memory", TargetID: memory.ID, OccurredAt: now}
	if err := database.PersistExtraction(ctx, memory.ProjectID, memory, record, result, event); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := database.db.QueryRowContext(ctx, `SELECT canonical_key FROM entities WHERE project_id = ?`, memory.ProjectID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	want := application.CanonicalEntityKey("repository", remote, "", "", "")
	if stored != want || stored != "repository:github.com/owner/repo" {
		t.Fatalf("persisted canonical key = %q, API key = %q", stored, want)
	}
}

func TestResolutionCandidatesPrioritizeExactAliasBeforeCap(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := time.Date(2026, 7, 23, 12, 0, 0, 0, time.UTC)
	seedKnowledgeProject(t, database, "alias-project", now)
	for index := 0; index < 51; index++ {
		id := fmt.Sprintf("entity-%02d", index)
		key := fmt.Sprintf("repository:example.test/%02d", index)
		if _, err := database.db.ExecContext(ctx, `INSERT INTO entities(project_id, id, type, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, created_at) VALUES ('alias-project', ?, 'repository', ?, ?, ?, '{}', 'active', ?, ?)`, id, key, normalizeSearchValue(key), id, timestamp(now), timestamp(now)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO entity_aliases(project_id, entity_id, alias, normalized_alias) VALUES ('alias-project', 'entity-50', 'exact alias', 'exact alias')`); err != nil {
		t.Fatal(err)
	}
	items, err := database.ResolutionCandidates(ctx, "alias-project", "repository", "exact alias")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 50 || items[0].ID != "entity-50" {
		t.Fatalf("alias candidate was capped out: first=%+v count=%d", items[0], len(items))
	}
}

func TestTraitSupersessionRequiresLiveSuccessorAndRejectsChains(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := time.Date(2026, 7, 23, 12, 0, 0, 0, time.UTC)
	seedKnowledgeProject(t, database, "trait-project", now)
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, created_at, updated_at, created_by_type) VALUES ('trait-memory', 'trait-project', 'custom', '{}', ?, .5, 'active', 1, 'trait-memory', ?, ?, 'test')`, strings.Repeat("c", 64), timestamp(now), timestamp(now)); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ id, state string }{{"old", "tentative"}, {"live", "verified"}, {"rejected", "rejected"}, {"next", "tentative"}} {
		if _, err := database.db.ExecContext(ctx, `INSERT INTO scoped_memory_traits(project_id, id, memory_id, kind, state, created_at, statement_text, updated_at) VALUES ('trait-project', ?, 'trait-memory', 'preference', ?, ?, ?, ?)`, item.id, item.state, timestamp(now), item.id, timestamp(now)); err != nil {
			t.Fatal(err)
		}
	}
	event := func(id string) domain.AuditEvent {
		return domain.AuditEvent{ProjectID: "trait-project", ActorType: "system", Action: "trait.supersede", TargetType: "trait", TargetID: id, OccurredAt: now.Add(time.Minute)}
	}
	if _, err := database.TransitionTrait(ctx, "trait-project", "next", "supersede", "rejected", event("next")); repositoryErrorCode(err) != domain.ErrorInvalidArgument {
		t.Fatalf("terminal successor error = %v", err)
	}
	if _, err := database.TransitionTrait(ctx, "trait-project", "old", "supersede", "live", event("old")); err != nil {
		t.Fatal(err)
	}
	if _, err := database.TransitionTrait(ctx, "trait-project", "live", "supersede", "next", event("live")); repositoryErrorCode(err) != domain.ErrorFailedPrecondition {
		t.Fatalf("supersession chain extension error = %v", err)
	}
	if _, err := database.TransitionTrait(ctx, "trait-project", "next", "supersede", "old", event("next")); repositoryErrorCode(err) != domain.ErrorInvalidArgument {
		t.Fatalf("superseded successor chain error = %v", err)
	}
}

func seedKnowledgeProject(t *testing.T, database *Database, projectID string, now time.Time) {
	t.Helper()
	ctx := context.Background()
	userID := projectID + "-user"
	if _, err := database.db.ExecContext(ctx, `INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES (?, ?, 'x', 1, ?)`, userID, userID+"@example.test", timestamp(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO projects(id, name, created_by, created_at) VALUES (?, ?, ?, ?)`, projectID, projectID, userID, timestamp(now)); err != nil {
		t.Fatal(err)
	}
}

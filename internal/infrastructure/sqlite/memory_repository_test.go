package sqlite

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func TestHardDeleteRemovesLineageContentAndLogicalDetail(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := timestamp(time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC))
	seed := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES ('u', 'u@example.test', 'hash', 1, ?)`, []any{now}},
		{`INSERT INTO projects(id, name, created_by, created_at) VALUES ('p', 'project', 'u', ?)`, []any{now}},
		{`INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, created_at, updated_at, created_by_type, created_by_id) VALUES ('m1', 'p', 'fact', ?, ?, .5, 'superseded', 1, 'm1', ?, ?, 'user', 'u')`, []any{`{"subject":"delete-marker","value":"sensitive-memory-content"}`, strings.Repeat("a", 64), now, now}},
		{`INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, supersedes_id, created_at, updated_at, created_by_type, created_by_id) VALUES ('m2', 'p', 'fact', ?, ?, .6, 'active', 2, 'm1', 'm1', ?, ?, 'user', 'u')`, []any{`{"subject":"delete-marker","value":"replacement-sensitive-content"}`, strings.Repeat("b", 64), now, now}},
		{`INSERT INTO memory_feedback(id, project_id, memory_id, kind, detail_json, created_at, actor_type, actor_id) VALUES ('f', 'p', 'm1', 'correct', ?, ?, 'user', 'u')`, []any{`{"note":"sensitive-memory-content"}`, now}},
		{`INSERT INTO memory_history(project_id, memory_id, action, occurred_at, actor_type, actor_id) VALUES ('p', 'm1', 'correct', ?, 'user', 'u')`, []any{now}},
	}
	for _, statement := range seed {
		if _, err := database.db.ExecContext(ctx, statement.query, statement.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	event := domain.AuditEvent{ProjectID: "p", ActorType: "user", ActorID: "u", Action: "memory.hard_delete", TargetType: "memory", TargetID: "m1", OccurredAt: parseTime(now)}
	if err := database.HardDeleteMemory(ctx, "p", "m1", event); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"memories", "memory_feedback", "memory_history", "memory_relationships", "memory_mutations"} {
		var count int
		if err := database.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE project_id = 'p'`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s retained %d lineage rows", table, count)
		}
	}
	var logical string
	if err := database.db.QueryRowContext(ctx, `SELECT group_concat(content_json, '') FROM memories`).Scan(&logical); err == nil && strings.Contains(logical, "sensitive-memory-content") {
		t.Fatal("logical database retained deleted content")
	}
}

func TestHardDeleteCheckpointNormalPathCompletesWithoutFailingDelete(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := timestamp(time.Now())
	if _, err := database.db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,is_admin,created_at) VALUES ('cp-user','checkpoint@example.test','x',1,?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO projects(id,name,created_by,created_at) VALUES ('cp-project','checkpoint','cp-user',?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('cp-memory','cp-project','fact','{}',?,.5,'active',1,'cp-memory',?,?,'system')`, strings.Repeat("8", 64), now, now); err != nil {
		t.Fatal(err)
	}
	event := domain.AuditEvent{ProjectID: "cp-project", ActorType: "user", ActorID: "cp-user", Action: "memory.hard_delete", TargetType: "memory", TargetID: "cp-memory", OccurredAt: parseTime(now)}
	if err := database.HardDeleteMemory(ctx, "cp-project", "cp-memory", event); err != nil {
		t.Fatalf("HardDeleteMemory() error = %v", err)
	}
	var count int
	if err := database.db.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE project_id='cp-project'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("memories remaining=%d error=%v", count, err)
	}
}

func TestHardDeleteRemovesLineageGraphEvidenceWithoutOrphans(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := "2026-07-22T12:00:00Z"
	statements := []string{
		`INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES ('graph-user', 'graph-delete@example.test', 'hash', 1, '` + now + `')`,
		`INSERT INTO projects(id, name, created_by, created_at) VALUES ('graph-project', 'project', 'graph-user', '` + now + `')`,
		`INSERT INTO episodes(id, project_id, kind, observation_json, metadata_json, content_hash, observed_at, created_at, created_by_type) VALUES ('graph-episode', 'graph-project', 'error', '{"error":"private excerpt"}', '{}', '` + strings.Repeat("a", 64) + `', '` + now + `', '` + now + `', 'test')`,
		`INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, created_at, updated_at, created_by_type) VALUES ('graph-memory', 'graph-project', 'custom', '{"summary":"private lineage"}', '` + strings.Repeat("b", 64) + `', .5, 'active', 1, 'graph-memory', '` + now + `', '` + now + `', 'test')`,
		`INSERT INTO memory_episode_references(project_id, memory_id, episode_id, purpose) VALUES ('graph-project', 'graph-memory', 'graph-episode', 'evidence')`,
		`INSERT INTO entities(project_id, id, type, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, created_at) VALUES ('graph-project', 'entity-a', 'repository', 'a', 'a', 'a', '{}', 'active', '` + now + `', '` + now + `')`,
		`INSERT INTO entities(project_id, id, type, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, created_at) VALUES ('graph-project', 'entity-b', 'file', 'b', 'b', 'b', '{}', 'active', '` + now + `', '` + now + `')`,
		`INSERT INTO graph_relations(project_id, id, source_entity_id, target_entity_id, predicate, status, confidence, valid_from, created_at) VALUES ('graph-project', 'relation', 'entity-a', 'entity-b', 'contains', 'active', 1, '` + now + `', '` + now + `')`,
		`INSERT INTO graph_evidence(project_id, id, source_type, source_id, locator, excerpt, created_at) VALUES ('graph-project', 'memory-evidence', 'memory', 'graph-memory', 'memory', 'private memory excerpt', '` + now + `')`,
		`INSERT INTO graph_evidence(project_id, id, source_type, source_id, locator, excerpt, created_at) VALUES ('graph-project', 'episode-evidence', 'episode', 'graph-episode', 'episode', 'private episode excerpt', '` + now + `')`,
		`INSERT INTO relation_evidence(project_id, relation_id, evidence_id) VALUES ('graph-project', 'relation', 'memory-evidence')`,
		`INSERT INTO relation_evidence(project_id, relation_id, evidence_id) VALUES ('graph-project', 'relation', 'episode-evidence')`,
	}
	for _, statement := range statements {
		if _, err := database.db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("seed graph deletion: %v", err)
		}
	}
	event := domain.AuditEvent{ProjectID: "graph-project", ActorType: "user", ActorID: "graph-user", Action: "memory.hard_delete", TargetType: "memory", TargetID: "graph-memory", OccurredAt: parseTime(now)}
	if err := database.HardDeleteMemory(ctx, "graph-project", "graph-memory", event); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"graph_evidence", "relation_evidence", "memory_entity_links"} {
		var count int
		if err := database.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE project_id = 'graph-project'`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s retained %d graph evidence rows", table, count)
		}
	}
	if err := database.IntegrityCheck(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestImmutableFieldTriggersAllowOnlyLifecycleUpdates(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := timestamp(time.Now())
	for _, statement := range []string{
		`INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES ('u', 'u@example.test', 'hash', 1, '` + now + `')`,
		`INSERT INTO projects(id, name, created_by, created_at) VALUES ('p', 'project', 'u', '` + now + `')`,
		`INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, created_at, updated_at, created_by_type) VALUES ('m', 'p', 'custom', '{"value":1}', '` + strings.Repeat("a", 64) + `', .5, 'active', 1, 'm', '` + now + `', '` + now + `', 'user')`,
	} {
		if _, err := database.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.db.ExecContext(ctx, `UPDATE memories SET content_json = '{"value":2}' WHERE id = 'm'`); err == nil {
		t.Fatal("immutable content update succeeded")
	}
	if _, err := database.db.ExecContext(ctx, `UPDATE memories SET confidence = .7, status = 'archived', updated_at = ? WHERE id = 'm'`, now); err != nil {
		t.Fatalf("lifecycle update: %v", err)
	}
}

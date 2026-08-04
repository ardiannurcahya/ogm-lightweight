package sqlite

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func TestBM25ScorePreservesLowerIsBetterOrdering(t *testing.T) {
	better, middle, worse := bm25Score(-2), bm25Score(-1), bm25Score(0)
	if !(better > middle && middle > worse) {
		t.Fatalf("BM25 scores = %v, %v, %v", better, middle, worse)
	}
}

func TestRecallUsesStableIDTieBreakAndResultCap(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	if _, err := database.db.ExecContext(ctx, `INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES ('tie-user', 'tie@example.com', 'x', 1, '2026-07-22T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO projects(id, name, created_by, created_at) VALUES ('tie-project', 'tie', 'tie-user', '2026-07-22T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"memory-b", "memory-a", "memory-c"} {
		if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, created_at, updated_at, created_by_type) VALUES (?, 'tie-project', 'custom', '{"summary":"stable ranking token"}', printf('%064d', 1), 0.5, 'active', 1, ?, '2026-07-22T00:00:00Z', '2026-07-22T00:00:00Z', 'test')`, id, id); err != nil {
			t.Fatal(err)
		}
	}
	results, err := database.Recall(ctx, domain.RecallQuery{ProjectID: "tie-project", Text: "stable ranking token", Limit: 2, AsOf: time.Date(2026, 7, 23, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].MemoryID != "memory-a" || results[1].MemoryID != "memory-b" {
		t.Fatalf("tie-break results = %+v", results)
	}
}

func TestRecallOrdersStrongerBM25MatchFirst(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := "2026-07-22T00:00:00Z"
	for _, statement := range []string{
		`INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES ('rank-user', 'rank@example.com', 'x', 1, '` + now + `')`,
		`INSERT INTO projects(id, name, created_by, created_at) VALUES ('rank-project', 'rank', 'rank-user', '` + now + `')`,
		`INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, created_at, updated_at, created_by_type) VALUES ('strong', 'rank-project', 'custom', '{"summary":"needle needle needle needle"}', '` + strings.Repeat("a", 64) + `', .5, 'active', 1, 'strong', '` + now + `', '` + now + `', 'system')`,
		`INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, created_at, updated_at, created_by_type) VALUES ('weak', 'rank-project', 'custom', '{"summary":"needle with several unrelated filler words"}', '` + strings.Repeat("b", 64) + `', .5, 'active', 1, 'weak', '` + now + `', '` + now + `', 'system')`,
	} {
		if _, err := database.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	results, err := database.Recall(ctx, domain.RecallQuery{ProjectID: "rank-project", Text: "needle", Limit: 2, AsOf: parseTime(now).Add(time.Hour)})
	if err != nil || len(results) != 2 || results[0].MemoryID != "strong" || results[0].Score.FTS <= results[1].Score.FTS {
		t.Fatalf("BM25 expected order = %+v, %v", results, err)
	}
}

func TestExactRecallNormalizesWhitespaceAndExcludesInactiveBeforeCapAndRebuild(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := "2026-07-22T00:00:00Z"
	if _, err := database.db.ExecContext(ctx, `INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES ('exact-user', 'exact@example.com', 'x', 1, ?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO projects(id, name, created_by, created_at) VALUES ('exact-project', 'exact', 'exact-user', ?)`, now); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 205; index++ {
		id := fmt.Sprintf("inactive-%03d", index)
		if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, created_at, updated_at, created_by_type) VALUES (?, 'exact-project', 'custom', '{"repository":"OGM   Lightweight"}', ?, .5, 'active', 1, ?, ?, ?, 'test')`, id, strings.Repeat("a", 64), id, now, now); err != nil {
			t.Fatal(err)
		}
		if _, err := database.db.ExecContext(ctx, `UPDATE memories SET status = 'archived', updated_at = ? WHERE project_id = 'exact-project' AND id = ?`, now, id); err != nil {
			t.Fatal(err)
		}
	}
	active := domain.Memory{ID: "zz-active", ProjectID: "exact-project", Type: "custom", Content: []byte(`{"repository":"OGM\t Lightweight"}`), ContentHash: strings.Repeat("b", 64), Confidence: .5, Status: "active", Version: 1, RootID: "zz-active", CreatedAt: parseTime(now), UpdatedAt: parseTime(now), CreatedByType: "system"}
	if _, _, err := database.CreateMemory(ctx, active.ProjectID, active, nil, domain.AuditEvent{ProjectID: active.ProjectID, ActorType: "system", Action: "memory.commit", TargetType: "memory", TargetID: active.ID, OccurredAt: active.CreatedAt}); err != nil {
		t.Fatal(err)
	}
	assertExact := func(stage string) {
		results, err := database.Recall(ctx, domain.RecallQuery{ProjectID: active.ProjectID, Exact: map[string]string{"repository": normalizeSearchValue("  ogm\n lightweight ")}, Limit: 1, AsOf: parseTime(now).Add(time.Hour)})
		if err != nil || len(results) != 1 || results[0].MemoryID != active.ID {
			t.Fatalf("%s exact recall = %+v, %v", stage, results, err)
		}
	}
	assertExact("transition")
	if _, _, err := database.RebuildSearch(ctx, active.ProjectID); err != nil {
		t.Fatal(err)
	}
	assertExact("rebuild")
}

func TestCapsuleToleratesCorruptMemoryContentWarnsAndContinues(t *testing.T) {
	database := initializedTestDatabase(t)
	ctx := context.Background()
	now := timestamp(time.Now())
	if _, err := database.db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,is_admin,created_at) VALUES ('cap-user','cap@example.test','x',1,?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO projects(id,name,created_by,created_at) VALUES ('cap-project','cap','cap-user',?)`, now); err != nil {
		t.Fatal(err)
	}
	// Array content is legal per the schema CHECK (json_valid) but is not an
	// object, so decoding into the summary map fails and must degrade to the
	// current nil-safe empty values instead of failing the recall list.
	if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id,project_id,type,content_json,content_hash,confidence,status,version,root_id,created_at,updated_at,created_by_type) VALUES ('cap-memory','cap-project','custom','[1,2]',?,.5,'active',1,'cap-memory',?,?,'system')`, strings.Repeat("7", 64), now, now); err != nil {
		t.Fatal(err)
	}

	var captures []string
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&slogSink{add: func(text string) { captures = append(captures, text) }}, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })

	capsule, err := database.capsule(ctx, "cap-project", "cap-memory", time.Now().UTC(), 4, 0, 0)
	if err != nil {
		t.Fatalf("capsule() error = %v", err)
	}
	if capsule.MemoryID != "cap-memory" || capsule.Summary != "" || capsule.RootCause != "" {
		t.Fatalf("capsule = %+v, want empty summary values on corrupt content", capsule)
	}
	if len(captures) != 1 || !strings.Contains(captures[0], "not a JSON object") {
		t.Fatalf("captured warnings = %v, want memory content warn", captures)
	}
}

type slogSink struct {
	add func(string)
}

func (s *slogSink) Write(data []byte) (int, error) {
	s.add(string(data))
	return len(data), nil
}

func TestRepositoryBoundsQueriesFromNonApplicationCallers(t *testing.T) {
	database := initializedTestDatabase(t)
	predicates := make([]string, 9)
	if _, err := database.Traverse(context.Background(), domain.GraphQuery{ProjectID: "project", EntityIDs: []string{"root"}, Predicates: predicates}); repositoryErrorCode(err) != domain.ErrorInvalidArgument {
		t.Fatalf("predicate bound error = %v", err)
	}
	exact := make(map[string]string, 7)
	for index := 0; index < 7; index++ {
		exact[fmt.Sprint(index)] = "value"
	}
	if _, err := database.Recall(context.Background(), domain.RecallQuery{ProjectID: "project", Exact: exact}); repositoryErrorCode(err) != domain.ErrorInvalidArgument {
		t.Fatalf("exact bound error = %v", err)
	}
}

func repositoryErrorCode(err error) domain.ErrorCode {
	var typed *domain.Error
	if errors.As(err, &typed) {
		return typed.Code()
	}
	return ""
}

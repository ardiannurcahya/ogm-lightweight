package sqlite

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

// The benchmark is intentionally small and deterministic so it can run on a VPS.
func BenchmarkDeterministicRecall(b *testing.B) {
	ctx := context.Background()
	database, err := Open(ctx, filepath.Join(b.TempDir(), "recall-benchmark.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = database.Close() })
	if err := database.Initialize(ctx, true); err != nil {
		b.Fatal(err)
	}
	project := "benchmark-project"
	if _, err := database.db.ExecContext(ctx, `INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES ('benchmark-user', 'benchmark@example.com', 'x', 1, '2026-07-22T00:00:00Z')`); err != nil {
		b.Fatal(err)
	}
	if _, err := database.db.ExecContext(ctx, `INSERT INTO projects(id, name, created_by, created_at) VALUES (?, 'benchmark', 'benchmark-user', '2026-07-22T00:00:00Z')`, project); err != nil {
		b.Fatal(err)
	}
	for index := 0; index < 8; index++ {
		content, _ := json.Marshal(map[string]any{"summary": "sqlite deterministic retrieval", "repository": "repo", "tags": []string{"benchmark"}, "index": index})
		if _, err := database.db.ExecContext(ctx, `INSERT INTO memories(id, project_id, type, content_json, content_hash, confidence, status, version, root_id, created_at, updated_at, created_by_type) VALUES (?, ?, 'fact', ?, printf('%064d', ?), 0.8, 'active', 1, ?, '2026-07-22T00:00:00Z', '2026-07-22T00:00:00Z', 'test')`, newBenchmarkID(index), project, string(content), index, newBenchmarkID(index)); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for range b.N {
		if _, err := database.Recall(ctx, domain.RecallQuery{ProjectID: project, Text: "sqlite deterministic", Limit: 5, AsOf: time.Date(2026, 7, 22, 1, 0, 0, 0, time.UTC)}); err != nil {
			b.Fatal(err)
		}
	}
}

func newBenchmarkID(index int) string { return "benchmark-memory-" + string(rune('a'+index)) }

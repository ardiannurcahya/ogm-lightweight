package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
)

func BenchmarkRecall_10K(b *testing.B) {
	ctx := context.Background()
	database := setupBenchDB(b, ctx)
	defer database.Close()
	security, userID := setupBenchSecurity(b, ctx, database)
	actor := application.Principal{Kind: "user", ID: userID, UserID: userID, Admin: true}
	mem := application.NewMemory(database, security)
	graph := application.NewGraph(database, security)

	projectID := "bench-project"
	createBenchProject(b, ctx, database, projectID, userID)

	for i := 0; i < 1000; i++ {
		obsJSON := map[string]any{
			"error":   fmt.Sprintf("error-code-%d", i%50),
			"summary": fmt.Sprintf("Benchmark memory about topic %d with keywords sqlite database performance", i),
			"repo":    fmt.Sprintf("repo-%d", i%20),
			"file":    fmt.Sprintf("file-%d.go", i%100),
			"symbol":  fmt.Sprintf("Func%d", i%80),
		}
		obsBytes, _ := json.Marshal(obsJSON)
		_, _, err := mem.CreateEpisode(ctx, actor, application.CreateEpisodeInput{
			ProjectID:      projectID,
			Kind:           "observation",
			Observation:    json.RawMessage(obsBytes),
			ObservedAt:     time.Now().UTC().Add(-time.Duration(i) * time.Minute),
			IdempotencyKey: fmt.Sprintf("bench-ep-%d", i),
		})
		if err != nil {
			b.Fatalf("seed episode %d: %v", i, err)
		}
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := graph.Recall(ctx, actor, domain.RecallQuery{
			ProjectID: projectID, Text: "sqlite database performance", Limit: 10,
		})
		if err != nil {
			b.Fatalf("recall: %v", err)
		}
	}
}

func BenchmarkRecall_Exact(b *testing.B) {
	ctx := context.Background()
	database := setupBenchDB(b, ctx)
	defer database.Close()
	security, userID := setupBenchSecurity(b, ctx, database)
	actor := application.Principal{Kind: "user", ID: userID, UserID: userID, Admin: true}
	mem := application.NewMemory(database, security)
	graph := application.NewGraph(database, security)

	projectID := "bench-exact"
	createBenchProject(b, ctx, database, projectID, userID)

	for i := 0; i < 500; i++ {
		obsJSON := map[string]any{"error": fmt.Sprintf("SQLITE_BUSY-%d", i%10), "repo": fmt.Sprintf("repo-%d", i%5)}
		obsBytes, _ := json.Marshal(obsJSON)
		_, _, err := mem.CreateEpisode(ctx, actor, application.CreateEpisodeInput{
			ProjectID: projectID, Kind: "observation", Observation: json.RawMessage(obsBytes),
			ObservedAt: time.Now().UTC().Add(-time.Duration(i) * time.Minute), IdempotencyKey: fmt.Sprintf("exact-ep-%d", i),
		})
		if err != nil {
			b.Fatalf("seed: %v", err)
		}
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := graph.Recall(ctx, actor, domain.RecallQuery{
			ProjectID: projectID, Exact: map[string]string{"error": "error-code-5", "repository": "repo-2"}, Limit: 10,
		})
		if err != nil {
			b.Fatalf("recall: %v", err)
		}
	}
}

func BenchmarkCommit(b *testing.B) {
	ctx := context.Background()
	database := setupBenchDB(b, ctx)
	defer database.Close()
	security, userID := setupBenchSecurity(b, ctx, database)
	actor := application.Principal{Kind: "user", ID: userID, UserID: userID, Admin: true}
	mem := application.NewMemory(database, security)

	projectID := "bench-commit"
	createBenchProject(b, ctx, database, projectID, userID)

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		content, _ := json.Marshal(map[string]any{"summary": fmt.Sprintf("Memory %d", i)})
		_, _, err := mem.Commit(ctx, actor, application.CommitMemoryInput{
			ProjectID: projectID, Type: "bugfix", Content: json.RawMessage(content),
			Confidence: 0.9, IdempotencyKey: fmt.Sprintf("commit-%d", i),
		})
		if err != nil {
			b.Fatalf("commit: %v", err)
		}
	}
}

func BenchmarkObserve(b *testing.B) {
	ctx := context.Background()
	database := setupBenchDB(b, ctx)
	defer database.Close()
	security, userID := setupBenchSecurity(b, ctx, database)
	actor := application.Principal{Kind: "user", ID: userID, UserID: userID, Admin: true}
	mem := application.NewMemory(database, security)

	projectID := "bench-observe"
	createBenchProject(b, ctx, database, projectID, userID)

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		obs, _ := json.Marshal(map[string]any{"text": fmt.Sprintf("Observation %d", i)})
		_, _, err := mem.CreateEpisode(ctx, actor, application.CreateEpisodeInput{
			ProjectID: projectID, Kind: "observation", Observation: json.RawMessage(obs),
			ObservedAt: time.Now().UTC(), IdempotencyKey: fmt.Sprintf("observe-%d", i),
		})
		if err != nil {
			b.Fatalf("observe: %v", err)
		}
	}
}

func TestPerformanceReport(t *testing.T) {
	artifactsDir := os.Getenv("ARTIFACTS_DIR")
	if artifactsDir == "" {
		artifactsDir = "artifacts"
	}
	os.MkdirAll(artifactsDir, 0o755)
	report := fmt.Sprintf(`=== ogm-lightweight Performance Report ===
Date: %s

Run benchmarks with:
  go test -bench='BenchmarkRecall|BenchmarkCommit|BenchmarkObserve' -benchmem -count=3 ./internal/eval/
`, time.Now().Format("2006-01-02 15:04:05"))
	reportPath := filepath.Join(artifactsDir, "eval-performance-report.txt")
	os.WriteFile(reportPath, []byte(report), 0o644)
	t.Logf("Report template: %s", reportPath)
}

func setupBenchDB(b *testing.B, ctx context.Context) *storesqlite.Database {
	dir := b.TempDir()
	database, err := storesqlite.Open(ctx, filepath.Join(dir, "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	if err := database.Initialize(ctx, true); err != nil {
		b.Fatal(err)
	}
	if err := database.Ready(ctx); err != nil {
		b.Fatal(err)
	}
	return database
}

func setupBenchSecurity(b *testing.B, ctx context.Context, db *storesqlite.Database) (*application.Security, string) {
	mgr, _ := auth.NewTokenManager("test", strings.Repeat("k", 32), time.Hour)
	sec := application.NewSecurity(db, mgr, 24*time.Hour, 60, 10)
	user, err := sec.BootstrapAdmin(ctx, "admin@bench.com", "long-test-password-123")
	if err != nil {
		b.Fatal(err)
	}
	return sec, user.ID
}

func createBenchProject(b *testing.B, ctx context.Context, db *storesqlite.Database, id, userID string) {
	if err := db.CreateProject(ctx, domain.Project{
		ID: id, Name: "Bench", CreatedBy: userID, CreatedAt: time.Now().UTC(),
	}, domain.Membership{
		ProjectID: id, UserID: userID, Role: domain.RoleOwner, CreatedAt: time.Now().UTC(),
	}, domain.AuditEvent{
		ProjectID: id, ActorType: "user", ActorID: userID,
		Action: "project.create", TargetType: "project", TargetID: id, OccurredAt: time.Now().UTC(),
	}); err != nil {
		b.Fatal(err)
	}
}

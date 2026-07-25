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

type locomoConversation struct {
	SampleID     string                          `json:"sample_id"`
	QA           []locomoQA                      `json:"qa"`
	Conversation map[string]any                  `json:"conversation"`
	Observation  map[string]any                  `json:"observation"`
}

type locomoQA struct {
	Question string   `json:"question"`
	Answer   any      `json:"answer"`
	Category int      `json:"category"`
	Evidence []string `json:"evidence"`
}

func TestLoCoMoRecallQuality(t *testing.T) {
	dataset := loadLoCoMo(t)
	if len(dataset) == 0 {
		t.Skip("LoCoMo dataset not found")
	}

	ctx := context.Background()
	database := setupTestDB(t, ctx)
	defer database.Close()

	security, userID := setupSecurity(t, ctx, database)
	t.Logf("Bootstrapped admin user ID: %s", userID)
	actor := application.Principal{Kind: "user", ID: userID, UserID: userID, Admin: true}
	mem := application.NewMemory(database, security)
	graph := application.NewGraph(database, security)

	// Seed conversations as memories
	episodeMap := make(map[string]string) // "D1:3" -> episode_id
	memoryCount := 0
	for _, conv := range dataset {
		projectID := "proj-" + conv.SampleID
		createTestProject(t, ctx, database, projectID, userID)

		// Extract sessions
		for key, val := range conv.Conversation {
			if !strings.HasPrefix(key, "session_") || strings.HasSuffix(key, "_date_time") {
				continue
			}
			sessionNum := strings.TrimPrefix(key, "session_")
			turns, ok := val.([]any)
			if !ok {
				continue
			}
			for turnIdx, turn := range turns {
				turnMap, ok := turn.(map[string]any)
				if !ok {
					continue
				}
				text, _ := turnMap["text"].(string)
				speaker, _ := turnMap["speaker"].(string)
				diaID := fmt.Sprintf("D%s:%d", sessionNum, turnIdx+1)

				obsJSON := map[string]any{
					"text":    text,
					"speaker": speaker,
					"session": sessionNum,
				}
				obsBytes, _ := json.Marshal(obsJSON)

				episodeID := fmt.Sprintf("ep-%s-%s-%d", conv.SampleID, sessionNum, turnIdx)
				ep, _, err := mem.CreateEpisode(ctx, actor, application.CreateEpisodeInput{
					ProjectID:      projectID,
					Kind:           "observation",
					Observation:    json.RawMessage(obsBytes),
					ObservedAt:     time.Now().UTC(),
					IdempotencyKey: "idem-" + episodeID,
				})
				if err != nil {
					continue
				}
				// Commit episode as memory so it becomes searchable
				memContent, _ := json.Marshal(map[string]any{
					"text":    text,
					"speaker": speaker,
					"session": sessionNum,
				})
				memRecord, _, commitErr := mem.Commit(ctx, actor, application.CommitMemoryInput{
					ProjectID:      projectID,
					Type:           "custom",
					Content:        json.RawMessage(memContent),
					Confidence:     1.0,
					References:     []domain.EpisodeReference{{EpisodeID: ep.ID, Purpose: "source"}},
					IdempotencyKey: "commit-" + episodeID,
				})
				if commitErr != nil {
					continue
				}
				episodeMap[conv.SampleID+":"+diaID] = memRecord.ID
				memoryCount++
			}
		}
	}
	t.Logf("Seeded %d episodes across %d conversations", memoryCount, len(dataset))

	// Rebuild search indexes
	for _, conv := range dataset {
		projectID := "proj-" + conv.SampleID
		counts, err := graph.Rebuild(ctx, actor, projectID)
		if err != nil {
		} else {
			t.Logf("Rebuilt search for %s: %v", projectID, counts)
		}
	}

	// Run QA evaluation
	var allResults []QueryResult
	categoryResults := make(map[int][]QueryResult)

	for _, conv := range dataset {
		projectID := "proj-" + conv.SampleID
		for _, qa := range conv.QA {
			// Build expected evidence set
			expected := make(map[string]bool)
			for _, ev := range qa.Evidence {
				key := conv.SampleID + ":" + ev
				if epID, ok := episodeMap[key]; ok {
					expected[epID] = true
				}
			}
			if len(expected) == 0 {
				continue
			}

			// Run recall
			query := domain.RecallQuery{
				ProjectID: projectID,
				Text:      qa.Question,
				Limit:     10,
			}
			capsules, err := graph.Recall(ctx, actor, query)
			if err != nil {
				q := qa.Question
			if len(q) > 50 { q = q[:50] }
			t.Logf("Recall error for %q: %v", q, err)
				continue
			}
			q := qa.Question
			if len(q) > 50 { q = q[:50] }
			if len(capsules) > 0 {
				t.Logf("Recall hit: query=%s got %d capsules", query.Text[:min(len(query.Text), 40)], len(capsules))
			}

			// Extract retrieved IDs
			var retrieved []string
			for _, c := range capsules {
				retrieved = append(retrieved, c.MemoryID)
			}

			// Compute metrics
			r3, r5, r10, p3, p5, p10, mrr, ndcg := EvaluateQuery(expected, retrieved)
			result := QueryResult{
				Question:      qa.Question,
				Category:      qa.Category,
				RecallAt3:     r3,
				RecallAt5:     r5,
				RecallAt10:    r10,
				PrecisionAt3:  p3,
				PrecisionAt5:  p5,
				PrecisionAt10: p10,
				MRR:           mrr,
				NDCGAt10:      ndcg,
			}
			allResults = append(allResults, result)
			categoryResults[qa.Category] = append(categoryResults[qa.Category], result)
		}
	}

	// Generate report
	report := generateLoCoMoReport(allResults, categoryResults)

	// Write to artifacts
	artifactsDir := os.Getenv("ARTIFACTS_DIR")
	if artifactsDir == "" {
		artifactsDir = "artifacts"
	}
	os.MkdirAll(artifactsDir, 0o755)
	reportPath := filepath.Join(artifactsDir, "eval-locomo-report.txt")
	if err := os.WriteFile(reportPath, []byte(report), 0o644); err != nil {
		t.Fatalf("write report: %v", err)
	}
	t.Logf("Report written to %s", reportPath)
	t.Logf("\n%s", report)
}

func generateLoCoMoReport(all []QueryResult, byCategory map[int][]QueryResult) string {
	categoryNames := map[int]string{
		1: "Factoid (C1)",
		2: "Temporal (C2)",
		3: "Multi-hop (C3)",
		4: "Open-domain (C4)",
		5: "Abstention (C5)",
	}

	var b strings.Builder
	b.WriteString("=== ogm-lightweight LoCoMo Recall Quality Report ===\n")
	b.WriteString(fmt.Sprintf("Date: %s\n", time.Now().Format("2006-01-02 15:04:05")))
	b.WriteString(fmt.Sprintf("Total queries evaluated: %d\n\n", len(all)))

	overall := AggregateMetrics(all)
	b.WriteString("--- Overall ---\n")
	b.WriteString(fmt.Sprintf("Recall@3:     %.3f\n", overall.RecallAt3))
	b.WriteString(fmt.Sprintf("Recall@5:     %.3f\n", overall.RecallAt5))
	b.WriteString(fmt.Sprintf("Recall@10:    %.3f\n", overall.RecallAt10))
	b.WriteString(fmt.Sprintf("Precision@3:  %.3f\n", overall.PrecisionAt3))
	b.WriteString(fmt.Sprintf("Precision@5:  %.3f\n", overall.PrecisionAt5))
	b.WriteString(fmt.Sprintf("Precision@10: %.3f\n", overall.PrecisionAt10))
	b.WriteString(fmt.Sprintf("MRR:          %.3f\n", overall.MRR))
	b.WriteString(fmt.Sprintf("NDCG@10:      %.3f\n\n", overall.NDCGAt10))

	b.WriteString("--- Per Category ---\n")
	b.WriteString(fmt.Sprintf("%-20s %8s %8s %8s %8s %8s %8s\n",
		"Category", "R@5", "R@10", "P@5", "P@10", "MRR", "NDCG@10"))
	b.WriteString(strings.Repeat("-", 80) + "\n")

	for cat := 1; cat <= 5; cat++ {
		results, ok := byCategory[cat]
		if !ok || len(results) == 0 {
			continue
		}
		m := AggregateMetrics(results)
		b.WriteString(fmt.Sprintf("%-20s %8.3f %8.3f %8.3f %8.3f %8.3f %8.3f\n",
			categoryNames[cat], m.RecallAt5, m.RecallAt10,
			m.PrecisionAt5, m.PrecisionAt10, m.MRR, m.NDCGAt10))
	}

	return b.String()
}

func loadLoCoMo(t *testing.T) []locomoConversation {
	t.Helper()
	path := filepath.Join("testdata", "locomo10.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Logf("LoCoMo dataset not found at %s: %v", path, err)
		return nil
	}
	var dataset []locomoConversation
	if err := json.Unmarshal(data, &dataset); err != nil {
		t.Fatalf("parse locomo10.json: %v", err)
	}
	return dataset
}

func setupTestDB(t *testing.T, ctx context.Context) *storesqlite.Database {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	database, err := storesqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatalf("initialize database: %v", err)
	}
	if err := database.Ready(ctx); err != nil {
		t.Fatalf("ready database: %v", err)
	}
	return database
}

func setupSecurity(t *testing.T, ctx context.Context, database *storesqlite.Database) (*application.Security, string) {
	t.Helper()
	manager, err := auth.NewTokenManager("test", strings.Repeat("k", 32), time.Hour)
	if err != nil {
		t.Fatalf("token manager: %v", err)
	}
	security := application.NewSecurity(database, manager, 24*time.Hour, 60, 10)
	user, err := security.BootstrapAdmin(ctx, "admin@test.com", "long-test-password-123")
	if err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	return security, user.ID
}

func createTestProject(t *testing.T, ctx context.Context, database *storesqlite.Database, projectID, userID string) {
	t.Helper()
	err := database.CreateProject(ctx, domain.Project{
		ID:        projectID,
		Name:      "Test " + projectID,
		CreatedBy: userID,
		CreatedAt: time.Now().UTC(),
	}, domain.Membership{
		ProjectID: projectID,
		UserID:    userID,
		Role:      domain.RoleOwner,
		CreatedAt: time.Now().UTC(),
	}, domain.AuditEvent{
		ProjectID:  projectID,
		ActorType:  "user",
		ActorID:    userID,
		Action:     "project.create",
		TargetType: "project",
		TargetID:   projectID,
		OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("create project %s: %v", projectID, err)
	}
}

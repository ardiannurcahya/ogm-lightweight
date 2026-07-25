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
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

type beamDataset struct {
	Description string                    `json:"description"`
	Version     string                    `json:"version"`
	Categories  map[string]string         `json:"categories"`
	Memories    []beamMemory              `json:"memories"`
	Questions   []beamQuestion            `json:"questions"`
}

type beamMemory struct {
	ID          string         `json:"id"`
	Type        string         `json:"type"`
	Content     map[string]any `json:"content"`
	Confidence  float64        `json:"confidence"`
	ObservedAt  string         `json:"observed_at"`
}

type beamQuestion struct {
	ID              string   `json:"id"`
	Question        string   `json:"question"`
	ExpectedIDs     []string `json:"expected_memory_ids"`
	SupersededIDs   []string `json:"superseded_ids,omitempty"`
	Category        string   `json:"category"`
	MustContain     string   `json:"must_contain,omitempty"`
	MustContainOne  []string `json:"must_contain_one_of,omitempty"`
	TemporalAsOf    string   `json:"temporal_as_of,omitempty"`
	Note            string   `json:"note,omitempty"`
}

func TestBEAMRecallQuality(t *testing.T) {
	dataset := loadBEAM(t)
	if dataset == nil {
		t.Skip("BEAM dataset not found")
	}

	ctx := context.Background()
	database := setupTestDB(t, ctx)
	defer database.Close()
	security, userID := setupSecurity(t, ctx, database)
	actor := application.Principal{Kind: "user", ID: userID, UserID: userID, Admin: true}
	mem := application.NewMemory(database, security)
	graph := application.NewGraph(database, security)

	projectID := "beam-project"
	createTestProject(t, ctx, database, projectID, userID)

	// Seed memories
	memoryIDMap := make(map[string]string) // synthetic ID -> actual memory ID
	for _, m := range dataset.Memories {
		contentBytes, _ := json.Marshal(m.Content)
		obsTime, _ := time.Parse(time.RFC3339, m.ObservedAt)

		// Create episode
		ep, _, err := mem.CreateEpisode(ctx, actor, application.CreateEpisodeInput{
			ProjectID:      projectID,
			Kind:           "observation",
			Observation:    json.RawMessage(contentBytes),
			ObservedAt:     obsTime,
			IdempotencyKey: "beam-ep-" + m.ID,
		})
		if err != nil {
			t.Fatalf("create episode %s: %v", m.ID, err)
		}

		// Commit as memory
		commitInput := application.CommitMemoryInput{
			ProjectID:      projectID,
			Type:           m.Type,
			Content:        json.RawMessage(contentBytes),
			Confidence:     m.Confidence,
			References:     []domain.EpisodeReference{{EpisodeID: ep.ID, Purpose: "source"}},
			IdempotencyKey: "beam-commit-" + m.ID,
		}

		memRecord, _, err := mem.Commit(ctx, actor, commitInput)
		if err != nil {
			t.Fatalf("commit memory %s: %v", m.ID, err)
		}
		memoryIDMap[m.ID] = memRecord.ID
	}

	// Rebuild search indexes
	counts, err := graph.Rebuild(ctx, actor, projectID)
	if err != nil {
		t.Fatalf("rebuild search: %v", err)
	}
	t.Logf("Seeded %d memories, rebuild: %v", len(dataset.Memories), counts)

	// Run questions
	var allResults []QueryResult
	categoryResults := make(map[string][]QueryResult)
	contentHits := 0
	contentMisses := 0

	for _, q := range dataset.Questions {
		// Build expected set
		expected := make(map[string]bool)
		for _, id := range q.ExpectedIDs {
			if actualID, ok := memoryIDMap[id]; ok {
				expected[actualID] = true
			}
		}
		if len(expected) == 0 {
			continue
		}

		// Run recall
		recallQuery := domain.RecallQuery{
			ProjectID: projectID,
			Text:      q.Question,
			Limit:     10,
		}
		if q.TemporalAsOf != "" {
			t, _ := time.Parse(time.RFC3339, q.TemporalAsOf)
			recallQuery.AsOf = t
		}

		capsules, err := graph.Recall(ctx, actor, recallQuery)
		if err != nil {
			t.Logf("Recall error for %s: %v", q.ID, err)
			continue
		}
		t.Logf("Recall for %s: query=%s, got %d capsules", q.ID, q.Question[:min(len(q.Question), 30)], len(capsules))

		// Check content match
		hit := false
		for _, c := range capsules {
			content := string(c.Content)
			if q.MustContain != "" && strings.Contains(strings.ToLower(content), strings.ToLower(q.MustContain)) {
				hit = true
				break
			}
			if len(q.MustContainOne) > 0 {
				for _, kw := range q.MustContainOne {
					if strings.Contains(strings.ToLower(content), strings.ToLower(kw)) {
						hit = true
						break
					}
				}
			}
		}
		if hit {
			contentHits++
		} else {
			contentMisses++
		}

		// Compute IR metrics
		var retrieved []string
		for _, c := range capsules {
			retrieved = append(retrieved, c.MemoryID)
		}
		r3, r5, r10, p3, p5, p10, mrr, ndcg := EvaluateQuery(expected, retrieved)

		// Map category to int for QueryResult
		catInt := categoryToInt(q.Category)
		result := QueryResult{
			Question:      q.Question,
			Category:      catInt,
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
		categoryResults[q.Category] = append(categoryResults[q.Category], result)
	}

	// Generate report
	report := generateBEAMReport(allResults, categoryResults, contentHits, contentMisses, len(dataset.Questions))

	artifactsDir := os.Getenv("ARTIFACTS_DIR")
	if artifactsDir == "" {
		artifactsDir = "artifacts"
	}
	os.MkdirAll(artifactsDir, 0o755)
	reportPath := filepath.Join(artifactsDir, "eval-beam-report.txt")
	if err := os.WriteFile(reportPath, []byte(report), 0o644); err != nil {
		t.Fatalf("write report: %v", err)
	}
	t.Logf("Report written to %s", reportPath)
	t.Logf("\n%s", report)
}

func categoryToInt(cat string) int {
	switch cat {
	case "bugfix_recall":
		return 10
	case "decision_recall":
		return 11
	case "knowledge_update":
		return 12
	case "multi_hop":
		return 13
	case "contradiction":
		return 14
	case "temporal":
		return 15
	default:
		return 0
	}
}

func categoryToName(cat string) string {
	switch cat {
	case "bugfix_recall":
		return "Bugfix Recall"
	case "decision_recall":
		return "Decision Recall"
	case "knowledge_update":
		return "Knowledge Update"
	case "multi_hop":
		return "Multi-hop"
	case "contradiction":
		return "Contradiction"
	case "temporal":
		return "Temporal"
	default:
		return cat
	}
}

func generateBEAMReport(all []QueryResult, byCategory map[string][]QueryResult, hits, misses, total int) string {
	var b strings.Builder
	b.WriteString("=== ogm-lightweight BEAM-like Technical Memory Report ===\n")
	b.WriteString(fmt.Sprintf("Date: %s\n", time.Now().Format("2006-01-02 15:04:05")))
	b.WriteString(fmt.Sprintf("Total questions: %d\n", total))
	b.WriteString(fmt.Sprintf("Content hits: %d / %d (%.1f%%)\n\n", hits, hits+misses, float64(hits)*100/float64(hits+misses)))

	if len(all) > 0 {
		overall := AggregateMetrics(all)
		b.WriteString("--- Overall IR Metrics ---\n")
		b.WriteString(fmt.Sprintf("Recall@3:     %.3f\n", overall.RecallAt3))
		b.WriteString(fmt.Sprintf("Recall@5:     %.3f\n", overall.RecallAt5))
		b.WriteString(fmt.Sprintf("Recall@10:    %.3f\n", overall.RecallAt10))
		b.WriteString(fmt.Sprintf("Precision@3:  %.3f\n", overall.PrecisionAt3))
		b.WriteString(fmt.Sprintf("Precision@5:  %.3f\n", overall.PrecisionAt5))
		b.WriteString(fmt.Sprintf("Precision@10: %.3f\n", overall.PrecisionAt10))
		b.WriteString(fmt.Sprintf("MRR:          %.3f\n", overall.MRR))
		b.WriteString(fmt.Sprintf("NDCG@10:      %.3f\n\n", overall.NDCGAt10))
	}

	b.WriteString("--- Per Category ---\n")
	b.WriteString(fmt.Sprintf("%-20s %5s %8s %8s %8s %8s %8s\n", "Category", "Count", "R@5", "P@5", "MRR", "NDCG@10", "Content"))
	b.WriteString(strings.Repeat("-", 80) + "\n")

	for _, cat := range []string{"bugfix_recall", "decision_recall", "knowledge_update", "multi_hop", "contradiction", "temporal"} {
		results, ok := byCategory[cat]
		if !ok || len(results) == 0 {
			continue
		}
		m := AggregateMetrics(results)
		catHits := 0
		for _, r := range results {
			if r.RecallAt5 > 0 {
				catHits++
			}
		}
		b.WriteString(fmt.Sprintf("%-20s %5d %8.3f %8.3f %8.3f %8.3f %5d/%d\n",
			categoryToName(cat), len(results), m.RecallAt5, m.PrecisionAt5, m.MRR, m.NDCGAt10, catHits, len(results)))
	}

	b.WriteString("\n--- Analysis ---\n")
	b.WriteString("BEAM-like benchmark tests technical memory capabilities:\n")
	b.WriteString("- Bugfix recall: Can the system retrieve known fixes for error patterns?\n")
	b.WriteString("- Decision recall: Can it retrieve architectural decisions?\n")
	b.WriteString("- Knowledge update: Does it prefer current facts over superseded ones?\n")
	b.WriteString("- Multi-hop: Can it chain multiple facts to answer complex questions?\n")
	b.WriteString("- Contradiction: Can it surface conflicting memories for user resolution?\n")
	b.WriteString("- Temporal: Does it respect time-qualified queries?\n")

	return b.String()
}

func loadBEAM(t *testing.T) *beamDataset {
	t.Helper()
	path := filepath.Join("testdata", "beam_synthetic.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Logf("BEAM dataset not found at %s: %v", path, err)
		return nil
	}
	var dataset beamDataset
	if err := json.Unmarshal(data, &dataset); err != nil {
		t.Fatalf("parse beam_synthetic.json: %v", err)
	}
	return &dataset
}

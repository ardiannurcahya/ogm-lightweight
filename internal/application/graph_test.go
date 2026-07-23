package application

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func TestGraphTraversalTemporalCyclesCapsAndIsolation(t *testing.T) {
	security, memory, owner, first, second, _, _ := newMemoryTestServices(t)
	service := NewGraph(memory.repository.(interface {
		UpsertEntity(context.Context, string, domain.Entity) (domain.Entity, error)
		CreateRelation(context.Context, string, domain.Relation, []domain.Evidence) (domain.Relation, error)
		LinkMemoryEntity(context.Context, string, string, string, string, string) error
		Traverse(context.Context, domain.GraphQuery) ([]domain.GraphPath, error)
		Recall(context.Context, domain.RecallQuery) ([]domain.MemoryCapsule, error)
		RebuildSearch(context.Context, string) (int, int, error)
	}), security)
	clock := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return clock }
	root, _ := service.UpsertEntity(context.Background(), owner, domain.Entity{ProjectID: first.ID, Type: "repository", CanonicalKey: "OGM", DisplayName: "OGM"})
	file, _ := service.UpsertEntity(context.Background(), owner, domain.Entity{ProjectID: first.ID, Type: "file", CanonicalKey: "internal/graph.go", DisplayName: "graph.go"})
	symbol, _ := service.UpsertEntity(context.Background(), owner, domain.Entity{ProjectID: first.ID, Type: "symbol", CanonicalKey: "Graph.Recall", DisplayName: "Recall"})
	until := clock.Add(time.Hour)
	firstEdge, err := service.CreateRelation(context.Background(), owner, domain.Relation{ProjectID: first.ID, SourceEntityID: root.ID, TargetEntityID: file.ID, Predicate: "contains", Confidence: 1, ValidUntil: &until}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateRelation(context.Background(), owner, domain.Relation{ProjectID: first.ID, SourceEntityID: file.ID, TargetEntityID: symbol.ID, Predicate: "defines", Confidence: .9}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateRelation(context.Background(), owner, domain.Relation{ProjectID: first.ID, SourceEntityID: symbol.ID, TargetEntityID: root.ID, Predicate: "related_to", Confidence: .8}, nil); err != nil {
		t.Fatal(err)
	}
	paths, err := service.Traverse(context.Background(), owner, domain.GraphQuery{ProjectID: first.ID, EntityIDs: []string{root.ID}, Predicates: []string{"contains", "defines"}, Depth: 2, Limit: 2, AsOf: clock.Add(30 * time.Minute)})
	if err != nil || len(paths) != 2 || paths[0].Relations[0].ID != firstEdge.ID || len(paths[1].Entities) != 3 {
		t.Fatalf("Traverse() = %+v, %v", paths, err)
	}
	for _, path := range paths {
		if len(path.Entities) > 3 {
			t.Fatalf("cycle escaped depth bound: %+v", path)
		}
	}
	paths, err = service.Traverse(context.Background(), owner, domain.GraphQuery{ProjectID: first.ID, EntityIDs: []string{root.ID}, Predicates: []string{"contains"}, Depth: 1, AsOf: clock.Add(2 * time.Hour)})
	if err != nil || len(paths) != 0 {
		t.Fatalf("expired traversal = %+v, %v", paths, err)
	}
	if _, err := service.Traverse(context.Background(), owner, domain.GraphQuery{ProjectID: second.ID, EntityIDs: []string{root.ID}, Depth: 1}); errorCode(err) != domain.ErrorNotFound {
		t.Fatalf("cross-project traversal error = %v", err)
	}
	if _, err := service.Traverse(context.Background(), owner, domain.GraphQuery{ProjectID: first.ID, EntityIDs: []string{root.ID}, Predicates: []string{"owns"}, Depth: 1}); errorCode(err) != domain.ErrorInvalidArgument {
		t.Fatalf("predicate allowlist error = %v", err)
	}
}

func TestEntityUpsertPreservesTemporalVersionsAndAliases(t *testing.T) {
	security, memory, owner, project, _, _, _ := newMemoryTestServices(t)
	service := NewGraph(memory.repository.(interface {
		UpsertEntity(context.Context, string, domain.Entity) (domain.Entity, error)
		CreateRelation(context.Context, string, domain.Relation, []domain.Evidence) (domain.Relation, error)
		LinkMemoryEntity(context.Context, string, string, string, string, string) error
		Traverse(context.Context, domain.GraphQuery) ([]domain.GraphPath, error)
		Recall(context.Context, domain.RecallQuery) ([]domain.MemoryCapsule, error)
		RebuildSearch(context.Context, string) (int, int, error)
	}), security)
	firstAt := time.Date(2026, 7, 22, 10, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return firstAt }
	first, err := service.UpsertEntity(context.Background(), owner, domain.Entity{ProjectID: project.ID, Type: "repository", CanonicalKey: "ogm", DisplayName: "Old name", Aliases: []string{"old alias"}})
	if err != nil {
		t.Fatal(err)
	}
	neighbor, err := service.UpsertEntity(context.Background(), owner, domain.Entity{ProjectID: project.ID, Type: "file", CanonicalKey: "graph.go", DisplayName: "graph.go"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateRelation(context.Background(), owner, domain.Relation{ProjectID: project.ID, SourceEntityID: first.ID, TargetEntityID: neighbor.ID, Predicate: "contains", Confidence: 1, ValidFrom: firstAt}, nil); err != nil {
		t.Fatal(err)
	}
	secondAt := firstAt.Add(time.Hour)
	service.now = func() time.Time { return secondAt }
	second, err := service.UpsertEntity(context.Background(), owner, domain.Entity{ProjectID: project.ID, Type: "repository", CanonicalKey: "ogm", DisplayName: "New name", Aliases: []string{"new alias"}})
	if err != nil || second.ID != first.ID {
		t.Fatalf("versioned upsert = %+v, %v", second, err)
	}
	oldPaths, err := service.Traverse(context.Background(), owner, domain.GraphQuery{ProjectID: project.ID, EntityIDs: []string{first.ID}, Depth: 1, AsOf: firstAt.Add(30 * time.Minute)})
	if err != nil || len(oldPaths) != 1 || oldPaths[0].Entities[0].DisplayName != "Old name" || len(oldPaths[0].Entities[0].Aliases) != 1 || oldPaths[0].Entities[0].Aliases[0] != "old alias" {
		t.Fatalf("old as_of path = %+v, %v", oldPaths, err)
	}
	newPaths, err := service.Traverse(context.Background(), owner, domain.GraphQuery{ProjectID: project.ID, EntityIDs: []string{first.ID}, Depth: 1, AsOf: secondAt.Add(time.Minute)})
	if err != nil || len(newPaths) != 1 || newPaths[0].Entities[0].DisplayName != "New name" || len(newPaths[0].Entities[0].Aliases) != 1 || newPaths[0].Entities[0].Aliases[0] != "new alias" {
		t.Fatalf("new as_of path = %+v, %v", newPaths, err)
	}
}

func TestEntityIdentityFieldsAreSecretSafe(t *testing.T) {
	security, memory, owner, project, _, _, _ := newMemoryTestServices(t)
	service := NewGraph(memory.repository.(interface {
		UpsertEntity(context.Context, string, domain.Entity) (domain.Entity, error)
		CreateRelation(context.Context, string, domain.Relation, []domain.Evidence) (domain.Relation, error)
		LinkMemoryEntity(context.Context, string, string, string, string, string) error
		Traverse(context.Context, domain.GraphQuery) ([]domain.GraphPath, error)
		Recall(context.Context, domain.RecallQuery) ([]domain.MemoryCapsule, error)
		RebuildSearch(context.Context, string) (int, int, error)
	}), security)
	secret := "identity-secret-value"
	entity, err := service.UpsertEntity(context.Background(), owner, domain.Entity{
		ProjectID: project.ID, Type: "repository", CanonicalKey: "password=" + secret,
		DisplayName: "Authorization: Bearer " + secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(entity.CanonicalKey, secret) || strings.Contains(entity.DisplayName, secret) {
		t.Fatalf("entity identity retained secret: %+v", entity)
	}
}

func TestRecallExactFTSGraphImmediateRebuildRankingInactiveAndSecrets(t *testing.T) {
	security, memory, owner, project, second, _, _ := newMemoryTestServices(t)
	service := NewGraph(memory.repository.(interface {
		UpsertEntity(context.Context, string, domain.Entity) (domain.Entity, error)
		CreateRelation(context.Context, string, domain.Relation, []domain.Evidence) (domain.Relation, error)
		LinkMemoryEntity(context.Context, string, string, string, string, string) error
		Traverse(context.Context, domain.GraphQuery) ([]domain.GraphPath, error)
		Recall(context.Context, domain.RecallQuery) ([]domain.MemoryCapsule, error)
		RebuildSearch(context.Context, string) (int, int, error)
	}), security)
	clock := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return clock }
	secret := "Bearer should-never-survive"
	episode, _, err := memory.CreateEpisode(context.Background(), owner, CreateEpisodeInput{ProjectID: project.ID, Kind: "error", Observation: []byte(`{"error":"SQLITE_BUSY","authorization":"` + secret + `"}`), Metadata: domain.EpisodeMetadata{Repository: "OGM", File: "graph.go", Symbol: "Recall", Dependency: "sqlite"}, IdempotencyKey: "graph-evidence"})
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := memory.Commit(context.Background(), owner, CommitMemoryInput{ProjectID: project.ID, Type: "custom", Content: []byte(`{"summary":"deterministic sqlite busy fix","root_cause":"writer contention","solution":"bounded retry","failed_attempts":["sleep"],"verification":true,"repository":"OGM","tags":["retrieval"]}`), Confidence: .9, References: []domain.EpisodeReference{{EpisodeID: episode.ID, Purpose: "verification"}}, IdempotencyKey: "recall-first"})
	if err != nil {
		t.Fatal(err)
	}
	secondMemory, _, err := memory.Commit(context.Background(), owner, CommitMemoryInput{ProjectID: project.ID, Type: "custom", Content: []byte(`{"subject":"deterministic sqlite busy fix","value":true,"repository":"OGM"}`), Confidence: .4, IdempotencyKey: "recall-second"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := memory.Commit(context.Background(), owner, CommitMemoryInput{ProjectID: second.ID, Type: "custom", Content: []byte(`{"subject":"deterministic sqlite busy fix","value":true,"repository":"OGM"}`), Confidence: 1, IdempotencyKey: "isolated"}); err != nil {
		t.Fatal(err)
	}
	entity, _ := service.UpsertEntity(context.Background(), owner, domain.Entity{ProjectID: project.ID, Type: "repository", CanonicalKey: "OGM", DisplayName: "OGM", Aliases: []string{"ogm-lightweight"}})
	if err := service.LinkMemoryEntity(context.Background(), owner, project.ID, first.ID, entity.ID, "context", ""); err != nil {
		t.Fatal(err)
	}
	exactResults, err := service.Recall(context.Background(), owner, domain.RecallQuery{ProjectID: project.ID, Exact: map[string]string{"repository": "ogm", "file": "graph.go"}, Limit: 10})
	if err != nil || len(exactResults) != 1 || exactResults[0].MemoryID != first.ID {
		t.Fatalf("multi-filter exact recall = %+v, %v", exactResults, err)
	}
	results, err := service.Recall(context.Background(), owner, domain.RecallQuery{ProjectID: project.ID, Text: "deterministic sqlite busy fix", Exact: map[string]string{"repository": "ogm"}, EntityKey: "ogm-lightweight", Limit: 10})
	if err != nil || len(results) != 2 || results[0].MemoryID != first.ID || results[0].RootCause != "writer contention" || results[0].Solution != "bounded retry" || len(results[0].ProvenanceIDs) == 0 || results[0].Score.Exact == 0 || results[0].Score.FTS == 0 || results[0].Score.Graph == 0 {
		t.Fatalf("Recall() = %+v, %v", results, err)
	}
	if strings.Contains(string(results[0].Content), secret) {
		t.Fatalf("secret in capsule: %s", results[0].Content)
	}
	if _, err := memory.SetStatus(context.Background(), owner, project.ID, first.ID, "archived", "archive-recall"); err != nil {
		t.Fatal(err)
	}
	results, err = service.Recall(context.Background(), owner, domain.RecallQuery{ProjectID: project.ID, Text: "deterministic sqlite busy fix", Limit: 10})
	if err != nil || len(results) != 1 || results[0].MemoryID != secondMemory.ID {
		t.Fatalf("inactive recall = %+v, %v", results, err)
	}
	counts, err := service.Rebuild(context.Background(), owner, project.ID)
	if err != nil || counts["memories"] != 1 || counts["episodes"] != 1 {
		t.Fatalf("Rebuild() = %+v, %v", counts, err)
	}
	results, err = service.Recall(context.Background(), owner, domain.RecallQuery{ProjectID: project.ID, Text: "deterministic sqlite busy fix", Limit: 10})
	if err != nil || len(results) != 1 {
		t.Fatalf("post-rebuild recall = %+v, %v", results, err)
	}
}

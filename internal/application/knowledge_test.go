package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/extraction"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
)

func TestCanonicalEntityKeysAreDeterministicAndScoped(t *testing.T) {
	tests := []struct{ name, got, want string }{
		{"repository URL", RepositoryKey("git@GitHub.com:Owner/Repo.git"), "repository:github.com/owner/repo"},
		{"fork distinct", RepositoryKey("https://github.com/fork/repo.git"), "repository:github.com/fork/repo"},
		{"file rename distinct", FileKey("github.com/o/r", "pkg/../internal/New.go"), "file:github.com/o/r:internal/New.go"},
		{"overloaded symbol scoped", SymbolKey("github.com/o/r", "a.go", "Run"), "symbol:github.com/o/r:a.go:Run"},
		{"dependency", DependencyKey("SQLite", "3.46"), "dependency:sqlite@3.46"},
		{"similar error normalized", ErrorKey("Failed ID 9 at 0xAF"), "error:failed id # at #"},
		{"multilingual preserved", CanonicalEntityKey("entity", "  東京  Δοκιμή ", "", "", ""), "entity:東京 δοκιμή"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.got != test.want {
				t.Fatalf("key = %q, want %q", test.got, test.want)
			}
		})
	}
	if RepositoryKey("github.com/upstream/repo") == RepositoryKey("github.com/fork/repo") {
		t.Fatal("forks collapsed")
	}
	if SymbolKey("r", "a.go", "Run") == SymbolKey("r", "b.go", "Run") {
		t.Fatal("overloaded symbols collapsed")
	}
}

func TestJSONSchemaDefaultsToAllowAdditionalProperties(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"known":{"type":"string"}}}`)
	if err := validateJSONSchema(schema, json.RawMessage(`{"known":"yes","extra":true}`)); err != nil {
		t.Fatalf("omitted additionalProperties rejected value: %v", err)
	}
	closed := json.RawMessage(`{"type":"object","properties":{"known":{"type":"string"}},"additionalProperties":false}`)
	if err := validateJSONSchema(closed, json.RawMessage(`{"known":"yes","extra":true}`)); err == nil {
		t.Fatal("additionalProperties=false accepted unknown property")
	}
}

func TestDeclarativeSchemaIsPreservedRatherThanRedacted(t *testing.T) {
	raw := json.RawMessage(`{"type":"object","properties":{"password":{"type":"string","pattern":"^password=[a-z]+$"}},"required":["password"]}`)
	got, err := validateDeclarativeJSONObject(raw, 32<<10)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateSchemaDefinition(got); err != nil {
		t.Fatalf("preserved schema is invalid: %v; schema=%s", err, got)
	}
	if string(got) == "" || !json.Valid(got) {
		t.Fatalf("schema output is invalid: %s", got)
	}
	secret := json.RawMessage(`{"type":"string","enum":["Authorization: Bearer private-value"]}`)
	if _, err := validateDeclarativeJSONObject(secret, 32<<10); errorCode(err) != domain.ErrorInvalidArgument {
		t.Fatalf("credential-bearing schema error = %v", err)
	}
}

func TestExtractMemoryDedupLookupErrorsDoNotCallProvider(t *testing.T) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "extract.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	manager, err := auth.NewTokenManager("test", strings.Repeat("x", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	security := NewSecurity(database, manager, time.Hour, 60, 10)
	admin, err := security.BootstrapAdmin(ctx, "owner@example.com", "owner password is secure")
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := security.Login(ctx, admin.Email, "owner password is secure", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := security.AuthenticateAccess(ctx, tokens.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	project, err := security.CreateProject(ctx, owner, "extraction")
	if err != nil {
		t.Fatal(err)
	}
	memoryService := NewMemory(database, security)
	episode, _, err := memoryService.CreateEpisode(ctx, owner, CreateEpisodeInput{ProjectID: project.ID, Kind: "observation", Observation: []byte(`{"result":"ok"}`), IdempotencyKey: "evidence"})
	if err != nil {
		t.Fatal(err)
	}
	committed, _, err := memoryService.Commit(ctx, owner, CommitMemoryInput{ProjectID: project.ID, Type: "custom", Content: []byte(`{"anything":{"nested":true}}`), Confidence: .5, IdempotencyKey: "extraction-memory", References: []domain.EpisodeReference{{EpisodeID: episode.ID, Purpose: "verification"}}})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("non-notfound lookup error is returned and provider is skipped", func(t *testing.T) {
		lookupErr := errors.New("extraction lookup unavailable")
		provider := &countingExtractionProvider{}
		var logs bytes.Buffer
		knowledge := NewKnowledge(&extractionFailureRepository{Database: database, lookupErr: lookupErr}, database, security, provider, true)
		knowledge.now = func() time.Time { return clock }
		knowledge.logger = slog.New(slog.NewTextHandler(&logs, nil))
		if _, _, err := knowledge.ExtractMemory(ctx, owner, project.ID, committed.ID, "run-1"); !errors.Is(err, lookupErr) {
			t.Fatalf("ExtractMemory() error = %v, want lookup error", err)
		}
		if provider.calls != 0 {
			t.Fatalf("provider called %d times despite lookup failure", provider.calls)
		}
		if !strings.Contains(logs.String(), "extraction dedup lookup failed") {
			t.Fatalf("missing warn log: %s", logs.String())
		}
	})

	t.Run("notfound lookup proceeds to provider", func(t *testing.T) {
		provider := &countingExtractionProvider{}
		var logs bytes.Buffer
		knowledge := NewKnowledge(&extractionFailureRepository{Database: database}, database, security, provider, true)
		knowledge.now = func() time.Time { return clock }
		knowledge.logger = slog.New(slog.NewTextHandler(&logs, nil))
		record, replayed, err := knowledge.ExtractMemory(ctx, owner, project.ID, committed.ID, "run-2")
		if err != nil || replayed {
			t.Fatalf("ExtractMemory() = (%+v, %v, %v)", record, replayed, err)
		}
		if provider.calls != 1 {
			t.Fatalf("provider called %d times, want 1", provider.calls)
		}
		if record.Provider != "fake-provider" || record.IdempotencyKey != "run-2" {
			t.Fatalf("unexpected record: %+v", record)
		}
	})

	t.Run("persist failure surfaces confirmation lookup error", func(t *testing.T) {
		confirmErr := domain.NewError(domain.ErrorInternal, errors.New("dedup confirmation failed"))
		provider := &countingExtractionProvider{}
		var logs bytes.Buffer
		knowledge := NewKnowledge(&extractionFailureRepository{Database: database, persistErr: errors.New("persist write failed"), lookupErr: confirmErr, realLookups: 1}, database, security, provider, true)
		knowledge.now = func() time.Time { return clock }
		knowledge.logger = slog.New(slog.NewTextHandler(&logs, nil))
		if _, _, err := knowledge.ExtractMemory(ctx, owner, project.ID, committed.ID, "run-3"); !errors.Is(err, confirmErr) {
			t.Fatalf("ExtractMemory() error = %v, want confirmation lookup error", err)
		}
		if provider.calls != 1 {
			t.Fatalf("provider called %d times, want 1", provider.calls)
		}
		if !strings.Contains(logs.String(), "extraction dedup confirmation failed") {
			t.Fatalf("missing warn log: %s", logs.String())
		}
	})
}

type countingExtractionProvider struct{ calls int }

func (p *countingExtractionProvider) Name() string { return "fake-provider" }
func (p *countingExtractionProvider) Model() string {
	return "fake-model-v1"
}
func (p *countingExtractionProvider) Extract(context.Context, extraction.Request) (domain.ExtractionResult, error) {
	p.calls++
	return domain.ExtractionResult{Entities: []domain.ExtractedEntity{}, Relations: []domain.ExtractedRelation{}, Traits: []domain.ExtractedTrait{}}, nil
}

// extractionFailureRepository embeds the real SQLite store and injects
// deterministic extraction lookup and persist failures. Lookup failures are
// returned once realLookups real (NotFound-returning) lookups have run.
type extractionFailureRepository struct {
	*storesqlite.Database
	persistErr  error
	lookupErr   error
	realLookups int
	lookups     int
}

func (r *extractionFailureRepository) ExtractionByKey(ctx context.Context, projectID, memoryID string, version int, provider, model, promptVersion, schemaVersion, idempotencyKey string) (domain.ExtractionRecord, error) {
	r.lookups++
	if r.lookups > r.realLookups && r.lookupErr != nil {
		return domain.ExtractionRecord{}, r.lookupErr
	}
	return r.Database.ExtractionByKey(ctx, projectID, memoryID, version, provider, model, promptVersion, schemaVersion, idempotencyKey)
}

func (r *extractionFailureRepository) PersistExtraction(ctx context.Context, projectID string, memory domain.Memory, record domain.ExtractionRecord, result domain.ExtractionResult, event domain.AuditEvent) error {
	if r.persistErr != nil {
		return r.persistErr
	}
	return r.Database.PersistExtraction(ctx, projectID, memory, record, result, event)
}

func TestCandidateScoresOnlyAutoMergeDeterministicIdentity(t *testing.T) {
	entity := domain.Entity{ID: "one", CanonicalKey: "symbol:r:a.go:Run", Aliases: []string{"old-run"}}
	if score, _ := candidateScore("symbol:r:a.go:Run", entity); score < ResolutionMergeThreshold {
		t.Fatalf("exact score = %v", score)
	}
	if score, _ := candidateScore("old-run", entity); score < ResolutionMergeThreshold {
		t.Fatalf("alias score = %v", score)
	}
	if score, _ := candidateScore("symbol:r:b.go:Run", entity); score >= ResolutionReviewThreshold {
		t.Fatalf("overloaded symbol score = %v", score)
	}
	first := domain.Entity{CanonicalKey: ErrorKey("timeout request 123")}
	if score, _ := candidateScore(ErrorKey("timeout response 456"), first); score >= ResolutionMergeThreshold {
		t.Fatalf("similar errors auto-merged: %v", score)
	}
}

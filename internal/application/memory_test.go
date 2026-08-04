package application

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
)

func TestEpisodeRedactionMetadataIdempotencyAndProjectIsolation(t *testing.T) {
	ctx := context.Background()
	security, memory, owner, first, second, path, closeDatabase := newMemoryTestServices(t)
	secret := "raw-secret-value-ARD19"
	input := CreateEpisodeInput{ProjectID: first.ID, Kind: "command", Observation: []byte(`{"command":"deploy password=` + secret + `","api_token":"` + secret + `"}`), Metadata: domain.EpisodeMetadata{Repository: "repo", Branch: "main", Commit: "abc", File: "main.go", Symbol: "run", Command: "curl -H 'Authorization: Bearer " + secret + "'", Runtime: "go", Dependency: "sqlite", Tool: "test", Session: "s1"}, IdempotencyKey: "episode-one"}
	episode, replayed, err := memory.CreateEpisode(ctx, owner, input)
	if err != nil || replayed {
		t.Fatalf("CreateEpisode() = (%+v, %v, %v)", episode, replayed, err)
	}
	if !strings.Contains(string(episode.Observation), "[REDACTED]") || strings.Contains(string(episode.Observation), secret) || episode.Metadata.Repository != "repo" || strings.Contains(episode.Metadata.Command, secret) {
		t.Fatalf("episode redaction/metadata = %+v %s", episode.Metadata, episode.Observation)
	}
	replay, replayed, err := memory.CreateEpisode(ctx, owner, input)
	if err != nil || !replayed || replay.ID != episode.ID {
		t.Fatalf("idempotent replay = (%s, %v, %v)", replay.ID, replayed, err)
	}
	input.Observation = []byte(`{"different":true}`)
	if _, _, err := memory.CreateEpisode(ctx, owner, input); errorCode(err) != domain.ErrorConflict {
		t.Fatalf("idempotency mismatch error = %v", err)
	}
	if _, _, err := memory.CreateEpisode(ctx, owner, CreateEpisodeInput{ProjectID: second.ID, Kind: "command", Observation: []byte(`{"ok":true}`), IdempotencyKey: "cross"}); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.Detail(ctx, owner, second.ID, "missing", false); errorCode(err) != domain.ErrorNotFound {
		t.Fatalf("missing detail error = %v", err)
	}
	_ = security
	closeDatabase()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		content, readErr := os.ReadFile(path + suffix)
		if readErr == nil && bytes.Contains(content, []byte(secret)) {
			t.Fatalf("raw secret persisted in %s", filepath.Base(path+suffix))
		}
	}
}

func TestMemoryCommitFeedbackVersionsAndEvidence(t *testing.T) {
	ctx := context.Background()
	_, service, owner, first, second, _, _ := newMemoryTestServices(t)
	episode, _, err := service.CreateEpisode(ctx, owner, CreateEpisodeInput{ProjectID: first.ID, Kind: "observation", Observation: []byte(`{"result":"tests pass"}`), IdempotencyKey: "evidence"})
	if err != nil {
		t.Fatal(err)
	}
	verified := CommitMemoryInput{ProjectID: first.ID, Type: "bugfix", Content: []byte(`{"summary":"fixed","verified":true}`), Confidence: .8, IdempotencyKey: "bugfix"}
	if _, _, err := service.Commit(ctx, owner, verified); errorCode(err) != domain.ErrorFailedPrecondition {
		t.Fatalf("verified without evidence error = %v", err)
	}
	verified.References = []domain.EpisodeReference{{EpisodeID: episode.ID, Purpose: "verification"}}
	memory, replayed, err := service.Commit(ctx, owner, verified)
	if err != nil || replayed {
		t.Fatalf("Commit() = (%+v, %v, %v)", memory, replayed, err)
	}
	replay, replayed, err := service.Commit(ctx, owner, verified)
	if err != nil || !replayed || replay.ID != memory.ID {
		t.Fatalf("memory replay = (%s, %v, %v)", replay.ID, replayed, err)
	}
	otherEpisode, _, _ := service.CreateEpisode(ctx, owner, CreateEpisodeInput{ProjectID: second.ID, Kind: "observation", Observation: []byte(`{"other":true}`), IdempotencyKey: "other"})
	verified.IdempotencyKey = "cross-project"
	verified.References = []domain.EpisodeReference{{EpisodeID: otherEpisode.ID, Purpose: "verification"}}
	if _, _, err := service.Commit(ctx, owner, verified); errorCode(err) != domain.ErrorNotFound {
		t.Fatalf("cross-project reference error = %v", err)
	}
	detail, _, err := service.Feedback(ctx, owner, FeedbackInput{ProjectID: first.ID, MemoryID: memory.ID, Kind: "confirm", IdempotencyKey: "confirm"})
	if err != nil || detail.Memory.Confidence != .9 {
		t.Fatalf("confirm detail = (%+v, %v)", detail.Memory, err)
	}
	corrected, _, err := service.Feedback(ctx, owner, FeedbackInput{ProjectID: first.ID, MemoryID: memory.ID, Kind: "correct", Content: []byte(`{"summary":"corrected","verified":false}`), IdempotencyKey: "correct"})
	if err != nil || corrected.Memory.Version != 2 || corrected.Memory.SupersedesID != memory.ID || corrected.Memory.ID == memory.ID {
		t.Fatalf("corrected detail = (%+v, %v)", corrected.Memory, err)
	}
	if _, err := service.Detail(ctx, owner, first.ID, memory.ID, false); errorCode(err) != domain.ErrorNotFound {
		t.Fatalf("inactive default detail error = %v", err)
	}
	old, err := service.Detail(ctx, owner, first.ID, memory.ID, true)
	if err != nil || old.Memory.Status != "superseded" || len(old.Feedback) != 2 || len(old.History) < 3 {
		t.Fatalf("old detail = (%+v, feedback=%d history=%d, %v)", old.Memory, len(old.Feedback), len(old.History), err)
	}
}

func TestMemoryInvalidTransitionsAndOwnerHardDelete(t *testing.T) {
	ctx := context.Background()
	security, service, owner, first, _, _, _ := newMemoryTestServices(t)
	memory, _, _ := service.Commit(ctx, owner, CommitMemoryInput{ProjectID: first.ID, Type: "fact", Content: []byte(`{"subject":"answer","value":1}`), Confidence: .5, IdempotencyKey: "fact"})
	if _, err := service.SetStatus(ctx, owner, first.ID, memory.ID, "archived", "archive"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Feedback(ctx, owner, FeedbackInput{ProjectID: first.ID, MemoryID: memory.ID, Kind: "confirm", IdempotencyKey: "after-archive"}); errorCode(err) != domain.ErrorFailedPrecondition {
		t.Fatalf("feedback on archived error = %v", err)
	}
	admin, _ := security.CreateUser(ctx, owner, "editor@example.com", "editor password is secure", false)
	if err := security.SetMembership(ctx, owner, first.ID, admin.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	tokens, _ := security.Login(ctx, admin.Email, "editor password is secure", "127.0.0.1")
	editor, _ := security.AuthenticateAccess(ctx, tokens.AccessToken)
	if err := service.HardDelete(ctx, editor, first.ID, memory.ID); errorCode(err) != domain.ErrorPermissionDenied {
		t.Fatalf("editor hard delete error = %v", err)
	}
	if err := service.HardDelete(ctx, owner, first.ID, memory.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Detail(ctx, owner, first.ID, memory.ID, true); errorCode(err) != domain.ErrorNotFound {
		t.Fatalf("deleted detail error = %v", err)
	}
}

func TestTypedContentSchemasAndCorrectionRevalidation(t *testing.T) {
	_, service, owner, project, _, _, _ := newMemoryTestServices(t)
	valid := map[string]string{
		"bugfix":     `{"summary":"fixed","verified":false}`,
		"decision":   `{"decision":"use sqlite","rationale":"local"}`,
		"preference": `{"subject":"format","preference":"concise"}`,
		"procedure":  `{"name":"test","steps":["run tests"]}`,
		"research":   `{"question":"why","finding":"because"}`,
		"trading":    `{"instrument":"ABC","thesis":"value"}`,
		"learning":   `{"topic":"sqlite","lesson":"serialize writers"}`,
		"fact":       `{"subject":"answer","value":42}`,
		"custom":     `{"anything":{"nested":true}}`,
	}
	for kind, content := range valid {
		memory, _, err := service.Commit(context.Background(), owner, CommitMemoryInput{ProjectID: project.ID, Type: kind, Content: []byte(content), Confidence: .5, IdempotencyKey: "typed-" + kind})
		if err != nil {
			t.Fatalf("Commit(%s): %v", kind, err)
		}
		if kind == "decision" {
			if _, _, err := service.Feedback(context.Background(), owner, FeedbackInput{ProjectID: project.ID, MemoryID: memory.ID, Kind: "correct", Content: []byte(`{"decision":"missing rationale"}`), IdempotencyKey: "invalid-correction"}); errorCode(err) != domain.ErrorInvalidArgument {
				t.Fatalf("invalid correction error = %v", err)
			}
		}
	}
}

func TestConcurrentFeedbackIsAtomicAndIdempotent(t *testing.T) {
	_, service, owner, project, _, _, _ := newMemoryTestServices(t)
	memory, _, err := service.Commit(context.Background(), owner, CommitMemoryInput{ProjectID: project.ID, Type: "fact", Content: []byte(`{"subject":"confidence","value":true}`), Confidence: .5, IdempotencyKey: "atomic-memory"})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for i := 0; i < 2; i++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			<-start
			_, _, err := service.Feedback(context.Background(), owner, FeedbackInput{ProjectID: project.ID, MemoryID: memory.ID, Kind: "confirm", IdempotencyKey: fmt.Sprintf("confirm-%d", index)})
			results <- err
		}(i)
	}
	close(start)
	workers.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	detail, err := service.Detail(context.Background(), owner, project.ID, memory.ID, true)
	if err != nil || detail.Memory.Confidence != .7 {
		t.Fatalf("confidence = %v, error = %v", detail.Memory.Confidence, err)
	}
	replay, replayed, err := service.Feedback(context.Background(), owner, FeedbackInput{ProjectID: project.ID, MemoryID: memory.ID, Kind: "confirm", IdempotencyKey: "confirm-0"})
	if err != nil || !replayed || replay.Memory.Confidence != .7 {
		t.Fatalf("replay = (%v, %v, %v)", replay.Memory.Confidence, replayed, err)
	}
}

func TestConcurrentTerminalStatusHasOneWinner(t *testing.T) {
	_, service, owner, project, _, _, _ := newMemoryTestServices(t)
	memory, _, err := service.Commit(context.Background(), owner, CommitMemoryInput{ProjectID: project.ID, Type: "fact", Content: []byte(`{"subject":"terminal","value":true}`), Confidence: .5, IdempotencyKey: "terminal-memory"})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for index, status := range []string{"archived", "invalidated"} {
		workers.Add(1)
		go func(index int, status string) {
			defer workers.Done()
			<-start
			_, err := service.SetStatus(context.Background(), owner, project.ID, memory.ID, status, fmt.Sprintf("status-%d", index))
			results <- err
		}(index, status)
	}
	close(start)
	workers.Wait()
	close(results)
	successes, failures := 0, 0
	for err := range results {
		if err == nil {
			successes++
		} else if errorCode(err) == domain.ErrorFailedPrecondition {
			failures++
		} else {
			t.Fatalf("status error = %v", err)
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("status results = %d successes, %d failures", successes, failures)
	}
	if _, _, err := service.Feedback(context.Background(), owner, FeedbackInput{ProjectID: project.ID, MemoryID: memory.ID, Kind: "confirm", IdempotencyKey: "no-resurrection"}); errorCode(err) != domain.ErrorFailedPrecondition {
		t.Fatalf("inactive feedback error = %v", err)
	}
}

func TestRedactionBypassCorpus(t *testing.T) {
	secret := "ARD-redaction-secret"
	input := map[string]any{
		"Authorization": "Bearer " + secret,
		"private-key":   secret,
		"text":          "Cookie: sid=" + secret + "\npassword = '" + secret + "' postgres://user:" + secret + "@host/db https://user:" + secret + "@example.test/path -----BEGIN PRIVATE KEY-----\n" + secret + "\n-----END PRIVATE KEY-----",
	}
	encoded, _ := json.Marshal(redactValue(input))
	if bytes.Contains(encoded, []byte(secret)) {
		t.Fatalf("secret survived redaction: %s", encoded)
	}
}

func newMemoryTestServices(t *testing.T) (*Security, *Memory, Principal, domain.Project, domain.Project, string, func()) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "memory.db")
	database, err := storesqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	closeDatabase := func() {
		if !closed {
			closed = true
			_ = database.Close()
		}
	}
	t.Cleanup(closeDatabase)
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	tokens, _ := auth.NewTokenManager("test", strings.Repeat("m", 32), time.Hour)
	security := NewSecurity(database, tokens, time.Hour, 60, 10)
	user, err := security.BootstrapAdmin(ctx, "owner@example.com", "owner password is sufficiently secure")
	if err != nil {
		t.Fatal(err)
	}
	login, _ := security.Login(ctx, user.Email, "owner password is sufficiently secure", "127.0.0.1")
	owner, _ := security.AuthenticateAccess(ctx, login.AccessToken)
	first, _ := security.CreateProject(ctx, owner, "first")
	second, _ := security.CreateProject(ctx, owner, "second")
	service := NewMemory(database, security)
	clock := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	security.now, service.now = func() time.Time { return clock }, func() time.Time { return clock }
	return security, service, owner, first, second, path, closeDatabase
}

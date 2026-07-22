package application

import (
	"encoding/json"
	"testing"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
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

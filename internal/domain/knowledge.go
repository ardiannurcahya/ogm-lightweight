package domain

import (
	"encoding/json"
	"time"
)

type OntologyType struct {
	ProjectID   string          `json:"project_id,omitempty"`
	Kind        string          `json:"kind"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema"`
	Status      string          `json:"status"`
	BuiltIn     bool            `json:"built_in"`
	Version     int             `json:"version"`
	SchemaHash  string          `json:"schema_hash"`
	CreatedAt   time.Time       `json:"created_at"`
}

type ResolutionCandidate struct {
	EntityID     string  `json:"entity_id"`
	Type         string  `json:"type"`
	CanonicalKey string  `json:"canonical_key"`
	DisplayName  string  `json:"display_name"`
	Score        float64 `json:"score"`
	Decision     string  `json:"decision"`
	Reason       string  `json:"reason"`
}

type ExtractedEntity struct {
	Ref        string          `json:"ref"`
	Type       string          `json:"type"`
	Name       string          `json:"name"`
	Repository string          `json:"repository,omitempty"`
	Path       string          `json:"path,omitempty"`
	Symbol     string          `json:"symbol,omitempty"`
	Version    string          `json:"version,omitempty"`
	Message    string          `json:"message,omitempty"`
	Aliases    []string        `json:"aliases,omitempty"`
	Attributes json.RawMessage `json:"attributes,omitempty"`
}

type ExtractedRelation struct {
	SourceRef  string  `json:"source_ref"`
	TargetRef  string  `json:"target_ref"`
	Predicate  string  `json:"predicate"`
	Confidence float64 `json:"confidence"`
}

type ExtractedTrait struct {
	Kind          string   `json:"kind"`
	Statement     string   `json:"statement"`
	Trigger       string   `json:"trigger,omitempty"`
	Steps         []string `json:"steps,omitempty"`
	Prerequisites []string `json:"prerequisites,omitempty"`
	Evidence      []string `json:"evidence,omitempty"`
	Warning       string   `json:"warning,omitempty"`
	Penalty       float64  `json:"penalty,omitempty"`
}

type ExtractionResult struct {
	Entities  []ExtractedEntity   `json:"entities"`
	Relations []ExtractedRelation `json:"relations"`
	Traits    []ExtractedTrait    `json:"traits"`
}

type ExtractionRecord struct {
	ID             string    `json:"id"`
	ProjectID      string    `json:"project_id"`
	MemoryID       string    `json:"memory_id"`
	Provider       string    `json:"provider"`
	Model          string    `json:"model"`
	PromptVersion  string    `json:"prompt_version"`
	SchemaVersion  string    `json:"schema_version"`
	MemoryVersion  int       `json:"memory_version"`
	IdempotencyKey string    `json:"idempotency_key"`
	ResultHash     string    `json:"result_hash"`
	CreatedAt      time.Time `json:"created_at"`
}

type EntitySplitRequest struct {
	EntityID     string             `json:"entity_id,omitempty"`
	Type         string             `json:"type,omitempty"`
	CanonicalKey string             `json:"canonical_key,omitempty"`
	DisplayName  string             `json:"display_name,omitempty"`
	Attributes   json.RawMessage    `json:"attributes,omitempty"`
	Aliases      []string           `json:"aliases"`
	RelationIDs  []string           `json:"relation_ids"`
	MemoryLinks  []EntityMemoryLink `json:"memory_links"`
}

type EntityMemoryLink struct {
	MemoryID string `json:"memory_id"`
	Role     string `json:"role"`
}

type EntityFeedbackRequest struct {
	Action         string              `json:"action"`
	SourceEntityID string              `json:"source_entity_id"`
	TargetEntityID string              `json:"target_entity_id,omitempty"`
	Alias          string              `json:"alias,omitempty"`
	Split          *EntitySplitRequest `json:"split,omitempty"`
}

type MemoryTrait struct {
	ID              string          `json:"id"`
	ProjectID       string          `json:"project_id"`
	MemoryID        string          `json:"memory_id"`
	Kind            string          `json:"kind"`
	Statement       string          `json:"statement"`
	State           string          `json:"state"`
	ScopeType       string          `json:"scope_type"`
	ScopeKey        string          `json:"scope_key"`
	Trigger         string          `json:"trigger,omitempty"`
	Steps           []string        `json:"steps,omitempty"`
	Prerequisites   []string        `json:"prerequisites,omitempty"`
	Evidence        []string        `json:"evidence,omitempty"`
	Warning         string          `json:"warning,omitempty"`
	Penalty         float64         `json:"penalty,omitempty"`
	SupersededByID  string          `json:"superseded_by_id,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	LifecycleDetail json.RawMessage `json:"-"`
}

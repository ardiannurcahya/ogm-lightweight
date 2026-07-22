package domain

import (
	"encoding/json"
	"time"
)

type Entity struct {
	ID           string          `json:"id"`
	ProjectID    string          `json:"project_id"`
	Type         string          `json:"type"`
	OntologyType string          `json:"ontology_type,omitempty"`
	CanonicalKey string          `json:"canonical_key"`
	DisplayName  string          `json:"display_name"`
	Aliases      []string        `json:"aliases,omitempty"`
	Attributes   json.RawMessage `json:"attributes,omitempty"`
	Status       string          `json:"status"`
	ValidFrom    time.Time       `json:"valid_from"`
	ValidUntil   *time.Time      `json:"valid_until,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}

type Evidence struct {
	ID         string    `json:"id"`
	SourceType string    `json:"source_type"`
	SourceID   string    `json:"source_id,omitempty"`
	Locator    string    `json:"locator,omitempty"`
	Excerpt    string    `json:"excerpt,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type Relation struct {
	ID             string     `json:"id"`
	ProjectID      string     `json:"project_id"`
	SourceEntityID string     `json:"source_entity_id"`
	TargetEntityID string     `json:"target_entity_id"`
	Predicate      string     `json:"predicate"`
	Status         string     `json:"status"`
	Confidence     float64    `json:"confidence"`
	ValidFrom      time.Time  `json:"valid_from"`
	ValidUntil     *time.Time `json:"valid_until,omitempty"`
	EvidenceIDs    []string   `json:"evidence_ids,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

type GraphPath struct {
	Entities  []Entity   `json:"entities"`
	Relations []Relation `json:"relations"`
}

type GraphQuery struct {
	ProjectID  string
	EntityIDs  []string
	Predicates []string
	Depth      int
	Limit      int
	AsOf       time.Time
}

type RecallQuery struct {
	ProjectID string
	Text      string
	Exact     map[string]string
	EntityKey string
	AsOf      time.Time
	Limit     int
}

type ScoreExplanation struct {
	Exact      float64 `json:"exact"`
	FTS        float64 `json:"fts"`
	Graph      float64 `json:"graph"`
	Status     float64 `json:"status"`
	Confidence float64 `json:"confidence"`
	Context    float64 `json:"context"`
	Stale      float64 `json:"stale_penalty"`
	Invalid    float64 `json:"invalid_penalty"`
	Total      float64 `json:"total"`
}

type MemoryCapsule struct {
	MemoryID       string           `json:"memory_id"`
	Type           string           `json:"type"`
	Summary        string           `json:"summary,omitempty"`
	RootCause      string           `json:"root_cause,omitempty"`
	Solution       string           `json:"solution,omitempty"`
	FailedAttempts any              `json:"failed_attempts,omitempty"`
	Verification   any              `json:"verification,omitempty"`
	Content        json.RawMessage  `json:"content"`
	Confidence     float64          `json:"confidence"`
	Status         string           `json:"status"`
	Score          ScoreExplanation `json:"score"`
	Entities       []Entity         `json:"entities,omitempty"`
	Paths          []GraphPath      `json:"paths,omitempty"`
	ProvenanceIDs  []string         `json:"provenance_ids,omitempty"`
	Traits         []MemoryTrait    `json:"traits,omitempty"`
	Warnings       []string         `json:"warnings,omitempty"`
	CreatedAt      time.Time        `json:"created_at"`
}

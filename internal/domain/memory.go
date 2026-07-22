package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type EpisodeMetadata struct {
	Repository string `json:"repository,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Commit     string `json:"commit,omitempty"`
	File       string `json:"file,omitempty"`
	Symbol     string `json:"symbol,omitempty"`
	Command    string `json:"command,omitempty"`
	Runtime    string `json:"runtime,omitempty"`
	Dependency string `json:"dependency,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Session    string `json:"session,omitempty"`
}

type Episode struct {
	ID             string          `json:"id"`
	ProjectID      string          `json:"project_id"`
	Kind           string          `json:"kind"`
	Observation    json.RawMessage `json:"observation"`
	Metadata       EpisodeMetadata `json:"metadata"`
	ContentHash    string          `json:"content_hash"`
	IdempotencyKey string          `json:"-"`
	ObservedAt     time.Time       `json:"observed_at"`
	CreatedAt      time.Time       `json:"created_at"`
	CreatedByType  string          `json:"-"`
	CreatedByID    string          `json:"-"`
}

type EpisodeReference struct {
	EpisodeID string `json:"episode_id"`
	Purpose   string `json:"purpose"`
}

type Memory struct {
	ID             string             `json:"id"`
	ProjectID      string             `json:"project_id"`
	Type           string             `json:"type"`
	Content        json.RawMessage    `json:"content"`
	ContentHash    string             `json:"content_hash"`
	Confidence     float64            `json:"confidence"`
	Status         string             `json:"status"`
	Version        int                `json:"version"`
	RootID         string             `json:"root_id"`
	SupersedesID   string             `json:"supersedes_id,omitempty"`
	IdempotencyKey string             `json:"-"`
	CreatedAt      time.Time          `json:"created_at"`
	UpdatedAt      time.Time          `json:"updated_at"`
	CreatedByType  string             `json:"-"`
	CreatedByID    string             `json:"-"`
	References     []EpisodeReference `json:"episodes,omitempty"`
	OriginIDs      []string           `json:"origin_ids,omitempty"`
}

type MemoryFeedback struct {
	ID             string          `json:"id"`
	MemoryID       string          `json:"memory_id"`
	Kind           string          `json:"kind"`
	Detail         json.RawMessage `json:"detail"`
	CreatedAt      time.Time       `json:"created_at"`
	ActorType      string          `json:"-"`
	ActorID        string          `json:"-"`
	IdempotencyKey string          `json:"-"`
	PayloadHash    string          `json:"-"`
	TargetID       string          `json:"-"`
	Confidence     *float64        `json:"-"`
}

type MemoryHistory struct {
	Action     string    `json:"action"`
	OccurredAt time.Time `json:"occurred_at"`
	ActorType  string    `json:"actor_type"`
	ActorID    string    `json:"actor_id,omitempty"`
}

type MemoryDetail struct {
	Memory   Memory           `json:"memory"`
	Episodes []Episode        `json:"episodes"`
	Evidence []Episode        `json:"evidence"`
	Feedback []MemoryFeedback `json:"feedback"`
	History  []MemoryHistory  `json:"history"`
}

func ValidEpisodeKind(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "observation", "message", "command", "command_output", "file", "code", "tool_call", "tool_result", "error", "event":
		return true
	default:
		return false
	}
}

func ValidMemoryType(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "bugfix", "decision", "preference", "procedure", "research", "trading", "learning", "fact", "custom":
		return true
	default:
		return false
	}
}

func ValidateReferences(references []EpisodeReference) error {
	if len(references) > 100 {
		return NewError(ErrorResourceExhausted, errors.New("too many episode references"))
	}
	seen := make(map[string]bool)
	for _, reference := range references {
		if !ValidID(reference.EpisodeID) {
			return NewError(ErrorInvalidArgument, errors.New("episode reference ID is required"))
		}
		switch reference.Purpose {
		case "source", "evidence", "verification":
		default:
			return NewError(ErrorInvalidArgument, errors.New("invalid episode reference purpose"))
		}
		key := reference.EpisodeID + "\x00" + reference.Purpose
		if seen[key] {
			return NewError(ErrorInvalidArgument, errors.New("duplicate episode reference"))
		}
		seen[key] = true
	}
	return nil
}

func ValidID(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= 200
}

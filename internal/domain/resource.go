package domain

import "time"

// ProjectProfile is the bounded, non-secret project metadata exposed to MCP.
type ProjectProfile struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	MemoryCount  int       `json:"memory_count"`
	EpisodeCount int       `json:"episode_count"`
	EntityCount  int       `json:"entity_count"`
	CreatedAt    time.Time `json:"created_at"`
}

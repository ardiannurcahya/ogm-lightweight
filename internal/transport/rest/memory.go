package rest

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

type MemoryHandler struct {
	service  *application.Memory
	security *SecurityHandler
}

func NewMemoryHandler(service *application.Memory, security *SecurityHandler) *MemoryHandler {
	return &MemoryHandler{service: service, security: security}
}

func (h *MemoryHandler) Register(runtime interface {
	Handle(string, string, http.Handler)
}) {
	runtime.Handle(http.MethodPost, "/v1/episodes", h.security.requireAuth(http.HandlerFunc(h.createEpisode)))
	runtime.Handle(http.MethodPost, "/v1/memories", h.security.requireAuth(http.HandlerFunc(h.commitMemory)))
	runtime.Handle(http.MethodGet, "/v1/memories/detail", h.security.requireAuth(http.HandlerFunc(h.detail)))
	runtime.Handle(http.MethodPost, "/v1/memories/feedback", h.security.requireAuth(http.HandlerFunc(h.feedback)))
	runtime.Handle(http.MethodPost, "/v1/memories/status", h.security.requireAuth(http.HandlerFunc(h.status)))
	runtime.Handle(http.MethodDelete, "/v1/memories", h.security.requireAuth(http.HandlerFunc(h.hardDelete)))
}

func (h *MemoryHandler) createEpisode(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID   string                 `json:"project_id"`
		Kind        string                 `json:"kind"`
		Observation json.RawMessage        `json:"observation"`
		Metadata    domain.EpisodeMetadata `json:"metadata"`
		ObservedAt  string                 `json:"observed_at,omitempty"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	observedAt, err := parseOptionalTimestamp(input.ObservedAt)
	if err != nil {
		httpError(w, r, domain.NewError(domain.ErrorInvalidArgument, err))
		return
	}
	episode, duplicate, err := h.service.CreateEpisode(r.Context(), principal(r.Context()), application.CreateEpisodeInput{ProjectID: input.ProjectID, Kind: input.Kind, Observation: input.Observation, Metadata: input.Metadata, ObservedAt: observedAt, IdempotencyKey: r.Header.Get("Idempotency-Key")})
	if err != nil {
		httpError(w, r, err)
		return
	}
	if duplicate {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, http.StatusCreated, episode)
}

func (h *MemoryHandler) commitMemory(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID  string                    `json:"project_id"`
		Type       string                    `json:"type"`
		Content    json.RawMessage           `json:"content"`
		Confidence float64                   `json:"confidence"`
		Episodes   []domain.EpisodeReference `json:"episodes"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	memory, duplicate, err := h.service.Commit(r.Context(), principal(r.Context()), application.CommitMemoryInput{ProjectID: input.ProjectID, Type: input.Type, Content: input.Content, Confidence: input.Confidence, References: input.Episodes, IdempotencyKey: r.Header.Get("Idempotency-Key")})
	if err != nil {
		httpError(w, r, err)
		return
	}
	if duplicate {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, http.StatusCreated, memory)
}

func (h *MemoryHandler) detail(w http.ResponseWriter, r *http.Request) {
	includeInactive := false
	if value := r.URL.Query().Get("include_inactive"); value != "" {
		var err error
		includeInactive, err = strconv.ParseBool(value)
		if err != nil {
			httpError(w, r, domain.NewError(domain.ErrorInvalidArgument, errors.New("include_inactive must be true or false")))
			return
		}
	}
	detail, err := h.service.Detail(r.Context(), principal(r.Context()), r.URL.Query().Get("project_id"), r.URL.Query().Get("memory_id"), includeInactive)
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *MemoryHandler) feedback(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID  string                    `json:"project_id"`
		MemoryID   string                    `json:"memory_id"`
		Kind       string                    `json:"kind"`
		Detail     json.RawMessage           `json:"detail,omitempty"`
		Content    json.RawMessage           `json:"content,omitempty"`
		Confidence *float64                  `json:"confidence,omitempty"`
		Episodes   []domain.EpisodeReference `json:"episodes,omitempty"`
		TargetID   string                    `json:"target_id,omitempty"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	detail, replayed, err := h.service.Feedback(r.Context(), principal(r.Context()), application.FeedbackInput{ProjectID: input.ProjectID, MemoryID: input.MemoryID, Kind: input.Kind, Detail: input.Detail, Content: input.Content, Confidence: input.Confidence, References: input.Episodes, TargetID: input.TargetID, IdempotencyKey: r.Header.Get("Idempotency-Key")})
	if err != nil {
		httpError(w, r, err)
		return
	}
	if replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *MemoryHandler) status(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID string `json:"project_id"`
		MemoryID  string `json:"memory_id"`
		Status    string `json:"status"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	replayed, err := h.service.SetStatus(r.Context(), principal(r.Context()), input.ProjectID, input.MemoryID, strings.ToLower(input.Status), r.Header.Get("Idempotency-Key"))
	if err != nil {
		httpError(w, r, err)
		return
	}
	if replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *MemoryHandler) hardDelete(w http.ResponseWriter, r *http.Request) {
	if err := h.service.HardDelete(r.Context(), principal(r.Context()), r.URL.Query().Get("project_id"), r.URL.Query().Get("memory_id")); err != nil {
		httpError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func parseOptionalTimestamp(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, errors.New("observed_at must be RFC3339")
	}
	return parsed, nil
}

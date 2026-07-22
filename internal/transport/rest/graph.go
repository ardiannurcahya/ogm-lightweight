package rest

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

type GraphHandler struct {
	service  *application.Graph
	security *SecurityHandler
}

func NewGraphHandler(service *application.Graph, security *SecurityHandler) *GraphHandler {
	return &GraphHandler{service: service, security: security}
}

func (h *GraphHandler) Register(runtime interface {
	Handle(string, string, http.Handler)
}) {
	runtime.Handle(http.MethodPost, "/v1/graph/entities", h.security.requireAuth(http.HandlerFunc(h.upsertEntity)))
	runtime.Handle(http.MethodPost, "/v1/graph/relations", h.security.requireAuth(http.HandlerFunc(h.createRelation)))
	runtime.Handle(http.MethodPost, "/v1/graph/memory-links", h.security.requireAuth(http.HandlerFunc(h.linkMemory)))
	runtime.Handle(http.MethodPost, "/v1/graph/query", h.security.requireAuth(http.HandlerFunc(h.query)))
	runtime.Handle(http.MethodPost, "/v1/retrieval/recall", h.security.requireAuth(http.HandlerFunc(h.recall)))
	runtime.Handle(http.MethodPost, "/v1/retrieval/rebuild", h.security.requireAuth(http.HandlerFunc(h.rebuild)))
}

func (h *GraphHandler) upsertEntity(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID    string          `json:"project_id"`
		Type         string          `json:"type"`
		CanonicalKey string          `json:"canonical_key"`
		DisplayName  string          `json:"display_name"`
		Aliases      []string        `json:"aliases"`
		Attributes   json.RawMessage `json:"attributes"`
		ValidFrom    string          `json:"valid_from,omitempty"`
		ValidUntil   string          `json:"valid_until,omitempty"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	validFrom, err := parseGraphTime(input.ValidFrom)
	if err != nil {
		httpError(w, r, err)
		return
	}
	validUntil, err := parseGraphTimePointer(input.ValidUntil)
	if err != nil {
		httpError(w, r, err)
		return
	}
	entity, err := h.service.UpsertEntity(r.Context(), principal(r.Context()), domain.Entity{ProjectID: input.ProjectID, Type: input.Type, CanonicalKey: input.CanonicalKey, DisplayName: input.DisplayName, Aliases: input.Aliases, Attributes: input.Attributes, ValidFrom: validFrom, ValidUntil: validUntil})
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, entity)
}

func (h *GraphHandler) createRelation(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID      string            `json:"project_id"`
		SourceEntityID string            `json:"source_entity_id"`
		TargetEntityID string            `json:"target_entity_id"`
		Predicate      string            `json:"predicate"`
		Confidence     float64           `json:"confidence"`
		ValidFrom      string            `json:"valid_from,omitempty"`
		ValidUntil     string            `json:"valid_until,omitempty"`
		Evidence       []domain.Evidence `json:"evidence,omitempty"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	validFrom, err := parseGraphTime(input.ValidFrom)
	if err != nil {
		httpError(w, r, err)
		return
	}
	validUntil, err := parseGraphTimePointer(input.ValidUntil)
	if err != nil {
		httpError(w, r, err)
		return
	}
	relation, err := h.service.CreateRelation(r.Context(), principal(r.Context()), domain.Relation{ProjectID: input.ProjectID, SourceEntityID: input.SourceEntityID, TargetEntityID: input.TargetEntityID, Predicate: input.Predicate, Confidence: input.Confidence, ValidFrom: validFrom, ValidUntil: validUntil}, input.Evidence)
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, relation)
}

func (h *GraphHandler) linkMemory(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID  string `json:"project_id"`
		MemoryID   string `json:"memory_id"`
		EntityID   string `json:"entity_id"`
		Role       string `json:"role"`
		EvidenceID string `json:"evidence_id,omitempty"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	if err := h.service.LinkMemoryEntity(r.Context(), principal(r.Context()), input.ProjectID, input.MemoryID, input.EntityID, input.Role, input.EvidenceID); err != nil {
		httpError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *GraphHandler) query(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID  string   `json:"project_id"`
		EntityIDs  []string `json:"entity_ids"`
		Predicates []string `json:"predicates,omitempty"`
		Depth      int      `json:"depth"`
		Limit      int      `json:"limit,omitempty"`
		AsOf       string   `json:"as_of,omitempty"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	asOf, err := parseGraphTime(input.AsOf)
	if err != nil {
		httpError(w, r, err)
		return
	}
	paths, err := h.service.Traverse(r.Context(), principal(r.Context()), domain.GraphQuery{ProjectID: input.ProjectID, EntityIDs: input.EntityIDs, Predicates: input.Predicates, Depth: input.Depth, Limit: input.Limit, AsOf: asOf})
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"paths": paths})
}

func (h *GraphHandler) recall(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID string            `json:"project_id"`
		Text      string            `json:"text,omitempty"`
		Exact     map[string]string `json:"exact,omitempty"`
		EntityKey string            `json:"entity_key,omitempty"`
		AsOf      string            `json:"as_of,omitempty"`
		Limit     int               `json:"limit,omitempty"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	asOf, err := parseGraphTime(input.AsOf)
	if err != nil {
		httpError(w, r, err)
		return
	}
	capsules, err := h.service.Recall(r.Context(), principal(r.Context()), domain.RecallQuery{ProjectID: input.ProjectID, Text: input.Text, Exact: input.Exact, EntityKey: input.EntityKey, AsOf: asOf, Limit: input.Limit})
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"capsules": capsules, "vector_provider": "optional_not_configured"})
}

func (h *GraphHandler) rebuild(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID string `json:"project_id"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	counts, err := h.service.Rebuild(r.Context(), principal(r.Context()), input.ProjectID)
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, counts)
}

func parseGraphTime(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("timestamp must be RFC3339"))
	}
	return parsed.UTC(), nil
}

func parseGraphTimePointer(value string) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	parsed, err := parseGraphTime(value)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

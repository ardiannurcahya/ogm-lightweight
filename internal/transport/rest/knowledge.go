package rest

import (
	"encoding/json"
	"net/http"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

type KnowledgeHandler struct {
	service  *application.Knowledge
	security *SecurityHandler
}

func NewKnowledgeHandler(service *application.Knowledge, security *SecurityHandler) *KnowledgeHandler {
	return &KnowledgeHandler{service: service, security: security}
}

func (h *KnowledgeHandler) Register(runtime interface {
	Handle(string, string, http.Handler)
}) {
	runtime.Handle(http.MethodGet, "/v1/ontology/types", h.security.requireAuth(http.HandlerFunc(h.listOntology)))
	runtime.Handle(http.MethodPost, "/v1/ontology/types", h.security.requireAuth(http.HandlerFunc(h.putOntology)))
	runtime.Handle(http.MethodPost, "/v1/entities/resolve", h.security.requireAuth(http.HandlerFunc(h.resolve)))
	runtime.Handle(http.MethodPost, "/v1/entities/feedback", h.security.requireAuth(http.HandlerFunc(h.feedback)))
	runtime.Handle(http.MethodPost, "/v1/extractions", h.security.requireAuth(http.HandlerFunc(h.extract)))
	runtime.Handle(http.MethodGet, "/v1/traits", h.security.requireAuth(http.HandlerFunc(h.listTraits)))
	runtime.Handle(http.MethodPost, "/v1/traits/lifecycle", h.security.requireAuth(http.HandlerFunc(h.transitionTrait)))
}

func (h *KnowledgeHandler) listOntology(w http.ResponseWriter, r *http.Request) {
	items, err := h.service.ListOntology(r.Context(), principal(r.Context()), r.URL.Query().Get("project_id"))
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"types": items})
}

func (h *KnowledgeHandler) putOntology(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID   string          `json:"project_id"`
		Kind        string          `json:"kind"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Schema      json.RawMessage `json:"schema"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	if err := h.service.PutOntology(r.Context(), principal(r.Context()), domain.OntologyType{ProjectID: input.ProjectID, Kind: input.Kind, Name: input.Name, Description: input.Description, Schema: input.Schema}); err != nil {
		httpError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *KnowledgeHandler) resolve(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID  string `json:"project_id"`
		Type       string `json:"type"`
		Key        string `json:"key"`
		Repository string `json:"repository,omitempty"`
		File       string `json:"file,omitempty"`
		Version    string `json:"version,omitempty"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	items, err := h.service.Resolve(r.Context(), principal(r.Context()), input.ProjectID, input.Type, input.Key, input.Repository, input.File, input.Version)
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": items, "merge_threshold": application.ResolutionMergeThreshold, "review_threshold": application.ResolutionReviewThreshold})
}

func (h *KnowledgeHandler) feedback(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID string `json:"project_id"`
		domain.EntityFeedbackRequest
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	if err := h.service.EntityFeedback(r.Context(), principal(r.Context()), input.ProjectID, input.EntityFeedbackRequest); err != nil {
		httpError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *KnowledgeHandler) extract(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID string `json:"project_id"`
		MemoryID  string `json:"memory_id"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	record, replayed, err := h.service.ExtractMemory(r.Context(), principal(r.Context()), input.ProjectID, input.MemoryID, r.Header.Get("Idempotency-Key"))
	if err != nil {
		httpError(w, r, err)
		return
	}
	if replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, http.StatusCreated, record)
}

func (h *KnowledgeHandler) listTraits(w http.ResponseWriter, r *http.Request) {
	items, err := h.service.ListTraits(r.Context(), principal(r.Context()), r.URL.Query().Get("project_id"), r.URL.Query().Get("memory_id"))
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"traits": items})
}

func (h *KnowledgeHandler) transitionTrait(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID   string `json:"project_id"`
		TraitID     string `json:"trait_id"`
		Action      string `json:"action"`
		SuccessorID string `json:"successor_id,omitempty"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	item, err := h.service.TransitionTrait(r.Context(), principal(r.Context()), input.ProjectID, input.TraitID, input.Action, input.SuccessorID)
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

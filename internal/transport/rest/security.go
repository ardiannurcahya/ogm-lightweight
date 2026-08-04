package rest

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

type SecurityHandler struct{ service *application.Security }

type principalContextKey struct{}

func NewSecurityHandler(service *application.Security) *SecurityHandler {
	return &SecurityHandler{service: service}
}

func (h *SecurityHandler) Register(runtime interface {
	Handle(string, string, http.Handler)
}) {
	runtime.Handle(http.MethodPost, "/v1/auth/login", http.HandlerFunc(h.login))
	runtime.Handle(http.MethodPost, "/v1/auth/refresh", http.HandlerFunc(h.refresh))
	runtime.Handle(http.MethodPost, "/v1/auth/logout", http.HandlerFunc(h.logout))
	runtime.Handle(http.MethodPost, "/v1/users", h.requireAuth(http.HandlerFunc(h.createUser)))
	runtime.Handle(http.MethodPost, "/v1/users/disable", h.requireAuth(http.HandlerFunc(h.disableUser)))
	runtime.Handle(http.MethodPost, "/v1/projects", h.requireAuth(http.HandlerFunc(h.createProject)))
	runtime.Handle(http.MethodPost, "/v1/projects/membership", h.requireAuth(http.HandlerFunc(h.membership)))
	runtime.Handle(http.MethodPost, "/v1/projects/api-keys", h.requireAuth(http.HandlerFunc(h.createKey)))
	runtime.Handle(http.MethodDelete, "/v1/projects/api-keys", h.requireAuth(http.HandlerFunc(h.revokeKey)))
	runtime.Handle(http.MethodPost, "/v1/legal-holds", h.requireAuth(http.HandlerFunc(h.createLegalHold)))
	runtime.Handle(http.MethodGet, "/v1/legal-holds", h.requireAuth(http.HandlerFunc(h.listLegalHolds)))
	runtime.Handle(http.MethodPost, "/v1/legal-holds/release", h.requireAuth(http.HandlerFunc(h.releaseLegalHold)))
}

func (h *SecurityHandler) createLegalHold(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID    string `json:"project_id"`
		ResourceType string `json:"resource_type"`
		ResourceID   string `json:"resource_id"`
		Reason       string `json:"reason"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	hold, err := h.service.CreateLegalHold(r.Context(), principal(r.Context()), input.ProjectID, input.ResourceType, input.ResourceID, input.Reason)
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, hold)
}

func (h *SecurityHandler) listLegalHolds(w http.ResponseWriter, r *http.Request) {
	holds, err := h.service.ListLegalHolds(r.Context(), principal(r.Context()), r.URL.Query().Get("project_id"))
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"holds": holds})
}

func (h *SecurityHandler) releaseLegalHold(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID string `json:"project_id"`
		HoldID    string `json:"hold_id"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	if err := h.service.ReleaseLegalHold(r.Context(), principal(r.Context()), input.ProjectID, input.HoldID); err != nil {
		httpError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type credentialsRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (h *SecurityHandler) login(w http.ResponseWriter, r *http.Request) {
	var input credentialsRequest
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	tokens, err := h.service.Login(r.Context(), input.Email, input.Password, clientIP(r))
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tokens)
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

func (h *SecurityHandler) refresh(w http.ResponseWriter, r *http.Request) {
	var input refreshRequest
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	tokens, err := h.service.Refresh(r.Context(), input.RefreshToken)
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tokens)
}

func (h *SecurityHandler) logout(w http.ResponseWriter, r *http.Request) {
	var input refreshRequest
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	if err := h.service.Logout(r.Context(), input.RefreshToken); err != nil {
		httpError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *SecurityHandler) createUser(w http.ResponseWriter, r *http.Request) {
	actor := principal(r.Context())
	var input struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Admin    bool   `json:"admin"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	user, err := h.service.CreateUser(r.Context(), actor, input.Email, input.Password, input.Admin)
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": user.ID, "email": user.Email, "admin": user.IsAdmin})
}

func (h *SecurityHandler) disableUser(w http.ResponseWriter, r *http.Request) {
	actor := principal(r.Context())
	var input struct {
		UserID string `json:"user_id"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	if err := h.service.DisableUser(r.Context(), actor, input.UserID); err != nil {
		httpError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *SecurityHandler) createProject(w http.ResponseWriter, r *http.Request) {
	actor := principal(r.Context())
	var input struct {
		Name string `json:"name"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	project, err := h.service.CreateProject(r.Context(), actor, input.Name)
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, project)
}

func (h *SecurityHandler) membership(w http.ResponseWriter, r *http.Request) {
	actor := principal(r.Context())
	var input struct {
		ProjectID string `json:"project_id"`
		UserID    string `json:"user_id"`
		Role      string `json:"role"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	if err := h.service.SetMembership(r.Context(), actor, input.ProjectID, input.UserID, input.Role); err != nil {
		httpError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *SecurityHandler) createKey(w http.ResponseWriter, r *http.Request) {
	actor := principal(r.Context())
	var input struct {
		ProjectID string     `json:"project_id"`
		Name      string     `json:"name"`
		Scopes    []string   `json:"scopes"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	key, secret, err := h.service.CreateAPIKey(r.Context(), actor, input.ProjectID, input.Name, input.Scopes, input.ExpiresAt)
	if err != nil {
		httpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": key.ID, "project_id": key.ProjectID, "name": key.Name, "scopes": key.Scopes, "secret": secret, "expires_at": key.ExpiresAt})
}

func (h *SecurityHandler) revokeKey(w http.ResponseWriter, r *http.Request) {
	actor := principal(r.Context())
	var input struct {
		ProjectID string `json:"project_id"`
		KeyID     string `json:"key_id"`
	}
	if !httpruntime.DecodeJSON(w, r, &input) {
		return
	}
	if err := h.service.RevokeAPIKey(r.Context(), actor, input.ProjectID, input.KeyID); err != nil {
		httpError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *SecurityHandler) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value, ok := bearerCredential(r.Header.Values("Authorization"))
		if !ok {
			httpError(w, r, domain.NewError(domain.ErrorUnauthenticated, errors.New("authorization required")))
			return
		}
		var actor application.Principal
		var err error
		if strings.HasPrefix(value, "ogm_") {
			actor, err = h.service.AuthenticateAPIKey(r.Context(), value)
		} else {
			actor, err = h.service.AuthenticateAccess(r.Context(), value)
		}
		if err != nil {
			httpError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalContextKey{}, actor)))
	})
}

func bearerCredential(headers []string) (string, bool) {
	if len(headers) != 1 || headers[0] == "" || strings.ContainsAny(headers[0], ",\r\n") {
		return "", false
	}
	value := headers[0]
	separator := strings.IndexByte(value, ' ')
	if separator <= 0 || separator == len(value)-1 || !strings.EqualFold(value[:separator], "Bearer") {
		return "", false
	}
	credential := value[separator+1:]
	if credential == "" || strings.ContainsAny(credential, " \t\r\n") {
		return "", false
	}
	return credential, true
}

func principal(ctx context.Context) application.Principal {
	actor, _ := ctx.Value(principalContextKey{}).(application.Principal)
	return actor
}

// clientIP returns the remote peer host for login rate limiting. Only the
// direct connection address is used; untrusted forwarding headers are ignored.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func httpError(w http.ResponseWriter, r *http.Request, err error) {
	httpruntime.WriteDomainError(w, r, err)
}

// errorEnvelope mirrors the public error shape used by
// httpruntime.WriteDomainError, so the safe 500 fallback below is identical
// to responses produced by the regular REST error helpers.
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorEnvelope{Error: errorBody{Code: code, Message: message, RequestID: w.Header().Get(httpruntime.RequestIDHeader)}})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		// The value cannot be encoded: fail with a safe generic 500 before any
		// success header is committed instead of shipping a truncated 200 body.
		writeJSONError(w, http.StatusInternalServerError, string(domain.ErrorInternal), "internal server error")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if _, err := w.Write(append(encoded, '\n')); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		slog.Warn("write JSON response failed",
			"request_id", w.Header().Get(httpruntime.RequestIDHeader),
			"status", status,
			"error", err,
		)
	}
}

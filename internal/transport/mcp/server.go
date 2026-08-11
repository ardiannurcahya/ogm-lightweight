package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/codebase"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

const (
	ProtocolVersion  = "2025-03-26"
	maxResponseBytes = 1 << 20
	maxStdioLine     = 1 << 20
)

var acceptedProtocolVersions = map[string]struct{}{
	ProtocolVersion: {},
	"2025-11-25":    {},
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type Services struct {
	Memory   *application.Memory
	Graph    *application.Graph
	Security *application.Security
	Codebase *codebase.Service
	Watcher  *codebase.Watcher
}

type Options struct {
	AllowedOrigins []string
	SessionTTL     time.Duration
	MaxSessions    int
	MaxBatchSize   int
}

type session struct {
	projectID, actorKind, actorID, principalSessionID string
	initialized, closed                               bool
	active                                            map[string]context.CancelFunc
	expiresAt                                         time.Time
	mu                                                sync.Mutex
}

type Server struct {
	services Services
	options  Options
	origins  map[string]struct{}
	sessions map[string]*session
	mu       sync.Mutex
	newID    func() string
	now      func() time.Time
}

func New(services Services) *Server { return NewWithOptions(services, Options{}) }

func NewWithOptions(services Services, options Options) *Server {
	if options.SessionTTL <= 0 {
		options.SessionTTL = 30 * time.Minute
	}
	if options.MaxSessions <= 0 {
		options.MaxSessions = 1000
	}
	if options.MaxBatchSize <= 0 {
		options.MaxBatchSize = 20
	}
	s := &Server{services: services, options: options, origins: make(map[string]struct{}), sessions: make(map[string]*session), newID: newSessionID, now: time.Now}
	for _, origin := range options.AllowedOrigins {
		s.origins[canonicalOrigin(origin)] = struct{}{}
	}
	return s
}

func (s *Server) Register(runtime interface {
	Handle(string, string, http.Handler)
}) {
	handler := http.HandlerFunc(s.serveHTTP)
	runtime.Handle(http.MethodPost, "/mcp", handler)
	runtime.Handle(http.MethodDelete, "/mcp", handler)
}

// Close cancels all active calls and removes every HTTP session.
func (s *Server) Close() {
	s.mu.Lock()
	sessions := s.sessions
	s.sessions = make(map[string]*session)
	s.mu.Unlock()
	for _, state := range sessions {
		state.close()
	}
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	origins := r.Header.Values("Origin")
	if len(origins) > 1 || len(origins) == 1 && (strings.ContainsAny(origins[0], ",\r\n") || !s.originAllowed(origins[0])) {
		http.Error(w, "Origin is not allowed", http.StatusForbidden)
		return
	}
	credential, ok := bearerCredential(r.Header.Values("Authorization"))
	if !ok {
		httpruntime.WriteDomainError(w, r, domain.NewError(domain.ErrorUnauthenticated, errors.New("authorization required")))
		return
	}
	actor, err := s.authenticate(r.Context(), credential)
	if err != nil {
		httpruntime.WriteDomainError(w, r, err)
		return
	}
	projectID := strings.TrimSpace(r.Header.Get("MCP-Project-ID"))
	if projectID == "" && actor.Kind == "api_key" {
		projectID = actor.ProjectID
	}
	if !domain.ValidID(projectID) {
		httpruntime.WriteDomainError(w, r, domain.NewError(domain.ErrorInvalidArgument, errors.New("MCP-Project-ID is required")))
		return
	}
	if _, err := s.services.Security.AuthorizeProject(r.Context(), actor, projectID, domain.ActionRead); err != nil {
		httpruntime.WriteDomainError(w, r, err)
		return
	}

	sessionID := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	if r.Method == http.MethodDelete {
		state := s.deleteSession(sessionID, actor, projectID)
		if sessionID == "" {
			http.Error(w, "Mcp-Session-Id is required", http.StatusBadRequest)
			return
		}
		if state == nil {
			http.Error(w, "MCP session not found", http.StatusNotFound)
			return
		}
		state.close()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	contentType, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	if strings.TrimSpace(contentType) != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	if !acceptsJSON(r.Header.Values("Accept")) {
		http.Error(w, "Accept must allow application/json", http.StatusNotAcceptable)
		return
	}
	messages, batch, parseResponse := decodeMessages(r.Body, s.options.MaxBatchSize)
	if parseResponse != nil {
		s.writeHTTPRPC(w, parseResponse, false)
		return
	}

	var state *session
	if sessionID == "" {
		if !validInitialBatch(messages) {
			http.Error(w, "MCP session not found", http.StatusNotFound)
			return
		}
		state = newSession(projectID, actor, s.now().Add(s.options.SessionTTL))
		if !validInitialize(messages[0]) {
			s.writeHTTPRPC(w, invalidParams(messages[0].ID), false)
			return
		}
		var stored bool
		sessionID, stored = s.storeSession(state)
		if !stored {
			http.Error(w, "MCP session capacity exceeded", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Mcp-Session-Id", sessionID)
	} else {
		state = s.loadSession(sessionID, actor, projectID)
		if state == nil {
			http.Error(w, "MCP session not found", http.StatusNotFound)
			return
		}
	}
	results := s.handleMessages(r.Context(), state, actor, messages)
	if state.isClosed() || r.Context().Err() != nil {
		s.removeSession(sessionID, state)
		state.close()
	}
	if len(results) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if batch {
		s.writeHTTPRPC(w, results, true)
	} else {
		s.writeHTTPRPC(w, results[0], false)
	}
}

func (s *Server) writeHTTPRPC(w http.ResponseWriter, value any, batch bool) {
	encoded, err := boundedMarshal(value)
	if err != nil {
		encoded, _ = json.Marshal(internalError(nil))
		batch = false
	}
	_ = batch
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(encoded, '\n'))
}

// ServeStdio runs newline-delimited JSON values. Context cancellation can only
// interrupt reads when input implements io.ReadCloser; plain io.Reader has no
// general cancellation mechanism in Go.
func (s *Server) ServeStdio(ctx context.Context, input io.Reader, output io.Writer, credential, projectID string) error {
	if strings.TrimSpace(credential) == "" || !domain.ValidID(projectID) {
		return errors.New("MCP credential and project environment are required")
	}
	ctx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()
	state := newSession(projectID, application.Principal{}, time.Time{})
	defer state.close()
	if closer, ok := input.(io.ReadCloser); ok {
		go func() { <-ctx.Done(); _ = closer.Close() }()
	}
	lines := newLineReader(input, maxStdioLine)
	type outgoing struct{ value any }
	responses := make(chan outgoing, s.options.MaxBatchSize)
	readDone := make(chan error, 1)
	var calls sync.WaitGroup
	go func() {
		defer func() { calls.Wait(); close(responses) }()
		for {
			line, err := lines.readLine()
			if err != nil {
				readDone <- err
				return
			}
			messages, batch, parseResponse := decodeMessages(bytes.NewReader(line), s.options.MaxBatchSize)
			if parseResponse != nil {
				select {
				case responses <- outgoing{parseResponse}:
				case <-ctx.Done():
				}
				continue
			}
			actor, authErr := s.authenticate(ctx, credential)
			if authErr == nil {
				_, authErr = s.services.Security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead)
			}
			if authErr != nil {
				select {
				case responses <- outgoing{domainRPCError(firstID(messages), authErr)}:
				case <-ctx.Done():
				}
				continue
			}
			process := func() any {
				results := s.handleMessages(ctx, state, actor, messages)
				if len(results) == 0 {
					return nil
				}
				if batch {
					return results
				}
				return results[0]
			}
			if hasLongCall(messages) {
				calls.Add(1)
				go func() {
					defer calls.Done()
					value := process()
					select {
					case responses <- outgoing{value}:
					case <-ctx.Done():
					}
				}()
			} else {
				value := process()
				select {
				case responses <- outgoing{value}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case item, ok := <-responses:
			if !ok {
				err := <-readDone
				if errors.Is(err, io.EOF) || ctx.Err() != nil {
					return nil
				}
				return err
			}
			if item.value == nil {
				if state.isClosed() {
					return nil
				}
				continue
			}
			encoded, err := boundedMarshal(item.value)
			if err != nil {
				encoded, _ = json.Marshal(internalError(nil))
			}
			if _, err := output.Write(append(encoded, '\n')); err != nil {
				return err
			}
			if state.isClosed() {
				return nil
			}
		}
	}
}

func hasLongCall(messages []request) bool {
	for _, message := range messages {
		if message.Method == "tools/call" || message.Method == "resources/read" {
			return true
		}
	}
	return false
}

func (s *Server) handleMessages(ctx context.Context, state *session, actor application.Principal, messages []request) []*response {
	results := make([]*response, 0, len(messages))
	for _, message := range messages {
		if result := s.handle(ctx, state, actor, message); result != nil {
			results = append(results, result)
		}
	}
	return results
}

func (s *Server) handle(parent context.Context, state *session, actor application.Principal, message request) *response {
	if message.JSONRPC != "2.0" || message.Method == "" || !validID(message.ID) {
		return invalidRequest(message.ID)
	}
	if len(message.ID) == 0 {
		if message.Method == "notifications/cancelled" {
			var p struct {
				RequestID json.RawMessage `json:"requestId"`
				Reason    string          `json:"reason,omitempty"`
			}
			if decodeStrict(message.Params, &p) == nil && validRequestID(p.RequestID) {
				state.cancel(string(p.RequestID))
			}
			return nil
		}
		if message.Method == "notifications/initialized" && state.initializing() {
			state.markInitialized()
		}
		return nil
	}
	if !state.reserve(string(message.ID)) {
		return rpcFailure(message.ID, -32600, "duplicate request id", nil)
	}
	ctx, cancel := context.WithCancel(parent)
	state.activate(string(message.ID), cancel)
	defer state.remove(string(message.ID))
	if message.Method != "initialize" && !state.ready() {
		return rpcFailure(message.ID, -32002, "server is not initialized", nil)
	}
	var result any
	var err error
	switch message.Method {
	case "initialize":
		if !validInitialize(message) {
			err = errors.New("invalid params")
			break
		}
		state.beginInitialize()
		result = map[string]any{"protocolVersion": ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{"listChanged": false}, "resources": map[string]any{"subscribe": false, "listChanged": false}}, "serverInfo": map[string]string{"name": "ogm-lightweight", "version": "1.0.0"}, "instructions": "Recall before work; observe evidence; commit only durable conclusions."}
	case "tools/list":
		result = map[string]any{"tools": tools()}
	case "tools/call":
		result, err = s.callTool(ctx, actor, state.projectID, message.Params)
		if err != nil && !strings.HasPrefix(err.Error(), "invalid params") && !errors.Is(err, context.Canceled) {
			result = toolError(err)
			err = nil
		}
	case "resources/list":
		result = map[string]any{"resources": resources()}
	case "resources/templates/list":
		result = map[string]any{"resourceTemplates": resourceTemplates()}
	case "resources/read":
		result, err = s.readResource(ctx, actor, state.projectID, message.Params)
	case "ping":
		result = map[string]any{}
	case "shutdown":
		state.close()
		result = map[string]any{}
	default:
		return rpcFailure(message.ID, -32601, "method not found", nil)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return rpcFailure(message.ID, -32800, "request cancelled", nil)
		}
		if strings.HasPrefix(err.Error(), "invalid params") {
			return invalidParams(message.ID)
		}
		return domainRPCError(message.ID, err)
	}
	return &response{JSONRPC: "2.0", ID: message.ID, Result: result}
}

func validInitialize(message request) bool {
	if message.JSONRPC != "2.0" || message.Method != "initialize" || len(message.ID) == 0 || !validID(message.ID) {
		return false
	}
	var p struct {
		ProtocolVersion string          `json:"protocolVersion"`
		Capabilities    json.RawMessage `json:"capabilities"`
		ClientInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	if decodeStrict(message.Params, &p) != nil {
		return false
	}
	_, supported := acceptedProtocolVersions[p.ProtocolVersion]
	return supported && jsonObject(p.Capabilities) && p.ClientInfo.Name != "" && p.ClientInfo.Version != ""
}

func jsonObject(raw json.RawMessage) bool {
	var value map[string]json.RawMessage
	return len(raw) > 0 && json.Unmarshal(raw, &value) == nil && value != nil
}

func decodeMessages(reader io.Reader, maximum int) ([]request, bool, *response) {
	var raw json.RawMessage
	decoder := json.NewDecoder(reader)
	if err := decoder.Decode(&raw); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return nil, false, parseError(nil)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false, parseError(nil)
	}
	if trimmed[0] != '[' {
		var value request
		if decodeRequest(trimmed, &value) != nil {
			return nil, false, invalidRequest(nil)
		}
		return []request{value}, false, nil
	}
	var items []json.RawMessage
	if json.Unmarshal(trimmed, &items) != nil {
		return nil, true, parseError(nil)
	}
	if len(items) == 0 || len(items) > maximum {
		return nil, true, invalidRequest(nil)
	}
	messages := make([]request, len(items))
	for i := range items {
		if decodeRequest(items[i], &messages[i]) != nil {
			messages[i] = request{}
		}
	}
	return messages, true, nil
}

func decodeRequest(raw []byte, target *request) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return errors.New("invalid request")
	}
	return nil
}
func validInitialBatch(messages []request) bool {
	return len(messages) > 0 && messages[0].Method == "initialize"
}
func firstID(messages []request) json.RawMessage {
	if len(messages) == 0 {
		return nil
	}
	return messages[0].ID
}

func (s *Server) authenticate(ctx context.Context, credential string) (application.Principal, error) {
	if strings.HasPrefix(credential, "ogm_") {
		return s.services.Security.AuthenticateAPIKey(ctx, credential)
	}
	return s.services.Security.AuthenticateAccess(ctx, credential)
}
func bearerCredential(headers []string) (string, bool) {
	if len(headers) != 1 || strings.ContainsAny(headers[0], ",\r\n") {
		return "", false
	}
	parts := strings.Split(headers[0], " ")
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" || strings.ContainsAny(parts[1], "\t\r\n") {
		return "", false
	}
	return parts[1], true
}
func acceptsJSON(values []string) bool {
	if len(values) == 0 {
		return true
	}
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			media := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
			if media == "application/json" || media == "application/*" || media == "*/*" {
				return true
			}
		}
	}
	return false
}
func canonicalOrigin(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else if scheme == "http" {
			port = "80"
		}
	}
	if (scheme != "http" && scheme != "https") || host == "" || port == "" {
		return ""
	}
	return scheme + "://" + host + ":" + port
}
func (s *Server) originAllowed(raw string) bool {
	canonical := canonicalOrigin(raw)
	_, ok := s.origins[canonical]
	return canonical != "" && ok
}

func newSession(projectID string, actor application.Principal, expiry time.Time) *session {
	return &session{projectID: projectID, actorKind: actor.Kind, actorID: actor.ID, principalSessionID: actor.SessionID, active: make(map[string]context.CancelFunc), expiresAt: expiry}
}
func (s *Server) cleanupLocked(now time.Time) {
	for id, state := range s.sessions {
		if state.expired(now) || state.isClosed() {
			delete(s.sessions, id)
			state.close()
		}
	}
}
func (s *Server) storeSession(state *session) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(s.now())
	if len(s.sessions) >= s.options.MaxSessions {
		return "", false
	}
	id := s.newID()
	s.sessions[id] = state
	return id, true
}
func (s *Server) loadSession(id string, actor application.Principal, projectID string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(s.now())
	state := s.sessions[id]
	if state == nil || !state.matches(actor, projectID) {
		return nil
	}
	state.touch(s.now().Add(s.options.SessionTTL))
	return state
}
func (s *Server) deleteSession(id string, actor application.Principal, projectID string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(s.now())
	state := s.sessions[id]
	if state == nil || !state.matches(actor, projectID) {
		return nil
	}
	delete(s.sessions, id)
	return state
}
func (s *Server) removeSession(id string, state *session) {
	s.mu.Lock()
	if s.sessions[id] == state {
		delete(s.sessions, id)
	}
	s.mu.Unlock()
}
func (state *session) matches(actor application.Principal, projectID string) bool {
	return state.projectID == projectID && state.actorKind == actor.Kind && state.actorID == actor.ID && state.principalSessionID == actor.SessionID
}
func (state *session) touch(expiry time.Time) {
	state.mu.Lock()
	state.expiresAt = expiry
	state.mu.Unlock()
}
func (state *session) expired(now time.Time) bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	return !state.expiresAt.IsZero() && !now.Before(state.expiresAt)
}

// reserve marks a request ID as outstanding so that concurrent batches cannot
// process the same ID twice, mirroring the active-cancellation map lifecycle.
// Unlike the former permanent seen set, an ID is released again by remove when
// the request completes or cancels, so a client may legitimately reuse an ID
// later in the session (JSON-RPC 2.0 only requires uniqueness per outstanding
// request), and memory stays bounded by in-flight concurrency.
// The reservation inserts a nil cancel entry so the ID is present in a
// concurrent close() snapshot; close() skips nil entries on purpose because a
// still-activating request cancels itself: activate() re-checks closed and
// invokes its context cancel when the session is already closed.
func (state *session) reserve(id string) bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.active == nil {
		state.active = make(map[string]context.CancelFunc)
	}
	if _, exists := state.active[id]; exists {
		return false
	}
	state.active[id] = nil
	return true
}
func (state *session) activate(id string, cancel context.CancelFunc) {
	state.mu.Lock()
	if state.active == nil {
		state.active = make(map[string]context.CancelFunc)
	}
	state.active[id] = cancel
	closed := state.closed
	state.mu.Unlock()
	// close() snapshots active and cancels only entries that already hold a
	// cancel function, so an activation racing with close() would otherwise
	// leave its request context uncancelled. Re-checking closed under the
	// same lock closes that window: the cancel still is recorded, but it is
	// invoked immediately when the session has already been closed.
	if closed {
		cancel()
	}
}
func (state *session) add(id string, cancel context.CancelFunc) { state.activate(id, cancel) }
func (state *session) remove(id string)                         { state.mu.Lock(); delete(state.active, id); state.mu.Unlock() }
func (state *session) cancel(id string) {
	state.mu.Lock()
	cancel := state.active[id]
	state.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
func (state *session) close() {
	state.mu.Lock()
	if state.closed {
		state.mu.Unlock()
		return
	}
	state.closed = true
	cancels := make([]context.CancelFunc, 0, len(state.active))
	for _, cancel := range state.active {
		if cancel != nil {
			cancels = append(cancels, cancel)
		}
	}
	state.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}
func (state *session) ready() bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.initialized && !state.closed
}
func (state *session) initializing() bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	return !state.closed && !state.initialized
}
func (state *session) beginInitialize() {
	state.mu.Lock()
	state.initialized = false
	state.mu.Unlock()
}
func (state *session) markInitialized() { state.mu.Lock(); state.initialized = true; state.mu.Unlock() }
func (state *session) isClosed() bool   { state.mu.Lock(); defer state.mu.Unlock(); return state.closed }

func validID(id json.RawMessage) bool {
	if len(id) == 0 {
		return true
	}
	if bytes.Equal(bytes.TrimSpace(id), []byte("null")) {
		return false
	}
	return validRequestID(id)
}
func validRequestID(id json.RawMessage) bool {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(id))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return false
	}
	switch value.(type) {
	case string, json.Number:
		return true
	}
	return false
}
func decodeStrict(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		raw = []byte(`{}`)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return errors.New("invalid params")
	}
	return nil
}
func boundedMarshal(value any) ([]byte, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(encoded) > maxResponseBytes {
		return nil, errors.New("MCP response is too large")
	}
	return encoded, nil
}
func parseError(id json.RawMessage) *response { return rpcFailure(id, -32700, "parse error", nil) }
func invalidRequest(id json.RawMessage) *response {
	return rpcFailure(id, -32600, "invalid request", nil)
}
func invalidParams(id json.RawMessage) *response {
	return rpcFailure(id, -32602, "invalid params", nil)
}
func internalError(id json.RawMessage) *response {
	return rpcFailure(id, -32603, "internal error", nil)
}
func rpcFailure(id json.RawMessage, code int, message string, data any) *response {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message, Data: data}}
}
func domainRPCError(id json.RawMessage, err error) *response {
	var d *domain.Error
	if !errors.As(err, &d) {
		return internalError(id)
	}
	code := map[domain.ErrorCode]int{domain.ErrorInvalidArgument: -32602, domain.ErrorUnauthenticated: -32001, domain.ErrorPermissionDenied: -32003, domain.ErrorNotFound: -32004, domain.ErrorConflict: -32009, domain.ErrorFailedPrecondition: -32012, domain.ErrorRateLimited: -32029, domain.ErrorResourceExhausted: -32013, domain.ErrorProviderUnavailable: -32014}[d.Code()]
	if code == 0 {
		code = -32603
	}
	return rpcFailure(id, code, string(d.Code()), map[string]string{"code": string(d.Code())})
}
func toolError(err error) map[string]any {
	text := "tool execution failed"
	var d *domain.Error
	if errors.As(err, &d) {
		text = string(d.Code())
	}
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": true}
}
func newSessionID() string {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic("cryptographic randomness unavailable")
	}
	return hex.EncodeToString(value[:])
}

type lineReader struct {
	reader io.Reader
	buffer []byte
	limit  int
}

func newLineReader(reader io.Reader, limit int) *lineReader {
	return &lineReader{reader: reader, limit: limit}
}
func (r *lineReader) readLine() ([]byte, error) {
	var one [4096]byte
	for {
		if index := bytes.IndexByte(r.buffer, '\n'); index >= 0 {
			line := append([]byte(nil), r.buffer[:index]...)
			r.buffer = r.buffer[index+1:]
			if len(line) > r.limit {
				return nil, errors.New("MCP message is too large")
			}
			return line, nil
		}
		if len(r.buffer) > r.limit {
			return nil, errors.New("MCP message is too large")
		}
		count, err := r.reader.Read(one[:])
		if count > 0 {
			r.buffer = append(r.buffer, one[:count]...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(bytes.TrimSpace(r.buffer)) > 0 {
				line := append([]byte(nil), r.buffer...)
				r.buffer = nil
				return line, nil
			}
			return nil, err
		}
	}
}
func resourceContent(uri string, value any) (map[string]any, error) {
	encoded, err := boundedMarshal(value)
	if err != nil {
		return nil, err
	}
	return map[string]any{"contents": []map[string]string{{"uri": uri, "mimeType": "application/json", "text": string(encoded)}}}, nil
}
func parseResourceURI(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "ogm" || parsed.Host != "project" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" || parsed.RawPath != "" || !strings.HasPrefix(parsed.Path, "/") {
		return nil, errors.New("invalid params")
	}
	return parsed, nil
}
func parseLimit(value string, maximum int) (int, error) {
	if value == "" {
		return min(20, maximum), nil
	}
	limit, err := strconv.Atoi(value)
	if err != nil || limit <= 0 || limit > maximum {
		return 0, errors.New("invalid params")
	}
	return limit, nil
}

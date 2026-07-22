package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/repository"
)

const (
	maxEpisodeJSON   = 256 << 10
	maxMemoryJSON    = 128 << 10
	maxFutureSkew    = 5 * time.Minute
	maxIDLength      = 200
	maxMetadataValue = 2048
)

var (
	assignmentSecret  = regexp.MustCompile(`(?i)(\b(?:authorization|credential|cookie|private[_-]?key|ssh[_-]?key|access[_-]?key|api[_-]?key|access[_-]?token|auth[_-]?token|password|passwd|pwd|secret)\b\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s,;]+)`)
	headerSecret      = regexp.MustCompile(`(?i)(\b(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key)\s*:\s*)[^\r\n]+`)
	authSecret        = regexp.MustCompile(`(?i)(\b(?:Basic|Bearer)\s+)[A-Za-z0-9._~+/=-]+`)
	credentialSecret  = regexp.MustCompile(`\b(?:ogm|rfr)_[A-Za-z0-9_-]+\b`)
	pemSecret         = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*(?:PRIVATE KEY|CERTIFICATE)-----.*?-----END [A-Z0-9 ]*(?:PRIVATE KEY|CERTIFICATE)-----`)
	dsnSecret         = regexp.MustCompile(`(?i)\b(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis|amqp(?:s)?)://[^\s"']+`)
	urlUserinfoSecret = regexp.MustCompile(`(?i)\bhttps?://[^\s/@:]+:[^\s/@]+@[^\s"']+`)
)

type Memory struct {
	repository repository.Memory
	security   *Security
	now        func() time.Time
}

type legalHoldPolicy interface {
	CheckLegalHold(context.Context, string, []string, []string) error
}

type CreateEpisodeInput struct {
	ProjectID      string
	Kind           string
	Observation    json.RawMessage
	Metadata       domain.EpisodeMetadata
	ObservedAt     time.Time
	IdempotencyKey string
}

type CommitMemoryInput struct {
	ProjectID      string
	Type           string
	Content        json.RawMessage
	Confidence     float64
	References     []domain.EpisodeReference
	IdempotencyKey string
}

type FeedbackInput struct {
	ProjectID      string
	MemoryID       string
	Kind           string
	Detail         json.RawMessage
	Content        json.RawMessage
	Confidence     *float64
	References     []domain.EpisodeReference
	TargetID       string
	IdempotencyKey string
}

func NewMemory(repository repository.Memory, security *Security) *Memory {
	return &Memory{repository: repository, security: security, now: time.Now}
}

func (s *Memory) CreateEpisode(ctx context.Context, actor Principal, input CreateEpisodeInput) (domain.Episode, bool, error) {
	authorized, err := s.security.AuthorizeProject(ctx, actor, input.ProjectID, domain.ActionWrite)
	if err != nil {
		return domain.Episode{}, false, err
	}
	input.Kind = strings.ToLower(strings.TrimSpace(input.Kind))
	input.IdempotencyKey = strings.TrimSpace(input.IdempotencyKey)
	if !validProjectAndKey(input.ProjectID, input.IdempotencyKey) || !domain.ValidEpisodeKind(input.Kind) {
		return domain.Episode{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("valid kind and idempotency key are required"))
	}
	observation, err := sanitizeJSON(input.Observation, maxEpisodeJSON)
	if err != nil {
		return domain.Episode{}, false, err
	}
	if err := validateMetadata(input.Metadata); err != nil {
		return domain.Episode{}, false, err
	}
	metadata := redactMetadata(input.Metadata)
	now := s.now().UTC()
	observedAt := input.ObservedAt.UTC()
	hashObservedAt := observedAt
	if input.ObservedAt.IsZero() {
		observedAt = now
		hashObservedAt = time.Time{}
	}
	if observedAt.After(now.Add(maxFutureSkew)) {
		return domain.Episode{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("observed_at is too far in the future"))
	}
	hash := hashJSON(struct {
		Kind        string                 `json:"kind"`
		Observation json.RawMessage        `json:"observation"`
		Metadata    domain.EpisodeMetadata `json:"metadata"`
		ObservedAt  time.Time              `json:"observed_at"`
	}{input.Kind, observation, metadata, hashObservedAt})
	episode := domain.Episode{ID: newID(), ProjectID: input.ProjectID, Kind: input.Kind, Observation: observation, Metadata: metadata, ContentHash: hash, IdempotencyKey: input.IdempotencyKey, ObservedAt: observedAt, CreatedAt: now, CreatedByType: authorized.Kind, CreatedByID: authorized.ID}
	stored, duplicate, err := s.repository.CreateEpisode(ctx, input.ProjectID, episode, audit(input.ProjectID, authorized, "episode.create", "episode", episode.ID, now))
	return stored, duplicate, err
}

func (s *Memory) Commit(ctx context.Context, actor Principal, input CommitMemoryInput) (domain.Memory, bool, error) {
	authorized, err := s.security.AuthorizeProject(ctx, actor, input.ProjectID, domain.ActionWrite)
	if err != nil {
		return domain.Memory{}, false, err
	}
	input.Type = strings.ToLower(strings.TrimSpace(input.Type))
	input.IdempotencyKey = strings.TrimSpace(input.IdempotencyKey)
	if !validProjectAndKey(input.ProjectID, input.IdempotencyKey) || !domain.ValidMemoryType(input.Type) || input.Confidence < 0 || input.Confidence > 1 {
		return domain.Memory{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid memory type, confidence, or idempotency key"))
	}
	content, err := sanitizeJSONObject(input.Content, maxMemoryJSON)
	if err != nil {
		return domain.Memory{}, false, err
	}
	if err := domain.ValidateReferences(input.References); err != nil {
		return domain.Memory{}, false, err
	}
	if err := validateTypedContent(input.Type, content); err != nil {
		return domain.Memory{}, false, err
	}
	if input.Type == "bugfix" && jsonBoolean(content, "verified") && !hasPurpose(input.References, "verification") {
		return domain.Memory{}, false, domain.NewError(domain.ErrorFailedPrecondition, errors.New("verified bugfix requires verification evidence"))
	}
	now := s.now().UTC()
	id := newID()
	hash := hashJSON(struct {
		Type       string                    `json:"type"`
		Content    json.RawMessage           `json:"content"`
		Confidence float64                   `json:"confidence"`
		References []domain.EpisodeReference `json:"references"`
	}{input.Type, content, input.Confidence, input.References})
	memory := domain.Memory{ID: id, ProjectID: input.ProjectID, Type: input.Type, Content: content, ContentHash: hash, Confidence: input.Confidence, Status: "active", Version: 1, RootID: id, IdempotencyKey: input.IdempotencyKey, CreatedAt: now, UpdatedAt: now, CreatedByType: authorized.Kind, CreatedByID: authorized.ID}
	stored, duplicate, err := s.repository.CreateMemory(ctx, input.ProjectID, memory, input.References, audit(input.ProjectID, authorized, "memory.commit", "memory", id, now))
	return stored, duplicate, err
}

func (s *Memory) Detail(ctx context.Context, actor Principal, projectID, memoryID string, includeInactive bool) (domain.MemoryDetail, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return domain.MemoryDetail{}, err
	}
	return s.repository.MemoryDetail(ctx, projectID, memoryID, includeInactive)
}

// Confidence rules are deterministic: confirm +0.10, reject 0, stale -0.20,
// verified 1.0. Corrected versions retain confidence unless explicitly set.
func (s *Memory) Feedback(ctx context.Context, actor Principal, input FeedbackInput) (domain.MemoryDetail, bool, error) {
	authorized, err := s.security.AuthorizeProject(ctx, actor, input.ProjectID, domain.ActionWrite)
	if err != nil {
		return domain.MemoryDetail{}, false, err
	}
	input.MemoryID = strings.TrimSpace(input.MemoryID)
	input.TargetID = strings.TrimSpace(input.TargetID)
	input.IdempotencyKey = strings.TrimSpace(input.IdempotencyKey)
	if !domain.ValidID(input.ProjectID) || !domain.ValidID(input.MemoryID) || input.IdempotencyKey == "" || len(input.IdempotencyKey) > maxIDLength || input.TargetID != "" && !domain.ValidID(input.TargetID) {
		return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid project, memory, target, or idempotency key"))
	}
	current, err := s.repository.MemoryDetail(ctx, input.ProjectID, input.MemoryID, true)
	if err != nil {
		return domain.MemoryDetail{}, false, err
	}
	kind := strings.ToLower(strings.TrimSpace(input.Kind))
	if !validFeedbackKind(kind) {
		return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid feedback kind"))
	}
	if kind == "reject" || kind == "stale" || kind == "correct" || kind == "merge" || kind == "supersede" {
		if policy, ok := s.repository.(legalHoldPolicy); ok {
			if err := policy.CheckLegalHold(ctx, input.ProjectID, []string{input.MemoryID, input.TargetID}, nil); err != nil {
				return domain.MemoryDetail{}, false, err
			}
		}
	}
	detail := json.RawMessage(`{}`)
	if len(input.Detail) > 0 {
		detail, err = sanitizeJSONObject(input.Detail, 32<<10)
		if err != nil {
			return domain.MemoryDetail{}, false, err
		}
	}
	if err := domain.ValidateReferences(input.References); err != nil {
		return domain.MemoryDetail{}, false, err
	}
	if input.TargetID != "" {
		var detailObject map[string]any
		_ = json.Unmarshal(detail, &detailObject)
		detailObject["target_id"] = input.TargetID
		detail, _ = json.Marshal(detailObject)
	}
	now := s.now().UTC()
	feedback := domain.MemoryFeedback{ID: newID(), MemoryID: input.MemoryID, Kind: kind, Detail: detail, CreatedAt: now, ActorType: authorized.Kind, ActorID: authorized.ID}
	var replacement *domain.Memory
	switch kind {
	case "confirm":
		current.Memory.Confidence = min(1, current.Memory.Confidence+0.10)
	case "reject":
		current.Memory.Confidence, current.Memory.Status = 0, "invalidated"
	case "stale":
		current.Memory.Confidence, current.Memory.Status = max(0, current.Memory.Confidence-0.20), "stale"
	case "verified":
		if !hasPurpose(input.References, "verification") {
			return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorFailedPrecondition, errors.New("verified feedback requires verification evidence"))
		}
		current.Memory.Confidence = 1
	case "correct", "merge":
		if kind == "merge" && strings.TrimSpace(input.TargetID) == "" {
			return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("merge target is required"))
		}
		if kind == "merge" {
			if input.TargetID == input.MemoryID {
				return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("memory cannot merge with itself"))
			}
			target, err := s.repository.MemoryDetail(ctx, input.ProjectID, input.TargetID, false)
			if err != nil {
				return domain.MemoryDetail{}, false, err
			}
			if target.Memory.Type != current.Memory.Type {
				return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("merge inputs must have the same type"))
			}
		}
		content, contentErr := sanitizeJSONObject(input.Content, maxMemoryJSON)
		if contentErr != nil {
			return domain.MemoryDetail{}, false, contentErr
		}
		if err := validateTypedContent(current.Memory.Type, content); err != nil {
			return domain.MemoryDetail{}, false, err
		}
		if current.Memory.Type == "bugfix" && jsonBoolean(content, "verified") && !hasPurpose(input.References, "verification") {
			return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorFailedPrecondition, errors.New("verified bugfix requires verification evidence"))
		}
		confidence := current.Memory.Confidence
		if input.Confidence != nil {
			confidence = *input.Confidence
		}
		if confidence < 0 || confidence > 1 {
			return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("confidence must be between zero and one"))
		}
		value := domain.Memory{ID: newID(), ProjectID: input.ProjectID, Type: current.Memory.Type, Content: content, ContentHash: hashJSON(content), Confidence: confidence, Status: "active", Version: current.Memory.Version + 1, RootID: current.Memory.RootID, SupersedesID: current.Memory.ID, CreatedAt: now, UpdatedAt: now, CreatedByType: authorized.Kind, CreatedByID: authorized.ID}
		replacement = &value
	case "supersede":
		if strings.TrimSpace(input.TargetID) == "" {
			return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("superseding memory is required"))
		}
		if input.TargetID == input.MemoryID {
			return domain.MemoryDetail{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("memory cannot supersede itself"))
		}
		if _, err := s.repository.MemoryDetail(ctx, input.ProjectID, input.TargetID, false); err != nil {
			return domain.MemoryDetail{}, false, err
		}
		current.Memory.Status = "superseded"
	}
	current.Memory.UpdatedAt = now
	payloadHash := hashJSON(struct {
		MemoryID   string                    `json:"memory_id"`
		Kind       string                    `json:"kind"`
		Detail     json.RawMessage           `json:"detail"`
		Content    json.RawMessage           `json:"content,omitempty"`
		Confidence *float64                  `json:"confidence,omitempty"`
		References []domain.EpisodeReference `json:"references,omitempty"`
		TargetID   string                    `json:"target_id,omitempty"`
	}{input.MemoryID, kind, detail, input.Content, input.Confidence, input.References, input.TargetID})
	feedback.IdempotencyKey, feedback.PayloadHash, feedback.TargetID, feedback.Confidence = input.IdempotencyKey, payloadHash, input.TargetID, input.Confidence
	event := audit(input.ProjectID, authorized, "memory.feedback."+kind, "memory", input.MemoryID, now)
	return s.repository.ApplyMemoryFeedback(ctx, input.ProjectID, feedback, current.Memory, replacement, input.References, event)
}

func (s *Memory) SetStatus(ctx context.Context, actor Principal, projectID, memoryID, status, idempotencyKey string) (bool, error) {
	authorized, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionWrite)
	if err != nil {
		return false, err
	}
	projectID, memoryID, idempotencyKey = strings.TrimSpace(projectID), strings.TrimSpace(memoryID), strings.TrimSpace(idempotencyKey)
	if !domain.ValidID(projectID) || !domain.ValidID(memoryID) || idempotencyKey == "" || len(idempotencyKey) > maxIDLength {
		return false, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid project, memory, or idempotency key"))
	}
	switch status {
	case "archived", "invalidated":
	default:
		return false, domain.NewError(domain.ErrorInvalidArgument, errors.New("status must be archived or invalidated"))
	}
	if policy, ok := s.repository.(legalHoldPolicy); ok {
		if err := policy.CheckLegalHold(ctx, projectID, []string{memoryID}, nil); err != nil {
			return false, err
		}
	}
	now := s.now().UTC()
	return s.repository.SetMemoryStatus(ctx, projectID, memoryID, status, idempotencyKey, hashJSON(struct{ MemoryID, Status string }{memoryID, status}), audit(projectID, authorized, "memory."+status, "memory", memoryID, now), now)
}

func (s *Memory) HardDelete(ctx context.Context, actor Principal, projectID, memoryID string) error {
	if !domain.ValidID(projectID) || !domain.ValidID(memoryID) {
		return domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid project or memory ID"))
	}
	authorized, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionDelete)
	if err != nil {
		return err
	}
	if policy, ok := s.repository.(legalHoldPolicy); ok {
		if err := policy.CheckLegalHold(ctx, projectID, []string{memoryID}, nil); err != nil {
			return err
		}
	}
	return s.repository.HardDeleteMemory(ctx, projectID, memoryID, audit(projectID, authorized, "memory.hard_delete", "memory", memoryID, s.now().UTC()))
}

// ProjectProfile returns bounded project metadata after the same read check as REST.
func (s *Memory) ProjectProfile(ctx context.Context, actor Principal, projectID string) (domain.ProjectProfile, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return domain.ProjectProfile{}, err
	}
	return s.repository.ProjectProfile(ctx, projectID)
}

// Recent returns at most 50 active memories without their potentially large evidence graph.
func (s *Memory) Recent(ctx context.Context, actor Principal, projectID string, limit int) ([]domain.Memory, error) {
	return s.Page(ctx, actor, projectID, limit, 0)
}

func (s *Memory) Page(ctx context.Context, actor Principal, projectID string, limit, offset int) ([]domain.Memory, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	if offset < 0 || offset > 1_000_000 {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid memory page offset"))
	}
	return s.repository.MemoryPage(ctx, projectID, limit, offset)
}

// EntityDetail returns one project-scoped entity after the shared read authorization check.
func (s *Memory) EntityDetail(ctx context.Context, actor Principal, projectID, entityID string) (domain.Entity, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return domain.Entity{}, err
	}
	if !domain.ValidID(entityID) {
		return domain.Entity{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid entity ID"))
	}
	return s.repository.EntityDetail(ctx, projectID, entityID)
}

func sanitizeJSON(raw json.RawMessage, limit int) (json.RawMessage, error) {
	if len(raw) == 0 || len(raw) > limit {
		return nil, domain.NewError(domain.ErrorResourceExhausted, errors.New("JSON content is empty or too large"))
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("content must be valid JSON"))
	}
	if decoder.Decode(&struct{}{}) == nil {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("content must contain one JSON value"))
	}
	value = redactValue(value)
	encoded, _ := json.Marshal(value)
	return encoded, nil
}

func sanitizeJSONObject(raw json.RawMessage, limit int) (json.RawMessage, error) {
	encoded, err := sanitizeJSON(raw, limit)
	if err != nil {
		return nil, err
	}
	var object map[string]any
	if json.Unmarshal(encoded, &object) != nil || object == nil {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("content must be a JSON object"))
	}
	return encoded, nil
}

func validateDeclarativeJSONObject(raw json.RawMessage, limit int) (json.RawMessage, error) {
	if len(raw) == 0 || len(raw) > limit {
		return nil, domain.NewError(domain.ErrorResourceExhausted, errors.New("JSON content is empty or too large"))
	}
	var object map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&object); err != nil || object == nil {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("content must be a JSON object"))
	}
	if decoder.Decode(&struct{}{}) == nil {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("content must contain one JSON value"))
	}
	if containsSecretValue(object) {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("declarative JSON must not contain credentials"))
	}
	encoded, _ := json.Marshal(object)
	return encoded, nil
}

func rejectSecretsInJSON(raw json.RawMessage) error {
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil || containsSecretValue(value) {
		return errors.New("unsafe JSON")
	}
	return nil
}

func containsSecretValue(value any) bool {
	return containsSecretValueAt("", value)
}

func containsSecretValueAt(parent string, value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if containsSecretValueAt(key, item) {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if containsSecretValueAt(parent, item) {
				return true
			}
		}
	case string:
		if parent == "pattern" {
			return false
		}
		return redactString(typed) != typed
	}
	return false
}

func redactValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if sensitiveKey(key) {
				typed[key] = "[REDACTED]"
			} else {
				typed[key] = redactValue(item)
			}
		}
	case []any:
		for index := range typed {
			typed[index] = redactValue(typed[index])
		}
	case string:
		return redactString(typed)
	}
	return value
}

func redactString(value string) string {
	value = pemSecret.ReplaceAllString(value, "[REDACTED]")
	value = headerSecret.ReplaceAllString(value, `${1}[REDACTED]`)
	value = assignmentSecret.ReplaceAllString(value, `${1}[REDACTED]`)
	value = authSecret.ReplaceAllString(value, `${1}[REDACTED]`)
	value = dsnSecret.ReplaceAllStringFunc(value, redactDSN)
	value = urlUserinfoSecret.ReplaceAllStringFunc(value, redactDSN)
	return credentialSecret.ReplaceAllString(value, "[REDACTED]")
}

func redactMetadata(value domain.EpisodeMetadata) domain.EpisodeMetadata {
	encoded, _ := json.Marshal(value)
	var object map[string]any
	_ = json.Unmarshal(encoded, &object)
	for key, item := range object {
		object[key] = redactValue(item)
	}
	encoded, _ = json.Marshal(object)
	_ = json.Unmarshal(encoded, &value)
	return value
}

func hashJSON(value any) string {
	encoded, _ := json.Marshal(value)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func jsonBoolean(content json.RawMessage, key string) bool {
	var object map[string]any
	_ = json.Unmarshal(content, &object)
	value, _ := object[key].(bool)
	return value
}

func hasPurpose(references []domain.EpisodeReference, purpose string) bool {
	for _, reference := range references {
		if reference.Purpose == purpose {
			return true
		}
	}
	return false
}

func validFeedbackKind(value string) bool {
	switch value {
	case "confirm", "reject", "correct", "supersede", "merge", "stale", "verified":
		return true
	default:
		return false
	}
}

func validProjectAndKey(projectID, key string) bool {
	return domain.ValidID(projectID) && key != "" && len(key) <= maxIDLength
}

func validateMetadata(value domain.EpisodeMetadata) error {
	encoded, _ := json.Marshal(value)
	var fields map[string]string
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return domain.NewError(domain.ErrorInvalidArgument, errors.New("metadata is invalid"))
	}
	for key, item := range fields {
		if len(key) > 100 || len(item) > maxMetadataValue {
			return domain.NewError(domain.ErrorResourceExhausted, errors.New("metadata field is too large"))
		}
	}
	return nil
}

func sensitiveKey(key string) bool {
	normalized := strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
	for _, part := range []string{"authorization", "credential", "cookie", "password", "passwd", "secret", "privatekey", "sshkey", "accesskey", "accesstoken", "authtoken", "apikey", "token"} {
		if strings.Contains(normalized, part) {
			return true
		}
	}
	return false
}

func redactDSN(value string) string {
	parsed, err := url.Parse(value)
	if err != nil || parsed.User == nil {
		return "[REDACTED]"
	}
	parsed.User = url.User("[REDACTED]")
	return parsed.String()
}

func validateTypedContent(kind string, raw json.RawMessage) error {
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return domain.NewError(domain.ErrorInvalidArgument, errors.New("content must be a JSON object"))
	}
	requireString := func(fields ...string) error {
		for _, field := range fields {
			value, ok := object[field].(string)
			if !ok || strings.TrimSpace(value) == "" || len(value) > 20000 {
				return domain.NewError(domain.ErrorInvalidArgument, errors.New("typed content field is required"))
			}
		}
		return nil
	}
	allowed := map[string]bool{"extensions": true}
	allow := func(fields ...string) {
		for _, field := range fields {
			allowed[field] = true
		}
	}
	switch kind {
	case "bugfix":
		allow("summary", "verified", "root_cause", "fix")
		if err := requireString("summary"); err != nil {
			return err
		}
		if value, ok := object["verified"]; ok {
			if _, ok := value.(bool); !ok {
				return domain.NewError(domain.ErrorInvalidArgument, errors.New("verified must be boolean"))
			}
		}
	case "decision":
		allow("decision", "rationale", "alternatives")
		if err := requireString("decision", "rationale"); err != nil {
			return err
		}
	case "preference":
		allow("subject", "preference", "context")
		if err := requireString("subject", "preference"); err != nil {
			return err
		}
	case "procedure":
		allow("name", "steps", "prerequisites")
		if err := requireString("name"); err != nil {
			return err
		}
		steps, ok := object["steps"].([]any)
		if !ok || len(steps) == 0 || len(steps) > 100 {
			return domain.NewError(domain.ErrorInvalidArgument, errors.New("procedure steps must be a non-empty array"))
		}
	case "research":
		allow("question", "finding", "sources")
		if err := requireString("question", "finding"); err != nil {
			return err
		}
	case "trading":
		allow("instrument", "thesis", "risk", "timeframe")
		if err := requireString("instrument", "thesis"); err != nil {
			return err
		}
	case "learning":
		allow("topic", "lesson", "application")
		if err := requireString("topic", "lesson"); err != nil {
			return err
		}
	case "fact":
		allow("subject", "value", "unit")
		if _, ok := object["value"]; !ok {
			return domain.NewError(domain.ErrorInvalidArgument, errors.New("fact value is required"))
		}
	case "custom":
		if len(object) == 0 {
			return domain.NewError(domain.ErrorInvalidArgument, errors.New("custom content cannot be empty"))
		}
		return nil
	}
	if extensions, ok := object["extensions"]; ok {
		if _, ok := extensions.(map[string]any); !ok {
			return domain.NewError(domain.ErrorInvalidArgument, errors.New("extensions must be an object"))
		}
	}
	for field := range object {
		if !allowed[field] {
			return domain.NewError(domain.ErrorInvalidArgument, errors.New("unknown typed content field"))
		}
	}
	return nil
}

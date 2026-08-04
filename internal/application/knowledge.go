package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/extraction"
	"github.com/ardiannurcahya/ogm-lightweight/internal/repository"
)

const (
	ResolutionMergeThreshold  = 0.99
	ResolutionReviewThreshold = 0.75
)

var ontologyName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

type Knowledge struct {
	repository repository.Knowledge
	memory     repository.Memory
	security   *Security
	provider   extraction.Provider
	enabled    bool
	now        func() time.Time
	logger     *slog.Logger
}

func NewKnowledge(repository repository.Knowledge, memory repository.Memory, security *Security, provider extraction.Provider, enabled bool) *Knowledge {
	return &Knowledge{repository: repository, memory: memory, security: security, provider: provider, enabled: enabled, now: time.Now, logger: slog.Default()}
}

func (s *Knowledge) ListOntology(ctx context.Context, actor Principal, projectID string) ([]domain.OntologyType, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return nil, err
	}
	items, err := s.repository.ListOntology(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for index := range items {
		items[index].Description = redactString(items[index].Description)
		if err := rejectSecretsInJSON(items[index].Schema); err != nil {
			return nil, domain.NewError(domain.ErrorInternal, errors.New("ontology schema contains sensitive content"))
		}
	}
	return items, nil
}

func (s *Knowledge) PutOntology(ctx context.Context, actor Principal, value domain.OntologyType) error {
	authorized, err := s.security.AuthorizeProject(ctx, actor, value.ProjectID, domain.ActionWrite)
	if err != nil {
		return err
	}
	value.Kind, value.Name, value.Description = strings.ToLower(strings.TrimSpace(value.Kind)), strings.ToLower(strings.TrimSpace(value.Name)), strings.TrimSpace(redactString(value.Description))
	if (value.Kind != "entity" && value.Kind != "relation") || !ontologyName.MatchString(value.Name) || len(value.Description) > 4096 {
		return domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid ontology type"))
	}
	if len(value.Schema) == 0 {
		value.Schema = json.RawMessage(`{}`)
	}
	value.Schema, err = validateDeclarativeJSONObject(value.Schema, 32<<10)
	if err != nil {
		return err
	}
	if err := validateSchemaDefinition(value.Schema); err != nil {
		return domain.NewError(domain.ErrorInvalidArgument, err)
	}
	value.Status, value.CreatedAt = "active", s.now().UTC()
	return s.repository.PutOntology(ctx, value.ProjectID, value, audit(value.ProjectID, authorized, "ontology.put", value.Kind+"_type", value.Name, value.CreatedAt))
}

func (s *Knowledge) Resolve(ctx context.Context, actor Principal, projectID, kind, raw, repository, file, version string) ([]domain.ResolutionCandidate, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return nil, err
	}
	key := CanonicalEntityKey(kind, raw, repository, file, version)
	if !domain.ValidID(projectID) || key == "" {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid resolution query"))
	}
	entities, err := s.repository.ResolutionCandidates(ctx, projectID, kind, key)
	if err != nil {
		return nil, err
	}
	result := make([]domain.ResolutionCandidate, 0, len(entities))
	for _, entity := range entities {
		score, reason := candidateScore(key, entity)
		decision := "none"
		if score >= ResolutionMergeThreshold {
			decision = "merge"
		} else if score >= ResolutionReviewThreshold {
			decision = "review"
		}
		result = append(result, domain.ResolutionCandidate{EntityID: entity.ID, Type: entity.Type, CanonicalKey: entity.CanonicalKey, DisplayName: entity.DisplayName, Score: score, Decision: decision, Reason: reason})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Score != result[j].Score {
			return result[i].Score > result[j].Score
		}
		return result[i].EntityID < result[j].EntityID
	})
	return result, nil
}

func (s *Knowledge) EntityFeedback(ctx context.Context, actor Principal, projectID string, request domain.EntityFeedbackRequest) error {
	authorized, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionWrite)
	if err != nil {
		return err
	}
	request.Action, request.Alias = strings.ToLower(strings.TrimSpace(request.Action)), strings.TrimSpace(request.Alias)
	if !domain.ValidID(projectID) || !domain.ValidID(request.SourceEntityID) || (request.Action != "alias" && request.Action != "split" && request.Action != "merge") || request.Action == "merge" && (!domain.ValidID(request.TargetEntityID) || request.TargetEntityID == request.SourceEntityID) || request.Action == "alias" && (request.Alias == "" || len(request.Alias) > 2048) {
		return domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid entity feedback"))
	}
	if request.Action == "split" {
		if request.Split == nil || len(request.Split.Aliases)+len(request.Split.RelationIDs)+len(request.Split.MemoryLinks) == 0 || len(request.Split.Aliases) > 100 || len(request.Split.RelationIDs) > 200 || len(request.Split.MemoryLinks) > 200 {
			return domain.NewError(domain.ErrorInvalidArgument, errors.New("split must explicitly move bounded aliases, relations, or links"))
		}
		request.Split.CanonicalKey = strings.TrimSpace(redactString(request.Split.CanonicalKey))
		request.Split.DisplayName = strings.TrimSpace(redactString(request.Split.DisplayName))
		for index := range request.Split.Aliases {
			request.Split.Aliases[index] = strings.TrimSpace(redactString(request.Split.Aliases[index]))
		}
		if request.Split.EntityID == "" && (strings.TrimSpace(request.Split.Type) == "" || strings.TrimSpace(request.Split.CanonicalKey) == "" || strings.TrimSpace(request.Split.DisplayName) == "") {
			return domain.NewError(domain.ErrorInvalidArgument, errors.New("split requires an existing target or complete new entity identity"))
		}
	}
	if request.Action == "merge" || request.Action == "split" {
		entities := []string{request.SourceEntityID, request.TargetEntityID}
		if request.Split != nil {
			entities = append(entities, request.Split.EntityID)
		}
		if policy, ok := s.repository.(legalHoldPolicy); ok {
			if err := policy.CheckLegalHold(ctx, projectID, nil, entities); err != nil {
				return err
			}
		}
	}
	return s.repository.ApplyEntityFeedback(ctx, projectID, request, audit(projectID, authorized, "entity."+request.Action, "entity", request.SourceEntityID, s.now().UTC()))
}

func (s *Knowledge) ExtractMemory(ctx context.Context, actor Principal, projectID, memoryID, idempotencyKey string) (domain.ExtractionRecord, bool, error) {
	authorized, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionWrite)
	if err != nil {
		return domain.ExtractionRecord{}, false, err
	}
	if !s.enabled || s.provider == nil {
		return domain.ExtractionRecord{}, false, domain.NewError(domain.ErrorFailedPrecondition, errors.New("extraction is disabled"))
	}
	detail, err := s.memory.MemoryDetail(ctx, projectID, memoryID, false)
	if err != nil {
		return domain.ExtractionRecord{}, false, err
	}
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if idempotencyKey == "" || len(idempotencyKey) > 200 {
		return domain.ExtractionRecord{}, false, domain.NewError(domain.ErrorInvalidArgument, errors.New("idempotency key is required"))
	}
	existing, lookupErr := s.repository.ExtractionByKey(ctx, projectID, memoryID, detail.Memory.Version, s.provider.Name(), s.provider.Model(), extraction.PromptVersion, extraction.SchemaVersion, idempotencyKey)
	if lookupErr == nil {
		return existing, true, nil
	}
	var missing *domain.Error
	if !errors.As(lookupErr, &missing) || missing.Code() != domain.ErrorNotFound {
		s.logger.Warn("extraction dedup lookup failed", "memory_id", memoryID, "idempotency_key", idempotencyKey, "error", lookupErr)
		return domain.ExtractionRecord{}, false, lookupErr
	}
	result, err := s.provider.Extract(ctx, extraction.Request{MemoryID: memoryID, IdempotencyKey: idempotencyKey, Type: detail.Memory.Type, Content: detail.Memory.Content})
	if err != nil {
		return domain.ExtractionRecord{}, false, err
	}
	if err := sanitizeExtractionResult(&result); err != nil {
		return domain.ExtractionRecord{}, false, err
	}
	ontology, err := s.repository.ListOntology(ctx, projectID)
	if err != nil {
		return domain.ExtractionRecord{}, false, err
	}
	for _, entity := range result.Entities {
		for _, item := range ontology {
			if !item.BuiltIn && item.Kind == "entity" && item.Name == entity.Type {
				if err := validateJSONSchema(item.Schema, entity.Attributes); err != nil {
					return domain.ExtractionRecord{}, false, domain.NewError(domain.ErrorInvalidArgument, err)
				}
			}
		}
	}
	now := s.now().UTC()
	encoded, _ := json.Marshal(result)
	digest := sha256.Sum256(encoded)
	record := domain.ExtractionRecord{ID: newID(), ProjectID: projectID, MemoryID: memoryID, Provider: s.provider.Name(), Model: s.provider.Model(), PromptVersion: extraction.PromptVersion, SchemaVersion: extraction.SchemaVersion, MemoryVersion: detail.Memory.Version, IdempotencyKey: idempotencyKey, ResultHash: hex.EncodeToString(digest[:]), CreatedAt: now}
	if err := s.repository.PersistExtraction(ctx, projectID, detail.Memory, record, result, audit(projectID, authorized, "memory.extract", "memory", memoryID, now)); err != nil {
		existing, lookupErr := s.repository.ExtractionByKey(ctx, projectID, memoryID, detail.Memory.Version, s.provider.Name(), s.provider.Model(), extraction.PromptVersion, extraction.SchemaVersion, idempotencyKey)
		if lookupErr == nil {
			return existing, true, nil
		}
		var missing *domain.Error
		if !errors.As(lookupErr, &missing) || missing.Code() != domain.ErrorNotFound {
			s.logger.Warn("extraction dedup confirmation failed", "memory_id", memoryID, "idempotency_key", idempotencyKey, "error", lookupErr)
			return domain.ExtractionRecord{}, false, lookupErr
		}
		return domain.ExtractionRecord{}, false, err
	}
	return record, false, nil
}

func (s *Knowledge) ListTraits(ctx context.Context, actor Principal, projectID, memoryID string) ([]domain.MemoryTrait, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return nil, err
	}
	if !domain.ValidID(projectID) || memoryID != "" && !domain.ValidID(memoryID) {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid trait scope"))
	}
	return s.repository.ListTraits(ctx, projectID, memoryID)
}

func (s *Knowledge) TransitionTrait(ctx context.Context, actor Principal, projectID, traitID, action, successorID string) (domain.MemoryTrait, error) {
	authorized, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionWrite)
	if err != nil {
		return domain.MemoryTrait{}, err
	}
	action = strings.ToLower(strings.TrimSpace(action))
	if !domain.ValidID(projectID) || !domain.ValidID(traitID) || !map[string]bool{"verify": true, "reject": true, "stale": true, "supersede": true}[action] || action == "supersede" && !domain.ValidID(successorID) {
		return domain.MemoryTrait{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid trait lifecycle transition"))
	}
	if action == "reject" || action == "stale" || action == "supersede" {
		if policy, ok := s.repository.(interface {
			CheckTraitLegalHold(context.Context, string, string) error
		}); ok {
			if err := policy.CheckTraitLegalHold(ctx, projectID, traitID); err != nil {
				return domain.MemoryTrait{}, err
			}
		}
	}
	return s.repository.TransitionTrait(ctx, projectID, traitID, action, successorID, audit(projectID, authorized, "trait."+action, "trait", traitID, s.now().UTC()))
}

func RepositoryKey(remote string) string {
	return domain.RepositoryKey(remote)
}

func FileKey(repository, file string) string {
	return domain.FileKey(repository, file)
}
func SymbolKey(repository, file, symbol string) string {
	return domain.SymbolKey(repository, file, symbol)
}
func DependencyKey(name, version string) string {
	return domain.DependencyKey(name, version)
}
func ErrorKey(message string) string {
	return domain.ErrorKey(message)
}
func CanonicalEntityKey(kind, name, repository, file, version string) string {
	return domain.CanonicalEntityKey(kind, name, repository, file, version)
}

func candidateScore(key string, entity domain.Entity) (float64, string) {
	if normalizeGraphKey(key) == normalizeGraphKey(entity.CanonicalKey) {
		return 1, "canonical_key"
	}
	for _, alias := range entity.Aliases {
		if normalizeGraphKey(key) == normalizeGraphKey(alias) {
			return .99, "explicit_alias"
		}
	}
	a, b := resolutionTokens(key), resolutionTokens(entity.CanonicalKey)
	common := 0
	set := map[string]bool{}
	for _, item := range a {
		set[item] = true
	}
	for _, item := range b {
		if set[item] {
			common++
		}
	}
	if len(a)+len(b)-common == 0 {
		return 0, "none"
	}
	return min(.74, .74*float64(common)/float64(len(a)+len(b)-common)), "token_similarity"
}

func resolutionTokens(value string) []string {
	return strings.FieldsFunc(normalizeGraphKey(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

func sanitizeExtractionResult(result *domain.ExtractionResult) error {
	if err := extraction.ValidateResult(*result); err != nil {
		return domain.NewError(domain.ErrorInvalidArgument, errors.New("provider response failed schema validation"))
	}
	for index := range result.Entities {
		value := &result.Entities[index]
		value.Ref, value.Type, value.Name = strings.TrimSpace(value.Ref), strings.ToLower(strings.TrimSpace(value.Type)), strings.TrimSpace(redactString(value.Name))
		value.Repository, value.Path, value.Symbol, value.Version, value.Message = redactString(strings.TrimSpace(value.Repository)), redactString(strings.TrimSpace(value.Path)), redactString(strings.TrimSpace(value.Symbol)), redactString(strings.TrimSpace(value.Version)), redactString(strings.TrimSpace(value.Message))
		if len(value.Repository) > 2048 || len(value.Path) > 4096 || len(value.Symbol) > 2048 || len(value.Version) > 256 || len(value.Message) > 8192 {
			return domain.NewError(domain.ErrorResourceExhausted, errors.New("provider entity field is too large"))
		}
		for aliasIndex := range value.Aliases {
			value.Aliases[aliasIndex] = strings.TrimSpace(redactString(value.Aliases[aliasIndex]))
			if value.Aliases[aliasIndex] == "" || len(value.Aliases[aliasIndex]) > 2048 {
				return domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid provider alias"))
			}
		}
		if len(value.Attributes) == 0 {
			value.Attributes = json.RawMessage(`{}`)
		}
		attributes, err := sanitizeJSONObject(value.Attributes, 32<<10)
		if err != nil {
			return err
		}
		value.Attributes = attributes
	}
	for index := range result.Relations {
		result.Relations[index].Predicate = strings.ToLower(strings.TrimSpace(result.Relations[index].Predicate))
		if len(result.Relations[index].Predicate) > 63 {
			return domain.NewError(domain.ErrorInvalidArgument, errors.New("provider predicate is too large"))
		}
	}
	for index := range result.Traits {
		trait := &result.Traits[index]
		trait.Statement, trait.Trigger, trait.Warning = strings.TrimSpace(redactString(trait.Statement)), strings.TrimSpace(redactString(trait.Trigger)), strings.TrimSpace(redactString(trait.Warning))
		if len(trait.Statement) > 8192 || len(trait.Trigger) > 4096 || len(trait.Warning) > 8192 {
			return domain.NewError(domain.ErrorResourceExhausted, errors.New("provider trait field is too large"))
		}
		for _, values := range [][]string{trait.Steps, trait.Prerequisites, trait.Evidence} {
			for itemIndex := range values {
				values[itemIndex] = strings.TrimSpace(redactString(values[itemIndex]))
				if values[itemIndex] == "" || len(values[itemIndex]) > 4096 {
					return domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid provider trait item"))
				}
			}
		}
	}
	return nil
}

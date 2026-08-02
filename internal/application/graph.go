package application

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/repository"
)

const (
	maxGraphResults = 100
	maxExactFilters = 6
	maxGraphRoots   = 20
	maxPredicates   = 8
)

var entityTypes = map[string]bool{"entity": true, "repository": true, "file": true, "symbol": true, "error": true, "test": true}
var graphPredicates = map[string]bool{"contains": true, "defines": true, "depends_on": true, "imports": true, "calls": true, "tests": true, "fails_with": true, "related_to": true}
var exactFields = map[string]bool{"error": true, "repository": true, "file": true, "symbol": true, "dependency": true, "tag": true}

type Graph struct {
	repository repository.Graph
	security   *Security
	now        func() time.Time
}

func NewGraph(repository repository.Graph, security *Security) *Graph {
	return &Graph{repository: repository, security: security, now: time.Now}
}

func (s *Graph) UpsertEntity(ctx context.Context, actor Principal, entity domain.Entity) (domain.Entity, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, entity.ProjectID, domain.ActionWrite); err != nil {
		return domain.Entity{}, err
	}
	entity.Type = strings.ToLower(strings.TrimSpace(entity.Type))
	entity.CanonicalKey = strings.TrimSpace(redactString(entity.CanonicalKey))
	entity.DisplayName = strings.TrimSpace(redactString(entity.DisplayName))
	if !domain.ValidID(entity.ProjectID) || entity.CanonicalKey == "" || len(entity.CanonicalKey) > 2048 || entity.DisplayName == "" || len(entity.DisplayName) > 2048 || len(entity.Aliases) > 100 {
		return domain.Entity{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid entity"))
	}
	allowed, err := s.ontologyAllowed(ctx, entity.ProjectID, "entity", entity.Type)
	if err != nil {
		return domain.Entity{}, err
	}
	if !allowed {
		return domain.Entity{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid entity"))
	}
	attributes := entity.Attributes
	if len(attributes) == 0 {
		attributes = json.RawMessage(`{}`)
	}
	if attributes, err = sanitizeJSONObject(attributes, 32<<10); err != nil {
		return domain.Entity{}, err
	}
	entity.Attributes = attributes
	entity.OntologyType = entity.Type
	if !entityTypes[entity.Type] {
		items, listErr := s.repository.(interface {
			ListOntology(context.Context, string) ([]domain.OntologyType, error)
		}).ListOntology(ctx, entity.ProjectID)
		if listErr != nil {
			return domain.Entity{}, listErr
		}
		for _, item := range items {
			if item.Kind == "entity" && item.Name == entity.Type && !item.BuiltIn {
				if err := validateJSONSchema(item.Schema, entity.Attributes); err != nil {
					return domain.Entity{}, domain.NewError(domain.ErrorInvalidArgument, err)
				}
			}
		}
	}
	for index := range entity.Aliases {
		entity.Aliases[index] = strings.TrimSpace(redactString(entity.Aliases[index]))
		if entity.Aliases[index] == "" || len(entity.Aliases[index]) > 2048 {
			return domain.Entity{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid entity alias"))
		}
	}
	now := s.now().UTC()
	if entity.ValidFrom.IsZero() {
		entity.ValidFrom = now
	}
	if entity.ValidUntil != nil && !entity.ValidUntil.After(entity.ValidFrom) {
		return domain.Entity{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("valid_until must follow valid_from"))
	}
	entity.ID, entity.Status, entity.CreatedAt = newID(), "active", now
	return s.repository.UpsertEntity(ctx, entity.ProjectID, entity)
}

func (s *Graph) CreateRelation(ctx context.Context, actor Principal, relation domain.Relation, evidence []domain.Evidence) (domain.Relation, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, relation.ProjectID, domain.ActionWrite); err != nil {
		return domain.Relation{}, err
	}
	relation.Predicate = strings.ToLower(strings.TrimSpace(relation.Predicate))
	if !domain.ValidID(relation.ProjectID) || !domain.ValidID(relation.SourceEntityID) || !domain.ValidID(relation.TargetEntityID) || relation.SourceEntityID == relation.TargetEntityID || relation.Confidence < 0 || relation.Confidence > 1 || len(evidence) > 100 {
		return domain.Relation{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid relation"))
	}
	allowed, err := s.ontologyAllowed(ctx, relation.ProjectID, "relation", relation.Predicate)
	if err != nil {
		return domain.Relation{}, err
	}
	if !allowed {
		return domain.Relation{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid relation"))
	}
	now := s.now().UTC()
	if relation.ValidFrom.IsZero() {
		relation.ValidFrom = now
	}
	if relation.ValidUntil != nil && !relation.ValidUntil.After(relation.ValidFrom) {
		return domain.Relation{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("valid_until must follow valid_from"))
	}
	for index := range evidence {
		if (evidence[index].SourceType != "episode" && evidence[index].SourceType != "memory" && evidence[index].SourceType != "external") || (evidence[index].SourceType != "external" && !domain.ValidID(evidence[index].SourceID)) || len(evidence[index].Locator) > 4096 || len(evidence[index].Excerpt) > 8192 {
			return domain.Relation{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid evidence"))
		}
		evidence[index].ID, evidence[index].CreatedAt = newID(), now
		evidence[index].Locator, evidence[index].Excerpt = redactString(evidence[index].Locator), redactString(evidence[index].Excerpt)
		relation.EvidenceIDs = append(relation.EvidenceIDs, evidence[index].ID)
	}
	relation.ID, relation.Status, relation.CreatedAt = newID(), "active", now
	return s.repository.CreateRelation(ctx, relation.ProjectID, relation, evidence)
}

func (s *Graph) LinkMemoryEntity(ctx context.Context, actor Principal, projectID, memoryID, entityID, role, evidenceID string) error {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionWrite); err != nil {
		return err
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if !domain.ValidID(projectID) || !domain.ValidID(memoryID) || !domain.ValidID(entityID) || !map[string]bool{"subject": true, "context": true, "root_cause": true, "solution": true, "verification": true}[role] || evidenceID != "" && !domain.ValidID(evidenceID) {
		return domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid memory entity link"))
	}
	return s.repository.LinkMemoryEntity(ctx, projectID, memoryID, entityID, role, evidenceID)
}

func (s *Graph) Traverse(ctx context.Context, actor Principal, query domain.GraphQuery) ([]domain.GraphPath, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, query.ProjectID, domain.ActionRead); err != nil {
		return nil, err
	}
	if len(query.EntityIDs) == 0 {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("depth must be 1 or 2 and roots are required"))
	}
	query.Depth = min(max(query.Depth, 1), 2)
	if len(query.EntityIDs) > maxGraphRoots {
		query.EntityIDs = query.EntityIDs[:maxGraphRoots]
	}
	if len(query.Predicates) > maxPredicates {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("too many graph predicates"))
	}
	for _, id := range query.EntityIDs {
		if !domain.ValidID(id) {
			return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid entity ID"))
		}
	}
	for _, predicate := range query.Predicates {
		allowed, err := s.ontologyAllowed(ctx, query.ProjectID, "relation", predicate)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("predicate is not allowed"))
		}
	}
	query.Limit = boundedLimit(query.Limit)
	if query.AsOf.IsZero() {
		query.AsOf = s.now().UTC()
	}
	return s.repository.Traverse(ctx, query)
}

func (s *Graph) ontologyAllowed(ctx context.Context, projectID, kind, name string) (bool, error) {
	if kind == "entity" && entityTypes[name] || kind == "relation" && graphPredicates[name] {
		return true, nil
	}
	registry, ok := s.repository.(interface {
		ListOntology(context.Context, string) ([]domain.OntologyType, error)
	})
	if !ok {
		return false, nil
	}
	items, err := registry.ListOntology(ctx, projectID)
	if err != nil {
		return false, err
	}
	for _, item := range items {
		if !item.BuiltIn && item.Kind == kind && item.Name == name && item.Status == "active" {
			return true, nil
		}
	}
	return false, nil
}

func (s *Graph) Recall(ctx context.Context, actor Principal, query domain.RecallQuery) ([]domain.MemoryCapsule, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, query.ProjectID, domain.ActionRead); err != nil {
		return nil, err
	}
	query.Text, query.EntityKey = strings.TrimSpace(query.Text), strings.TrimSpace(query.EntityKey)
	if !domain.ValidID(query.ProjectID) || len(query.Text) > 4096 || len(query.EntityKey) > 2048 || query.Text == "" && query.EntityKey == "" && len(query.Exact) == 0 {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("a bounded recall query is required"))
	}
	if len(query.Exact) > maxExactFilters {
		return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("too many exact filters"))
	}
	for field, value := range query.Exact {
		if !exactFields[field] || strings.TrimSpace(value) == "" || len(value) > 2048 {
			return nil, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid exact filter"))
		}
		query.Exact[field] = normalizeGraphKey(value)
	}
	query.Limit = boundedLimit(query.Limit)
	if query.AsOf.IsZero() {
		query.AsOf = s.now().UTC()
	}
	return s.repository.Recall(ctx, query)
}

func (s *Graph) Rebuild(ctx context.Context, actor Principal, projectID string) (map[string]int, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionWrite); err != nil {
		return nil, err
	}
	memories, episodes, err := s.repository.RebuildSearch(ctx, projectID)
	return map[string]int{"memories": memories, "episodes": episodes}, err
}

func boundedLimit(value int) int {
	if value <= 0 {
		return 20
	}
	if value > maxGraphResults {
		return maxGraphResults
	}
	return value
}

func normalizeGraphKey(value string) string {
	// Case folding and Unicode whitespace collapsing are deterministic in Go.
	// Canonically equivalent Unicode sequences are intentionally not NFC-folded.
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
}

package repository

import (
	"context"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

type Graph interface {
	UpsertEntity(context.Context, string, domain.Entity) (domain.Entity, error)
	CreateRelation(context.Context, string, domain.Relation, []domain.Evidence) (domain.Relation, error)
	LinkMemoryEntity(context.Context, string, string, string, string, string) error
	Traverse(context.Context, domain.GraphQuery) ([]domain.GraphPath, error)
	Recall(context.Context, domain.RecallQuery) ([]domain.MemoryCapsule, error)
	RebuildSearch(context.Context, string) (int, int, error)
}

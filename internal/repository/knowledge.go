package repository

import (
	"context"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

type Knowledge interface {
	ListOntology(context.Context, string) ([]domain.OntologyType, error)
	PutOntology(context.Context, string, domain.OntologyType, domain.AuditEvent) error
	ResolutionCandidates(context.Context, string, string, string) ([]domain.Entity, error)
	ApplyEntityFeedback(context.Context, string, domain.EntityFeedbackRequest, domain.AuditEvent) error
	ExtractionByKey(context.Context, string, string, int, string, string, string, string, string) (domain.ExtractionRecord, error)
	PersistExtraction(context.Context, string, domain.Memory, domain.ExtractionRecord, domain.ExtractionResult, domain.AuditEvent) error
	ListTraits(context.Context, string, string) ([]domain.MemoryTrait, error)
	TransitionTrait(context.Context, string, string, string, string, domain.AuditEvent) (domain.MemoryTrait, error)
}

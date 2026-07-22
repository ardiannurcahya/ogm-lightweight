package repository

import (
	"context"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

type Memory interface {
	CreateEpisode(context.Context, string, domain.Episode, domain.AuditEvent) (domain.Episode, bool, error)
	CreateMemory(context.Context, string, domain.Memory, []domain.EpisodeReference, domain.AuditEvent) (domain.Memory, bool, error)
	MemoryDetail(context.Context, string, string, bool) (domain.MemoryDetail, error)
	ApplyMemoryFeedback(context.Context, string, domain.MemoryFeedback, domain.Memory, *domain.Memory, []domain.EpisodeReference, domain.AuditEvent) (domain.MemoryDetail, bool, error)
	SetMemoryStatus(context.Context, string, string, string, string, string, domain.AuditEvent, time.Time) (bool, error)
	HardDeleteMemory(context.Context, string, string, domain.AuditEvent) error
	ProjectProfile(context.Context, string) (domain.ProjectProfile, error)
	RecentMemories(context.Context, string, int) ([]domain.Memory, error)
	MemoryPage(context.Context, string, int, int) ([]domain.Memory, error)
	EntityDetail(context.Context, string, string) (domain.Entity, error)
}

package repository

import (
	"context"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

type Security interface {
	UserCount(context.Context) (int, error)
	CreateInitialUser(context.Context, domain.User) error
	CreateUser(context.Context, domain.User) error
	UserByEmail(context.Context, string) (domain.User, error)
	UserByID(context.Context, string) (domain.User, error)
	DisableUser(context.Context, string, time.Time) error
	CreateRefreshSession(context.Context, domain.RefreshSession) error
	SessionUserByID(context.Context, string, time.Time) (domain.User, error)
	RotateRefreshSession(context.Context, []byte, domain.RefreshSession, time.Time) (domain.User, bool, error)
	RevokeRefreshSession(context.Context, []byte, time.Time) error
	RevokeUserSessions(context.Context, string, time.Time) error
	CreateProject(context.Context, domain.Project, domain.Membership, domain.AuditEvent) error
	ProjectRole(context.Context, string, string) (domain.Role, error)
	UpsertMembership(context.Context, string, domain.Membership, domain.AuditEvent) error
	CreateAPIKey(context.Context, string, domain.APIKey, domain.AuditEvent) error
	APIKeyByID(context.Context, string) (domain.APIKey, error)
	TouchAPIKey(context.Context, string, time.Time) error
	RevokeAPIKey(context.Context, string, string, domain.AuditEvent, time.Time) error
	RecordAudit(context.Context, domain.AuditEvent) error
	AuditEvents(context.Context, string) ([]domain.AuditEvent, error)
	AdminOverview(context.Context, string, string) (domain.AdminOverview, error)
	CreateLegalHold(context.Context, string, string, string, string, string) (domain.LegalHold, error)
	ReleaseLegalHold(context.Context, string, string, string) error
	ListLegalHolds(context.Context, string) ([]domain.LegalHold, error)
}

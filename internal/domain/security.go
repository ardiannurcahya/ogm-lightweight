package domain

import (
	"errors"
	"strings"
	"time"
)

type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleEditor Role = "editor"
	RoleViewer Role = "viewer"
)

type ProjectAction string

const (
	ActionRead       ProjectAction = "read"
	ActionWrite      ProjectAction = "write"
	ActionManageKeys ProjectAction = "manage_keys"
	ActionMembers    ProjectAction = "manage_members"
	ActionDelete     ProjectAction = "delete"
)

type Scope string

const (
	ScopeRead  Scope = "read"
	ScopeWrite Scope = "write"
)

type User struct {
	ID           string
	Email        string
	PasswordHash string
	IsAdmin      bool
	DisabledAt   *time.Time
	CreatedAt    time.Time
}

func (u User) Disabled() bool { return u.DisabledAt != nil }

type Project struct {
	ID        string
	Name      string
	CreatedBy string
	CreatedAt time.Time
}

type Membership struct {
	ProjectID string
	UserID    string
	Role      Role
	CreatedAt time.Time
}

type RefreshSession struct {
	ID         string
	FamilyID   string
	UserID     string
	TokenHash  []byte
	ExpiresAt  time.Time
	RevokedAt  *time.Time
	ReplacedBy string
	CreatedAt  time.Time
}

type APIKey struct {
	ID         string
	ProjectID  string
	Name       string
	SecretHash []byte
	Scopes     []Scope
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	CreatedBy  string
	CreatedAt  time.Time
}

type AuditEvent struct {
	ProjectID  string
	ActorType  string
	ActorID    string
	Action     string
	TargetType string
	TargetID   string
	OccurredAt time.Time
}

type AdminProject struct{ ID, Name, CreatedAt string }
type AdminMembership struct{ ProjectID, ProjectName, UserID, Email, Role string }
type AdminAPIKey struct {
	ID, ProjectID, Name, Scopes, CreatedAt string
	RevokedAt                              *time.Time
}
type AdminOverview struct {
	Projects    []AdminProject
	Memberships []AdminMembership
	APIKeys     []AdminAPIKey
	Audit       []AuditEvent
}

type LegalHold struct {
	ID           string  `json:"id"`
	ProjectID    string  `json:"project_id"`
	ResourceType string  `json:"resource_type"`
	ResourceID   string  `json:"resource_id"`
	Reason       string  `json:"reason"`
	CreatedBy    string  `json:"created_by"`
	CreatedAt    string  `json:"created_at"`
	ReleasedBy   *string `json:"released_by,omitempty"`
	ReleasedAt   *string `json:"released_at,omitempty"`
}

func ParseRole(value string) (Role, error) {
	role := Role(strings.ToLower(strings.TrimSpace(value)))
	switch role {
	case RoleOwner, RoleAdmin, RoleEditor, RoleViewer:
		return role, nil
	default:
		return "", NewError(ErrorInvalidArgument, errors.New("invalid project role"))
	}
}

func ParseScopes(values []string) ([]Scope, error) {
	if len(values) == 0 {
		return nil, NewError(ErrorInvalidArgument, errors.New("at least one API key scope is required"))
	}
	seen := make(map[Scope]bool)
	result := make([]Scope, 0, len(values))
	for _, value := range values {
		scope := Scope(strings.ToLower(strings.TrimSpace(value)))
		if scope != ScopeRead && scope != ScopeWrite {
			return nil, NewError(ErrorInvalidArgument, errors.New("invalid API key scope"))
		}
		if !seen[scope] {
			seen[scope] = true
			result = append(result, scope)
		}
	}
	return result, nil
}

func RoleAllows(role Role, action ProjectAction) bool {
	switch action {
	case ActionRead, ActionWrite, ActionManageKeys, ActionMembers, ActionDelete:
	default:
		return false
	}
	switch role {
	case RoleOwner:
		return true
	case RoleAdmin:
		return action != ActionDelete
	case RoleEditor:
		return action == ActionRead || action == ActionWrite
	case RoleViewer:
		return action == ActionRead
	default:
		return false
	}
}

func ScopesAllow(scopes []Scope, action ProjectAction) bool {
	var want Scope
	switch action {
	case ActionRead:
		want = ScopeRead
	case ActionWrite:
		want = ScopeWrite
	default:
		return false
	}
	for _, scope := range scopes {
		if scope == want || (scope == ScopeWrite && want == ScopeRead) {
			return true
		}
	}
	return false
}

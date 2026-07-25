package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func (d *Database) UserCount(ctx context.Context) (int, error) {
	var count int
	if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return 0, domain.NewError(domain.ErrorInternal, errors.New("count users"))
	}
	return count, nil
}

func (d *Database) CreateUser(ctx context.Context, user domain.User) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES (?, ?, ?, ?, ?)`,
			user.ID, user.Email, user.PasswordHash, user.IsAdmin, timestamp(user.CreatedAt)); err != nil {
			return domain.NewError(domain.ErrorConflict, errors.New("user already exists"))
		}
		return insertAudit(ctx, tx, domain.AuditEvent{ActorType: "system", Action: "account.create", TargetType: "user", TargetID: user.ID, OccurredAt: user.CreatedAt})
	})
}

func (d *Database) CreateInitialUser(ctx context.Context, user domain.User) error {
	return d.withinImmediate(ctx, func(connection *sql.Conn) error {
		var count int
		if err := connection.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return domain.NewError(domain.ErrorConflict, errors.New("initial administrator already exists"))
		}
		_, err := connection.ExecContext(ctx, `INSERT INTO users(id, email, password_hash, is_admin, created_at) VALUES (?, ?, ?, 1, ?)`,
			user.ID, user.Email, user.PasswordHash, timestamp(user.CreatedAt))
		if err != nil {
			return err
		}
		return insertAuditConn(ctx, connection, domain.AuditEvent{ActorType: "system", Action: "account.bootstrap", TargetType: "user", TargetID: user.ID, OccurredAt: user.CreatedAt})
	})
}

func (d *Database) UserByEmail(ctx context.Context, email string) (domain.User, error) {
	return scanUser(d.db.QueryRowContext(ctx, `SELECT id, email, password_hash, is_admin, disabled_at, created_at FROM users WHERE email = ? COLLATE NOCASE`, email))
}

func (d *Database) UserByID(ctx context.Context, id string) (domain.User, error) {
	return scanUser(d.db.QueryRowContext(ctx, `SELECT id, email, password_hash, is_admin, disabled_at, created_at FROM users WHERE id = ?`, id))
}

func (d *Database) DisableUser(ctx context.Context, userID string, now time.Time) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE users SET disabled_at = ? WHERE id = ? AND disabled_at IS NULL`, timestamp(now), userID)
		if err != nil {
			return err
		}
		changed, _ := result.RowsAffected()
		if changed != 1 {
			return domain.NewError(domain.ErrorNotFound, errors.New("user not found"))
		}
		if _, err = tx.ExecContext(ctx, `UPDATE refresh_sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, timestamp(now), userID); err != nil {
			return err
		}
		return insertAudit(ctx, tx, domain.AuditEvent{ActorType: "system", Action: "account.disable", TargetType: "user", TargetID: userID, OccurredAt: now})
	})
}

func (d *Database) CreateRefreshSession(ctx context.Context, session domain.RefreshSession) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO refresh_sessions(id, family_id, user_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			session.ID, session.FamilyID, session.UserID, session.TokenHash, timestamp(session.ExpiresAt), timestamp(session.CreatedAt)); err != nil {
			return domain.NewError(domain.ErrorInternal, errors.New("create refresh session"))
		}
		return insertAudit(ctx, tx, domain.AuditEvent{ActorType: "user", ActorID: session.UserID, Action: "session.create", TargetType: "session", TargetID: session.ID, OccurredAt: session.CreatedAt})
	})
}

func (d *Database) SessionUserByID(ctx context.Context, sessionID string, now time.Time) (domain.User, error) {
	return scanUser(d.db.QueryRowContext(ctx, `SELECT u.id, u.email, u.password_hash, u.is_admin, u.disabled_at, u.created_at
FROM refresh_sessions s JOIN users u ON u.id = s.user_id
WHERE s.id = ? AND s.revoked_at IS NULL AND s.expires_at > ? AND u.disabled_at IS NULL`, sessionID, timestamp(now)))
}

func (d *Database) RotateRefreshSession(ctx context.Context, oldHash []byte, replacement domain.RefreshSession, now time.Time) (domain.User, bool, error) {
	var user domain.User
	var replay bool
	err := d.withinImmediate(ctx, func(connection *sql.Conn) error {
		var oldID, familyID, expiresAt string
		var revokedAt sql.NullString
		row := connection.QueryRowContext(ctx, `SELECT s.id, s.family_id, s.expires_at, s.revoked_at, u.id, u.email, u.password_hash, u.is_admin, u.disabled_at, u.created_at
FROM refresh_sessions s JOIN users u ON u.id = s.user_id
WHERE s.token_hash = ? AND u.disabled_at IS NULL`, oldHash)
		var disabledAt, createdAt sql.NullString
		if err := row.Scan(&oldID, &familyID, &expiresAt, &revokedAt, &user.ID, &user.Email, &user.PasswordHash, &user.IsAdmin, &disabledAt, &createdAt); err != nil {
			return credentialError(err)
		}
		if revokedAt.Valid {
			replay = true
			if _, err := connection.ExecContext(ctx, `UPDATE refresh_sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE family_id = ?`, timestamp(now), familyID); err != nil {
				return err
			}
			return insertAuditConn(ctx, connection, domain.AuditEvent{ActorType: "system", Action: "session.refresh_reuse", TargetType: "session_family", TargetID: familyID, OccurredAt: now})
		}
		if !parseTime(expiresAt).After(now) {
			return domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid refresh token"))
		}
		user.DisabledAt = parseOptionalTime(disabledAt)
		user.CreatedAt = parseTime(createdAt.String)
		replacement.UserID = user.ID
		replacement.FamilyID = familyID
		if _, err := connection.ExecContext(ctx, `INSERT INTO refresh_sessions(id, family_id, user_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			replacement.ID, familyID, user.ID, replacement.TokenHash, timestamp(replacement.ExpiresAt), timestamp(replacement.CreatedAt)); err != nil {
			return err
		}
		result, err := connection.ExecContext(ctx, `UPDATE refresh_sessions SET revoked_at = ?, replaced_by = ? WHERE id = ? AND revoked_at IS NULL`,
			timestamp(now), replacement.ID, oldID)
		if err != nil {
			return err
		}
		changed, _ := result.RowsAffected()
		if changed != 1 {
			return domain.NewError(domain.ErrorUnauthenticated, errors.New("refresh token was already rotated"))
		}
		return insertAuditConn(ctx, connection, domain.AuditEvent{ActorType: "user", ActorID: user.ID, Action: "session.refresh", TargetType: "session", TargetID: replacement.ID, OccurredAt: now})
	})
	if replay && err == nil {
		err = domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid refresh token"))
	}
	return user, replay, err
}

func (d *Database) RevokeRefreshSession(ctx context.Context, hash []byte, now time.Time) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		var id, userID string
		if err := tx.QueryRowContext(ctx, `SELECT id, user_id FROM refresh_sessions WHERE token_hash = ?`, hash).Scan(&id, &userID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE refresh_sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`, timestamp(now), id); err != nil {
			return err
		}
		return insertAudit(ctx, tx, domain.AuditEvent{ActorType: "user", ActorID: userID, Action: "session.revoke", TargetType: "session", TargetID: id, OccurredAt: now})
	})
}

func (d *Database) RevokeUserSessions(ctx context.Context, userID string, now time.Time) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE refresh_sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE user_id = ?`, timestamp(now), userID); err != nil {
			return err
		}
		return insertAudit(ctx, tx, domain.AuditEvent{ActorType: "system", Action: "session.revoke_user", TargetType: "user", TargetID: userID, OccurredAt: now})
	})
}

func (d *Database) CreateProject(ctx context.Context, project domain.Project, owner domain.Membership, event domain.AuditEvent) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO projects(id, name, created_by, created_at) VALUES (?, ?, ?, ?)`, project.ID, project.Name, project.CreatedBy, timestamp(project.CreatedAt)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_memberships(project_id, user_id, role, created_at) VALUES (?, ?, ?, ?)`, owner.ProjectID, owner.UserID, owner.Role, timestamp(owner.CreatedAt)); err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
}

func (d *Database) ProjectRole(ctx context.Context, projectID, userID string) (domain.Role, error) {
	var role domain.Role
	if err := d.db.QueryRowContext(ctx, `SELECT role FROM project_memberships WHERE project_id = ? AND user_id = ?`, projectID, userID).Scan(&role); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", domain.NewError(domain.ErrorNotFound, errors.New("project not found"))
		}
		return "", domain.NewError(domain.ErrorInternal, errors.New("read project membership"))
	}
	return role, nil
}

func (d *Database) UpsertMembership(ctx context.Context, authorizedProjectID string, membership domain.Membership, event domain.AuditEvent) error {
	if authorizedProjectID != membership.ProjectID {
		return domain.NewError(domain.ErrorPermissionDenied, errors.New("project authorization mismatch"))
	}
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		var userExists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = ?`, membership.UserID).Scan(&userExists); err != nil {
			return err
		}
		if userExists != 1 {
			return domain.NewError(domain.ErrorNotFound, errors.New("user not found"))
		}
		var currentRole domain.Role
		err := tx.QueryRowContext(ctx, `SELECT role FROM project_memberships WHERE project_id = ? AND user_id = ?`, authorizedProjectID, membership.UserID).Scan(&currentRole)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if currentRole == domain.RoleOwner && membership.Role != domain.RoleOwner {
			return domain.NewError(domain.ErrorFailedPrecondition, errors.New("project owner cannot be demoted"))
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO project_memberships(project_id, user_id, role, created_at) VALUES (?, ?, ?, ?)
ON CONFLICT(project_id, user_id) DO UPDATE SET role = excluded.role`, membership.ProjectID, membership.UserID, membership.Role, timestamp(membership.CreatedAt))
		if err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
}

func (d *Database) CreateAPIKey(ctx context.Context, authorizedProjectID string, key domain.APIKey, event domain.AuditEvent) error {
	if authorizedProjectID != key.ProjectID {
		return domain.NewError(domain.ErrorPermissionDenied, errors.New("project authorization mismatch"))
	}
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		var expiresAt any
		if key.ExpiresAt != nil {
			expiresAt = timestamp(*key.ExpiresAt)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO project_api_keys(id, project_id, name, secret_hash, scopes, expires_at, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			key.ID, key.ProjectID, key.Name, key.SecretHash, encodeScopes(key.Scopes), expiresAt, key.CreatedBy, timestamp(key.CreatedAt))
		if err != nil {
			return err
		}
		return insertAudit(ctx, tx, event)
	})
}

func (d *Database) APIKeyByID(ctx context.Context, id string) (domain.APIKey, error) {
	var key domain.APIKey
	var scopes string
	var expiresAt, revokedAt sql.NullString
	err := d.db.QueryRowContext(ctx, `SELECT id, project_id, name, secret_hash, scopes, expires_at, revoked_at, created_by, created_at FROM project_api_keys WHERE id = ?`, id).
		Scan(&key.ID, &key.ProjectID, &key.Name, &key.SecretHash, &scopes, &expiresAt, &revokedAt, &key.CreatedBy, newTimeScanner(&key.CreatedAt))
	if err != nil {
		return domain.APIKey{}, credentialError(err)
	}
	key.Scopes = decodeScopes(scopes)
	key.ExpiresAt = parseOptionalTime(expiresAt)
	key.RevokedAt = parseOptionalTime(revokedAt)
	return key, nil
}

func (d *Database) TouchAPIKey(ctx context.Context, id string, now time.Time) error {
	_, err := d.db.ExecContext(ctx, `UPDATE project_api_keys SET last_used_at = ? WHERE id = ?`, timestamp(now), id)
	return err
}

func (d *Database) RevokeAPIKey(ctx context.Context, authorizedProjectID, keyID string, event domain.AuditEvent, now time.Time) error {
	return d.WithinTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE project_api_keys SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ? AND project_id = ?`, timestamp(now), keyID, authorizedProjectID)
		if err != nil {
			return err
		}
		changed, _ := result.RowsAffected()
		if changed != 1 {
			return domain.NewError(domain.ErrorNotFound, errors.New("API key not found"))
		}
		return insertAudit(ctx, tx, event)
	})
}

func scanUser(row *sql.Row) (domain.User, error) {
	var user domain.User
	var disabledAt sql.NullString
	var createdAt string
	if err := row.Scan(&user.ID, &user.Email, &user.PasswordHash, &user.IsAdmin, &disabledAt, &createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.User{}, domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid credentials"))
		}
		return domain.User{}, domain.NewError(domain.ErrorInternal, errors.New("read user"))
	}
	user.DisabledAt = parseOptionalTime(disabledAt)
	user.CreatedAt = parseTime(createdAt)
	return user, nil
}

func credentialError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid credential"))
	}
	return domain.NewError(domain.ErrorInternal, errors.New("read credential"))
}

func insertAudit(ctx context.Context, tx *sql.Tx, event domain.AuditEvent) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_events(project_id, actor_type, actor_id, action, target_type, target_id, occurred_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		nullString(event.ProjectID), event.ActorType, nullString(event.ActorID), event.Action, event.TargetType, nullString(event.TargetID), timestamp(event.OccurredAt))
	return err
}

func insertAuditConn(ctx context.Context, connection *sql.Conn, event domain.AuditEvent) error {
	_, err := connection.ExecContext(ctx, `INSERT INTO audit_events(project_id, actor_type, actor_id, action, target_type, target_id, occurred_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		nullString(event.ProjectID), event.ActorType, nullString(event.ActorID), event.Action, event.TargetType, nullString(event.TargetID), timestamp(event.OccurredAt))
	return err
}

func (d *Database) RecordAudit(ctx context.Context, event domain.AuditEvent) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO audit_events(project_id, actor_type, actor_id, action, target_type, target_id, occurred_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		nullString(event.ProjectID), event.ActorType, nullString(event.ActorID), event.Action, event.TargetType, nullString(event.TargetID), timestamp(event.OccurredAt))
	if err != nil {
		return domain.NewError(domain.ErrorInternal, errors.New("record audit event"))
	}
	return nil
}

func (d *Database) AuditEvents(ctx context.Context, action string) ([]domain.AuditEvent, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT COALESCE(project_id, ''), actor_type, COALESCE(actor_id, ''), action, target_type, COALESCE(target_id, ''), occurred_at FROM audit_events WHERE action = ? ORDER BY id`, action)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []domain.AuditEvent
	for rows.Next() {
		var event domain.AuditEvent
		var occurred string
		if err := rows.Scan(&event.ProjectID, &event.ActorType, &event.ActorID, &event.Action, &event.TargetType, &event.TargetID, &occurred); err != nil {
			return nil, err
		}
		event.OccurredAt = parseTime(occurred)
		events = append(events, event)
	}
	return events, rows.Err()
}

func (d *Database) AdminOverview(ctx context.Context, projectID, auditAction string) (domain.AdminOverview, error) {
	var out domain.AdminOverview
	rows, err := d.db.QueryContext(ctx, `SELECT id,name,created_at FROM projects WHERE (?='' OR id=?) ORDER BY created_at DESC`, projectID, projectID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var item domain.AdminProject
		if err := rows.Scan(&item.ID, &item.Name, &item.CreatedAt); err != nil {
			rows.Close()
			return out, err
		}
		out.Projects = append(out.Projects, item)
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	rows, err = d.db.QueryContext(ctx, `SELECT m.project_id,p.name,m.user_id,u.email,m.role FROM project_memberships m JOIN projects p ON p.id=m.project_id JOIN users u ON u.id=m.user_id WHERE (?='' OR m.project_id=?) ORDER BY p.name,u.email`, projectID, projectID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var item domain.AdminMembership
		if err := rows.Scan(&item.ProjectID, &item.ProjectName, &item.UserID, &item.Email, &item.Role); err != nil {
			rows.Close()
			return out, err
		}
		out.Memberships = append(out.Memberships, item)
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	rows, err = d.db.QueryContext(ctx, `SELECT id,project_id,name,scopes,created_at,revoked_at FROM project_api_keys WHERE (?='' OR project_id=?) ORDER BY created_at DESC`, projectID, projectID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var item domain.AdminAPIKey
		var revoked sql.NullString
		if err := rows.Scan(&item.ID, &item.ProjectID, &item.Name, &item.Scopes, &item.CreatedAt, &revoked); err != nil {
			rows.Close()
			return out, err
		}
		item.RevokedAt = parseOptionalTime(revoked)
		out.APIKeys = append(out.APIKeys, item)
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	query := `SELECT COALESCE(project_id,''),actor_type,COALESCE(actor_id,''),action,target_type,COALESCE(target_id,''),occurred_at FROM audit_events WHERE (?='' OR project_id=?) AND (?='' OR action=?) ORDER BY id DESC LIMIT 200`
	rows, err = d.db.QueryContext(ctx, query, projectID, projectID, auditAction, auditAction)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item domain.AuditEvent
		var at string
		if err := rows.Scan(&item.ProjectID, &item.ActorType, &item.ActorID, &item.Action, &item.TargetType, &item.TargetID, &at); err != nil {
			return out, err
		}
		item.OccurredAt = parseTime(at)
		out.Audit = append(out.Audit, item)
	}
	return out, rows.Err()
}

func encodeScopes(scopes []domain.Scope) string {
	values := make([]string, len(scopes))
	for i, scope := range scopes {
		values[i] = string(scope)
	}
	return strings.Join(values, ",")
}

func decodeScopes(value string) []domain.Scope {
	parts := strings.Split(value, ",")
	result := make([]domain.Scope, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			result = append(result, domain.Scope(part))
		}
	}
	return result
}

func timestamp(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) }

func parseTime(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339Nano, value)
	return parsed
}

func parseOptionalTime(value sql.NullString) *time.Time {
	if !value.Valid {
		return nil
	}
	parsed := parseTime(value.String)
	return &parsed
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

type timeScanner struct{ target *time.Time }

func newTimeScanner(target *time.Time) *timeScanner { return &timeScanner{target: target} }

func (s *timeScanner) Scan(src any) error {
	value, ok := src.(string)
	if !ok {
		return errors.New("invalid timestamp")
	}
	*s.target = parseTime(value)
	return nil
}

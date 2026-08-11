package application

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/mail"
	"strings"
	"sync"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/repository"
)

type Principal struct {
	Kind      string
	ID        string
	UserID    string
	SessionID string
	ProjectID string
	Scopes    []domain.Scope
	Admin     bool
}

type Tokens struct {
	AccessToken      string    `json:"access_token"`
	RefreshToken     string    `json:"refresh_token"`
	ExpiresAt        time.Time `json:"expires_at"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
}

type Security struct {
	repository        repository.Security
	tokens            *auth.TokenManager
	refreshTTL        time.Duration
	now               func() time.Time
	verifyPassword    func(encoded, password string) bool
	logger            *slog.Logger
	limiter           *keyLimiter
	loginIPLimiter    *keyLimiter
	loginEmailLimiter *keyLimiter
	refreshMu         sync.Mutex
	refreshes         map[string]*refreshFlight
}

type refreshFlight struct {
	ready   chan struct{}
	tokens  Tokens
	err     error
	expires time.Time
}

func NewSecurity(repository repository.Security, tokens *auth.TokenManager, refreshTTL time.Duration, requestsPerMinute, burst int) *Security {
	return &Security{repository: repository, tokens: tokens, refreshTTL: refreshTTL, now: time.Now, verifyPassword: auth.VerifyPassword, logger: slog.Default(), limiter: newKeyLimiter(requestsPerMinute, burst), loginIPLimiter: newKeyLimiter(requestsPerMinute, burst), loginEmailLimiter: newKeyLimiter(loginEmailPerMinute, loginEmailBurst), refreshes: make(map[string]*refreshFlight)}
}

func (s *Security) BootstrapAdmin(ctx context.Context, email, password string) (domain.User, error) {
	normalized, err := normalizeEmail(email)
	if err != nil {
		return domain.User{}, err
	}
	passwordHash, err := auth.HashPassword(password)
	if err != nil {
		return domain.User{}, domain.NewError(domain.ErrorInvalidArgument, err)
	}
	user := domain.User{ID: newID(), Email: normalized, PasswordHash: passwordHash, IsAdmin: true, CreatedAt: s.now().UTC()}
	if err := s.repository.CreateInitialUser(ctx, user); err != nil {
		return domain.User{}, err
	}
	return user, nil
}

func (s *Security) CreateUser(ctx context.Context, actor Principal, email, password string, admin bool) (domain.User, error) {
	if actor.Kind != "user" || !actor.Admin {
		return domain.User{}, domain.NewError(domain.ErrorPermissionDenied, errors.New("administrator required"))
	}
	return s.createUser(ctx, email, password, admin)
}

func (s *Security) createUser(ctx context.Context, email, password string, admin bool) (domain.User, error) {
	normalized, err := normalizeEmail(email)
	if err != nil {
		return domain.User{}, err
	}
	passwordHash, err := auth.HashPassword(password)
	if err != nil {
		return domain.User{}, domain.NewError(domain.ErrorInvalidArgument, err)
	}
	now := s.now().UTC()
	user := domain.User{ID: newID(), Email: normalized, PasswordHash: passwordHash, IsAdmin: admin, CreatedAt: now}
	if err := s.repository.CreateUser(ctx, user); err != nil {
		return domain.User{}, err
	}
	return user, nil
}

func (s *Security) Login(ctx context.Context, email, password, remoteIP string) (Tokens, error) {
	email = strings.TrimSpace(email)
	now := s.now().UTC()
	// Rate limiting is applied before the account lookup so the error is
	// identical for known and unknown emails (no account existence oracle).
	// The IP bucket (general tier) is evaluated first: a spraying client
	// exhausts its own bucket before unique email buckets are inserted,
	// keeping the limiters bounded by client addresses rather than by
	// attacker-chosen emails. The email bucket (dedicated stricter tier)
	// bounds per-account guesses regardless of address rotation.
	if !s.loginIPLimiter.allow(loginIPKey(remoteIP), now) || !s.loginEmailLimiter.allow(loginEmailKey(email), now) {
		return Tokens{}, domain.NewError(domain.ErrorRateLimited, errors.New("too many login attempts"))
	}
	user, err := s.repository.UserByEmail(ctx, email)
	if err != nil {
		// Unknown account: verify against a fixed dummy hash anyway so the
		// response is as expensive as a wrong password against a real account.
		// Without this an unthrottled client could enumerate registered emails
		// by timing (Argon2id ~200-500ms vs an immediate lookup miss).
		// ANY error here, including transient internal failures, is
		// intentionally masked as invalid credentials with a dummy-hash burn
		// so the response error and timing stay uniform.
		s.verifyPassword(dummyPasswordHash, password)
		s.recordFailure(ctx, "authentication.login_failure", "user", "")
		return Tokens{}, domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid credentials"))
	}
	if user.Disabled() {
		// Disabled account: same dummy verification so disabled vs
		// wrong-password outcomes are timing-indistinguishable as well.
		s.verifyPassword(dummyPasswordHash, password)
		s.recordFailure(ctx, "authentication.login_failure", "user", "")
		return Tokens{}, domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid credentials"))
	}
	if !s.verifyPassword(user.PasswordHash, password) {
		s.recordFailure(ctx, "authentication.login_failure", "user", "")
		return Tokens{}, domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid credentials"))
	}
	return s.newSession(ctx, user)
}

// dummyPasswordHash is a fixed Argon2id hash of a constant placeholder password
// used only to equalize login failure timing. It is generated with the exact
// parameters the application uses for real credentials (m=65536, t=3, p=1), so
// VerifyPassword performs the full expensive derivation and cannot be
// short-circuited by parameter mismatch or formatting checks. It must never be
// used as an actual credential.
const dummyPasswordHash = "$argon2id$v=19$m=65536,t=3,p=1$ZHVtbXktc2FsdC0wMDAwMA$cdoRn3bRo7V04z6QlZWHn9pGD3rPYmfy4jNnee+vDNI"

func (s *Security) newSession(ctx context.Context, user domain.User) (Tokens, error) {
	now := s.now().UTC()
	sessionID, refreshToken, refreshHash, err := auth.NewOpaqueCredential("rfr")
	if err != nil {
		return Tokens{}, domain.NewError(domain.ErrorInternal, err)
	}
	session := domain.RefreshSession{ID: sessionID, FamilyID: sessionID, UserID: user.ID, TokenHash: refreshHash, ExpiresAt: now.Add(s.refreshTTL), CreatedAt: now}
	if err := s.repository.CreateRefreshSession(ctx, session); err != nil {
		return Tokens{}, err
	}
	accessToken, expiresAt, err := s.tokens.Issue(user.ID, sessionID, user.IsAdmin, now)
	if err != nil {
		s.revokeRefreshQuietly(ctx, refreshHash)
		return Tokens{}, domain.NewError(domain.ErrorInternal, errors.New("issue access token"))
	}
	return Tokens{AccessToken: accessToken, RefreshToken: refreshToken, ExpiresAt: expiresAt, RefreshExpiresAt: session.ExpiresAt}, nil
}

func (s *Security) Refresh(ctx context.Context, oldToken string) (Tokens, error) {
	_, oldHash, ok := auth.ParseOpaqueCredential(oldToken, "rfr")
	if !ok {
		return Tokens{}, domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid refresh token"))
	}
	now := s.now().UTC()
	flightKey := base64.RawURLEncoding.EncodeToString(oldHash)
	s.refreshMu.Lock()
	for key, existing := range s.refreshes {
		if !now.Before(existing.expires) {
			delete(s.refreshes, key)
		}
	}
	if flight := s.refreshes[flightKey]; flight != nil && now.Before(flight.expires) {
		s.refreshMu.Unlock()
		select {
		case <-flight.ready:
			return flight.tokens, flight.err
		case <-ctx.Done():
			return Tokens{}, ctx.Err()
		}
	}
	flight := &refreshFlight{ready: make(chan struct{}), expires: now.Add(2 * time.Second)}
	s.refreshes[flightKey] = flight
	s.refreshMu.Unlock()
	defer func() { close(flight.ready) }()
	sessionID, refreshToken, refreshHash, err := auth.NewOpaqueCredential("rfr")
	if err != nil {
		flight.err = domain.NewError(domain.ErrorInternal, err)
		return Tokens{}, flight.err
	}
	replacement := domain.RefreshSession{ID: sessionID, TokenHash: refreshHash, ExpiresAt: now.Add(s.refreshTTL), CreatedAt: now}
	user, _, err := s.repository.RotateRefreshSession(ctx, oldHash, replacement, now)
	if err != nil {
		var domainError *domain.Error
		if errors.As(err, &domainError) && domainError.Code() == domain.ErrorInternal {
			flight.err = err
			return Tokens{}, err
		}
		flight.err = domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid refresh token"))
		return Tokens{}, flight.err
	}
	accessToken, expiresAt, err := s.tokens.Issue(user.ID, sessionID, user.IsAdmin, now)
	if err != nil {
		s.revokeRefreshQuietly(ctx, refreshHash)
		flight.err = domain.NewError(domain.ErrorInternal, errors.New("issue access token"))
		return Tokens{}, flight.err
	}
	flight.tokens = Tokens{AccessToken: accessToken, RefreshToken: refreshToken, ExpiresAt: expiresAt, RefreshExpiresAt: replacement.ExpiresAt}
	return flight.tokens, nil
}

// Legal-hold administration intentionally requires both instance administrator
// status and project ownership. Neither privilege alone can alter preservation policy.
func (s *Security) CreateLegalHold(ctx context.Context, actor Principal, projectID, resourceType, resourceID, reason string) (domain.LegalHold, error) {
	if actor.Kind != "user" || !actor.Admin {
		return domain.LegalHold{}, domain.NewError(domain.ErrorPermissionDenied, errors.New("global administrator required"))
	}
	role, err := s.repository.ProjectRole(ctx, projectID, actor.UserID)
	if err != nil || role != domain.RoleOwner {
		return domain.LegalHold{}, domain.NewError(domain.ErrorPermissionDenied, errors.New("project owner required"))
	}
	return s.repository.CreateLegalHold(ctx, projectID, strings.TrimSpace(resourceType), strings.TrimSpace(resourceID), reason, actor.UserID)
}

func (s *Security) ListLegalHolds(ctx context.Context, actor Principal, projectID string) ([]domain.LegalHold, error) {
	if _, err := s.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return nil, err
	}
	return s.repository.ListLegalHolds(ctx, projectID)
}

func (s *Security) ReleaseLegalHold(ctx context.Context, actor Principal, projectID, holdID string) error {
	if actor.Kind != "user" || !actor.Admin {
		return domain.NewError(domain.ErrorPermissionDenied, errors.New("global administrator required"))
	}
	role, err := s.repository.ProjectRole(ctx, projectID, actor.UserID)
	if err != nil || role != domain.RoleOwner {
		return domain.NewError(domain.ErrorPermissionDenied, errors.New("project owner required"))
	}
	return s.repository.ReleaseLegalHold(ctx, projectID, holdID, actor.UserID)
}

func (s *Security) Logout(ctx context.Context, refreshToken string) error {
	_, hash, ok := auth.ParseOpaqueCredential(refreshToken, "rfr")
	if !ok {
		return nil
	}
	return s.repository.RevokeRefreshSession(ctx, hash, s.now().UTC())
}

func (s *Security) AuthenticateAccess(ctx context.Context, token string) (Principal, error) {
	claims, ok := s.tokens.Verify(token, s.now().UTC())
	if !ok {
		s.recordFailure(ctx, "authentication.access_failure", "session", "")
		return Principal{}, domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid access token"))
	}
	user, err := s.repository.SessionUserByID(ctx, claims.SessionID, s.now().UTC())
	if err != nil || user.ID != claims.Subject {
		s.recordFailure(ctx, "authentication.access_failure", "session", claims.SessionID)
		return Principal{}, domain.NewError(domain.ErrorUnauthenticated, errors.New("inactive session"))
	}
	return Principal{Kind: "user", ID: user.ID, UserID: user.ID, SessionID: claims.SessionID, Admin: user.IsAdmin}, nil
}

func (s *Security) DisableUser(ctx context.Context, actor Principal, userID string) error {
	if actor.Kind != "user" || !actor.Admin {
		return domain.NewError(domain.ErrorPermissionDenied, errors.New("administrator required"))
	}
	return s.repository.DisableUser(ctx, userID, s.now().UTC())
}

func (s *Security) CreateProject(ctx context.Context, actor Principal, name string) (domain.Project, error) {
	if actor.Kind != "user" {
		return domain.Project{}, domain.NewError(domain.ErrorPermissionDenied, errors.New("user session required"))
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 {
		return domain.Project{}, domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid project name"))
	}
	now := s.now().UTC()
	project := domain.Project{ID: newID(), Name: name, CreatedBy: actor.UserID, CreatedAt: now}
	owner := domain.Membership{ProjectID: project.ID, UserID: actor.UserID, Role: domain.RoleOwner, CreatedAt: now}
	event := audit(project.ID, actor, "project.create", "project", project.ID, now)
	if err := s.repository.CreateProject(ctx, project, owner, event); err != nil {
		return domain.Project{}, err
	}
	return project, nil
}

func (s *Security) AuthorizeProject(ctx context.Context, actor Principal, projectID string, action domain.ProjectAction) (Principal, error) {
	if projectID == "" {
		return Principal{}, domain.NewError(domain.ErrorNotFound, errors.New("project not found"))
	}
	if actor.Kind == "system" || (actor.Admin && actor.UserID == "") {
		actor.ProjectID = projectID
		return actor, nil
	}
	if actor.Kind == "api_key" {
		if actor.ProjectID != projectID {
			return Principal{}, domain.NewError(domain.ErrorNotFound, errors.New("project not found"))
		}
		if !domain.ScopesAllow(actor.Scopes, action) || action == domain.ActionMembers || action == domain.ActionManageKeys || action == domain.ActionDelete {
			return Principal{}, domain.NewError(domain.ErrorPermissionDenied, errors.New("API key scope denied"))
		}
		return actor, nil
	}
	role, err := s.repository.ProjectRole(ctx, projectID, actor.UserID)
	if err != nil {
		return Principal{}, err
	}
	if !domain.RoleAllows(role, action) {
		return Principal{}, domain.NewError(domain.ErrorPermissionDenied, errors.New("project role denied"))
	}
	actor.ProjectID = projectID
	return actor, nil
}

func (s *Security) SetMembership(ctx context.Context, actor Principal, projectID, userID, roleValue string) error {
	if !domain.ValidID(projectID) || !domain.ValidID(userID) {
		return domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid project or user ID"))
	}
	authorized, err := s.AuthorizeProject(ctx, actor, projectID, domain.ActionMembers)
	if err != nil {
		return err
	}
	role, err := domain.ParseRole(roleValue)
	if err != nil {
		return err
	}
	if role == domain.RoleOwner {
		return domain.NewError(domain.ErrorInvalidArgument, errors.New("ownership cannot be assigned through membership update"))
	}
	currentRole, err := s.repository.ProjectRole(ctx, projectID, userID)
	if err != nil {
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code() != domain.ErrorNotFound {
			return err
		}
		// User is not a member yet, proceed to add
	} else if currentRole == domain.RoleOwner {
		return domain.NewError(domain.ErrorFailedPrecondition, errors.New("project owner cannot be demoted"))
	}
	now := s.now().UTC()
	membership := domain.Membership{ProjectID: projectID, UserID: userID, Role: role, CreatedAt: now}
	return s.repository.UpsertMembership(ctx, projectID, membership, audit(projectID, authorized, "membership.upsert", "user", userID, now))
}

func (s *Security) CreateAPIKey(ctx context.Context, actor Principal, projectID, name string, scopeValues []string, expiresAt *time.Time) (domain.APIKey, string, error) {
	authorized, err := s.AuthorizeProject(ctx, actor, projectID, domain.ActionManageKeys)
	if err != nil {
		return domain.APIKey{}, "", err
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 {
		return domain.APIKey{}, "", domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid API key name"))
	}
	scopes, err := domain.ParseScopes(scopeValues)
	if err != nil {
		return domain.APIKey{}, "", err
	}
	now := s.now().UTC()
	if expiresAt != nil {
		normalized := expiresAt.UTC()
		expiresAt = &normalized
		if !expiresAt.After(now) {
			return domain.APIKey{}, "", domain.NewError(domain.ErrorInvalidArgument, errors.New("API key expiry must be in the future"))
		}
	}
	keyID, secret, secretHash, err := auth.NewOpaqueCredential("ogm")
	if err != nil {
		return domain.APIKey{}, "", domain.NewError(domain.ErrorInternal, err)
	}
	key := domain.APIKey{ID: keyID, ProjectID: projectID, Name: name, SecretHash: secretHash, Scopes: scopes, ExpiresAt: expiresAt, CreatedBy: actor.UserID, CreatedAt: now}
	if err := s.repository.CreateAPIKey(ctx, projectID, key, audit(projectID, authorized, "api_key.create", "api_key", key.ID, now)); err != nil {
		return domain.APIKey{}, "", err
	}
	key.SecretHash = nil
	return key, secret, nil
}

func (s *Security) AuthenticateAPIKey(ctx context.Context, credential string) (Principal, error) {
	keyID, hash, ok := auth.ParseOpaqueCredential(credential, "ogm")
	if !ok {
		s.recordFailure(ctx, "api_key.authenticate_failure", "api_key", "")
		return Principal{}, domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid API key"))
	}
	key, err := s.repository.APIKeyByID(ctx, keyID)
	now := s.now().UTC()
	if err != nil || subtle.ConstantTimeCompare(hash, key.SecretHash) != 1 || key.RevokedAt != nil || key.ExpiresAt != nil && !key.ExpiresAt.After(now) {
		s.limiter.remove(keyID)
		s.recordFailure(ctx, "api_key.authenticate_failure", "api_key", keyID)
		return Principal{}, domain.NewError(domain.ErrorUnauthenticated, errors.New("invalid API key"))
	}
	if !s.limiter.allow(key.ID, now) {
		return Principal{}, domain.NewError(domain.ErrorRateLimited, errors.New("API key rate limit exceeded"))
	}
	if err := s.repository.TouchAPIKey(ctx, key.ID, now); err != nil {
		s.logger.Warn("api key touch failed", "api_key_id", key.ID, "error", err)
	}
	return Principal{Kind: "api_key", ID: key.ID, ProjectID: key.ProjectID, Scopes: key.Scopes}, nil
}

func (s *Security) RevokeAPIKey(ctx context.Context, actor Principal, projectID, keyID string) error {
	authorized, err := s.AuthorizeProject(ctx, actor, projectID, domain.ActionManageKeys)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	if err := s.repository.RevokeAPIKey(ctx, projectID, keyID, audit(projectID, authorized, "api_key.revoke", "api_key", keyID, now), now); err != nil {
		return err
	}
	s.limiter.remove(keyID)
	return nil
}

func (s *Security) AdminOverview(ctx context.Context, actor Principal, projectID, auditAction string) (domain.AdminOverview, error) {
	if actor.Kind != "user" || !actor.Admin {
		return domain.AdminOverview{}, domain.NewError(domain.ErrorPermissionDenied, errors.New("administrator required"))
	}
	return s.repository.AdminOverview(ctx, projectID, auditAction)
}

func (s *Security) recordFailure(ctx context.Context, action, targetType, targetID string) {
	event := domain.AuditEvent{ActorType: "system", Action: action, TargetType: targetType, TargetID: targetID, OccurredAt: s.now().UTC()}
	if err := s.repository.RecordAudit(ctx, event); err != nil {
		s.logger.Warn("security audit record failed", "action", action, "target", targetType, "target_id", targetID, "error", err)
	}
}

// revokeRefreshQuietly best-effort revokes a refresh session created for a
// session whose access token could not be issued. The failure is logged
// without any credential material.
func (s *Security) revokeRefreshQuietly(ctx context.Context, hash []byte) {
	if err := s.repository.RevokeRefreshSession(ctx, hash, s.now().UTC()); err != nil {
		s.logger.Warn("refresh session revocation failed", "error", err)
	}
}

func normalizeEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	address, err := mail.ParseAddress(value)
	if err != nil || address.Address != value || len(value) > 254 {
		return "", domain.NewError(domain.ErrorInvalidArgument, errors.New("invalid email address"))
	}
	return value, nil
}

func newID() string {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		panic("cryptographic randomness unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(value)
}

func audit(projectID string, actor Principal, action, targetType, targetID string, now time.Time) domain.AuditEvent {
	return domain.AuditEvent{ProjectID: projectID, ActorType: actor.Kind, ActorID: actor.ID, Action: action, TargetType: targetType, TargetID: targetID, OccurredAt: now}
}

type keyBucket struct {
	tokens float64
	last   time.Time
}

// loginEmailPerMinute and loginEmailBurst define the dedicated, stricter
// rate-limit tier for per-account login attempts. The general tier used for
// API keys (~120 requests per minute per key) would permit roughly 7200
// password guesses per hour against a single account; bounding the per-account
// email bucket to 10 attempts per minute (burst 5) cuts that to 600 per hour.
// The client IP bucket keeps the general tier: it still bounds distributed
// sprays while a legitimate user signing into several accounts from one
// address is not punished.
const (
	loginEmailPerMinute = 10
	loginEmailBurst     = 5
)

// maxLimiterBuckets bounds each per-limiter bucket map. The login limiters are
// reachable unauthenticated, so without a cap a client rotating emails or
// addresses could grow the map without limit. When the map is at capacity a
// NEW key first triggers an expiry sweep; if no room is reclaimed the new key
// fails closed (rate limited) instead of growing the map. Keys already
// admitted always keep working, so legitimate concurrent users are unaffected.
const maxLimiterBuckets = 4096

type keyLimiter struct {
	mu        sync.Mutex
	perMinute float64
	burst     float64
	buckets   map[string]keyBucket
	lastSweep time.Time
}

func newKeyLimiter(perMinute, burst int) *keyLimiter {
	return &keyLimiter{perMinute: float64(perMinute), burst: float64(burst), buckets: make(map[string]keyBucket)}
}

func (l *keyLimiter) allow(id string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lastSweep.IsZero() || now.Sub(l.lastSweep) >= time.Minute {
		staleBefore := now.Add(-2 * time.Minute)
		for key, bucket := range l.buckets {
			if bucket.last.Before(staleBefore) {
				delete(l.buckets, key)
			}
		}
		l.lastSweep = now
	}
	if _, exists := l.buckets[id]; !exists && len(l.buckets) >= maxLimiterBuckets {
		// Map is at capacity from key spraying: reclaim expired buckets and,
		// if still full, fail the new key closed without inserting it.
		staleBefore := now.Add(-2 * time.Minute)
		for key, bucket := range l.buckets {
			if bucket.last.Before(staleBefore) {
				delete(l.buckets, key)
			}
		}
		if len(l.buckets) >= maxLimiterBuckets {
			return false
		}
	}
	bucket, exists := l.buckets[id]
	if !exists {
		bucket = keyBucket{tokens: l.burst, last: now}
	} else if refill := now.Sub(bucket.last).Minutes() * l.perMinute; refill > 0 {
		// A backward clock jump (NTP correction, test clock injection) must
		// not drain the bucket through a negative refill.
		bucket.tokens += refill
	}
	if bucket.tokens > l.burst {
		bucket.tokens = l.burst
	}
	bucket.last = now
	if bucket.tokens < 1 {
		l.buckets[id] = bucket
		return false
	}
	bucket.tokens--
	l.buckets[id] = bucket
	return true
}

func (l *keyLimiter) remove(id string) {
	l.mu.Lock()
	delete(l.buckets, id)
	l.mu.Unlock()
}

// loginEmailKey and loginIPKey scope separate limiter buckets per account and
// per client address so rotating IPs cannot outrun an account limit and one IP
// cannot spray every account.
func loginEmailKey(email string) string { return "email:" + strings.ToLower(email) }

func loginIPKey(remoteIP string) string { return "ip:" + remoteIP }

package application

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
)

func TestSessionLifecycleAndDisabledUser(t *testing.T) {
	service, clock := newSecurityTestService(t, 10)
	ctx := context.Background()
	admin, err := service.BootstrapAdmin(ctx, "Admin@Example.com", "correct horse battery staple")
	if err != nil {
		t.Fatalf("BootstrapAdmin() error = %v", err)
	}
	if admin.Email != "admin@example.com" || strings.Contains(admin.PasswordHash, "correct horse") {
		t.Fatal("administrator email or password storage is unsafe")
	}
	if _, err := service.BootstrapAdmin(ctx, "other@example.com", "another secure password"); errorCode(err) != domain.ErrorConflict {
		t.Fatalf("second BootstrapAdmin() error = %v, want conflict", err)
	}
	if _, err := service.Login(ctx, admin.Email, "wrong password value"); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("Login(wrong) error = %v", err)
	}

	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple")
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	principal, err := service.AuthenticateAccess(ctx, tokens.AccessToken)
	if err != nil || principal.UserID != admin.ID || !principal.Admin {
		t.Fatalf("AuthenticateAccess() = (%+v, %v)", principal, err)
	}
	rotated, err := service.Refresh(ctx, tokens.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if rotated.RefreshToken == tokens.RefreshToken {
		t.Fatal("refresh token did not rotate")
	}
	*clock = clock.Add(3 * time.Second)
	if _, err := service.Refresh(ctx, tokens.RefreshToken); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("reused refresh token error = %v", err)
	}
	if _, err := service.AuthenticateAccess(ctx, tokens.AccessToken); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("access token for rotated session error = %v", err)
	}
	if err := service.Logout(ctx, rotated.RefreshToken); err != nil {
		t.Fatalf("Logout() error = %v", err)
	}
	if _, err := service.AuthenticateAccess(ctx, rotated.AccessToken); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("access after logout error = %v", err)
	}

	fresh, err := service.Login(ctx, admin.Email, "correct horse battery staple")
	if err != nil {
		t.Fatalf("second Login() error = %v", err)
	}
	if err := service.DisableUser(ctx, principal, admin.ID); err != nil {
		t.Fatalf("DisableUser() error = %v", err)
	}
	if _, err := service.Login(ctx, admin.Email, "correct horse battery staple"); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("disabled Login() error = %v", err)
	}
	if _, err := service.AuthenticateAccess(ctx, fresh.AccessToken); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("disabled access error = %v", err)
	}
}

func TestRefreshAndAccessExpiry(t *testing.T) {
	service, clock := newSecurityTestService(t, 10)
	ctx := context.Background()
	admin, err := service.BootstrapAdmin(ctx, "admin@example.com", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(16 * time.Minute)
	if _, err := service.AuthenticateAccess(ctx, tokens.AccessToken); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("expired access error = %v", err)
	}
	*clock = clock.Add(31 * 24 * time.Hour)
	if _, err := service.Refresh(ctx, tokens.RefreshToken); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("expired refresh error = %v", err)
	}
}

func TestProjectAuthorizationIsExplicitAndNonLeaking(t *testing.T) {
	service, _ := newSecurityTestService(t, 10)
	ctx := context.Background()
	admin, _ := service.BootstrapAdmin(ctx, "admin@example.com", "correct horse battery staple")
	adminTokens, _ := service.Login(ctx, admin.Email, "correct horse battery staple")
	adminPrincipal, _ := service.AuthenticateAccess(ctx, adminTokens.AccessToken)
	member, err := service.CreateUser(ctx, adminPrincipal, "member@example.com", "member password is secure", false)
	if err != nil {
		t.Fatal(err)
	}
	memberTokens, _ := service.Login(ctx, member.Email, "member password is secure")
	memberPrincipal, _ := service.AuthenticateAccess(ctx, memberTokens.AccessToken)
	first, err := service.CreateProject(ctx, adminPrincipal, "first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.CreateProject(ctx, adminPrincipal, "second")
	if err != nil {
		t.Fatal(err)
	}
	otherAdmin, err := service.CreateUser(ctx, adminPrincipal, "other-admin@example.com", "other admin secure password", true)
	if err != nil {
		t.Fatal(err)
	}
	otherTokens, _ := service.Login(ctx, otherAdmin.Email, "other admin secure password")
	otherPrincipal, _ := service.AuthenticateAccess(ctx, otherTokens.AccessToken)
	if _, err := service.AuthorizeProject(ctx, otherPrincipal, first.ID, domain.ActionRead); errorCode(err) != domain.ErrorNotFound {
		t.Fatalf("global admin received implicit project access: %v", err)
	}
	if err := service.SetMembership(ctx, adminPrincipal, first.ID, member.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	if err := service.SetMembership(ctx, adminPrincipal, first.ID, "missing-user", "viewer"); errorCode(err) != domain.ErrorNotFound {
		t.Fatalf("missing membership user error = %v", err)
	}
	if _, err := service.AuthorizeProject(ctx, memberPrincipal, first.ID, domain.ActionRead); err != nil {
		t.Fatalf("viewer read error = %v", err)
	}
	if _, err := service.AuthorizeProject(ctx, memberPrincipal, first.ID, domain.ActionWrite); errorCode(err) != domain.ErrorPermissionDenied {
		t.Fatalf("viewer write error = %v", err)
	}
	if _, err := service.AuthorizeProject(ctx, memberPrincipal, second.ID, domain.ActionRead); errorCode(err) != domain.ErrorNotFound {
		t.Fatalf("cross-project error = %v, want non-leaking not_found", err)
	}
	if err := service.SetMembership(ctx, memberPrincipal, second.ID, member.ID, "editor"); errorCode(err) != domain.ErrorNotFound {
		t.Fatalf("cross-project membership error = %v", err)
	}
}

func TestProjectOwnerCannotBeDemoted(t *testing.T) {
	service, _ := newSecurityTestService(t, 10)
	ctx := context.Background()
	owner, _ := service.BootstrapAdmin(ctx, "owner@example.com", "correct horse battery staple")
	tokens, _ := service.Login(ctx, owner.Email, "correct horse battery staple")
	principal, _ := service.AuthenticateAccess(ctx, tokens.AccessToken)
	project, _ := service.CreateProject(ctx, principal, "protected owner")
	if err := service.SetMembership(ctx, principal, project.ID, owner.ID, "admin"); errorCode(err) != domain.ErrorFailedPrecondition {
		t.Fatalf("owner demotion error = %v", err)
	}
}

func TestConcurrentRefreshIsSingleFlightAndDelayedReplayRevokesDescendant(t *testing.T) {
	service, clock := newSecurityTestService(t, 10)
	ctx := context.Background()
	admin, err := service.BootstrapAdmin(ctx, "admin@example.com", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	results := make(chan struct {
		tokens Tokens
		err    error
	}, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			rotated, err := service.Refresh(ctx, tokens.RefreshToken)
			results <- struct {
				tokens Tokens
				err    error
			}{rotated, err}
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	var winner Tokens
	successes, failures := 0, 0
	for result := range results {
		if result.err == nil {
			successes++
			winner = result.tokens
		} else if errorCode(result.err) == domain.ErrorUnauthenticated {
			failures++
		} else {
			t.Fatalf("Refresh() error = %v", result.err)
		}
	}
	if successes != 2 || failures != 0 {
		t.Fatalf("refresh results = %d successes, %d failures", successes, failures)
	}
	if _, err := service.AuthenticateAccess(ctx, winner.AccessToken); err != nil {
		t.Fatalf("normal parallel refresh revoked descendant: %v", err)
	}
	*clock = clock.Add(3 * time.Second)
	if _, err := service.Refresh(ctx, tokens.RefreshToken); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("delayed replay was accepted: %v", err)
	}
	if _, err := service.Refresh(ctx, winner.RefreshToken); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("replay did not revoke descendant refresh token: %v", err)
	}
}

func TestSecurityAuditEventsAreQueryableAndSecretSafe(t *testing.T) {
	service, _ := newSecurityTestService(t, 10)
	ctx := context.Background()
	admin, err := service.BootstrapAdmin(ctx, "admin@example.com", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Login(ctx, admin.Email, "wrong password value"); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatal(err)
	}
	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Logout(ctx, tokens.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateAPIKey(ctx, "ogm_not-a-key"); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatal(err)
	}

	for action, want := range map[string]int{"account.bootstrap": 1, "authentication.login_failure": 1, "session.create": 1, "session.revoke": 1, "api_key.authenticate_failure": 1} {
		events, err := service.repository.AuditEvents(ctx, action)
		if err != nil {
			t.Fatalf("AuditEvents(%q): %v", action, err)
		}
		if len(events) != want {
			t.Fatalf("AuditEvents(%q) count = %d, want %d", action, len(events), want)
		}
		for _, event := range events {
			if event.ProjectID != "" {
				t.Fatalf("global event %q has project %q", action, event.ProjectID)
			}
			encoded := event.Action + event.ActorID + event.TargetID
			if strings.Contains(encoded, "correct horse") || strings.Contains(encoded, "ogm_not-a-key") {
				t.Fatal("audit event leaked a credential")
			}
		}
	}
}

func TestAPIKeySecrecyScopesExpiryRevocationAndRateLimit(t *testing.T) {
	service, clock := newSecurityTestService(t, 2)
	ctx := context.Background()
	admin, _ := service.BootstrapAdmin(ctx, "admin@example.com", "correct horse battery staple")
	tokens, _ := service.Login(ctx, admin.Email, "correct horse battery staple")
	principal, _ := service.AuthenticateAccess(ctx, tokens.AccessToken)
	project, _ := service.CreateProject(ctx, principal, "keys")

	key, secret, err := service.CreateAPIKey(ctx, principal, project.ID, "reader", []string{"read"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(key.SecretHash) != 0 || !strings.HasPrefix(secret, "ogm_") {
		t.Fatal("API key response exposed hash or omitted one-time secret")
	}
	stored, err := service.repository.APIKeyByID(ctx, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(stored.SecretHash) != string(auth.HashCredential(secret)) || strings.Contains(string(stored.SecretHash), secret) {
		t.Fatal("API key was not stored as a secret-safe hash")
	}
	apiPrincipal, err := service.AuthenticateAPIKey(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthorizeProject(ctx, apiPrincipal, project.ID, domain.ActionRead); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthorizeProject(ctx, apiPrincipal, project.ID, domain.ActionWrite); errorCode(err) != domain.ErrorPermissionDenied {
		t.Fatalf("read key write error = %v", err)
	}
	if _, err := service.AuthorizeProject(ctx, apiPrincipal, "other-project", domain.ActionRead); errorCode(err) != domain.ErrorNotFound {
		t.Fatalf("cross-project API key error = %v", err)
	}
	if _, err := service.AuthenticateAPIKey(ctx, secret); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateAPIKey(ctx, secret); errorCode(err) != domain.ErrorRateLimited {
		t.Fatalf("rate limit error = %v", err)
	}

	*clock = clock.Add(time.Minute)
	if _, err := service.AuthenticateAPIKey(ctx, secret); err != nil {
		t.Fatalf("refilled rate limit error = %v", err)
	}
	if err := service.RevokeAPIKey(ctx, principal, project.ID, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateAPIKey(ctx, secret); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("revoked API key error = %v", err)
	}

	expires := clock.Add(time.Minute)
	_, expiringSecret, err := service.CreateAPIKey(ctx, principal, project.ID, "expiring", []string{"write"}, &expires)
	if err != nil {
		t.Fatal(err)
	}
	*clock = expires
	if _, err := service.AuthenticateAPIKey(ctx, expiringSecret); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("expired API key error = %v", err)
	}
}

func TestKeyLimiterRemovesRevokedAndStaleBuckets(t *testing.T) {
	now := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	limiter := newKeyLimiter(60, 1)
	if !limiter.allow("revoked", now) || !limiter.allow("stale", now) {
		t.Fatal("initial limiter requests were denied")
	}
	limiter.remove("revoked")
	if _, exists := limiter.buckets["revoked"]; exists {
		t.Fatal("removed API key retained a limiter bucket")
	}
	if !limiter.allow("current", now.Add(3*time.Minute)) {
		t.Fatal("current limiter request was denied")
	}
	if _, exists := limiter.buckets["stale"]; exists {
		t.Fatal("stale limiter bucket was not swept")
	}
}

func newSecurityTestService(t *testing.T, burst int) (*Security, *time.Time) {
	t.Helper()
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "security.db"))
	if err != nil {
		t.Fatalf("sqlite.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	manager, err := auth.NewTokenManager("test", strings.Repeat("s", 32), 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	service := NewSecurity(database, manager, 30*24*time.Hour, 60, burst)
	service.now = func() time.Time { return clock }
	return service, &clock
}

func errorCode(err error) domain.ErrorCode {
	var domainError *domain.Error
	if errors.As(err, &domainError) {
		return domainError.Code()
	}
	return ""
}

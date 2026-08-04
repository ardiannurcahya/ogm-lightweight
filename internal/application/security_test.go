package application

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
	"github.com/ardiannurcahya/ogm-lightweight/internal/repository"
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
	if _, err := service.Login(ctx, admin.Email, "wrong password value", "127.0.0.1"); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("Login(wrong) error = %v", err)
	}

	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1")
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

	fresh, err := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1")
	if err != nil {
		t.Fatalf("second Login() error = %v", err)
	}
	if err := service.DisableUser(ctx, principal, admin.ID); err != nil {
		t.Fatalf("DisableUser() error = %v", err)
	}
	if _, err := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1"); errorCode(err) != domain.ErrorUnauthenticated {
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
	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1")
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
	adminTokens, _ := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1")
	adminPrincipal, _ := service.AuthenticateAccess(ctx, adminTokens.AccessToken)
	member, err := service.CreateUser(ctx, adminPrincipal, "member@example.com", "member password is secure", false)
	if err != nil {
		t.Fatal(err)
	}
	memberTokens, _ := service.Login(ctx, member.Email, "member password is secure", "127.0.0.1")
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
	otherTokens, _ := service.Login(ctx, otherAdmin.Email, "other admin secure password", "127.0.0.1")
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
	tokens, _ := service.Login(ctx, owner.Email, "correct horse battery staple", "127.0.0.1")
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
	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1")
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
	if _, err := service.Login(ctx, admin.Email, "wrong password value", "127.0.0.1"); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatal(err)
	}
	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1")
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
	tokens, _ := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1")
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

func TestLoginRateLimitingIsKeyedByEmailAndIPAndDoesNotLeak(t *testing.T) {
	service, clock := newSecurityTestService(t, 2)
	ctx := context.Background()
	admin, err := service.BootstrapAdmin(ctx, "Admin@Example.com", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	// The IP bucket keeps the general tier (burst 2 in this fixture): two
	// attempts from one address pass, the third is limited regardless of the
	// account.
	for range 2 {
		if _, err := service.Login(ctx, admin.Email, "wrong password", "127.0.0.1"); errorCode(err) != domain.ErrorUnauthenticated {
			t.Fatalf("Login() error = %v", err)
		}
	}
	if _, err := service.Login(ctx, admin.Email, "wrong password", "127.0.0.1"); errorCode(err) != domain.ErrorRateLimited {
		t.Fatalf("exhausted IP login error = %v, want rate_limited", err)
	}
	// Rotating the address cannot outrun the dedicated per-account email tier
	// (burst 5): the two attempts above already consumed two tokens, so three
	// more fresh-address attempts pass and the sixth is rate limited.
	for _, address := range []string{"10.9.8.6", "10.9.8.7", "10.9.8.8"} {
		if _, err := service.Login(ctx, admin.Email, "wrong password", address); errorCode(err) != domain.ErrorUnauthenticated {
			t.Fatalf("rotating IP login error = %v", err)
		}
	}
	if _, err := service.Login(ctx, admin.Email, "wrong password", "10.9.8.9"); errorCode(err) != domain.ErrorRateLimited {
		t.Fatalf("exhausted email login error = %v, want rate_limited", err)
	}
	if _, err := service.Login(ctx, "unknown@example.com", "wrong password", "127.0.0.1"); errorCode(err) != domain.ErrorRateLimited {
		t.Fatalf("unknown email login error = %v, want identical rate_limited", err)
	}
	if _, err := service.Login(ctx, "someone@example.com", "wrong password", "10.0.0.1"); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("unrelated login error = %v", err)
	}
	*clock = clock.Add(time.Minute)
	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1")
	if err != nil {
		t.Fatalf("refilled Login() error = %v", err)
	}
	if tokens.AccessToken == "" {
		t.Fatal("refilled login returned no tokens")
	}
}

func TestSecurityLogsWarnOnBestEffortFailures(t *testing.T) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "warn.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	manager, err := auth.NewTokenManager("test", strings.Repeat("s", 32), 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	service := NewSecurity(database, manager, 30*24*time.Hour, 60, 10)
	service.now = func() time.Time { return clock }
	admin, err := service.BootstrapAdmin(ctx, "admin@example.com", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := service.AuthenticateAccess(ctx, tokens.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	project, err := service.CreateProject(ctx, actor, "keys")
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := service.CreateAPIKey(ctx, actor, project.ID, "reader", []string{"read"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateAPIKey(ctx, secret); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	service.logger = slog.New(slog.NewTextHandler(&logs, nil))
	service.repository = securityFailureWrapper{
		Security:  database,
		recordErr: errors.New("audit write failed"),
		revokeErr: errors.New("revoke write failed"),
		touchErr:  errors.New("touch write failed"),
	}

	if _, err := service.Login(ctx, admin.Email, "wrong password", "127.0.0.1"); errorCode(err) != domain.ErrorUnauthenticated {
		t.Fatalf("Login() error = %v", err)
	}
	if _, err := service.AuthenticateAPIKey(ctx, secret); err != nil {
		t.Fatal(err)
	}
	service.revokeRefreshQuietly(ctx, []byte("cleanup-hash"))
	output := logs.String()
	for _, want := range []string{"security audit record failed", "api key touch failed", "refresh session revocation failed", "audit write failed", "touch write failed", "revoke write failed"} {
		if !strings.Contains(output, want) {
			t.Fatalf("warn log missing %q: %s", want, output)
		}
	}
	if strings.Contains(output, "correct horse battery staple") || strings.Contains(output, "wrong password") {
		t.Fatal("warn log leaked a credential")
	}
}

// securityFailureWrapper embeds the real SQLite store and injects failures for
// best-effort security bookkeeping so their warn-on-fail handling is testable.
type securityFailureWrapper struct {
	repository.Security
	recordErr error
	revokeErr error
	touchErr  error
}

func (w securityFailureWrapper) RecordAudit(context.Context, domain.AuditEvent) error {
	return w.recordErr
}
func (w securityFailureWrapper) RevokeRefreshSession(context.Context, []byte, time.Time) error {
	return w.revokeErr
}
func (w securityFailureWrapper) TouchAPIKey(context.Context, string, time.Time) error {
	return w.touchErr
}

func TestKeyLimiterBackwardClockJumpDoesNotPoisonBuckets(t *testing.T) {
	now := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	limiter := newKeyLimiter(60, 10)
	if !limiter.allow("a", now) {
		t.Fatal("initial request was denied")
	}
	// A backward clock jump just after use must not drain the remaining burst
	// through a negative refill (NTP corrections, injected test clocks).
	if !limiter.allow("a", now.Add(-24*time.Hour)) {
		t.Fatal("backward clock jump drained a healthy bucket")
	}
	if !limiter.allow("a", now) || !limiter.allow("a", now) {
		t.Fatal("bucket lost capacity across clock jump correction")
	}
	drained := newKeyLimiter(60, 2)
	if !drained.allow("a", now) || !drained.allow("a", now) {
		t.Fatal("initial burst requests were denied")
	}
	if drained.allow("a", now.Add(-24*time.Hour)) {
		t.Fatal("drained bucket was refilled by a backward clock jump")
	}
	if !drained.allow("b", now.Add(-24*time.Hour)) {
		t.Fatal("fresh bucket was poisoned by a backward clock jump")
	}
	if !drained.allow("a", now.Add(time.Minute)) || !drained.allow("a", now.Add(time.Minute)) {
		t.Fatal("drained bucket failed to refill after clock correction")
	}
	if drained.allow("a", now.Add(time.Minute)) {
		t.Fatal("bucket exceeded burst after clock correction")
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

// TestLoginLimiterSprayFromOneIPIsBoundedAndIPTripsFirst proves the
// unauthenticated login limiters evaluate the client IP bucket before the
// email bucket. A spray of unique emails from one IP pauses at its own bucket,
// so each buckets map grows by the burst constant instead of by the number of
// attacker-chosen emails.
func TestLoginLimiterSprayFromOneIPIsBoundedAndIPTripsFirst(t *testing.T) {
	service, clock := newSecurityTestService(t, 2)
	ctx := context.Background()
	if _, err := service.BootstrapAdmin(ctx, "admin@example.com", "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	const attempts = 2000
	rateLimited := 0
	for i := 0; i < attempts; i++ {
		_, err := service.Login(ctx, fmt.Sprintf("spray-%d@example.com", i), "wrong password", "198.51.100.7")
		switch errorCode(err) {
		case domain.ErrorUnauthenticated:
			// The login itself failed; the burst slots are being consumed.
		case domain.ErrorRateLimited:
			rateLimited++
		default:
			t.Fatalf("Login() error = %v", err)
		}
	}
	if rateLimited == 0 {
		t.Fatal("IP limit never tripped during the email spray")
	}
	// The IP limiter holds only the spraying address; the email limiter
	// admitted at most the burst number of emails before the IP tripped.
	if count := len(service.loginIPLimiter.buckets); count != 1 {
		t.Fatalf("login IP limiter buckets after spray = %d, want 1", count)
	}
	if count := len(service.loginEmailLimiter.buckets); count > 2 {
		t.Fatalf("login email limiter buckets after spray = %d, want <= 2 (burst 2)", count)
	}
	// The spraying IP bucket is exhausted, so a fresh email from that IP is
	// rejected by the IP limit before its own (untouched) email bucket.
	if service.loginIPLimiter.allow(loginIPKey("198.51.100.7"), *clock) {
		t.Fatal("spraying IP bucket retained capacity")
	}
	if _, exists := service.loginEmailLimiter.buckets[loginEmailKey("spray-1999@example.com")]; exists {
		t.Fatal("sprayed email bucket was admitted after the IP limit tripped")
	}
}

// TestLoginEmailBucketUsesStricterDedicatedTier proves the per-account email
// bucket does not inherit the general API-key tier. The fixture runs the
// general tier at burst 2, yet the same account survives five attempts from
// fresh addresses because the dedicated login email tier allows burst 5, and
// only the sixth attempt is rate limited.
func TestLoginEmailBucketUsesStricterDedicatedTier(t *testing.T) {
	service, clock := newSecurityTestService(t, 2)
	ctx := context.Background()
	admin, err := service.BootstrapAdmin(ctx, "admin@example.com", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := service.Login(ctx, admin.Email, "wrong password", fmt.Sprintf("203.0.113.%d", i+1)); errorCode(err) != domain.ErrorUnauthenticated {
			t.Fatalf("attempt %d error = %v, want unauthenticated", i+1, err)
		}
	}
	if _, err := service.Login(ctx, admin.Email, "wrong password", "203.0.113.99"); errorCode(err) != domain.ErrorRateLimited {
		t.Fatalf("sixth attempt error = %v, want rate_limited", err)
	}
	*clock = clock.Add(time.Minute)
	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple", "203.0.113.99")
	if err != nil {
		t.Fatalf("refilled Login() error = %v", err)
	}
	if tokens.AccessToken == "" {
		t.Fatal("refilled login returned no tokens")
	}
}

// verifyCallSpy records every password-verifier invocation so tests can prove
// Login performs the expensive verification on every failure outcome.
type verifyCallSpy struct {
	calls       int
	lastEncoded string
}

// TestLoginBurnsVerificationForEveryInvalidCredentialOutcome proves the
// lookup-miss and disabled-account branches of Login do not become an
// email-existence oracle by skipping the password check: each must invoke the
// verifier exactly once with the fixed dummy hash, the same work a wrong
// password performs against a real account.
func TestLoginBurnsVerificationForEveryInvalidCredentialOutcome(t *testing.T) {
	service, _ := newSecurityTestService(t, 60)
	ctx := context.Background()
	admin, err := service.BootstrapAdmin(ctx, "admin@example.com", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	// Authorize an admin principal before swapping in the spy so the disabled
	// branch is set up solely through the public API.
	tokens, err := service.Login(ctx, admin.Email, "correct horse battery staple", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	principal, err := service.AuthenticateAccess(ctx, tokens.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	// A second, active account exercises the wrong-password branch: the admin
	// is disabled below, so logging in as the admin again would take the
	// dummy-verify disabled branch instead of the stored-hash comparison.
	active, err := service.CreateUser(ctx, principal, "active@example.com", "active user secure password", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DisableUser(ctx, principal, admin.ID); err != nil {
		t.Fatal(err)
	}

	spy := &verifyCallSpy{lastEncoded: "sentinel"}
	service.verifyPassword = func(encoded, password string) bool {
		spy.calls++
		spy.lastEncoded = encoded
		return false
	}

	t.Run("unknown email verifies once against the dummy hash", func(t *testing.T) {
		callsBefore := spy.calls
		if _, err := service.Login(ctx, "missing@example.com", "guess value here", "10.1.1.1"); errorCode(err) != domain.ErrorUnauthenticated {
			t.Fatalf("Login(unknown) error = %v", err)
		}
		if spy.calls-callsBefore != 1 || spy.lastEncoded != dummyPasswordHash {
			t.Fatalf("verifier calls delta = %d with hash %q, want exactly one dummy-hash call", spy.calls-callsBefore, spy.lastEncoded)
		}
	})
	t.Run("disabled user verifies once against the dummy hash", func(t *testing.T) {
		callsBefore := spy.calls
		if _, err := service.Login(ctx, admin.Email, "correct horse battery staple", "10.1.1.2"); errorCode(err) != domain.ErrorUnauthenticated {
			t.Fatalf("Login(disabled) error = %v", err)
		}
		if spy.calls-callsBefore != 1 || spy.lastEncoded != dummyPasswordHash {
			t.Fatalf("verifier calls delta = %d with hash %q, want exactly one dummy-hash call", spy.calls-callsBefore, spy.lastEncoded)
		}
	})
	t.Run("wrong password verifies once against the stored hash", func(t *testing.T) {
		callsBefore := spy.calls
		if _, err := service.Login(ctx, active.Email, "incorrect guess value", "10.1.1.3"); errorCode(err) != domain.ErrorUnauthenticated {
			t.Fatalf("Login(wrong) error = %v", err)
		}
		if spy.calls-callsBefore != 1 || spy.lastEncoded != active.PasswordHash {
			t.Fatalf("verifier calls delta = %d with hash %q, want exactly one call with the stored hash", spy.calls-callsBefore, spy.lastEncoded)
		}
	})
}

// TestLoginDummyHashIsAValidExpensiveCredential guarantees the baked-in dummy
// hash is a well-formed Argon2id document using the application's exact
// parameters. VerifyPassword must run the full derivation on it instead of
// returning early on a parameter or format mismatch, otherwise the
// timing-equalization fix degrades to a fast path.
func TestLoginDummyHashIsAValidExpensiveCredential(t *testing.T) {
	parts := strings.Split(dummyPasswordHash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != "v=19" || parts[3] != "m=65536,t=3,p=1" {
		t.Fatalf("dummy hash does not use production parameters: %q", dummyPasswordHash)
	}
	// A malformed edit shrinking the salt or digest would let VerifyPassword
	// short-circuit on format and silently degrade the dummy verification to a
	// fast path, so pin the exact decoded sizes: 16-byte salt, 32-byte digest.
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) != 16 {
		t.Fatalf("dummy hash salt does not decode to 16 bytes: %q (err %v)", parts[4], err)
	}
	digest, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(digest) != 32 {
		t.Fatalf("dummy hash digest does not decode to 32 bytes: %q (err %v)", parts[5], err)
	}
	if auth.VerifyPassword(dummyPasswordHash, "any wrong password value") {
		t.Fatal("dummy hash matched a real candidate password")
	}
}

// TestKeyLimiterCapsBucketMapSize proves allow() fails new keys closed once
// the bucket map reaches its bound, while previously admitted keys keep
// working and expired buckets are swept so the map can shrink again.
func TestKeyLimiterCapsBucketMapSize(t *testing.T) {
	now := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	limiter := newKeyLimiter(60, 10)
	for i := 0; i < maxLimiterBuckets; i++ {
		if !limiter.allow(fmt.Sprintf("email:%d", i), now) {
			t.Fatalf("initial key %d was denied", i)
		}
	}
	if limiter.allow("email:new-key", now) {
		t.Fatal("new key was admitted beyond the bucket cap")
	}
	if count := len(limiter.buckets); count != maxLimiterBuckets {
		t.Fatalf("buckets beyond cap = %d, want %d", count, maxLimiterBuckets)
	}
	if _, exists := limiter.buckets["email:new-key"]; exists {
		t.Fatal("denied new key was still inserted into the map")
	}
	// Existing keys must not lose availability when the map is at capacity.
	if !limiter.allow("email:0", now) {
		t.Fatal("existing bucket was denied at capacity")
	}
	// After the two-minute expiry window the stale sweep reclaims the map.
	if !limiter.allow("email:new-key", now.Add(3*time.Minute)) {
		t.Fatal("new key was denied after the stale sweep reclaimed capacity")
	}
	if count := len(limiter.buckets); count > 1 {
		t.Fatalf("buckets after stale sweep = %d, want small", count)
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

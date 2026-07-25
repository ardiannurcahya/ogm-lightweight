package rest

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/auth"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

func TestAdminLoginRoundTripOverHTTPAndHTTPS(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "loopback-http", true: "production-https"}[secure], func(t *testing.T) {
			testAdminLoginRoundTrip(t, secure)
		})
	}
}

func testAdminLoginRoundTrip(t *testing.T, secure bool) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	manager, _ := auth.NewTokenManager("test", strings.Repeat("k", 32), time.Hour)
	security := application.NewSecurity(database, manager, 24*time.Hour, 60, 10)
	if _, err := security.BootstrapAdmin(ctx, "admin@example.test", "long-test-password"); err != nil {
		t.Fatal(err)
	}
	runtime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 4096, RequestTimeout: time.Second}, database, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	NewAdminHandler(security, AdminOptions{SecureCookies: secure}).Register(runtime)
	server := httptest.NewServer(runtime)
	if secure {
		server.Close()
		server = httptest.NewTLSServer(runtime)
	}
	defer server.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := server.Client()
	client.Jar = jar
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	form := url.Values{"email": {"admin@example.test"}, "password": {"long-test-password"}}
	response, err := client.PostForm(server.URL+"/admin/login", form)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status=%d", response.StatusCode)
	}
	requestURL, _ := url.Parse(server.URL)
	var access, csrf *http.Cookie
	for _, cookie := range response.Cookies() {
		if cookie.Name == "ogm_access" {
			access = cookie
		}
		if cookie.Name == "ogm_csrf" {
			csrf = cookie
		}
		if cookie.Secure != secure {
			t.Fatalf("cookie secure=%v, want %v", cookie.Secure, secure)
		}
	}
	if access == nil || csrf == nil || !access.HttpOnly || csrf.HttpOnly {
		t.Fatal("cookie security attributes are incomplete")
	}
	client.CheckRedirect = nil
	page, err := client.Get(server.URL + "/admin")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	if page.StatusCode != http.StatusOK || len(jar.Cookies(requestURL)) < 3 {
		t.Fatalf("authenticated page status=%d cookies=%d", page.StatusCode, len(jar.Cookies(requestURL)))
	}
	mutation := httptest.NewRequest(http.MethodPost, "/admin/project", strings.NewReader("name=test"))
	mutation.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mutation.AddCookie(access)
	mutation.AddCookie(csrf)
	blocked := httptest.NewRecorder()
	runtime.ServeHTTP(blocked, mutation)
	if blocked.Code != http.StatusSeeOther || !strings.Contains(blocked.Header().Get("Location"), "CSRF") {
		t.Fatalf("missing CSRF response=%d %q", blocked.Code, blocked.Header().Get("Location"))
	}
}

func TestAdminDoesNotExposeTokenFieldsOnLoginPage(t *testing.T) {
	response := httptest.NewRecorder()
	NewAdminHandler(nil).page(response, httptest.NewRequest(http.MethodGet, "/admin", nil))
	body := response.Body.String()
	if !strings.Contains(body, `type="password"`) || strings.Contains(body, "access_token") || strings.Contains(body, "refresh_token") {
		t.Fatalf("unexpected login page: %s", body)
	}
}

func TestAdminAPIKeyPageReturnsUsableCredentialAndFreshSubmission(t *testing.T) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "key.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	manager, _ := auth.NewTokenManager("test", strings.Repeat("k", 32), time.Hour)
	security := application.NewSecurity(database, manager, 24*time.Hour, 60, 10)
	admin, err := security.BootstrapAdmin(ctx, "admin@example.test", "long-test-password")
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := security.Login(ctx, admin.Email, "long-test-password")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := security.AuthenticateAccess(ctx, tokens.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	project, err := security.CreateProject(ctx, actor, "key project")
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"csrf": {"csrf"}, "submission": {"first-submission"}, "project_id": {project.ID}, "name": {"agent"}, "scopes": {"read write"}}
	request := httptest.NewRequest(http.MethodPost, "/admin/key", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(&http.Cookie{Name: "ogm_access", Value: tokens.AccessToken})
	request.AddCookie(&http.Cookie{Name: "ogm_refresh", Value: tokens.RefreshToken})
	request.AddCookie(&http.Cookie{Name: "ogm_csrf", Value: "csrf"})
	request.AddCookie(&http.Cookie{Name: "ogm_key_submission", Value: "first-submission"})
	response := httptest.NewRecorder()
	NewAdminHandler(security).key(response, request)
	credential := regexp.MustCompile(`ogm_[A-Za-z0-9_-]{16}\.[A-Za-z0-9_-]{43}`).FindString(response.Body.String())
	if credential == "" {
		t.Fatalf("credential missing from response: %s", response.Body.String())
	}
	if parsed, ok := bearerCredential([]string{"Bearer " + credential}); !ok || parsed != credential {
		t.Fatalf("displayed credential is not usable: %q", credential)
	}
	var freshSubmission string
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == "ogm_key_submission" && cookie.MaxAge >= 0 {
			freshSubmission = cookie.Value
		}
	}
	if freshSubmission == "" || freshSubmission == "first-submission" || !strings.Contains(response.Body.String(), `name="submission" value="`+freshSubmission+`"`) {
		t.Fatalf("fresh submission token missing: cookie=%q body=%s", freshSubmission, response.Body.String())
	}
}

func TestAdminMissingCSRFCookieDoesNotConsumeRefreshToken(t *testing.T) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "csrf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	manager, _ := auth.NewTokenManager("test", strings.Repeat("k", 32), time.Hour)
	security := application.NewSecurity(database, manager, 24*time.Hour, 60, 10)
	admin, _ := security.BootstrapAdmin(ctx, "admin@example.test", "long-test-password")
	tokens, _ := security.Login(ctx, admin.Email, "long-test-password")
	request := httptest.NewRequest(http.MethodGet, "/admin", nil)
	request.AddCookie(&http.Cookie{Name: "ogm_refresh", Value: tokens.RefreshToken})
	response := httptest.NewRecorder()
	if _, ok := NewAdminHandler(security).actor(response, request); ok {
		t.Fatal("actor authenticated without CSRF cookie")
	}
	if _, err := security.Refresh(ctx, tokens.RefreshToken); err != nil {
		t.Fatalf("missing CSRF consumed refresh token: %v", err)
	}
}

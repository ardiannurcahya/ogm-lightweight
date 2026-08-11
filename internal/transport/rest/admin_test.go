package rest

import (
	"bytes"
	"context"
	"errors"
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
	"github.com/ardiannurcahya/ogm-lightweight/internal/codebase"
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

func TestAdminLoginRateLimitsAndUnknownEmailIsIdentical(t *testing.T) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "admin-limit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Initialize(ctx, true); err != nil {
		t.Fatal(err)
	}
	manager, _ := auth.NewTokenManager("test", strings.Repeat("k", 32), time.Hour)
	security := application.NewSecurity(database, manager, 24*time.Hour, 60, 1)
	if _, err := security.BootstrapAdmin(ctx, "admin@example.test", "long-test-password"); err != nil {
		t.Fatal(err)
	}
	handler := NewAdminHandler(security)
	login := func(email, password string) *httptest.ResponseRecorder {
		form := url.Values{"email": {email}, "password": {password}}
		request := httptest.NewRequest(http.MethodPost, "/admin/login", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()
		handler.login(recorder, request)
		return recorder
	}
	errorMessage := func(response *httptest.ResponseRecorder) string {
		if response.Code != http.StatusSeeOther {
			t.Fatalf("login status = %d", response.Code)
		}
		location, err := url.Parse(response.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		return location.Query().Get("error")
	}
	if message := errorMessage(login("admin@example.test", "wrong password")); message != "invalid credentials" {
		t.Fatalf("first login message = %q", message)
	}
	limited := errorMessage(login("admin@example.test", "wrong password"))
	if limited != "too many login attempts, try again later" {
		t.Fatalf("limited login message = %q", limited)
	}
	if message := errorMessage(login("unknown@example.test", "wrong password")); message != limited {
		t.Fatalf("unknown email login message = %q, want identical %q", message, limited)
	}
}

func TestAdminLogoutClearsCookiesAndSurfacesRevocationFailure(t *testing.T) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "logout-fail.db"))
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
	loginRequest := httptest.NewRequest(http.MethodPost, "/admin/login", strings.NewReader(url.Values{"email": {"admin@example.test"}, "password": {"long-test-password"}}.Encode()))
	loginRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mock := httptest.NewRecorder()
	NewAdminHandler(security).login(mock, loginRequest)
	var access, refresh *http.Cookie
	for _, cookie := range mock.Result().Cookies() {
		switch cookie.Name {
		case "ogm_access":
			access = cookie
		case "ogm_refresh":
			refresh = cookie
		}
	}
	if access == nil || refresh == nil {
		t.Fatal("login did not issue session cookies")
	}

	request := httptest.NewRequest(http.MethodPost, "/admin/logout", strings.NewReader("csrf=csrf-value"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(&http.Cookie{Name: "ogm_access", Value: access.Value})
	request.AddCookie(&http.Cookie{Name: "ogm_refresh", Value: refresh.Value})
	request.AddCookie(&http.Cookie{Name: "ogm_csrf", Value: "csrf-value"})
	response := httptest.NewRecorder()
	failing := application.NewSecurity(logoutFailStore{Database: database, revokeErr: errors.New("revocation transport failed")}, manager, 24*time.Hour, 60, 10)
	NewAdminHandler(failing).logout(response, request)
	location, err := url.Parse(response.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if location.Query().Get("error") == "" {
		t.Fatalf("logout revocation failure was not surfaced: %q", location)
	}
	cleared := map[string]bool{}
	for _, cookie := range response.Result().Cookies() {
		if cookie.MaxAge < 0 {
			cleared[cookie.Name] = true
		}
	}
	for _, name := range []string{"ogm_access", "ogm_refresh", "ogm_csrf", "ogm_key_submission"} {
		if !cleared[name] {
			t.Fatalf("cookie %s was not cleared after failed revocation", name)
		}
	}

	// Happy path: successful revocation clears cookies and redirects cleanly.
	request2 := httptest.NewRequest(http.MethodPost, "/admin/logout", strings.NewReader("csrf=csrf-value"))
	request2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request2.AddCookie(&http.Cookie{Name: "ogm_access", Value: access.Value})
	request2.AddCookie(&http.Cookie{Name: "ogm_refresh", Value: refresh.Value})
	request2.AddCookie(&http.Cookie{Name: "ogm_csrf", Value: "csrf-value"})
	response2 := httptest.NewRecorder()
	NewAdminHandler(application.NewSecurity(database, manager, 24*time.Hour, 60, 10)).logout(response2, request2)
	location2, err := url.Parse(response2.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if location2.Query().Get("error") != "" || location2.Path != "/admin" {
		t.Fatalf("happy-path logout location = %q", location2)
	}
}

// logoutFailStore embeds the real SQLite store and fails session revocation.
type logoutFailStore struct {
	*storesqlite.Database
	revokeErr error
}

func (s logoutFailStore) RevokeRefreshSession(context.Context, []byte, time.Time) error {
	return s.revokeErr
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
	tokens, err := security.Login(ctx, admin.Email, "long-test-password", "127.0.0.1")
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
	tokens, _ := security.Login(ctx, admin.Email, "long-test-password", "127.0.0.1")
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

func TestAdminTemplateRenderFailureIsLoggedAtWarnWithoutFailingRequest(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	writer := &restFailingResponseWriter{header: make(http.Header), writeErr: errors.New("client disconnected")}
	handler := NewAdminHandler(nil)
	handler.page(writer, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if !strings.Contains(logs.String(), `"msg":"render admin page failed"`) ||
		!strings.Contains(logs.String(), `"error":"client disconnected"`) {
		t.Fatalf("template render failure was not logged at warn: %s", logs.String())
	}
	if strings.Contains(logs.String(), "OGM administration") {
		t.Fatalf("page content was logged: %s", logs.String())
	}
	if !writer.wroteHeader {
		t.Fatal("page render did not commit response headers before the write error")
	}
}

func TestAdminCodebaseKnowledgeGraphPage(t *testing.T) {
	ctx := context.Background()
	database, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "codebase_admin.db"))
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
	memory := application.NewMemory(database, security)
	graph := application.NewGraph(database, security)
	codebaseSvc := codebase.NewService(database, graph, memory, security)

	runtime := httpruntime.New(httpruntime.Options{MaxBodyBytes: 4096, RequestTimeout: time.Second}, database, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	NewAdminHandler(security, AdminOptions{Memory: memory, Codebase: codebaseSvc}).Register(runtime)
	server := httptest.NewServer(runtime)
	defer server.Close()

	jar, _ := cookiejar.New(nil)
	client := server.Client()
	client.Jar = jar
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

	form := url.Values{"email": {"admin@example.test"}, "password": {"long-test-password"}}
	res, err := client.PostForm(server.URL+"/admin/login", form)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	client.CheckRedirect = nil
	page, err := client.Get(server.URL + "/admin/codebase")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()

	var buf bytes.Buffer
	buf.ReadFrom(page.Body)
	if !strings.Contains(buf.String(), "OGM Codebase Knowledge Graph") || !strings.Contains(buf.String(), "Symbol Explorer") {
		t.Fatalf("unexpected codebase page body: %s", buf.String())
	}
}

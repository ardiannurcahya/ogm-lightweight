package rest

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

type AdminHandler struct {
	security      *application.Security
	memory        *application.Memory
	secureCookies bool
}

type AdminOptions struct {
	Memory        *application.Memory
	SecureCookies bool
}

func NewAdminHandler(security *application.Security, options ...AdminOptions) *AdminHandler {
	h := &AdminHandler{security: security}
	if len(options) > 0 {
		h.memory = options[0].Memory
		h.secureCookies = options[0].SecureCookies
	}
	return h
}

func (h *AdminHandler) Register(runtime interface {
	Handle(string, string, http.Handler)
}) {
	for _, route := range []struct {
		method, path string
		handler      http.HandlerFunc
	}{
		{http.MethodGet, "/admin", h.page}, {http.MethodPost, "/admin/login", h.login}, {http.MethodPost, "/admin/logout", h.logout},
		{http.MethodPost, "/admin/project", h.project}, {http.MethodPost, "/admin/membership", h.membership}, {http.MethodPost, "/admin/key", h.key}, {http.MethodPost, "/admin/key/revoke", h.revokeKey},
		{http.MethodGet, "/admin/memory", h.memoryDetail}, {http.MethodPost, "/admin/memory/status", h.memoryStatus}, {http.MethodPost, "/admin/memory/feedback", h.memoryFeedback}, {http.MethodPost, "/admin/memory/delete", h.memoryDelete},
		{http.MethodGet, "/admin/project/detail", h.projectDetail}, {http.MethodGet, "/admin/evidence", h.evidenceDetail},
		{http.MethodPost, "/admin/legal-hold", h.createHold}, {http.MethodPost, "/admin/legal-hold/release", h.releaseHold},
	} {
		runtime.Handle(route.method, route.path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { adminHeaders(w); route.handler(w, r) }))
	}
}

var adminTemplate = template.Must(template.New("admin").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>OGM Admin</title><style>:root{color-scheme:light;--ink:#17232b;--paper:#f3efe5;--panel:#fffdf8;--accent:#15566b;--danger:#932f2f}*{box-sizing:border-box}body{font:16px/1.45 ui-sans-serif,system-ui,sans-serif;margin:0;background:var(--paper);color:var(--ink)}header,main{width:min(78rem,100%);margin:auto;padding:1rem}header{display:flex;gap:1rem;align-items:center;justify-content:space-between;flex-wrap:wrap}main{display:grid;grid-template-columns:repeat(12,1fr);gap:1rem}section{grid-column:span 6;background:var(--panel);padding:1rem;border:1px solid #c9c3b6;border-radius:.4rem;overflow:auto}.wide{grid-column:1/-1}form{display:grid;gap:.55rem;margin:.6rem 0}.row{display:flex;gap:.5rem;flex-wrap:wrap}.row>*{flex:1 1 10rem}label{display:grid;gap:.2rem}input,select,textarea,button{font:inherit;padding:.55rem;border:1px solid #8b918f;border-radius:.25rem;max-width:100%}button{background:var(--accent);color:white;cursor:pointer}.danger{background:var(--danger)}table{border-collapse:collapse;width:100%;font-size:.9rem}th,td{text-align:left;padding:.45rem;border-bottom:1px solid #ddd6c8;vertical-align:top}code,pre{overflow-wrap:anywhere;white-space:pre-wrap}.error{color:var(--danger);font-weight:700}.secret{background:#fff0ae;padding:.75rem}a{color:#075d7a}@media(max-width:48rem){section{grid-column:1/-1}table{display:block;overflow-x:auto}}</style></head><body><header><h1>OGM administration</h1>{{if .User}}<div>Signed in as <strong>{{.User}}</strong><form method="post" action="/admin/logout"><input type="hidden" name="csrf" value="{{.CSRF}}"><button>Sign out</button></form></div>{{end}}</header><main>{{if .Error}}<p class="error wide" role="alert">{{.Error}}</p>{{end}}{{if not .User}}<section><h2>Sign in</h2><form method="post" action="/admin/login"><label>Email<input required type="email" name="email" autocomplete="username"></label><label>Password<input required type="password" name="password" autocomplete="current-password"></label><button>Sign in</button></form></section>{{else}}{{if .Secret}}<p class="secret wide" role="status">Copy this key once: <code>{{.Secret}}</code></p>{{end}}<section><h2>Projects</h2><form method="post" action="/admin/project"><input type="hidden" name="csrf" value="{{.CSRF}}"><label>Name<input required name="name" maxlength="200"></label><button>Create</button></form><table><tr><th>Name</th><th>ID</th></tr>{{range .Overview.Projects}}<tr><td>{{.Name}}</td><td><a href="/admin?project={{.ID}}"><code>{{.ID}}</code></a></td></tr>{{end}}</table></section><section><h2>Members</h2><form method="post" action="/admin/membership"><input type="hidden" name="csrf" value="{{.CSRF}}"><div class="row"><label>Project ID<input required name="project_id" value="{{.ProjectID}}"></label><label>User ID<input required name="user_id"></label><label>Role<select name="role"><option>viewer</option><option>editor</option><option>admin</option></select></label></div><button>Set membership</button></form><table><tr><th>Project</th><th>User</th><th>Role</th></tr>{{range .Overview.Memberships}}<tr><td>{{.ProjectName}}</td><td>{{.Email}}<br><code>{{.UserID}}</code></td><td>{{.Role}}</td></tr>{{end}}</table></section><section><h2>API keys</h2><form method="post" action="/admin/key"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="submission" value="{{.Submission}}"><label>Project ID<input required name="project_id" value="{{.ProjectID}}"></label><div class="row"><label>Name<input required name="name"></label><label>Scopes<input required name="scopes" value="read"></label></div><button>Create key</button></form><table><tr><th>Name</th><th>Scopes</th><th>Action</th></tr>{{range .Overview.APIKeys}}<tr><td>{{.Name}}<br><code>{{.ID}}</code></td><td>{{.Scopes}}</td><td>{{if not .RevokedAt}}<form method="post" action="/admin/key/revoke"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="project_id" value="{{.ProjectID}}"><input type="hidden" name="key_id" value="{{.ID}}"><button class="danger">Revoke</button></form>{{else}}Revoked{{end}}</td></tr>{{end}}</table></section><section><h2>Memory operations</h2><form method="get" action="/admin/memory"><div class="row"><label>Project ID<input required name="project" value="{{.ProjectID}}"></label><label>Memory ID<input required name="id"></label></div><button>Open detail</button></form><p>Detail includes status, provenance episodes, evidence, feedback, and history. Destructive deletion requires typing <code>DELETE</code>.</p></section><section><h2>Legal holds</h2><form method="post" action="/admin/legal-hold"><input type="hidden" name="csrf" value="{{.CSRF}}"><label>Project ID<input required name="project_id" value="{{.ProjectID}}"></label><div class="row"><label>Resource type<select name="resource_type"><option>project</option><option>memory</option><option>entity</option></select></label><label>Resource ID<input required name="resource_id"></label></div><label>Reason<input required name="reason"></label><button>Create hold</button></form><table>{{range .Holds}}<tr><td>{{.ResourceType}} <code>{{.ResourceID}}</code><br>{{.Reason}}</td><td>{{if not .ReleasedAt}}<form method="post" action="/admin/legal-hold/release"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="project_id" value="{{.ProjectID}}"><input type="hidden" name="hold_id" value="{{.ID}}"><button>Release</button></form>{{else}}Released{{end}}</td></tr>{{end}}</table></section><section class="wide"><h2>Audit</h2><form method="get" action="/admin" class="row"><label>Project ID<input name="project" value="{{.ProjectID}}"></label><label>Exact action<input name="action" value="{{.AuditAction}}"></label><button>Filter</button></form><table><tr><th>Time</th><th>Actor</th><th>Action</th><th>Target</th></tr>{{range .Overview.Audit}}<tr><td>{{.OccurredAt}}</td><td>{{.ActorType}} <code>{{.ActorID}}</code></td><td>{{.Action}}</td><td>{{.TargetType}} <code>{{.TargetID}}</code></td></tr>{{end}}</table></section>{{end}}</main></body></html>`))

var memoryTemplate = template.Must(template.New("memory").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Memory detail</title></head><body><main><a href="/admin?project={{.ProjectID}}">Back</a><h1>Memory <code>{{.Detail.Memory.ID}}</code></h1><dl><dt>Status</dt><dd>{{.Detail.Memory.Status}}</dd><dt>Type</dt><dd>{{.Detail.Memory.Type}}</dd><dt>Confidence</dt><dd>{{.Detail.Memory.Confidence}}</dd></dl><h2>Content</h2><pre>{{printf "%s" .Detail.Memory.Content}}</pre><h2>Provenance and evidence</h2>{{range .Detail.Episodes}}<article><code>{{.ID}}</code><pre>{{printf "%s" .Observation}}</pre></article>{{end}}{{range .Detail.Evidence}}<article><code>{{.ID}}</code><pre>{{printf "%s" .Observation}}</pre></article>{{end}}<h2>Feedback</h2>{{range .Detail.Feedback}}<p>{{.Kind}}: <code>{{printf "%s" .Detail}}</code></p>{{end}}<h2>History</h2>{{range .Detail.History}}<p>{{.OccurredAt}} {{.Action}}</p>{{end}}<h2>Status</h2><form method="post" action="/admin/memory/status"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="project_id" value="{{.ProjectID}}"><input type="hidden" name="memory_id" value="{{.Detail.Memory.ID}}"><select name="status"><option>archived</option><option>invalidated</option></select><input required name="idempotency_key" placeholder="Unique operation key"><button>Apply</button></form><h2>Feedback</h2><form method="post" action="/admin/memory/feedback"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="project_id" value="{{.ProjectID}}"><input type="hidden" name="memory_id" value="{{.Detail.Memory.ID}}"><select name="kind"><option>confirm</option><option>reject</option><option>stale</option></select><input required name="idempotency_key" placeholder="Unique operation key"><button>Submit</button></form><h2>Delete</h2><form method="post" action="/admin/memory/delete"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="project_id" value="{{.ProjectID}}"><input type="hidden" name="memory_id" value="{{.Detail.Memory.ID}}"><label>Type DELETE<input required name="confirm" pattern="DELETE"></label><button>Delete permanently</button></form></main></body></html>`))

var projectTemplate = template.Must(template.New("project-detail").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Project detail</title></head><body><main><a href="/admin?project={{.Profile.ID}}">Back</a><h1>{{.Profile.Name}}</h1><p><code>{{.Profile.ID}}</code> | memories {{.Profile.MemoryCount}} | episodes {{.Profile.EpisodeCount}} | entities {{.Profile.EntityCount}}</p><h2>Memories</h2>{{range .Memories}}<article><a href="/admin/memory?project={{$.Profile.ID}}&id={{.ID}}"><code>{{.ID}}</code></a> {{.Type}} {{.Status}} <a href="/admin/evidence?project={{$.Profile.ID}}&memory={{.ID}}">graph/evidence</a></article>{{else}}<p>No memories on this page.</p>{{end}}<nav>{{if .HasPrevious}}<a href="?project={{.Profile.ID}}&offset={{.Previous}}">Previous</a>{{end}} {{if .Next}}<a href="?project={{.Profile.ID}}&offset={{.Next}}">Next</a>{{end}}</nav></main></body></html>`))

var evidenceTemplate = template.Must(template.New("evidence-detail").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Graph and evidence</title></head><body><main><a href="/admin/project/detail?project={{.ProjectID}}">Project</a><h1>Graph and evidence for <code>{{.Detail.Memory.ID}}</code></h1><h2>Origin graph</h2>{{range .Detail.Memory.OriginIDs}}<p><code>{{.}}</code></p>{{else}}<p>No predecessor memories.</p>{{end}}<h2>Episodes</h2>{{range .Detail.Episodes}}<article><code>{{.ID}}</code><pre>{{printf "%s" .Observation}}</pre></article>{{else}}<p>No linked episodes.</p>{{end}}<h2>Evidence</h2>{{range .Detail.Evidence}}<article><code>{{.ID}}</code><pre>{{printf "%s" .Observation}}</pre></article>{{else}}<p>No dedicated evidence episodes.</p>{{end}}</main></body></html>`))

type adminPage struct {
	User, CSRF, Error, Secret, Submission, ProjectID, AuditAction string
	Overview                                                      domain.AdminOverview
	Holds                                                         []domain.LegalHold
}
type memoryPage struct {
	User, CSRF, ProjectID string
	Detail                domain.MemoryDetail
}
type projectPage struct {
	Profile     domain.ProjectProfile
	Memories    []domain.Memory
	Previous    int
	Next        int
	HasPrevious bool
}

// renderTemplate executes the page template and logs mid-write failures at
// warn so a dropped render is not silent. Page content is intentionally not
// logged.
func renderTemplate(w http.ResponseWriter, r *http.Request, tmpl *template.Template, data any) {
	if err := tmpl.Execute(w, data); err != nil {
		slog.Warn("render admin page failed",
			"request_id", httpruntime.RequestID(r.Context()),
			"error", err,
		)
	}
}

func adminHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}
func (h *AdminHandler) page(w http.ResponseWriter, r *http.Request) {
	page := h.authenticated(w, r)
	page.Error = r.URL.Query().Get("error")
	page.ProjectID = r.URL.Query().Get("project")
	page.AuditAction = r.URL.Query().Get("action")
	if page.User != "" {
		page.Overview, _ = h.security.AdminOverview(r.Context(), application.Principal{Kind: "user", ID: page.User, UserID: page.User, Admin: true}, page.ProjectID, page.AuditAction)
		page.Submission = randomToken()
		h.setCookie(w, "ogm_key_submission", page.Submission, false, time.Hour)
		if page.ProjectID != "" {
			page.Holds, _ = h.security.ListLegalHolds(r.Context(), application.Principal{Kind: "user", ID: page.User, UserID: page.User, Admin: true}, page.ProjectID)
		}
	}
	renderTemplate(w, r, adminTemplate, page)
}
func (h *AdminHandler) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		h.redirectError(w, r, "cross-origin login rejected")
		return
	}
	if r.ParseForm() != nil {
		h.redirectError(w, r, "invalid form")
		return
	}
	tokens, err := h.security.Login(r.Context(), r.FormValue("email"), r.FormValue("password"), clientIP(r))
	if err != nil {
		var domainError *domain.Error
		if errors.As(err, &domainError) && domainError.Code() == domain.ErrorRateLimited {
			h.redirectError(w, r, "too many login attempts, try again later")
			return
		}
		h.redirectError(w, r, "invalid credentials")
		return
	}
	h.setSession(w, tokens, randomToken())
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}
func (h *AdminHandler) setSession(w http.ResponseWriter, t application.Tokens, csrf string) {
	accessTTL := time.Until(t.ExpiresAt)
	refreshTTL := time.Until(t.RefreshExpiresAt)
	h.setCookie(w, "ogm_access", t.AccessToken, true, accessTTL)
	h.setCookie(w, "ogm_refresh", t.RefreshToken, true, refreshTTL)
	h.setCookie(w, "ogm_csrf", csrf, false, refreshTTL)
}
func (h *AdminHandler) setCookie(w http.ResponseWriter, name, value string, httpOnly bool, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: httpOnly, Secure: h.secureCookies, SameSite: http.SameSiteStrictMode, MaxAge: int(ttl.Seconds())})
}
func (h *AdminHandler) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Path: "/", HttpOnly: name != "ogm_csrf", Secure: h.secureCookies, SameSite: http.SameSiteStrictMode, Expires: time.Unix(1, 0), MaxAge: -1})
}
func sameOrigin(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	return err == nil && strings.EqualFold(parsed.Host, r.Host) && (parsed.Scheme == "https" || parsed.Scheme == "http")
}
func (h *AdminHandler) logout(w http.ResponseWriter, r *http.Request) {
	revocationFailed := false
	if actor, ok := h.actor(w, r); ok && h.csrf(r) {
		if c, e := r.Cookie("ogm_refresh"); e == nil {
			if err := h.security.Logout(r.Context(), c.Value); err != nil {
				slog.Warn("admin logout could not revoke refresh session", "error", err)
				revocationFailed = true
			}
		}
		_ = actor
		for _, n := range []string{"ogm_access", "ogm_refresh", "ogm_csrf", "ogm_key_submission"} {
			h.clearCookie(w, n)
		}
	}
	if revocationFailed {
		h.redirectError(w, r, "signed out locally, but server session revocation failed")
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}
func (h *AdminHandler) authorized(w http.ResponseWriter, r *http.Request) (application.Principal, bool) {
	actor, ok := h.actor(w, r)
	if !ok || !h.csrf(r) {
		h.redirectError(w, r, "authentication or CSRF check failed")
		return actor, false
	}
	return actor, true
}
func (h *AdminHandler) project(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authorized(w, r)
	if !ok {
		return
	}
	if _, e := h.security.CreateProject(r.Context(), a, r.FormValue("name")); e != nil {
		h.redirectError(w, r, "project operation failed")
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}
func (h *AdminHandler) membership(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authorized(w, r)
	if !ok {
		return
	}
	if h.security.SetMembership(r.Context(), a, r.FormValue("project_id"), r.FormValue("user_id"), r.FormValue("role")) != nil {
		h.redirectError(w, r, "membership operation failed")
		return
	}
	http.Redirect(w, r, "/admin?project="+url.QueryEscape(r.FormValue("project_id")), http.StatusSeeOther)
}
func (h *AdminHandler) key(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authorized(w, r)
	if !ok {
		return
	}
	submission, e := r.Cookie("ogm_key_submission")
	if e != nil || submission.Value == "" || submission.Value != r.FormValue("submission") {
		h.redirectError(w, r, "key form was already submitted")
		return
	}
	h.clearCookie(w, "ogm_key_submission")
	_, secret, e := h.security.CreateAPIKey(r.Context(), a, r.FormValue("project_id"), r.FormValue("name"), strings.Fields(r.FormValue("scopes")), nil)
	if e != nil {
		h.redirectError(w, r, "API key operation failed")
		return
	}
	page := h.authenticated(w, r)
	page.Secret = secret
	page.Submission = randomToken()
	h.setCookie(w, "ogm_key_submission", page.Submission, false, time.Hour)
	renderTemplate(w, r, adminTemplate, page)
}
func (h *AdminHandler) revokeKey(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authorized(w, r)
	if !ok {
		return
	}
	if h.security.RevokeAPIKey(r.Context(), a, r.FormValue("project_id"), r.FormValue("key_id")) != nil {
		h.redirectError(w, r, "API key revoke failed")
		return
	}
	http.Redirect(w, r, "/admin?project="+url.QueryEscape(r.FormValue("project_id")), http.StatusSeeOther)
}
func (h *AdminHandler) memoryDetail(w http.ResponseWriter, r *http.Request) {
	a, ok := h.actor(w, r)
	if !ok || h.memory == nil {
		h.redirectError(w, r, "authentication failed")
		return
	}
	detail, e := h.memory.Detail(r.Context(), a, r.URL.Query().Get("project"), r.URL.Query().Get("id"), true)
	if e != nil {
		h.redirectError(w, r, "memory not found")
		return
	}
	csrf, e := r.Cookie("ogm_csrf")
	if e != nil {
		h.redirectError(w, r, "authentication failed")
		return
	}
	renderTemplate(w, r, memoryTemplate, memoryPage{User: a.ID, CSRF: csrf.Value, ProjectID: r.URL.Query().Get("project"), Detail: detail})
}
func (h *AdminHandler) projectDetail(w http.ResponseWriter, r *http.Request) {
	a, ok := h.actor(w, r)
	if !ok || h.memory == nil {
		h.redirectError(w, r, "authentication failed")
		return
	}
	projectID := r.URL.Query().Get("project")
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	profile, err := h.memory.ProjectProfile(r.Context(), a, projectID)
	if err != nil {
		h.redirectError(w, r, "project not found")
		return
	}
	memories, err := h.memory.Page(r.Context(), a, projectID, 25, offset)
	if err != nil {
		h.redirectError(w, r, "memory list failed")
		return
	}
	page := projectPage{Profile: profile, Memories: memories, HasPrevious: offset > 0}
	if offset > 25 {
		page.Previous = offset - 25
	}
	if len(memories) == 25 {
		page.Next = offset + 25
	}
	renderTemplate(w, r, projectTemplate, page)
}
func (h *AdminHandler) evidenceDetail(w http.ResponseWriter, r *http.Request) {
	a, ok := h.actor(w, r)
	if !ok || h.memory == nil {
		h.redirectError(w, r, "authentication failed")
		return
	}
	projectID := r.URL.Query().Get("project")
	detail, err := h.memory.Detail(r.Context(), a, projectID, r.URL.Query().Get("memory"), true)
	if err != nil {
		h.redirectError(w, r, "evidence not found")
		return
	}
	renderTemplate(w, r, evidenceTemplate, memoryPage{User: a.ID, ProjectID: projectID, Detail: detail})
}
func (h *AdminHandler) memoryStatus(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authorized(w, r)
	if !ok {
		return
	}
	if _, e := h.memory.SetStatus(r.Context(), a, r.FormValue("project_id"), r.FormValue("memory_id"), r.FormValue("status"), r.FormValue("idempotency_key")); e != nil {
		h.redirectError(w, r, "status operation failed")
		return
	}
	h.redirectMemory(w, r)
}
func (h *AdminHandler) memoryFeedback(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authorized(w, r)
	if !ok {
		return
	}
	_, _, e := h.memory.Feedback(r.Context(), a, application.FeedbackInput{ProjectID: r.FormValue("project_id"), MemoryID: r.FormValue("memory_id"), Kind: r.FormValue("kind"), IdempotencyKey: r.FormValue("idempotency_key")})
	if e != nil {
		h.redirectError(w, r, "feedback operation failed")
		return
	}
	h.redirectMemory(w, r)
}
func (h *AdminHandler) memoryDelete(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authorized(w, r)
	if !ok {
		return
	}
	if r.FormValue("confirm") != "DELETE" {
		h.redirectError(w, r, "delete confirmation required")
		return
	}
	if h.memory.HardDelete(r.Context(), a, r.FormValue("project_id"), r.FormValue("memory_id")) != nil {
		h.redirectError(w, r, "delete operation failed")
		return
	}
	http.Redirect(w, r, "/admin?project="+url.QueryEscape(r.FormValue("project_id")), http.StatusSeeOther)
}
func (h *AdminHandler) redirectMemory(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/admin/memory?project="+url.QueryEscape(r.FormValue("project_id"))+"&id="+url.QueryEscape(r.FormValue("memory_id")), http.StatusSeeOther)
}
func (h *AdminHandler) createHold(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authorized(w, r)
	if !ok {
		return
	}
	if _, e := h.security.CreateLegalHold(r.Context(), a, r.FormValue("project_id"), r.FormValue("resource_type"), r.FormValue("resource_id"), r.FormValue("reason")); e != nil {
		h.redirectError(w, r, "legal hold operation failed")
		return
	}
	http.Redirect(w, r, "/admin?project="+url.QueryEscape(r.FormValue("project_id")), http.StatusSeeOther)
}
func (h *AdminHandler) releaseHold(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authorized(w, r)
	if !ok {
		return
	}
	if h.security.ReleaseLegalHold(r.Context(), a, r.FormValue("project_id"), r.FormValue("hold_id")) != nil {
		h.redirectError(w, r, "legal hold release failed")
		return
	}
	http.Redirect(w, r, "/admin?project="+url.QueryEscape(r.FormValue("project_id")), http.StatusSeeOther)
}
func (h *AdminHandler) actor(w http.ResponseWriter, r *http.Request) (application.Principal, bool) {
	if h.security == nil {
		return application.Principal{}, false
	}
	if c, e := r.Cookie("ogm_access"); e == nil {
		if a, e := h.security.AuthenticateAccess(r.Context(), c.Value); e == nil && a.Admin {
			return a, true
		}
	}
	refresh, e := r.Cookie("ogm_refresh")
	if e != nil {
		return application.Principal{}, false
	}
	csrf, e := r.Cookie("ogm_csrf")
	if e != nil {
		for _, n := range []string{"ogm_access", "ogm_refresh"} {
			h.clearCookie(w, n)
		}
		return application.Principal{}, false
	}
	tokens, e := h.security.Refresh(r.Context(), refresh.Value)
	if e != nil {
		for _, n := range []string{"ogm_access", "ogm_refresh", "ogm_csrf"} {
			h.clearCookie(w, n)
		}
		return application.Principal{}, false
	}
	h.setSession(w, tokens, csrf.Value)
	a, e := h.security.AuthenticateAccess(r.Context(), tokens.AccessToken)
	return a, e == nil && a.Admin
}
func (h *AdminHandler) authenticated(w http.ResponseWriter, r *http.Request) adminPage {
	a, ok := h.actor(w, r)
	if !ok {
		return adminPage{}
	}
	csrf, e := r.Cookie("ogm_csrf")
	if e != nil {
		return adminPage{}
	}
	return adminPage{User: a.ID, CSRF: csrf.Value}
}
func (h *AdminHandler) csrf(r *http.Request) bool {
	c, e := r.Cookie("ogm_csrf")
	return e == nil && c.Value != "" && c.Value == r.FormValue("csrf") && sameOrigin(r)
}
func (h *AdminHandler) redirectError(w http.ResponseWriter, r *http.Request, message string) {
	http.Redirect(w, r, "/admin?error="+url.QueryEscape(message), http.StatusSeeOther)
}
func randomToken() string {
	value := make([]byte, 32)
	if _, e := rand.Read(value); e != nil {
		panic("crypto/rand unavailable: " + e.Error())
	}
	return base64.RawURLEncoding.EncodeToString(value)
}

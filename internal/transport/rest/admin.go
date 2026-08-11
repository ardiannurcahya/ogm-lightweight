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
	"github.com/ardiannurcahya/ogm-lightweight/internal/codebase"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	"github.com/ardiannurcahya/ogm-lightweight/internal/transport/httpruntime"
)

type AdminHandler struct {
	security      *application.Security
	memory        *application.Memory
	codebase      *codebase.Service
	watcher       *codebase.Watcher
	secureCookies bool
}

type AdminOptions struct {
	Memory        *application.Memory
	Codebase      *codebase.Service
	Watcher       *codebase.Watcher
	SecureCookies bool
}

func NewAdminHandler(security *application.Security, options ...AdminOptions) *AdminHandler {
	h := &AdminHandler{security: security}
	if len(options) > 0 {
		h.memory = options[0].Memory
		h.codebase = options[0].Codebase
		h.watcher = options[0].Watcher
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
		{http.MethodGet, "/admin/codebase", h.codebasePage}, {http.MethodPost, "/admin/codebase/index", h.codebaseIndex},
		{http.MethodPost, "/admin/legal-hold", h.createHold}, {http.MethodPost, "/admin/legal-hold/release", h.releaseHold},
	} {
		runtime.Handle(route.method, route.path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { adminHeaders(w); route.handler(w, r) }))
	}
}

var adminTemplate = template.Must(template.New("admin").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>OGM Admin</title><style>:root{color-scheme:light;--ink:#17232b;--paper:#f3efe5;--panel:#fffdf8;--accent:#15566b;--danger:#932f2f}*{box-sizing:border-box}body{font:16px/1.45 ui-sans-serif,system-ui,sans-serif;margin:0;background:var(--paper);color:var(--ink)}header,main{width:min(78rem,100%);margin:auto;padding:1rem}header{display:flex;gap:1rem;align-items:center;justify-content:space-between;flex-wrap:wrap}nav{display:flex;gap:.8rem;align-items:center}nav a{color:var(--accent);font-weight:600;text-decoration:none;padding:.3rem .6rem;background:#e7e2d6;border-radius:.3rem}nav a:hover{background:#dcd6c8}main{display:grid;grid-template-columns:repeat(12,1fr);gap:1rem}section{grid-column:span 6;background:var(--panel);padding:1rem;border:1px solid #c9c3b6;border-radius:.4rem;overflow:auto}.wide{grid-column:1/-1}form{display:grid;gap:.55rem;margin:.6rem 0}.row{display:flex;gap:.5rem;flex-wrap:wrap}.row>*{flex:1 1 10rem}label{display:grid;gap:.2rem}input,select,textarea,button{font:inherit;padding:.55rem;border:1px solid #8b918f;border-radius:.25rem;max-width:100%}button{background:var(--accent);color:white;cursor:pointer}.danger{background:var(--danger)}table{border-collapse:collapse;width:100%;font-size:.9rem}th,td{text-align:left;padding:.45rem;border-bottom:1px solid #ddd6c8;vertical-align:top}code,pre{overflow-wrap:anywhere;white-space:pre-wrap}.error{color:var(--danger);font-weight:700}.secret{background:#fff0ae;padding:.75rem}a{color:#075d7a}@media(max-width:48rem){section{grid-column:1/-1}table{display:block;overflow-x:auto}}</style></head><body><header><div><h1>OGM administration</h1><nav><a href="/admin">Overview</a><a href="/admin/codebase">🧠 Codebase Graph Explorer</a></nav></div>{{if .User}}<div>Signed in as <strong>{{.User}}</strong><form method="post" action="/admin/logout"><input type="hidden" name="csrf" value="{{.CSRF}}"><button>Sign out</button></form></div>{{end}}</header><main>{{if .Error}}<p class="error wide" role="alert">{{.Error}}</p>{{end}}{{if not .User}}<section><h2>Sign in</h2><form method="post" action="/admin/login"><label>Email<input required type="email" name="email" autocomplete="username"></label><label>Password<input required type="password" name="password" autocomplete="current-password"></label><button>Sign in</button></form></section>{{else}}{{if .Secret}}<p class="secret wide" role="status">Copy this key once: <code>{{.Secret}}</code></p>{{end}}<section><h2>Projects</h2><form method="post" action="/admin/project"><input type="hidden" name="csrf" value="{{.CSRF}}"><label>Name<input required name="name" maxlength="200"></label><button>Create</button></form><table><tr><th>Name</th><th>ID</th><th>Graph</th></tr>{{range .Overview.Projects}}<tr><td>{{.Name}}</td><td><a href="/admin?project={{.ID}}"><code>{{.ID}}</code></a></td><td><a href="/admin/codebase?project={{.ID}}">Explore Graph &rarr;</a></td></tr>{{end}}</table></section><section><h2>Members</h2><form method="post" action="/admin/membership"><input type="hidden" name="csrf" value="{{.CSRF}}"><div class="row"><label>Project ID<input required name="project_id" value="{{.ProjectID}}"></label><label>User ID<input required name="user_id"></label><label>Role<select name="role"><option>viewer</option><option>editor</option><option>admin</option></select></label></div><button>Set membership</button></form><table><tr><th>Project</th><th>User</th><th>Role</th></tr>{{range .Overview.Memberships}}<tr><td>{{.ProjectName}}</td><td>{{.Email}}<br><code>{{.UserID}}</code></td><td>{{.Role}}</td></tr>{{end}}</table></section><section><h2>API keys</h2><form method="post" action="/admin/key"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="submission" value="{{.Submission}}"><label>Project ID<input required name="project_id" value="{{.ProjectID}}"></label><div class="row"><label>Name<input required name="name"></label><label>Scopes<input required name="scopes" value="read"></label></div><button>Create key</button></form><table><tr><th>Name</th><th>Scopes</th><th>Action</th></tr>{{range .Overview.APIKeys}}<tr><td>{{.Name}}<br><code>{{.ID}}</code></td><td>{{.Scopes}}</td><td>{{if not .RevokedAt}}<form method="post" action="/admin/key/revoke"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="project_id" value="{{.ProjectID}}"><input type="hidden" name="key_id" value="{{.ID}}"><button class="danger">Revoke</button></form>{{else}}Revoked{{end}}</td></tr>{{end}}</table></section><section><h2>Memory operations</h2><form method="get" action="/admin/memory"><div class="row"><label>Project ID<input required name="project" value="{{.ProjectID}}"></label><label>Memory ID<input required name="id"></label></div><button>Open detail</button></form><p>Detail includes status, provenance episodes, evidence, feedback, and history. Destructive deletion requires typing <code>DELETE</code>.</p></section><section><h2>Legal holds</h2><form method="post" action="/admin/legal-hold"><input type="hidden" name="csrf" value="{{.CSRF}}"><label>Project ID<input required name="project_id" value="{{.ProjectID}}"></label><div class="row"><label>Resource type<select name="resource_type"><option>project</option><option>memory</option><option>entity</option></select></label><label>Resource ID<input required name="resource_id"></label></div><label>Reason<input required name="reason"></label><button>Create hold</button></form><table>{{range .Holds}}<tr><td>{{.ResourceType}} <code>{{.ResourceID}}</code><br>{{.Reason}}</td><td>{{if not .ReleasedAt}}<form method="post" action="/admin/legal-hold/release"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="project_id" value="{{.ProjectID}}"><input type="hidden" name="hold_id" value="{{.ID}}"><button>Release</button></form>{{else}}Released{{end}}</td></tr>{{end}}</table></section><section class="wide"><h2>Audit</h2><form method="get" action="/admin" class="row"><label>Project ID<input name="project" value="{{.ProjectID}}"></label><label>Exact action<input name="action" value="{{.AuditAction}}"></label><button>Filter</button></form><table><tr><th>Time</th><th>Actor</th><th>Action</th><th>Target</th></tr>{{range .Overview.Audit}}<tr><td>{{.OccurredAt}}</td><td>{{.ActorType}} <code>{{.ActorID}}</code></td><td>{{.Action}}</td><td>{{.TargetType}} <code>{{.TargetID}}</code></td></tr>{{end}}</table></section>{{end}}</main></body></html>`))

var codebaseTemplate = template.Must(template.New("codebase").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Codebase Knowledge Graph | OGM</title><style>:root{color-scheme:light;--bg:#0f172a;--panel:#1e293b;--panel-hover:#334155;--border:#334155;--text:#f8fafc;--muted:#94a3b8;--accent:#38bdf8;--accent-bg:#0369a1;--fn:#4ade80;--struct:#f472b6;--iface:#fbbf24;--type:#a78bfa}*{box-sizing:border-box}body{font:14px/1.5 ui-sans-serif,system-ui,sans-serif;margin:0;background:var(--bg);color:var(--text)}header{background:#0b1120;border-bottom:1px solid var(--border);padding:.8rem 1.5rem;display:flex;justify-content:space-between;align-items:center;flex-wrap:wrap;gap:1rem}header h1{font-size:1.2rem;margin:0;display:flex;align-items:center;gap:.5rem}header nav{display:flex;gap:.6rem}header nav a{color:var(--text);text-decoration:none;font-size:.9rem;padding:.3rem .7rem;border-radius:.3rem;background:#1e293b;border:1px solid #334155}header nav a:hover{background:#334155}.toolbar{background:#131c2e;border-bottom:1px solid var(--border);padding:.8rem 1.5rem;display:flex;gap:1rem;align-items:center;flex-wrap:wrap;justify-content:space-between}.stats-bar{display:flex;gap:1.5rem;font-size:.85rem;color:var(--muted)}.stat-badge{color:var(--accent);font-weight:700}.controls{display:flex;gap:.6rem;align-items:center;flex-wrap:wrap}input,select,button{background:#1e293b;color:var(--text);border:1px solid var(--border);padding:.45rem .8rem;border-radius:.3rem;font:inherit}input:focus,select:focus{outline:2px solid var(--accent);border-color:transparent}button{background:var(--accent-bg);color:white;cursor:pointer;font-weight:600}button:hover{opacity:.9}.layout{display:grid;grid-template-columns:300px 1fr 340px;height:calc(100vh - 110px);overflow:hidden}.col{border-right:1px solid var(--border);overflow-y:auto;padding:1rem;height:100%}.col:last-child{border-right:none}.col-title{font-size:.85rem;text-transform:uppercase;letter-spacing:.05em;color:var(--muted);margin-bottom:.8rem;font-weight:700}.symbol-list{display:flex;flex-direction:column;gap:.4rem}.sym-item{padding:.6rem .8rem;border-radius:.4rem;background:#182234;border:1px solid transparent;cursor:pointer;transition:all .15s}.sym-item:hover{background:var(--panel-hover);border-color:var(--accent)}.sym-item.active{background:#0c4a6e;border-color:var(--accent)}.sym-kind{font-size:.7rem;text-transform:uppercase;padding:.15rem .4rem;border-radius:.25rem;font-weight:700;display:inline-block;margin-right:.4rem}.kind-function{background:#065f46;color:#6ee7b7}.kind-method{background:#1e3a8a;color:#93c5fd}.kind-struct{background:#831843;color:#fbcfe8}.kind-interface{background:#78350f;color:#fde68a}.kind-type{background:#4c1d95;color:#ddd6fe}.sym-name{font-weight:600;font-family:ui-monospace,monospace;font-size:.9rem}.sym-file{font-size:.75rem;color:var(--muted);margin-top:.2rem;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.graph-view{background:#080d1a;padding:1.5rem;display:flex;flex-direction:column;gap:1.5rem;overflow-y:auto}.flow-card{background:var(--panel);border:1px solid var(--border);border-radius:.5rem;padding:1rem}.flow-card h3{margin:0 0 .5rem;font-size:1rem;display:flex;align-items:center;justify-content:space-between}.node-chip{display:inline-flex;align-items:center;gap:.4rem;background:#0f172a;border:1px solid #334155;padding:.3rem .6rem;border-radius:.3rem;font-family:ui-monospace,monospace;font-size:.85rem;margin:.2rem}.call-arrow{color:var(--accent);font-weight:700;margin:0 .3rem}.detail-panel{background:var(--panel);border:1px solid var(--border);border-radius:.5rem;padding:1rem;display:flex;flex-direction:column;gap:1rem}.code-block{background:#090d16;padding:.8rem;border-radius:.4rem;font-family:ui-monospace,monospace;font-size:.85rem;overflow-x:auto;border:1px solid #232d3f;white-space:pre-wrap;color:#38bdf8}.doc-box{background:#162032;padding:.8rem;border-left:3px solid var(--accent);border-radius:.2rem;font-size:.85rem;color:#cbd5e1;line-height:1.4}.memory-box{background:#172554;border:1px solid #1e40af;padding:.7rem;border-radius:.4rem;font-size:.8rem;color:#bfdbfe;margin-top:.5rem}@media(max-width:64rem){.layout{grid-template-columns:1fr;height:auto}}</style></head><body><header><h1>🧠 OGM Codebase Knowledge Graph</h1><nav><a href="/admin?project={{.ProjectID}}">&larr; Back to Admin</a><a href="/admin/codebase?project={{.ProjectID}}">Refresh Graph</a></nav></header><div class="toolbar"><div class="stats-bar"><div>Project: <strong style="color:var(--text)">{{.ProjectID}}</strong></div><div>Files Indexed: <span class="stat-badge">{{len .Files}}</span></div><div>Symbols: <span class="stat-badge">{{len .Symbols}}</span></div></div><div class="controls"><form method="post" action="/admin/codebase/index" style="margin:0;display:flex;gap:.5rem"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="project_id" value="{{.ProjectID}}"><button>⚡ Re-Index Codebase Now</button></form></div></div><div class="layout"><div class="col"><div class="col-title">Symbol Explorer ({{len .Symbols}})</div><input type="text" id="symFilter" placeholder="Filter functions, structs..." style="width:100%;margin-bottom:.8rem" oninput="filterSymbols()"><div class="symbol-list" id="symbolList">{{range .Symbols}}<div class="sym-item" onclick="selectSymbol('{{.Name}}', '{{.Kind}}', '{{.File}}', '{{.Signature}}', '{{.Doc}}', '{{range .Calls}}{{.}},{{end}}')"><span class="sym-kind kind-{{.Kind}}">{{.Kind}}</span><span class="sym-name">{{.Name}}</span><div class="sym-file">{{.File}}:{{.StartLine}}</div></div>{{else}}<p style="color:var(--muted)">No symbols indexed yet. Click "Re-Index Codebase Now".</p>{{end}}</div></div><div class="col graph-view"><div class="col-title">Relational Call & Definition Flow</div><div class="flow-card"><h3>Topology & Call Chains</h3><p style="color:var(--muted);font-size:.85rem">Visual mapping of active function callers, callees, and dependencies.</p><div id="graphCanvas" style="display:flex;flex-direction:column;gap:.8rem">{{range .Symbols}}{{if .Calls}}<div style="padding:.6rem;background:#111927;border-radius:.4rem;border:1px solid #1f293d"><span class="node-chip" style="color:var(--fn)">{{.Name}}</span><span class="call-arrow">&rarr; calls &rarr;</span>{{range .Calls}}<span class="node-chip" style="color:var(--accent)">{{.}}</span>{{end}}</div>{{end}}{{end}}</div></div></div><div class="col"><div class="col-title">Symbol Contract Inspector</div><div class="detail-panel" id="inspectorBox"><div><span class="sym-kind" id="insKind" style="background:#0369a1">SELECT SYMBOL</span><h2 id="insName" style="margin:.4rem 0;font-size:1.1rem;font-family:ui-monospace,monospace">Click any symbol on the left</h2><div id="insFile" style="font-size:.8rem;color:var(--muted)">Location will show here</div></div><div><div style="font-size:.8rem;color:var(--muted);margin-bottom:.3rem">Type Signature</div><pre class="code-block" id="insSig">// Select a function, method or struct</pre></div><div><div style="font-size:.8rem;color:var(--muted);margin-bottom:.3rem">Contract & Docstrings</div><div class="doc-box" id="insDoc">No symbol selected.</div></div><div><div style="font-size:.8rem;color:var(--muted);margin-bottom:.3rem">Outgoing Callees</div><div id="insCalls" style="font-size:.85rem;color:var(--text)">-</div></div></div></div></div><script>function filterSymbols(){const q=document.getElementById('symFilter').value.toLowerCase();document.querySelectorAll('.sym-item').forEach(el=>{const t=el.innerText.toLowerCase();el.style.display=t.includes(q)?'':'none';});}function selectSymbol(name,kind,file,sig,doc,callsRaw){document.querySelectorAll('.sym-item').forEach(el=>el.classList.remove('active'));event.currentTarget.classList.add('active');document.getElementById('insName').innerText=name;document.getElementById('insKind').innerText=kind;document.getElementById('insKind').className='sym-kind kind-'+kind;document.getElementById('insFile').innerText=file;document.getElementById('insSig').innerText=sig||name;document.getElementById('insDoc').innerText=doc||'No documentation comment provided.';const calls=callsRaw?callsRaw.split(',').filter(Boolean):[];if(calls.length>0){document.getElementById('insCalls').innerHTML=calls.map(c=>'<span class="node-chip">'+c+'</span>').join(' ');}else{document.getElementById('insCalls').innerHTML='<span style="color:var(--muted)">No downstream calls detected</span>';}}</script></body></html>`))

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
func (h *AdminHandler) codebasePage(w http.ResponseWriter, r *http.Request) {
	a, ok := h.actor(w, r)
	if !ok {
		h.redirectError(w, r, "authentication failed")
		return
	}
	csrf, e := r.Cookie("ogm_csrf")
	if e != nil {
		h.redirectError(w, r, "authentication failed")
		return
	}
	projectID := r.URL.Query().Get("project")
	if projectID == "" {
		overview, err := h.security.AdminOverview(r.Context(), a, "", "")
		if err == nil && len(overview.Projects) > 0 {
			projectID = overview.Projects[0].ID
		} else {
			projectID = "default"
		}
	}

	var symbols []domain.CodeSymbol
	if h.codebase != nil {
		symbols, _ = h.codebase.FindSymbol(r.Context(), a, projectID, "", "", "")
	}

	renderTemplate(w, r, codebaseTemplate, struct {
		User, CSRF, ProjectID, Error string
		Symbols                      []domain.CodeSymbol
		Files                        []domain.CodeFile
	}{
		User:      a.ID,
		CSRF:      csrf.Value,
		ProjectID: projectID,
		Symbols:   symbols,
	})
}

func (h *AdminHandler) codebaseIndex(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authorized(w, r)
	if !ok {
		return
	}
	projectID := r.FormValue("project_id")
	if projectID == "" {
		projectID = "default"
	}
	if h.codebase != nil {
		_, err := h.codebase.IndexDirectory(r.Context(), a, projectID, ".", nil)
		if err != nil {
			h.redirectError(w, r, "codebase indexing failed: "+err.Error())
			return
		}
	}
	http.Redirect(w, r, "/admin/codebase?project="+url.QueryEscape(projectID), http.StatusSeeOther)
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

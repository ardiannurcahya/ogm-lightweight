# Getting Started

This guide installs OGM Lightweight as a native service on a small VPS, creates
the initial administrator, and verifies memory storage and recall. OGM
Lightweight is a SQLite-backed memory and knowledge service with REST, MCP,
graph, ontology, traits, audit, and administration capabilities.

## Install On A VPS

Download the release binary for the VPS operating system and architecture as
described in [Installation](installation.md). Create a dedicated service user
and persistent data directory, then place the binary in a directory on `PATH`.

For a source checkout used during development:

```bash
mkdir -p bin var
go build -o bin/ogm-lightweight ./cmd/server
```

Use a loopback listener when a reverse proxy will provide external HTTPS:

```json
{
  "server": {
    "address": "127.0.0.1:8080"
  },
  "admin": {
    "secure_cookies": true
  },
  "database": {
    "path": "/var/lib/ogm-lightweight/memory.db",
    "auto_migrate": true
  }
}
```

Production administration must be accessed through HTTPS. Set
`admin.secure_cookies` to `true` behind the HTTPS reverse proxy. Plain HTTP is
supported only for loopback development, where the default is `false`.

## Bootstrap And Start

Provide bootstrap credentials through the environment rather than command-line
arguments:

```bash
export MEMORY_BOOTSTRAP_EMAIL=admin@example.com
export MEMORY_BOOTSTRAP_PASSWORD='use-a-long-random-password'
ogm-lightweight bootstrap -config /etc/ogm-lightweight/config.json
unset MEMORY_BOOTSTRAP_EMAIL MEMORY_BOOTSTRAP_PASSWORD
ogm-lw serve -config /etc/ogm-lightweight/config.json
```

Install the same command under the VPS process manager for persistent startup.
See [Operations](operations.md) for service ownership, backup, restore, and
upgrade procedures.

## Verify The Service

`/health` confirms that HTTP is serving. `/ready` also confirms that SQLite is
reachable, migrated, and initialized.

```bash
curl --fail http://127.0.0.1:8080/health
curl --fail http://127.0.0.1:8080/ready
```

Expected responses are `{"status":"ok"}` and `{"status":"ready"}`. A live
process can return `503` from `/ready` while a migration is pending.

Open `https://your-host.example/admin` through the production reverse proxy,
sign in with the bootstrap administrator, create a project, and issue a scoped
API key with `read write` scopes. Record the project ID and one-time key secret.

## Store And Recall Memory

Set the values returned by the admin console, then commit and recall a fact:

```bash
export OGM_PROJECT_ID='<project-id>'
export OGM_API_KEY='<one-time-project-api-key>'

curl --fail-with-body -X POST http://127.0.0.1:8080/v1/memories \
  -H "Authorization: Bearer ${OGM_API_KEY}" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: getting-started-fact-v1' \
  -d "{\"project_id\":\"${OGM_PROJECT_ID}\",\"type\":\"fact\",\"content\":{\"subject\":\"getting-started\",\"value\":\"memory persistence verified\"},\"confidence\":1}"

curl --fail-with-body -X POST http://127.0.0.1:8080/v1/retrieval/recall \
  -H "Authorization: Bearer ${OGM_API_KEY}" \
  -H 'Content-Type: application/json' \
  -d "{\"project_id\":\"${OGM_PROJECT_ID}\",\"text\":\"memory persistence verified\",\"limit\":5}"
```

The recall response should contain the committed fact. Unset `OGM_API_KEY`
after verification. See [Agent harness integration](agent-harness.md) for MCP
client configuration and [OpenAPI](openapi.json) for the complete HTTP surface.

## Connect An Agent Harness

After the OGM engine is running through Docker, a release binary, a script, or
HTTP, use the harness installer to connect an agent to that engine:

```bash
ogm-lw --h opencode
ogm-lw --h claude-code
```

The shortcut previews by default. Add `--apply` after exporting an existing
engine credential:

```bash
export OGM_API_KEY='<project-api-key>'
export OGM_PROJECT_ID='<project-id>'
ogm-lw --h opencode --engine binary --apply
```

Apply mode writes `~/.config/ogm-lightweight/env` with `0600` permissions,
creates a dedicated stdio config with `auto_migrate=false`, updates the harness
MCP config when a known path exists, and installs an
`ogm-memory` skill/policy file for supported local harnesses. It does not create
an admin, project, API key, database, or engine process.

Useful modes:

```bash
ogm-lw --h opencode --dry-run
ogm-lw --h opencode --print
ogm-lw --h opencode --apply
ogm-lw harness doctor --harness opencode
```

See [Agent harness integration](agent-harness.md) for exact JSON snippets,
supported harness aliases, and manual stdio configuration.

Verify OpenCode after installation:

```bash
opencode mcp list
# Expected: ogm connected
```

Then call `memory_recall` with a unique text query. An empty array is a valid
success response and means the project has no matching active memory yet.

## Agent Workflow Example

A typical agent interaction follows this pattern:

### 1. Observe (store raw evidence)

```bash
curl -X POST http://127.0.0.1:8080/v1/episodes \
  -H "Authorization: Bearer ${OGM_API_KEY}" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: episode-sqlite-busy-v1' \
  -d "{
    \"project_id\": \"${OGM_PROJECT_ID}\",
    \"kind\": \"error\",
    \"observation\": {\"error\": \"SQLITE_BUSY in checkout\", \"file\": \"transaction.go\"},
    \"metadata\": {\"repository\": \"my-app\", \"symbol\": \"Checkout\"},
    \"idempotency_key\": \"episode-sqlite-busy-v1\"
  }"
```

### 2. Commit (store durable conclusion)

```bash
curl -X POST http://127.0.0.1:8080/v1/memories \
  -H "Authorization: Bearer ${OGM_API_KEY}" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: memory-sqlite-fix-v1' \
  -d "{
    \"project_id\": \"${OGM_PROJECT_ID}\",
    \"type\": \"bugfix\",
    \"content\": {
      \"summary\": \"SQLITE_BUSY fix\",
      \"root_cause\": \"writer contention in checkout\",
      \"solution\": \"bounded retry with exponential backoff\",
      \"verification\": true
    },
    \"confidence\": 0.9,
    \"references\": [{\"episode_id\": \"<episode-id-from-step-1>\", \"purpose\": \"verification\"}]
  }"
```

### 3. Recall (find relevant knowledge)

```bash
curl -X POST http://127.0.0.1:8080/v1/retrieval/recall \
  -H "Authorization: Bearer ${OGM_API_KEY}" \
  -H 'Content-Type: application/json' \
  -d "{
    \"project_id\": \"${OGM_PROJECT_ID}\",
    \"text\": \"SQLITE_BUSY\",
    \"exact\": {\"repository\": \"my-app\"},
    \"limit\": 5
  }"
```

### 4. Feedback (correct stale knowledge)

```bash
curl -X POST http://127.0.0.1:8080/v1/memories/feedback \
  -H "Authorization: Bearer ${OGM_API_KEY}" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: feedback-stale-v1' \
  -d "{
    \"project_id\": \"${OGM_PROJECT_ID}\",
    \"memory_id\": \"<memory-id-from-step-2>\",
    \"kind\": \"stale\",
    \"idempotency_key\": \"feedback-stale-v1\"
  }"
```

For MCP integration, the same operations are available as tools:
`memory_observe`, `memory_commit`, `memory_recall`, `memory_feedback`,
`memory_forget`, and `memory_inspect`. See
[Agent harness integration](agent-harness.md) for client configuration.

## Compose Alternative

The repository also includes a Compose definition for operators who already
deploy with containers. Compose is optional and is not required for native VPS
installation. See [Installation](installation.md) for its configuration and
persistence details.

## Next Steps

1. Read [Configuration](configuration.md) before exposing a listener or moving
   the database.
2. Configure HTTPS, a stable token signing key, process supervision, and
   scheduled backups before production use.
3. Read [Operations](operations.md) before restore, retention, export/import,
   or upgrade work.

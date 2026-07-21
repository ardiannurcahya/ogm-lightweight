# Lightweight Agent Experience Memory

Lightweight Agent Experience Memory is a self-hosted, multi-project memory service for AI agents. The MVP is one Go binary backed by SQLite. REST, MCP, and CLI transports share application services; external extraction and embeddings are optional.

## Current Foundation

The repository provides the server entrypoint, process lifecycle, package boundaries, validated configuration, SQLite lifecycle with forward migrations, and a shared HTTP runtime with health and readiness endpoints.

## Requirements

- Go 1.26 or newer for source-based development.
- Docker with Compose support for container startup.
- No external service is required for foundation startup.

The service supports three startup paths. Development uses `go run`, container deployments use Docker, and downloadable macOS, Linux, and Windows binaries are produced only by GitHub Actions.

## 1. Run From Source

Start with safe local defaults:

```bash
go run ./cmd/server
```

Or use the documented JSON configuration:

```bash
go run ./cmd/server -config config.example.json
```

Stop with Ctrl+C. The optional extraction provider is disabled by default.

Verify the running process:

```bash
curl http://127.0.0.1:8080/health
curl http://127.0.0.1:8080/ready
```

The default SQLite database is `memory.db` in the current directory.

## 2. Run With Docker

The shortest path uses Docker Compose:

```bash
docker compose up --build
```

Or build and run the image directly:

```bash
docker build -t ogm-lightweight:local .
docker run --rm --name ogm-lightweight -p 8080:8080 -v ogm-lightweight-data:/data ogm-lightweight:local
```

Verify it from another terminal:

```bash
curl http://127.0.0.1:8080/health
curl http://127.0.0.1:8080/ready
```

The named volume stores `/data/memory.db` and keeps SQLite data across container replacement. Stop Compose with `docker compose down`; add `-v` only when you intentionally want to delete the database volume.

## 3. Run A Device Binary

Device binaries are server executables, not desktop GUI applications. They are built only by `.github/workflows/build-binaries.yml`; do not build release artifacts locally.

To produce downloadable artifacts:

1. Open **Actions > Build device binaries > Run workflow** for temporary 14-day workflow artifacts.
2. Push a version tag such as `v0.1.0` to additionally create or update a GitHub Release with archives and `SHA256SUMS`.

The matrix produces:

- Linux AMD64 and ARM64 `.tar.gz` archives.
- macOS Intel and Apple Silicon `.tar.gz` archives.
- Windows AMD64 and ARM64 `.zip` archives.

Each archive includes the executable, `README.md`, and `config.example.json`. After extracting the appropriate archive:

Linux:

```bash
cd ogm-lightweight-v0.1.0-linux-amd64
chmod +x ./ogm-lightweight
./ogm-lightweight
```

macOS:

```bash
cd ogm-lightweight-v0.1.0-darwin-arm64
chmod +x ./ogm-lightweight
./ogm-lightweight
```

Windows PowerShell:

```powershell
Set-Location .\ogm-lightweight-v0.1.0-windows-amd64
.\ogm-lightweight.exe
```

By default, a device binary listens on `127.0.0.1:8080` and stores `memory.db` beside the current working directory. Configuration files and `MEMORY_*` environment variables work identically across all three startup paths.

## Configuration

Precedence is deterministic, from lowest to highest:

1. Built-in local defaults.
2. JSON file selected by `MEMORY_CONFIG_FILE`.
3. JSON file selected by `-config`, which overrides `MEMORY_CONFIG_FILE` as the selected file.
4. Individual `MEMORY_*` environment values.

Unknown JSON fields, malformed values, missing required values, and incompatible settings fail startup. Errors identify the setting but never include its configured value.

| JSON setting | Environment variable | Default |
|---|---|---|
| `server.address` | `MEMORY_SERVER_ADDRESS` | `127.0.0.1:8080` |
| `server.max_header_bytes` | `MEMORY_SERVER_MAX_HEADER_BYTES` | `1048576` |
| `server.max_body_bytes` | `MEMORY_SERVER_MAX_BODY_BYTES` | `1048576` |
| `server.read_header_timeout` | `MEMORY_SERVER_READ_HEADER_TIMEOUT` | `5s` |
| `server.read_timeout` | `MEMORY_SERVER_READ_TIMEOUT` | `15s` |
| `server.write_timeout` | `MEMORY_SERVER_WRITE_TIMEOUT` | `35s` |
| `server.idle_timeout` | `MEMORY_SERVER_IDLE_TIMEOUT` | `60s` |
| `server.request_timeout` | `MEMORY_SERVER_REQUEST_TIMEOUT` | `30s` |
| `server.shutdown_timeout` | `MEMORY_SERVER_SHUTDOWN_TIMEOUT` | `15s` |
| `database.path` | `MEMORY_DATABASE_PATH` | `memory.db` |
| `database.auto_migrate` | `MEMORY_DATABASE_AUTO_MIGRATE` | `true` |
| `log.level` | `MEMORY_LOG_LEVEL` | `info` |
| `token.issuer` | `MEMORY_TOKEN_ISSUER` | `memory-server` |
| `token.signing_key` | `MEMORY_TOKEN_SIGNING_KEY` | unset |
| `token.access_ttl` | `MEMORY_TOKEN_ACCESS_TTL` | `15m` |
| `token.refresh_ttl` | `MEMORY_TOKEN_REFRESH_TTL` | `720h` |
| `rate_limit.requests_per_minute` | `MEMORY_RATE_LIMIT_REQUESTS_PER_MINUTE` | `120` |
| `rate_limit.burst` | `MEMORY_RATE_LIMIT_BURST` | `20` |
| `extraction.enabled` | `MEMORY_EXTRACTION_ENABLED` | `false` |
| `extraction.provider` | `MEMORY_EXTRACTION_PROVIDER` | `openai-compatible` |
| `extraction.base_url` | `MEMORY_EXTRACTION_BASE_URL` | unset |
| `extraction.api_key` | `MEMORY_EXTRACTION_API_KEY` | unset |
| `extraction.model` | `MEMORY_EXTRACTION_MODEL` | unset |
| `extraction.timeout` | `MEMORY_EXTRACTION_TIMEOUT` | `30s` |
| `extraction.retries` | `MEMORY_EXTRACTION_RETRIES` | `2` |
| `extraction.concurrency` | `MEMORY_EXTRACTION_CONCURRENCY` | `2` |

Durations use Go duration syntax such as `15m`, `30s`, or `24h`. Put secrets in protected environment injection, not committed files or visible command-line arguments. A signing key, when supplied, must contain at least 32 bytes. Enabling extraction requires an absolute HTTP(S) base URL, API key, and model.

## SQLite Lifecycle

Development startup opens the configured local SQLite file and applies embedded forward-only migrations automatically. To run the same migration and integrity path without starting the service loop:

```bash
go run ./cmd/server -config config.example.json -migrate
```

Set `database.auto_migrate` to `false` when deployments require an explicit migration step. The service remains not ready while migrations are pending. Migration files are immutable and checksum-verified; schema changes use a new migration rather than editing an applied one.

SQLite uses foreign keys, WAL, a 5-second busy timeout, `FULL` synchronous durability, and a bounded four-connection pool. WAL permits concurrent readers but SQLite still has one writer at a time. The database must be on a fixed local filesystem. Windows remote drives and common Linux/macOS network filesystems such as NFS, SMB, AFP, Ceph, AFS, and WebDAV are rejected when detected; unusual remote filesystem drivers remain unsupported even if the operating system does not identify them as remote.

All pending migrations run atomically under `BEGIN IMMEDIATE`. A failed migration rolls back pending schema changes and leaves readiness false so a corrected forward migration can be retried. There are no down migrations. After a successful schema upgrade, operational rollback means restoring a pre-upgrade backup; automated backup and restore tooling is delivered separately.

## HTTP Runtime

The service exposes `GET /health` for process liveness and `GET /ready` for database and migration readiness. Every application HTTP response includes `X-Request-ID`; structured request logs carry the same ID and omit headers, bodies, raw paths, query strings, database paths, and configured secrets.

Errors use a stable JSON envelope:

```json
{
  "error": {
    "code": "invalid_argument",
    "message": "invalid argument",
    "request_id": "00000000000000000000000000000000"
  }
}
```

Request bodies and headers are bounded. Handler deadlines are cooperative and application/database work must honor request contexts. On shutdown, readiness fails first, new connections stop, and in-flight requests receive the configured drain window before forced close.

## Package Boundaries

- `cmd/server`: executable composition only.
- `internal/transport/rest` and `internal/transport/mcp`: protocol mapping.
- `internal/application`: use-case orchestration and transaction boundaries.
- `internal/domain`: transport- and storage-independent rules.
- `internal/repository`: project-scoped persistence interfaces.
- `internal/infrastructure/sqlite`: SQLite implementation.
- `internal/auth`, `internal/extraction`, and `internal/ranking`: focused supporting components.

Transport packages do not execute SQL or implement business rules. Domain packages do not depend on transports, SQLite, token libraries, or model providers.

## Verification

```bash
gofmt -w .
go vet ./...
go test ./...
docker run --rm -v "$PWD:/src" -w /src golang:1.26 go test -race ./...
```

Release binary compilation is intentionally absent from the local workflow. GitHub Actions owns the macOS, Linux, and Windows build matrix.

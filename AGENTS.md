# Engineering Guide

## Architecture

Keep dependency direction explicit:

`transport -> application -> domain -> repository interface -> infrastructure adapter`

- REST, MCP, and CLI are transports over the same application services.
- Protected application and repository methods always receive an authorized project ID.
- Domain packages must not import HTTP, MCP, SQL drivers, token libraries, or provider types.
- SQLite is the only required MVP datastore. External model and embedding providers are optional.
- Episodes are immutable. Corrections use invalidation or supersession.
- Never call an external provider while a SQLite write transaction is open.
- Domain purity is enforced by a test: `internal/domain/architecture_test.go` fails `go test ./...` if any non-test domain file imports `database/sql`, `net/http`, transport or infrastructure packages, SQLite drivers, or provider SDKs.

## Developer Commands

Format and static analysis:

```bash
gofmt -w .
test -z "$(gofmt -l .)"
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.7.0 ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.6.0 ./...
```

Unit and integration tests:

```bash
go test ./...
go test -race ./...
go test -count=1 -covermode=atomic -coverprofile=coverage.out ./...
go tool cover -func=coverage.out
```

Resource-constrained host (serial tests):

```bash
GOMAXPROCS=2 go test -p=1 -count=1 ./...
```

Acceptance harness (serial, writes `artifacts/benchmarks.txt`):

```bash
sh scripts/test-acceptance.sh
```

MCP integration tests:

```bash
sh scripts/test-mcp-integration.sh
```

SQLite is `modernc.org/sqlite` (pure Go); CI builds with `CGO_ENABLED=0` — no C toolchain needed. Heavy LoCoMo/BEAM evaluation is `sh scripts/eval-benchmark.sh` (long running); `scripts/test-acceptance.sh` is the light CI acceptance suite.

Local startup:

```bash
go run ./cmd/server serve -config config.example.json
```

Release binaries for macOS, Linux, and Windows are built only by GitHub Actions. Do not treat a local binary as a release artifact.

## Server Subcommands

The release binary is named `ogm-lm` and supports multiple subcommands (see `cmd/server/main.go`):

- `serve` (default) - start HTTP server
- `migrate` - apply migrations and exit
- `bootstrap` - create initial administrator (requires `MEMORY_BOOTSTRAP_EMAIL` and `MEMORY_BOOTSTRAP_PASSWORD` env vars)
- `mcp` - serve MCP over stdio (requires `MEMORY_MCP_CREDENTIAL` and `MEMORY_MCP_PROJECT_ID` env vars)
- `harness install`, `harness print`, `harness doctor` - configure or diagnose local MCP harness integrations; shortcut `--h <harness>` previews `harness install` — `--apply` requires `OGM_API_KEY` and `OGM_PROJECT_ID` env vars and an already-running engine (the connector never bootstraps admins, projects, keys, or migrations).
- `backup`, `restore`, `integrity`, `checkpoint`, `fts-rebuild`, `vacuum` - database maintenance
- `export`, `import`, `retention` - data lifecycle
- `hold-create`, `hold-list`, `hold-release` - legal holds

Legacy `-migrate` flag is still supported for backward compatibility.

## Testing Rules

Tests must be deterministic and must not require a live model provider or network access.

- Use `t.TempDir` for filesystem state and loopback addresses for HTTP tests.
- Inject clocks, IDs, or randomness when asserting their output.
- SQLite migration fixtures under `internal/infrastructure/sqlite/testdata/previous` must remain an exact, immutable prefix of the current migrations.

## Configuration

Configuration precedence (lowest to highest): built-in defaults → `MEMORY_CONFIG_FILE` env → `-config` flag → individual `MEMORY_*` environment variables.

Use protected environment injection for secrets. Configuration errors identify the setting but intentionally omit configured values.

## Key Paths

| Path | Purpose |
|------|---------|
| `cmd/server/` | Binary entrypoint with all subcommands |
| `internal/application/` | Business logic services |
| `internal/domain/` | Domain types and errors (no external imports) |
| `internal/repository/` | Project-scoped persistence interfaces consumed by application services (implemented under `internal/infrastructure/sqlite/`) |
| `internal/infrastructure/sqlite/` | SQLite adapter, migrations, repositories |
| `internal/transport/rest/`, `internal/transport/mcp/`, `internal/transport/httpruntime/` | REST handlers, MCP server, shared HTTP runtime |
| `internal/runtime/` | Server lifecycle and maintenance orchestration |
| `internal/config/` | Configuration loading and validation |
| `internal/auth/` | Authentication and authorization |
| `scripts/` | Test harness scripts |
| `docs/` | User-facing documentation |

## Docker

Dockerfile uses multi-stage build with Alpine. Container runs as non-root `memory` user. Healthcheck hits `GET /health`.

Named volume `memory-data` retains `/data/memory.db`. Do not run `docker compose down -v` unless intentionally deleting data.

The bundled Compose file is for trusted local devices only. Application authentication is provided but not TLS. Set `MEMORY_ADMIN_SECURE_COOKIES=true` behind HTTPS reverse proxy.

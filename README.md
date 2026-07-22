# OGM Lightweight

OGM Lightweight is the lightweight, single-binary runtime in the
[OpenGraphMemory](https://github.com/ardiannurcahya/open-graph-memory) family.
It is designed for one device or one container and uses a local SQLite
database instead of the multi-service OpenGraphMemory stack.

> [!IMPORTANT]
> The current release provides configuration, SQLite lifecycle and migrations,
> process lifecycle, health checks, authentication, project authorization,
> scoped project API keys, REST APIs, retrieval, graph operations, and MCP over
> Streamable HTTP and stdio. See
> [Agent harness integration](docs/agent-harness.md) before attempting to
> connect an AI client.

## Current Capabilities

| Capability                                  | Status            |
| ------------------------------------------- | ----------------- |
| One Go server process                       | Available         |
| Local SQLite persistence foundation         | Available         |
| Forward-only, checksum-verified migrations  | Available         |
| Docker packaging and persistent volume      | Available (static config validation only in constrained environments) |
| `GET /health` and `GET /ready`              | Available         |
| Graceful shutdown                           | Available         |
| Authentication and project authorization   | Available         |
| Scoped project API keys                     | Available         |
| Episode and structured memory persistence   | Available         |
| REST memory lifecycle API                   | Available         |
| Memory retrieval and ranking                | Available         |
| MCP Streamable HTTP and stdio               | Available         |
| Native backup/restore/integrity CLI          | Available         |
| Versioned project export/import and retention| Available         |
| Minimal server-rendered admin console        | Available         |
| OpenGraphMemory API or schema compatibility | Not provided      |

## Quick Start With Docker

Requirements: Docker Engine and Docker Compose v2.

```bash
git clone https://github.com/ardiannurcahya/ogm-lightweight.git
cd ogm-lightweight
docker compose config --quiet
docker compose up -d --build
```

Verify the process and database:

```bash
curl --fail http://127.0.0.1:8080/health
curl --fail http://127.0.0.1:8080/ready
```

Expected responses:

```json
{"status":"ok"}
{"status":"ready"}
```

Stop without deleting data:

```bash
docker compose down
```

The named volume `memory-data` retains `/data/memory.db`. Do not run
`docker compose down -v` unless you intentionally want to delete that volume.

The bundled Compose file is intended for a trusted local device. OGM
Lightweight provides application authentication but not TLS. Terminate TLS at
a trusted local reverse proxy before exposing the service beyond the device.
Its loopback HTTP configuration sets `MEMORY_ADMIN_SECURE_COOKIES=false` so the
admin console works locally; production HTTPS deployments must set it to
`true`.

## Run From Source

Requirements: Go 1.26 or newer.

```bash
git clone https://github.com/ardiannurcahya/ogm-lightweight.git
cd ogm-lightweight
go run ./cmd/server serve -config config.example.json
```

The example configuration listens on `127.0.0.1:8080` and writes `memory.db`
in the current working directory. Use an absolute database path for a
persistent installation.

Run database migrations without starting the server with:

```bash
go run ./cmd/server migrate -config config.example.json
```

Run MCP over stdio without opening a listener. Inject credentials through the
environment, never argv:

```bash
MEMORY_MCP_CREDENTIAL='<project-api-key-or-access-token>' \
MEMORY_MCP_PROJECT_ID='<project-id>' \
go run ./cmd/server mcp -config config.example.json
```

The HTTP server exposes authenticated MCP at `POST /mcp`; initialize returns a
`Mcp-Session-Id`. See [Agent harness integration](docs/agent-harness.md) for
client configurations and supported protocol limitations.

For compatibility, omitting `serve` and using the legacy `-migrate` flag remain
supported.

## Install A Prebuilt Binary

Tagged releases can publish archives for Linux, macOS, and Windows on the
[Releases page](https://github.com/ardiannurcahya/ogm-lightweight/releases).
Do not assume an archive exists for an unreleased version. Verify every
download against the release's `SHA256SUMS` file before running it.

See [Install OGM Lightweight](docs/installation.md) for architecture selection,
checksum verification, recommended paths, and platform-specific commands.

## Configuration

Configuration precedence, from lowest to highest, is:

1. Built-in defaults.
2. The JSON file selected by `MEMORY_CONFIG_FILE`.
3. The JSON file selected by `-config`, when supplied.
4. Individual `MEMORY_*` environment variables.

Use protected environment injection for secrets. Configuration errors identify
the setting but intentionally omit configured values.

See [Configuration reference](docs/configuration.md) for active and reserved
settings. Some fields are accepted for forward compatibility but are not yet
wired to runtime features.

## Documentation

- [Documentation index](docs/index.md)
- [Getting started](docs/getting-started.md)
- [Installation on Linux, macOS, Windows, and Docker](docs/installation.md)
- [Configuration reference](docs/configuration.md)
- [Running and operating the service](docs/operations.md)
- [Agent harness integration status](docs/agent-harness.md)
- [Troubleshooting](docs/troubleshooting.md)
- [HTTP runtime contract](docs/http-runtime.md)
- [OpenAPI contract](docs/openapi.json)

Memory mutation requests use project-scoped idempotency keys. Privileged
hard-delete has documented SQLite physical-erasure limitations; see
[Running and operating the service](docs/operations.md).

## Relationship To OpenGraphMemory

[OpenGraphMemory](https://github.com/ardiannurcahya/open-graph-memory) is the
full graph platform with a different architecture and product surface. OGM
Lightweight targets a smaller single-device footprint. It is not currently a
drop-in replacement and does not claim API, storage, SDK, or schema
compatibility with OpenGraphMemory.

## Development Verification

See [CONTRIBUTING.md](CONTRIBUTING.md) for the complete CI-equivalent workflow,
test fixture rules, and architecture requirements.

The release acceptance harness is `scripts/test-acceptance.sh`. It runs serial
low-resource tests and writes repeatable benchmark output to
`artifacts/benchmarks.txt`; `/artifacts` is ignored because local benchmark output is generated evidence, and local benchmark thresholds are intentionally not
gates because host load varies. Cross-platform binaries and Docker images are
built only in CI. A constrained VPS must use native tests and
`docker compose config --quiet` only, never Docker build/up/image operations.

```bash
test -z "$(gofmt -l .)"
go vet ./...
go test ./...
```

Race tests require a Go environment with race-detector support:

```bash
go test -race ./...
```

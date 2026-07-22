# OGM Lightweight

OGM Lightweight is the lightweight, single-binary runtime in the
[OpenGraphMemory](https://github.com/ardiannurcahya/open-graph-memory) family.
It is designed for one device or one container and uses a local SQLite
database instead of the multi-service OpenGraphMemory stack.

> [!IMPORTANT]
> The current foundation release provides configuration, SQLite lifecycle and
> migrations, process lifecycle, and HTTP health checks. Memory store/recall,
> graph operations, authentication, REST memory APIs, and MCP agent-harness
> integration are not available yet. See
> [Agent harness integration](docs/agent-harness.md) before attempting to
> connect an AI client.

## Current Capabilities

| Capability                                  | Status            |
| ------------------------------------------- | ----------------- |
| One Go server process                       | Available         |
| Local SQLite persistence foundation         | Available         |
| Forward-only, checksum-verified migrations  | Available         |
| Docker packaging and persistent volume      | Available         |
| `GET /health` and `GET /ready`              | Available         |
| Graceful shutdown                           | Available         |
| Memory store and recall                     | Not available yet |
| REST memory API                             | Not available yet |
| MCP and agent-harness integration           | Not available yet |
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
Lightweight does not currently provide authentication or TLS. Do not expose
port 8080 to an untrusted network.

## Run From Source

Requirements: Go 1.26 or newer.

```bash
git clone https://github.com/ardiannurcahya/ogm-lightweight.git
cd ogm-lightweight
go run ./cmd/server -config config.example.json
```

The example configuration listens on `127.0.0.1:8080` and writes `memory.db`
in the current working directory. Use an absolute database path for a
persistent installation.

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

## Relationship To OpenGraphMemory

[OpenGraphMemory](https://github.com/ardiannurcahya/open-graph-memory) is the
full graph platform with a different architecture and product surface. OGM
Lightweight targets a smaller single-device footprint. It is not currently a
drop-in replacement and does not claim API, storage, SDK, or schema
compatibility with OpenGraphMemory.

## Development Verification

```bash
gofmt -w .
go vet ./...
go test ./...
```

Race tests require a Go environment with race-detector support:

```bash
go test -race ./...
```

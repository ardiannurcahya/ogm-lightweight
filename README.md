<div align="center">

# OGM Lightweight

**Persistent memory service for AI coding agents**

A lightweight, single-binary runtime in the [OpenGraphMemory](https://github.com/ardiannurcahya/open-graph-memory) family.

[![Go Version](https://img.shields.io/badge/go-1.26+-00ADD8?style=flat&logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Docker](https://img.shields.io/badge/docker-ready-2496ED?style=flat&logo=docker)](Dockerfile)
[![Release](https://img.shields.io/github/v/release/ardiannurcahya/ogm-lightweight)](https://github.com/ardiannurcahya/ogm-lightweight/releases)

[Getting Started](#quick-start) | [Documentation](#documentation) | [Contributing](CONTRIBUTING.md)

</div>

---

## Overview

OGM Lightweight is a **persistent memory service for AI coding agents**. It stores, retrieves, and manages knowledge that agents accumulate across sessions — bug investigations, architecture decisions, troubleshooting history, and codebase context.

Designed for **one device or one container** using a local SQLite database instead of the multi-service OpenGraphMemory stack.

### Key Features

| Feature | Description |
|---------|-------------|
| Single Binary | One Go server process, no external dependencies |
| SQLite Persistence | Local database with forward-only migrations |
| Memory Lifecycle | Store, retrieve, and manage agent knowledge |
| MCP Integration | Streamable HTTP and stdio protocol support |
| Project Scoping | Multi-agent support with project-scoped API keys |
| Docker Ready | Containerized deployment with persistent volumes |
| Admin Console | Minimal server-rendered management interface |
| Backup & Restore | Native CLI tools for data lifecycle management |

### What It's For

- **AI Agent Memory** — Agents call `memory_observe` to store evidence, `memory_commit` to save conclusions, and `memory_recall` to find relevant knowledge
- **Personal Knowledge Base** — Search troubleshooting history, configuration decisions, and bug investigations
- **Temporal Knowledge Graph** — Track relationships between repositories, files, symbols, and dependencies
- **Compliance & Legal Hold** — Preserve evidence with configurable retention policies

### What It's Not

- Not a vector database — uses exact match, FTS5, and graph traversal
- Not for high-throughput — SQLite single-writer, 4-connection pool
- Not for multi-server — one binary, one SQLite file, no horizontal scaling
- Not for large-scale data — optimized for ~100K memories

## Quick Start

### With Docker

```bash
git clone https://github.com/ardiannurcahya/ogm-lightweight.git
cd ogm-lightweight
docker compose up -d --build
```

Verify it's running:

```bash
curl --fail http://127.0.0.1:8080/health
# Expected: {"status":"ok"}
```

### From Source

```bash
git clone https://github.com/ardiannurcahya/ogm-lightweight.git
cd ogm-lightweight
go run ./cmd/server serve -config config.example.json
```

### Install Prebuilt Binary

Download from the [Releases page](https://github.com/ardiannurcahya/ogm-lightweight/releases). Verify downloads against the release's `SHA256SUMS` file.

See [Installation Guide](docs/installation.md) for platform-specific instructions.

## Usage Example

```
Agent A finds: "SQLITE_BUSY in checkout caused by writer contention,
solution: bounded retry in transaction.go"
→ memory_commit → stored permanently

Weeks later, Agent B encounters similar error
→ memory_recall("SQLITE_BUSY") → finds previous solution
```

## Data Model

| Concept | Description |
|---------|-------------|
| **Episode** | Immutable raw observation (error log, command output, code change) |
| **Memory** | Durable conclusion with type, confidence, status, and version history |
| **Entity** | Named thing in the codebase with temporal versions |
| **Relation** | Typed connection between entities |
| **Trait** | Scoped knowledge attached to a memory |
| **Ontology** | Registry of allowed entity types and relation predicates |

## Documentation

- [Getting Started](docs/getting-started.md)
- [Installation Guide](docs/installation.md)
- [Configuration Reference](docs/configuration.md)
- [Operations Guide](docs/operations.md)
- [Agent Harness Integration](docs/agent-harness.md)
- [HTTP Runtime Contract](docs/http-runtime.md)
- [Troubleshooting](docs/troubleshooting.md)
- [OpenAPI Specification](docs/openapi.json)

## Contributing

Contributions are welcome! Please read our [Contributing Guide](CONTRIBUTING.md) before submitting a pull request.

```bash
# Run tests
go test ./...

# Run linters
go vet ./...
test -z "$(gofmt -l .)"

# Run race tests
go test -race ./...
```

## Relationship to OpenGraphMemory

[OpenGraphMemory](https://github.com/ardiannurcahya/open-graph-memory) is the full graph platform with a different architecture and product surface. OGM Lightweight targets a smaller single-device footprint and does not claim API, storage, SDK, or schema compatibility with OpenGraphMemory.

## License

This project is licensed under the MIT License — see the [LICENSE](LICENSE) file for details.

## Acknowledgments

Built as part of the [OpenGraphMemory](https://github.com/ardiannurcahya/open-graph-memory) ecosystem for AI agent memory management.

---

<div align="center">

**[Documentation](docs/index.md)** | **[Report Bug](https://github.com/ardiannurcahya/ogm-lightweight/issues)** | **[Request Feature](https://github.com/ardiannurcahya/ogm-lightweight/issues)**

</div>
// Automated Webhook Verification Test

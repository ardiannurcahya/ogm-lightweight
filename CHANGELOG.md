# Changelog

## Unreleased

- Added OpenCode 1.18+ MCP initialization compatibility for client protocol
  `2025-11-25` while negotiating the implemented `2025-03-26` server version.
- Accepted optional MCP `_meta` tool-call metadata and normalized successful
  `structuredContent` to an object for strict clients.
- Hardened harness installation with a dedicated `auto_migrate=false` stdio
  config, absolute database paths, protected env loading, and shell-safe values.
- Expanded the generated `ogm-memory` skill with typed-content contracts,
  idempotency guidance, provenance workflow, cleanup, and safety rules.
- Added actionable diagnostics for HTTP/stdio database lock conflicts and
  regression tests for current OpenCode wire payloads and installer output.

All notable changes to OGM Lightweight are documented in this file.

This project follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html). While the project is pre-1.0, minor versions may include API, CLI, MCP, configuration, or storage changes that require operator review.

## [Unreleased]

## [0.1.1] - 2026-08-04

### Fixed

- Added rate-limited password login for REST and admin console (per-account and per-IP token buckets, generic 429 responses).
- Bounded MCP session request-ID tracking; duplicates are rejected only while outstanding and IDs are released when requests complete.
- Validated archive import; non-object memory and episode JSON is now rejected while export stays lenient with a warning.
- Recall no longer silently degrades on corrupt stored JSON (warn and continue).
- Logged previously swallowed best-effort security writes (audit records, API-key touch, refresh revocation, admin logout).
- Added best-effort rollback after a failed COMMIT and bounded SQLite connection lifetime.
- Surfaced WAL checkpoint results on hard delete when physical erasure may be incomplete.
- Made response encoding and template rendering failure-safe with logging.
- Panic recovery now logs the panic value and closes connections on partial writes.
- Retention now purges aged stale memories.
- Extraction deduplication calls external providers only on genuine not-found errors.
- Restore and vacuum now reject a missing apply flag at the runtime layer.
- Token-bucket refills are robust to backward clock jumps.

### Changed

- Startup logs a warning when migrations are pending and auto-migrate is disabled.
- Admin logout surfaces server-side session revocation failure while still clearing cookies.
- Login rate-limit tier is stricter than the general API-key tier.

### Verified

- go vet ./...
- go test ./... (173 tests passing on the verification host, 5 pre-existing Windows-only environment failures outside these changes).
- gofmt clean on all files modified by this release.
- go test -race ./... and sh scripts/test-acceptance.sh confirmed by CI on Linux.

## [0.1.0] - 2026-08-02

### Added

- Added the `ogm-lm` release binary name for Linux, macOS, Windows, and Docker images.
- Added native one-line harness connector commands:
  - `ogm-lm --h <harness>`
  - `ogm-lm harness install --harness <name>`
  - `ogm-lm harness print --harness <name>`
  - `ogm-lm harness doctor --harness <name>`
- Added harness connector engine modes: `binary`, `docker`, `script`, and `http`.
- Added MCP connector generation for OpenCode, Claude Code, Hermes, stdio, and Streamable HTTP endpoints.
- Added local `ogm-memory` skill/policy installation for supported harnesses.
- Added benchmark and evaluation coverage for retrieval metrics, LoCoMo-style evaluation, BEAM-like technical memory evaluation, and recall/commit/observe performance.
- Added native MCP stdio and Streamable HTTP memory tools for agent harnesses.
- Added project-scoped authentication, scoped API keys, REST memory APIs, graph operations, backup/restore/integrity, retention, legal holds, and a minimal admin console.

### Changed

- Renamed packaged release artifacts to include `ogm-lm`; Docker keeps an `ogm-lightweight` symlink for compatibility.
- Clarified the engine-first harness connector model: the connector installs MCP config, env references, and skill policy for an existing engine; it does not bootstrap admins, create projects, create API keys, migrate databases, or start the engine.
- Updated documentation for MVP capabilities, operational commands, agent harness integration, and release binary usage.

### Fixed

- Fixed CLI and MCP configuration handling.
- Fixed recall and mutation behavior in SQLite-backed memory flows.
- Fixed admin credential workflows.
- Fixed FTS token handling for identifiers containing underscores.
- Fixed security, JSON schema, runtime, and transport edge cases found during MVP audit.

### Verified

- `go test ./...`
- Harness connector print smoke test.
- Harness connector apply smoke test with placeholder environment values in a temporary config home.

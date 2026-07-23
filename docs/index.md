# OGM Lightweight Documentation

This documentation applies to the current OGM Lightweight foundation release.
It describes only behavior implemented by the server executable.

## Start Here

- [Getting started](getting-started.md): run a local instance and verify it.
- [Installation](installation.md): install on Linux, macOS, Windows, or Docker.
- [Configuration](configuration.md): configure the listener, SQLite, logging,
  limits, and timeouts.

## Operate OGM Lightweight

- [Operations](operations.md): migration, startup, shutdown, logs, backup,
  restore, and upgrade.
- [Troubleshooting](troubleshooting.md): diagnose common startup, database,
  networking, and container problems.
- [HTTP runtime contract](http-runtime.md): exact health, readiness, request ID,
  timeout, and error behavior.
- The server-rendered `/admin` console provides secure-cookie login and minimal
  project, membership, and one-time API-key administration. Use the native CLI
  for database maintenance and project portability.

## Connect An Agent

- [Agent harness integration](agent-harness.md): MCP and REST configuration for
  OpenCode, Claude Code, and Hermes.

OGM Lightweight exposes six MCP tools (`memory_recall`, `memory_observe`,
`memory_commit`, `memory_feedback`, `memory_forget`, `memory_inspect`) over
Streamable HTTP and stdio. REST endpoints are also available for direct
integration. See the agent harness guide for transport limitations and client
configuration.

## Product Scope

OGM Lightweight is the single-binary, SQLite-based member of the
[OpenGraphMemory](https://github.com/ardiannurcahya/open-graph-memory) family.
The two repositories have different runtime architectures. No API, database,
or SDK compatibility is currently promised.

## Resource Requirements

| Profile | RAM | Use case |
|---------|-----|----------|
| Idle, fresh install | ~30-50 MB | Single user, <100 memories |
| Normal use | ~50-100 MB | 1-2 agents, <1000 memories, 1-2 MCP sessions |
| Moderate | ~100-200 MB | 10K memories, extraction active, several sessions |
| Heavy | ~200-500 MB | 100K memories, high concurrency |

CPU requirements are low for normal use. Login (Argon2id) is the most
CPU-intensive operation at ~64 MiB memory and 3 iterations per hash. A 2-vCPU
VPS with 2 GB RAM handles typical single-developer workloads comfortably.
Database size is approximately 1-5 MB per 1000 memories including FTS indexes.

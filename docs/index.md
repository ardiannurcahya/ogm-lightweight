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

- [Agent harness integration](agent-harness.md): current integration status and
  the release criteria for MCP or REST-based harness support.

The current release cannot store or recall agent memory and does not expose an
MCP server. Health endpoints are operational checks, not an agent API.

## Product Scope

OGM Lightweight is the single-binary, SQLite-based member of the
[OpenGraphMemory](https://github.com/ardiannurcahya/open-graph-memory) family.
The two repositories have different runtime architectures. No API, database,
or SDK compatibility is currently promised.

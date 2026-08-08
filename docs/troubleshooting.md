# Troubleshooting

## OpenCode Reports `invalid params` During MCP Connection

OpenCode 1.18+ initializes with MCP protocol `2025-11-25` and may include
`_meta` on tool calls. Use a build that accepts this client version and tool
metadata. `opencode mcp list` must show the OGM connector as `connected`.

## MCP Stdio Stops While The HTTP Service Is Active

If both processes use a config with `database.auto_migrate=true`, each attempts
to coordinate migration and the stdio process can fail with a database-in-use
error. Keep automatic migration on the long-running HTTP service and use a
dedicated stdio config with the same absolute database path and
`auto_migrate=false`. `ogm-lm harness install --harness opencode --apply`
generates this layout automatically.

If the HTTP service cannot restart after replacing a connector, stop any stale
`ogm-lm mcp` child process that still references the old migration-enabled
config, then restart the service. Current CLI builds report this lock conflict
explicitly instead of only logging a generic server failure.

## Tool Succeeds Server-Side But OpenCode Rejects The Response

MCP `structuredContent` must be an object. Current builds wrap array-valued
results as `{ "result": [...] }`. An empty `memory_recall` result is successful;
it does not indicate a transport or authorization failure.

## `memory_commit` Returns `invalid_argument`

Typed content is strict. Use only the fields documented in the tool schema and
installed `ogm-memory` skill. For example, a `fact` accepts `subject`, `value`,
and optional `unit`; arbitrary fields such as `scope` are rejected. Store raw
evidence with `memory_observe`, then reference the returned episode ID from
`memory_commit`.

## The Process Does Not Start

Run the executable in a terminal or inspect process-manager/container logs.
Configuration failures name the invalid setting but intentionally do not print
its value.

Common causes:

- The JSON file does not exist or cannot be read.
- JSON contains an unknown field, `null`, multiple values, or an invalid
  duration.
- The database parent directory does not exist.
- The service user cannot write to the data directory.
- The configured port is already in use.
- The database is on an unsupported network filesystem.

## `database.path parent directory must exist`

OGM Lightweight creates the SQLite file but not its parent directories. Create
the complete directory first, then grant write permission to the account that
runs the service.

Use an absolute path. Relative paths are resolved from the process working
directory, which often changes under systemd, launchd, Task Scheduler, or a
container.

## The Filesystem Is Rejected

Move the database to a fixed local disk. Network shares, NAS mounts, mapped
remote drives, and common NFS/SMB/AFP/WebDAV/Ceph/AFS filesystems are rejected
when detected and remain unsupported even if a platform cannot detect them.

## The Port Is Already In Use

Choose another loopback port in `server.address`, for example
`127.0.0.1:8081`, then use the same port for health checks. Do not change only
the Docker host port and assume the container's internal healthcheck changed.

## `/health` Returns `200` But `/ready` Returns `503`

The HTTP process is alive but the service is not ready. Likely reasons:

- Automatic migration is disabled and `-migrate` has not run.
- SQLite cannot be reached.
- Migration history is missing, non-contiguous, changed, or newer than the
  executable.
- An integrity check failed.
- The process is draining during shutdown.

Run the migration command with the exact same configuration and database path:

```bash
ogm-lightweight -config /absolute/path/config.json -migrate
```

Do not edit applied migration files or the `schema_migrations` table manually.

## Docker Data Disappeared

Check whether the named volume still exists:

```bash
docker volume ls
docker compose ps -a
```

`docker compose down` preserves data. `docker compose down -v` deletes the
named volume intentionally. A container started without the expected volume
will use a different writable layer and will not see the previous database.

## Docker Bind Mount Has Permission Errors

The image runs as a non-root `memory` user. Prefer the bundled named volume. If
using a host bind mount, ensure the mounted directory is writable by the
container account without changing the container to root.

## macOS Or Windows Blocks The Binary

Release checksums verify archive contents, but the project does not currently
promise code signing or notarization. Verify `SHA256SUMS`, then approve only
the specific downloaded binary through the operating system UI. Do not disable
Gatekeeper or SmartScreen globally.

## The Agent Harness Cannot Connect

Check that the MCP credential and project ID are set correctly. For stdio,
verify `MEMORY_MCP_CREDENTIAL` and `MEMORY_MCP_PROJECT_ID` environment
variables. For HTTP, verify the `Authorization: Bearer` header and
`Mcp-Session-Id` flow. The server must be ready (`/ready` returns 200) before
MCP sessions can be established.

Common causes:

- The API key has been revoked or expired.
- The project ID does not match the API key's bound project.
- The server is not ready (migration pending or database unreachable).
- The client sends `Accept: text/event-stream` without `application/json`;
  the server requires `application/json` in the Accept header.

See [Agent harness integration](agent-harness.md) for client configuration and
supported protocol limitations.

## Logs Do Not Contain The Underlying Error Or Path

This is intentional. Public errors and structured logs omit configured values,
database paths, SQL, wrapped causes, request bodies, headers, and panic values.
Use the setting name, exit code, readiness state, permissions, and direct
filesystem/database inspection for diagnosis.

## Collect Safe Diagnostics

When reporting a problem, include:

- OGM Lightweight release or Git commit.
- Operating system and CPU architecture.
- Installation method: binary, Docker, or source.
- Exit code and sanitized log event.
- `/health` and `/ready` status codes.
- Whether the database is on a local disk.
- Whether automatic migration is enabled.

Do not include API keys, signing keys, full configuration files, authorization
headers, private request data, or database contents.

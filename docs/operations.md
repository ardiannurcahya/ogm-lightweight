# Running And Operating OGM Lightweight

OGM Lightweight is designed for one process using one SQLite database on a
fixed local filesystem.

## Startup Sequence

For automatic migration, set `database.auto_migrate` to `true` and start the
service normally:

```bash
ogm-lightweight serve -config /absolute/path/config.json
```

For controlled production migration, set `database.auto_migrate` to `false`:

```bash
ogm-lightweight migrate -config /absolute/path/config.json
ogm-lightweight serve -config /absolute/path/config.json
```

The service can remain live but not ready while migrations are pending, but
`migrate` is exclusive and refuses to run until every serving/MCP process exits.
The legacy forms without `serve` and with `-migrate` remain supported for
existing scripts.

## Secure Initial Setup

There is no HTTP bootstrap endpoint. Stop the server and run the operator-only
`bootstrap` command once, supplying credentials through protected environment
injection rather than command arguments:

```bash
MEMORY_BOOTSTRAP_EMAIL='owner@example.com' \
MEMORY_BOOTSTRAP_PASSWORD='a unique password of at least 12 bytes' \
ogm-lightweight bootstrap -config /absolute/path/config.json
```

Unset both variables after the command. The command applies pending migrations,
atomically refuses to run when any user already exists, stores only an Argon2id
password hash, and never prints credential values. Do not place these variables
in a checked-in file, shell history, process arguments, or long-lived service
configuration. Start `serve` only after bootstrap succeeds.

## API Key Rate Limiting

API key token buckets are process-local, which is intentional for the
single-binary MVP and avoids SQLite write contention. Restarting the process
resets buckets; revoked-key buckets are removed immediately, and idle buckets
are removed by bounded periodic cleanup. Deployments requiring multiple server
processes need a separate distributed limiter before scaling out.

## MCP Reverse Proxy Safety

Keep MCP on loopback unless remote access is required. For remote browser-based
clients, terminate TLS at a trusted reverse proxy and configure each exact
public origin in `mcp.allowed_origins`, including its scheme and non-default
port. The proxy must preserve the client `Origin` header, reject malformed or
multiple Origin values, and must not derive it from untrusted `Forwarded` or
`X-Forwarded-*` headers. Do not add the proxy's internal origin as a workaround
and do not use wildcard origin matching.

Non-browser MCP clients should omit `Origin`. All clients still require bearer
authentication; origin validation is an additional DNS-rebinding/browser
boundary, not authentication or TLS.

## Health And Readiness

```bash
curl --fail http://127.0.0.1:8080/health
curl --fail http://127.0.0.1:8080/ready
```

- `/health` is liveness. It confirms the HTTP process is serving.
- `/ready` is readiness. It checks draining state, SQLite connectivity,
  migration state, and initial integrity.

Use `/health` for process restart decisions and `/ready` for traffic admission.
No metrics endpoint is available in the current release.

## Logs

Logs are structured JSON on standard output. OGM Lightweight intentionally
omits request headers, bodies, raw paths, query strings, configured values,
database paths, and internal error causes.

Docker:

```bash
docker compose logs --follow memory
```

Native installations should use the operating system's process manager to
capture standard output. HTTP application logs include the same
`X-Request-ID` returned to the client.

## Graceful Shutdown

Send an interrupt or `SIGTERM`. On shutdown, OGM Lightweight:

1. Marks readiness as failed.
2. Stops accepting new connections.
3. Gives in-flight requests the configured shutdown window.
4. Force-closes remaining requests if the window expires.
5. Cancels active MCP calls and deletes all in-memory MCP sessions.

Docker uses `SIGTERM`. The bundled Compose configuration gives the process 20
seconds, which is longer than the default 15-second application shutdown
timeout.

## Filesystem And Instance Boundaries

- Use an absolute database path.
- Create the parent directory before startup.
- Ensure the service user owns or can write to the data directory.
- Keep the database on a fixed local filesystem.
- Do not use NFS, SMB, AFP, WebDAV, Ceph, AFS, mapped network drives, or a
  cloud-synchronized folder.
- Serving and MCP processes use shared operation locks. Online-safe backup,
  integrity, checkpoint, and export may coexist with them. Migration,
  bootstrap, restore, vacuum, import, FTS rebuild, and retention are exclusive
  and refuse to start while any service or maintenance process holds the lock.

SQLite may create `memory.db-wal` and `memory.db-shm` beside the main file.
Treat the entire data directory as one operational unit.

The database file is forced to mode `0600`. Keep its parent directory private
so SQLite sidecars are not exposed through directory permissions. Hard-delete
is privileged and removes the complete memory lineage, feedback, references,
relationships, mutation records, and history from the logical database.

SQLite `secure_delete` and WAL truncation reduce recoverable remnants, but this
is not cryptographic erasure. Backups, filesystem snapshots, copy-on-write
storage, and wear-levelled media may retain old bytes. Stop the service and run
`VACUUM` during a planned maintenance window when page compaction is required.
All currently registered REST write paths pass memory, episode, entity, and
graph evidence text through the application redactor before persistence or
response. Redaction is pattern-based rather than a confidentiality boundary:
it cannot recognize every secret format, encoded payload, or domain-specific
credential. Redact sensitive material before submission and apply equivalent
sanitization to any future transport before registering it.

## Backup, Restore, And Maintenance

The native CLI is the supported maintenance interface. It does not require a
Node toolchain or a running container:

```bash
ogm-lightweight backup -out /secure/backups/memory-2026-07-23.db -config /etc/ogm/config.json
ogm-lightweight integrity -config /etc/ogm/config.json
ogm-lightweight checkpoint -config /etc/ogm/config.json
ogm-lightweight fts-rebuild -config /etc/ogm/config.json
ogm-lightweight vacuum -config /etc/ogm/config.json
```

`backup` uses SQLite `VACUUM INTO`, which creates a consistent standalone
snapshot while the service is online. The destination must not already exist,
is created with mode `0600`, and must be stored outside the active data
directory. `checkpoint` is online-safe; `vacuum` requires a planned
maintenance window because it obtains an exclusive SQLite lock.

Restore is explicitly stopped-only. Stop all processes using the database,
confirm the process exited, then run:

```bash
ogm-lightweight restore -from /secure/backups/memory-2026-07-23.db -config /etc/ogm/config.json
```

The source is opened separately, migrated only when requested by the command's
validation path, checked for page and foreign-key integrity, and checked for
readiness before installation. The current database is renamed to
`<database>.pre-restore`; resolve that safety copy only after `/health` and
`/ready` pass. Never copy only a live main file by hand.

## Project Portability And Retention

Exports are deterministic, versioned JSON archives. They contain project
security metadata that is safe to carry, members that match local users,
episodes, memories, provenance, graph, FTS source data, traits, and audit data.
Password hashes, refresh-token hashes, API-key hashes, raw API-key secrets, and
provider credentials are excluded. API-key metadata is informational and keys
must be recreated after import.

```bash
ogm-lightweight export -project PROJECT_ID -out project.json -config /etc/ogm/config.json
ogm-lightweight import -in project.json -owner admin@example.com -config /etc/ogm/config.json
ogm-lightweight import -in project.json -owner admin@example.com -project NEW_ID -apply -config /etc/ogm/config.json
ogm-lightweight retention -older-than 365d -config /etc/ogm/config.json
ogm-lightweight retention -older-than 365d -apply -config /etc/ogm/config.json
```

Import validates format, schema, ownership, and foreign keys in one
transaction. Without `-apply` it is a dry run and rolls back. Retention is also
dry-run by default, only considers terminal inactive memories and graph
entities, never removes audit rows, and records an audit event when applied.
Legal holds are enforced by application and repository transaction boundaries.
A project hold protects all project content; memory holds protect the complete
memory lineage and linked entities; entity holds protect the entity, adjacent
graph context, and linked memories. Hard delete, destructive memory status and
feedback, entity merge/split, destructive trait transitions, evidence-link
replacement, and retention fail or skip rather than altering held context.

Creating or releasing a hold intentionally requires both instance-global admin
status and the `owner` role in that project. This dual-control policy applies to
the JSON API, admin console, and CLI. Listing requires project read access in
the JSON API; the operator CLI also requires the email of an active global
administrator who owns the project:

```bash
ogm-lightweight hold-create -project PROJECT_ID -owner owner@example.com -resource-type memory -resource-id MEMORY_ID -reason 'case 123' -config /etc/ogm/config.json
ogm-lightweight hold-list -project PROJECT_ID -owner owner@example.com -config /etc/ogm/config.json
ogm-lightweight hold-release -project PROJECT_ID -owner owner@example.com -hold HOLD_ID -config /etc/ogm/config.json
```

Contractual schedules and external backup copies remain operator
responsibilities; no command can infer them.

## Upgrade

Migrations are forward-only and checksum-verified. There are no down
migrations.

1. Read release notes and configuration changes.
2. Back up the stopped instance.
3. Verify the new archive or image.
4. Run the new binary with `migrate` when automatic migration is disabled.
5. Start the new version.
6. Verify `/health` and `/ready`.

If a schema upgrade must be rolled back, restore both the previous binary and
the pre-upgrade database backup. Replacing only the binary may fail when the
database schema is newer than the service.

## Persistent Startup

Use an operating-system process manager rather than leaving the service in an
interactive terminal. A production unit must use:

- Absolute binary, configuration, and database paths.
- A dedicated unprivileged account where practical.
- Automatic restart on unexpected failure.
- Standard-output log capture.
- A graceful `SIGTERM` stop.

Platform-specific service definitions should be tested on the exact supported
OS release before distribution. The current repository does not install a
native systemd unit, launchd plist, or Windows service automatically.

Docker users can add `restart: unless-stopped` to the service in a local
Compose override after verifying that migration and failure behavior match
their operational policy.

## Uninstall

Stop the service, remove the executable or container, and remove service-manager
configuration. Preserve the data directory unless deletion is intentional.

For Docker, `docker compose down` preserves the named volume. The following is
destructive and permanently removes the Compose volume:

```bash
docker compose down -v
```

# Running And Operating OGM Lightweight

OGM Lightweight is designed for one process using one SQLite database on a
fixed local filesystem.

## Startup Sequence

For automatic migration, set `database.auto_migrate` to `true` and start the
service normally:

```bash
ogm-lightweight -config /absolute/path/config.json
```

For controlled production migration, set `database.auto_migrate` to `false`:

```bash
ogm-lightweight -config /absolute/path/config.json -migrate
ogm-lightweight -config /absolute/path/config.json
```

The service can remain live but not ready while migrations are pending.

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
- Do not run multiple OGM Lightweight processes or containers against the same
  SQLite file.

SQLite may create `memory.db-wal` and `memory.db-shm` beside the main file.
Treat the entire data directory as one operational unit.

## Offline Backup

The current release has no online backup command. Use an offline procedure:

1. Stop OGM Lightweight cleanly.
2. Confirm the process or container has exited.
3. Copy the entire data directory, including any SQLite sidecar files.
4. Record the OGM Lightweight release version with the backup.
5. Store the backup outside the device's active data directory.

Docker named-volume backup should also be performed while the service is
stopped. Do not copy only `memory.db` from a running instance because committed
data may still be represented in the WAL.

## Restore

1. Stop OGM Lightweight.
2. Preserve the current data directory until restore verification succeeds.
3. Restore the complete backed-up data directory.
4. Correct ownership and permissions for the service user.
5. Start the same or a compatible OGM Lightweight version.
6. Verify `/health` and `/ready`.

Practice restore on a disposable instance before relying on a backup strategy.

## Upgrade

Migrations are forward-only and checksum-verified. There are no down
migrations.

1. Read release notes and configuration changes.
2. Back up the stopped instance.
3. Verify the new archive or image.
4. Run the new binary with `-migrate` when automatic migration is disabled.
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

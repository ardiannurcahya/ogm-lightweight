# Configuration Reference

OGM Lightweight starts from safe local defaults and can load a JSON file plus
individual environment overrides.

## Precedence

From lowest to highest priority:

1. Built-in defaults.
2. JSON selected by `MEMORY_CONFIG_FILE`.
3. JSON selected by the `-config` command-line flag. This selects the file in
   place of `MEMORY_CONFIG_FILE`.
4. Individual `MEMORY_*` environment variables.

Unknown JSON fields, `null`, multiple JSON values, malformed values, and files
larger than 1 MiB are rejected. Durations use Go syntax such as `30s`, `15m`,
or `24h`.

## Minimal Native Configuration

Use absolute paths for persistent installations:

```json
{
  "server": {
    "address": "127.0.0.1:8080"
  },
  "admin": {
    "secure_cookies": true
  },
  "database": {
    "path": "/absolute/path/to/ogm-lightweight/memory.db",
    "auto_migrate": true
  },
  "log": {
    "level": "info"
  }
}
```

OGM Lightweight creates the database file, not its parent directory. Create
the parent first and ensure the service user can write to it.

## Active Settings

These settings affect observable behavior in the current server:

<!-- markdownlint-disable MD013 -->

| JSON setting                 | Environment variable                | Default          |
| ---------------------------- | ----------------------------------- | ---------------- |
| `server.address`             | `MEMORY_SERVER_ADDRESS`             | `127.0.0.1:8080` |
| `server.max_header_bytes`    | `MEMORY_SERVER_MAX_HEADER_BYTES`    | `1048576`        |
| `server.max_body_bytes`      | `MEMORY_SERVER_MAX_BODY_BYTES`      | `1048576`        |
| `server.read_header_timeout` | `MEMORY_SERVER_READ_HEADER_TIMEOUT` | `5s`             |
| `server.read_timeout`        | `MEMORY_SERVER_READ_TIMEOUT`        | `15s`            |
| `server.write_timeout`       | `MEMORY_SERVER_WRITE_TIMEOUT`       | `35s`            |
| `server.idle_timeout`        | `MEMORY_SERVER_IDLE_TIMEOUT`        | `60s`            |
| `server.request_timeout`     | `MEMORY_SERVER_REQUEST_TIMEOUT`     | `30s`            |
| `server.shutdown_timeout`    | `MEMORY_SERVER_SHUTDOWN_TIMEOUT`    | `15s`            |
| `admin.secure_cookies`       | `MEMORY_ADMIN_SECURE_COOKIES`       | `false`          |
| `mcp.allowed_origins`        | `MEMORY_MCP_ALLOWED_ORIGINS`        | `[]`             |
| `mcp.session_ttl`            | `MEMORY_MCP_SESSION_TTL`            | `30m`            |
| `mcp.max_sessions`           | `MEMORY_MCP_MAX_SESSIONS`           | `1000`           |
| `mcp.max_batch_size`         | `MEMORY_MCP_MAX_BATCH_SIZE`         | `20`             |
| `database.path`              | `MEMORY_DATABASE_PATH`              | `memory.db`      |
| `database.auto_migrate`      | `MEMORY_DATABASE_AUTO_MIGRATE`      | `true`           |
| `log.level`                  | `MEMORY_LOG_LEVEL`                  | `info`           |

<!-- markdownlint-enable MD013 -->

`server.write_timeout` must exceed `server.request_timeout` by at least one
second. Log level must be `debug`, `info`, `warn`, or `error`.

`admin.secure_cookies` may be `false` only when `server.address` is a loopback
address. This permits a complete admin login flow during local HTTP development.
Set it to `true` in production and expose the admin interface only through
HTTPS. Wildcard, hostname, and other non-loopback listeners are rejected when
secure cookies are disabled.

`mcp.allowed_origins` contains exact browser origins. The environment form is a
comma-separated list. Matching canonicalizes hostname case and default ports,
but never ignores scheme or effective port. An empty list rejects requests that
send `Origin`; non-browser MCP clients normally omit it. MCP sessions expire
after inactivity, are capped process-wide, and are removed on protocol shutdown,
explicit DELETE, or process shutdown.

## Reserved Settings

The token and rate-limit settings below are active security controls. Extraction
settings remain reserved until the extraction milestone.

<!-- markdownlint-disable MD013 -->

| JSON setting                     | Environment variable                    | Default             |
| -------------------------------- | --------------------------------------- | ------------------- |
| `token.issuer`                   | `MEMORY_TOKEN_ISSUER`                   | `memory-server`     |
| `token.signing_key`              | `MEMORY_TOKEN_SIGNING_KEY`              | unset               |
| `token.access_ttl`               | `MEMORY_TOKEN_ACCESS_TTL`               | `15m`               |
| `token.refresh_ttl`              | `MEMORY_TOKEN_REFRESH_TTL`              | `720h`              |
| `rate_limit.requests_per_minute` | `MEMORY_RATE_LIMIT_REQUESTS_PER_MINUTE` | `120`               |
| `rate_limit.burst`               | `MEMORY_RATE_LIMIT_BURST`               | `20`                |
| `extraction.enabled`             | `MEMORY_EXTRACTION_ENABLED`             | `false`             |
| `extraction.provider`            | `MEMORY_EXTRACTION_PROVIDER`            | `openai-compatible` |
| `extraction.base_url`            | `MEMORY_EXTRACTION_BASE_URL`            | unset               |
| `extraction.api_key`             | `MEMORY_EXTRACTION_API_KEY`             | unset               |
| `extraction.model`               | `MEMORY_EXTRACTION_MODEL`               | unset               |
| `extraction.timeout`             | `MEMORY_EXTRACTION_TIMEOUT`             | `30s`               |
| `extraction.retries`             | `MEMORY_EXTRACTION_RETRIES`             | `2`                 |
| `extraction.concurrency`         | `MEMORY_EXTRACTION_CONCURRENCY`         | `2`                 |

<!-- markdownlint-enable MD013 -->

Access tokens are signed with the configured key. If no signing key is
configured, the process generates an ephemeral key at startup, invalidating
access tokens on restart; production deployments should inject a stable key.
Refresh tokens and API-key secrets are stored only as hashes. API-key rate
limiting is enforced per key with the configured burst and refill rate.

## Command-Line Flags

```text
serve [-config <path>]    Start the server. This is the default command.
migrate [-config <path>]  Apply pending migrations, validate SQLite, and exit.
```

The legacy `-config <path>` and `-migrate` flags remain supported for existing
scripts.

Normal exit returns code `0`. Configuration, database, migration, or runtime
failure returns code `1`. Invalid command-line usage returns code `2`.

## Environment-Only Example

POSIX shell:

```bash
export MEMORY_SERVER_ADDRESS=127.0.0.1:8080
export MEMORY_DATABASE_PATH=/home/your-user/.local/share/ogm-lightweight/memory.db
export MEMORY_DATABASE_AUTO_MIGRATE=true
export MEMORY_LOG_LEVEL=info
ogm-lightweight
```

Windows PowerShell:

```powershell
$env:MEMORY_SERVER_ADDRESS = "127.0.0.1:8080"
$env:MEMORY_DATABASE_PATH = "C:/Users/your-user/AppData/Local/OGM Lightweight/data/memory.db"
$env:MEMORY_DATABASE_AUTO_MIGRATE = "true"
$env:MEMORY_LOG_LEVEL = "info"
.\ogm-lightweight.exe
```

## Secret Handling

- Do not commit signing keys or provider keys to JSON files.
- Use protected process-manager, container, or platform secret injection.
- Do not place secrets in command-line arguments.
- Configuration and database paths should be readable only by the service
  account when they contain sensitive data.

Extraction provider secrets are required only when extraction is enabled.

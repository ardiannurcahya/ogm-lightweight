# Getting Started

This guide starts OGM Lightweight on one trusted device and verifies the
current runtime foundation. It does not perform a memory store/recall workflow,
because memory APIs and agent integrations are not implemented in the current
release.

## Choose An Installation Method

| Method          | Recommended for                                   |
| --------------- | ------------------------------------------------- |
| Docker Compose  | Fastest evaluation and isolated local operation   |
| Prebuilt binary | Persistent installation without a Go toolchain    |
| Source          | Contributors and unreleased development revisions |

For binary instructions, see [Installation](installation.md).

## Start With Docker Compose

```bash
git clone https://github.com/ardiannurcahya/ogm-lightweight.git
cd ogm-lightweight
docker compose config --quiet
docker compose up -d --build
```

Inspect container state and logs:

```bash
docker compose ps
docker compose logs memory
```

## Verify Liveness

`/health` confirms that the HTTP process is serving:

```bash
curl --fail http://127.0.0.1:8080/health
```

Expected body:

```json
{ "status": "ok" }
```

## Verify Readiness

`/ready` confirms that the service is not draining and that SQLite is
reachable, current, and initialized:

```bash
curl --fail http://127.0.0.1:8080/ready
```

Expected body:

```json
{ "status": "ready" }
```

It is possible for `/health` to return `200` while `/ready` returns `503`. The
process can be alive while migrations are pending or the database is not ready.

## Confirm Persistence

Restart the container and check readiness again:

```bash
docker compose restart memory
curl --fail http://127.0.0.1:8080/ready
```

The named volume `memory-data` survives container replacement. The current
schema contains runtime metadata and migration state; it does not yet contain
agent memories.

## Stop Safely

```bash
docker compose down
```

Do not add `-v` unless data deletion is intentional. The `-v` option removes
the named volume that contains SQLite.

## Next Steps

1. Read [Configuration](configuration.md) before changing the listener or data
   path.
2. Read [Operations](operations.md) before setting up persistent startup,
   backup, or upgrade procedures.
3. Read [Agent harness integration](agent-harness.md) before trying to connect
   OpenCode, Claude, Cursor, or another MCP client.

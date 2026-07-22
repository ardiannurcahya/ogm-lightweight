# Agent Harness Integration

An agent harness is a client that runs an AI agent and connects it to tools or
memory services, such as OpenCode, Claude Code/Desktop, Cursor, or another MCP
client.

## Current Status

OGM Lightweight does **not** currently expose an MCP server, an MCP stdio
command, an MCP HTTP endpoint, or a REST memory API. The only registered HTTP
routes are:

```text
GET /health
GET /ready
```

These are operational endpoints. They cannot store, search, recall, invalidate,
or supersede agent memory. Pointing an MCP client at port 8080 will not work,
and adding a guessed `/mcp`, `/v1/memory`, or `/api` path will return an error.

The `internal/transport/mcp` and `internal/transport/rest` packages currently
define architecture boundaries only; package presence does not mean that a
transport is available in the released server.

## What You Can Integrate Today

Monitoring or a local supervisor can use:

```bash
curl --fail http://127.0.0.1:8080/health
curl --fail http://127.0.0.1:8080/ready
```

Do not configure these URLs as MCP endpoints or agent tools.

## Planned Integration Contract

Harness-specific setup documentation will be published only after a released
binary provides a tested transport. An integration release must define:

1. Transport mode: MCP stdio, MCP Streamable HTTP, REST, or a documented
   combination.
2. Stable tool or endpoint names and schemas.
3. Project-scoping and authorization behavior.
4. Store, search, recall, invalidation, and supersession semantics.
5. Data persistence across process restart.
6. Timeouts, rate limits, and public error behavior.
7. A clean-install example tested against each named harness.

## Publication Gate

An OpenCode, Claude, Cursor, or generic MCP configuration will be added here
only when all of these checks pass against a tagged artifact:

- The harness initializes the transport.
- The harness lists the documented tools.
- A memory record can be stored.
- The record can be recalled in a new session.
- Recall still succeeds after OGM Lightweight restarts.
- Unauthorized project access is rejected when authorization is enabled.
- Shutdown and transport errors are documented and reproducible.

Until then, any third-party harness configuration for OGM Lightweight is
experimental and unsupported.

## Relationship To OpenGraphMemory

Do not reuse OpenGraphMemory HTTP endpoints, SDK examples, project headers, or
storage configuration with OGM Lightweight. The full platform uses a different
architecture and there is no current compatibility contract between the two
runtimes.

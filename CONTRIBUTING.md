# Contributing

## Requirements

- Go 1.26 or newer
- Staticcheck v0.7.0
- govulncheck v1.6.0

Docker is not required for source verification.

## Before Submitting a Pull Request

Run the same checks as CI:

```bash
test -z "$(gofmt -l .)"
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.7.0 ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.6.0 ./...
go test -count=1 ./...
go test -count=1 -race ./...
go test -count=1 -covermode=atomic -coverprofile=coverage.out ./...
go tool cover -func=coverage.out
```

On a resource-constrained development host, run package tests serially:

```bash
GOMAXPROCS=2 go test -p=1 -count=1 ./...
```

Race tests and supported-platform cross-builds may be left to CI when the local
host cannot run them safely.

## Tests and Fixtures

- Tests must be deterministic.
- Tests must not require network access, live model providers, or credentials.
- Use `t.TempDir` for filesystem state and loopback addresses for HTTP tests.
- Inject clocks, IDs, or randomness when asserting their output.
- SQLite migration fixtures under
  `internal/infrastructure/sqlite/testdata/previous` must remain an exact,
  immutable prefix of the current migrations.

## Architecture

Preserve the dependency direction:

`transport -> application -> domain -> repository interface -> infrastructure adapter`

Domain packages must not import transports, infrastructure adapters, SQL
drivers, HTTP packages, token libraries, or model-provider implementations.
Protected application and repository operations must receive an authorized
project ID.

## Pull Requests

Describe the changed behavior, tests added, migration implications, and any
platform-specific impact. CI must pass before merge.

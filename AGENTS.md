# Engineering Guide

## Architecture

Keep dependency direction explicit:

`transport -> application -> domain -> repository interface -> infrastructure adapter`

- REST, MCP, and CLI are transports over the same application services.
- Protected application and repository methods always receive an authorized project ID.
- Domain packages must not import HTTP, MCP, SQL drivers, token libraries, or provider types.
- SQLite is the only required MVP datastore. External model and embedding providers are optional.
- Episodes are immutable. Corrections use invalidation or supersession.
- Never call an external provider while a SQLite write transaction is open.

## Developer Commands

- Format: `gofmt -w .`
- Check formatting without edits: `test -z "$(gofmt -l .)"`
- Static checks: `go vet ./...`
- Unit and integration tests: `go test ./...`
- Race tests: `go test -race ./...`
- Local startup: `go run ./cmd/server -config config.example.json`

Release binaries for macOS, Linux, and Windows are built only by GitHub Actions. Do not treat a local binary as a release artifact.

Tests must be deterministic and must not require a live model provider.

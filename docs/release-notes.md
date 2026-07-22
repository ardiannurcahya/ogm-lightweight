# Release Notes And Checklist

## Release Checklist

- Run `test -z "$(gofmt -l .)"`, `go vet ./...`, staticcheck, and serial tests with `GOMAXPROCS=2 -p=1`.
- Run race tests and the supported CI cross-build matrix in CI, not on a constrained VPS.
- Run `scripts/test-acceptance.sh` and retain benchmark artifacts.
- Run `sh -n scripts/*.sh docker/healthcheck.sh`.
- Run `docker compose config --quiet` only for static Compose validation.
- Review migrations, fixtures, generated OpenAPI, release notes, and the dirty diff.
- Verify backup, integrity, restore, project export/import, retention dry-run, and audit behavior on disposable SQLite data.
- Confirm no password, token, API-key secret, provider credential, or inline browser secret is shipped.
- Practice a stopped restore and verify `/health` and `/ready` before release.

## Limitations And Non-Goals

- SQLite remains a single-local-filesystem, single-process datastore. Distributed
  deployment, network filesystems, and cryptographic erasure are not supported.
- API-key rate limiting is process-local and resets on restart.
- The admin console is intentionally minimal. It does not replace a full
  observability dashboard, bulk data browser, or external identity provider.
- Browser tests are httptest-level in this repository. Playwright is optional
  and is not installed by the project.
- Retention enforces registered project, memory, and entity legal holds but
  cannot infer unregistered contractual schedules or external backup policy.
  Audit rows are preserved, but filesystem snapshots and old backups may retain
  deleted bytes.
- Provider extraction and vector search remain optional/non-goals for the low-
  resource acceptance path.

## VPS Safety

No Docker image, container, build, compose-up, release, or cross-platform image
operation is part of local verification. CI owns Docker packaging and release
cross-builds.

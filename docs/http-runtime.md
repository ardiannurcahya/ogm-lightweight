# HTTP Runtime Contract

## Operational Endpoints

`GET /health` returns `200` with `{"status":"ok"}` while the HTTP process is serving.

`GET /ready` returns `200` with `{"status":"ready"}` only when the service is not draining and SQLite reports a current, reachable migration state. It returns `503` with code `not_ready` otherwise.

All application responses carry a server-generated `X-Request-ID`. Error responses also include that value in `error.request_id`. HTTP parser failures rejected by Go's `net/http` server before a request reaches the application, such as malformed request lines or oversized headers, use the protocol server's response and are outside the application response/access-log contract.

Incremental transports register with `HandleStreaming`. They retain request IDs, request-body limits, panic containment before response commit, and access logs while owning their session deadline and supporting `http.Flusher` through the shared response tracker.

Request deadlines require cooperative handlers. Once a handler commits a response, HTTP cannot replace its status after a later panic or deadline; the access log still records the terminal result. Write and flush failures are recorded as `transport_error`.

## Error Envelope

```json
{
  "error": {
    "code": "invalid_argument",
    "message": "invalid argument",
    "request_id": "opaque-server-generated-id"
  }
}
```

Domain codes map consistently: `invalid_argument` 400, `unauthenticated` 401, `permission_denied` 403, `not_found` 404, `conflict` 409, `failed_precondition` 412, `rate_limited` 429, `resource_exhausted` 413, `provider_unavailable` 503, and `internal` 500. Transport timeout uses `request_timeout` 504; readiness uses `not_ready` 503.

Internal errors, SQL, paths, wrapped causes, panic values, request headers, request bodies, and configured secrets are never included in the public envelope.

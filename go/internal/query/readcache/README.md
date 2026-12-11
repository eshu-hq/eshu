# readcache

## Purpose

Provides scope-safe singleflight request coalescing and bounded short-TTL
in-memory HTTP response caching for high-traffic read endpoints across four
allowlisted query families: `security`, `cloud_resources`, `supply_chain`, and
`status`. See `doc.go` for the full contract.

## Ownership boundary

Owns route-family allowlist classification, auth-context-scoped SHA-256 cache
key derivation, bounded LRU storage (entry-count and payload-byte caps),
refcounted singleflight coalescing with detached backend fetch timeouts,
HTTP conditional-GET (`ETag` / `If-None-Match` -> `304`) and `Cache-Control`
semantics, and family purge on supply-chain suppression mutations.

Middleware placement is owned by callers:

- `go/internal/query/serve.go` wraps the `*http.ServeMux` inside `WrapCoreAuth`
  (so `auth.AuthContext` is already populated on the request context).
- `go/cmd/eshu-local-api/wiring.go` places `readcache.Middleware` between
  `query.RequestMetricsMiddlewareWithHandler` (outer) and
  `pgaccess.WithCheckpoint` (inner) so cache hits and coalesced joiners skip
  Postgres writer checkpoints while still emitting per-route request metrics
  and `Server-Timing`.

## Layout

- `config.go` — `Config`, `DefaultConfig`, `ConfigFromEnv`, and bounds validation
  for the six `ESHU_QUERY_READ_CACHE_*` environment variables.
- `key.go` — closed `Family` route allowlist (`ClassifyRoute`), suppression
  mutation detector, and length-prefixed SHA-256 `BuildCacheKey`.
- `store.go` — mutex-guarded LRU (`container/list` + map) enforcing
  `MaxEntries` and `MaxBytes`, lazy expiry on `Get`, tail expiry sweep on
  `Set`, and `PurgeFamily` with per-family purge epochs.
- `flight.go` — refcounted `flightTable` distinguishing leader (`miss`) vs
  joiner (`coalesced`), detached backend timeout, individual caller 499 on
  disconnect, full backend cancel when waiters reach zero, and panic recovery.
- `middleware.go` — HTTP middleware, fail-closed response buffering,
  singleflight dispatch, and `POST` suppression purge.
- `http_headers.go` — header allowlist (`Content-Type`, non-hop-by-hop
  `X-Eshu-*`), `Cache-Control` / `Pragma` parsing, `Vary`, weak `ETag` /
  `If-None-Match` `304`, and response writer wrappers.

## Dependencies

`internal/query/auth`, `internal/query/querycontract`, `internal/query/tracing`,
`internal/telemetry`, and OpenTelemetry tracing. No dependency on root package
`query` or storage packages.

## Configuration

| Variable | Default | Bounds | Notes |
| --- | --- | --- | --- |
| `ESHU_QUERY_READ_CACHE_ENABLED` | `true` | bool | `false` is pure pass-through (disables caching and singleflight). |
| `ESHU_QUERY_READ_CACHE_TTL` | `15s` | `0s..60s` | `0s` disables TTL storage while keeping singleflight active. |
| `ESHU_QUERY_READ_CACHE_MAX_ENTRIES` | `2048` | `>= 1` | LRU entry-count ceiling. |
| `ESHU_QUERY_READ_CACHE_MAX_BYTES` | `67108864` | `>= 1` | LRU total payload byte ceiling (64 MiB). |
| `ESHU_QUERY_READ_CACHE_MAX_ENTRY_BYTES` | `2097152` | `>= 1` | Per-entry payload size cap (2 MiB). |
| `ESHU_QUERY_READ_CACHE_BACKEND_TIMEOUT` | `30s` | `1s..120s` | Detached singleflight backend fetch timeout. |

## Telemetry

- `eshu_dp_query_read_cache_requests_total` (`family`, `outcome` in `hit`,
  `not_modified`, `miss`, `coalesced`, `bypass`, `canceled`, `error`).
- `eshu_dp_query_read_cache_evictions_total` (`family`, `reason` in `expired`,
  `capacity`, `purge`).
- `eshu_dp_query_read_cache_entries` and `eshu_dp_query_read_cache_bytes`
  gauges updated on store mutations outside the LRU mutex.
- Span `query.read_cache` with bounded `eshu.read_cache.family` and
  `eshu.read_cache.outcome` attributes.

## Gotchas / invariants

- Never omit any `auth.AuthContext` field consulted by downstream authorization
  from `BuildCacheKey`. Any cross-tenant or cross-grant cache hit is a security
  boundary violation.
- Never hold the flight-table mutex and the LRU store mutex at the same time.
- Emit telemetry metrics outside mutex critical sections.
- In-flight fetches capture the family's purge epoch before invoking the
  downstream handler and skip `Set` if a concurrent `PurgeFamily` advanced it.

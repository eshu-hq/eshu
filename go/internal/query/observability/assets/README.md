# observability/assets

## Purpose

Serves the fleet observability read endpoints (`GET /api/v0/observability/dashboards`,
`GET /api/v0/observability/rules`, and `GET /api/v0/observability/signals`) and
provides the bounded cross-domain `ObservabilityEnricher` over
`observability_assets_current` (#12235) and the #12236 Neo4j observability and
PagerDuty topology edges. See `doc.go` for the package contract.

## Ownership boundary

Owns the three HTTP fleet routes, filter/cursor validation, the Postgres SQL
builders and read store (`PostgresAssetStore`), the Neo4j graph binder
(`GraphAssetBinder`), capability metadata (`CapabilityDashboards`,
`CapabilityRules`, `CapabilitySignals`, `Support`), and the bounded
`ObservabilityEnricher`. Fact projection lives in
`internal/reducer/obscoverage/assets`, graph edge writes live in
`internal/storage/cypher/edge/writer`, and MCP route/tool definitions live in
`internal/mcp/observability/assets`.

## Layout

- `capability.go` — capability constants and `Support()`.
- `types.go` — `ObservabilityAssetStore`, `AssetKey`, `FormatAssetID`,
  `AssetGrant`, `GrantFromAccess`, `AssetMatch`, `AssetFilter`, `AssetLookup`,
  and `AssetRow`.
- `cursor.go` — version-1 opaque base64url JSON keyset cursor with 12-byte
  SHA-256 filter digest and `DisallowUnknownFields`.
- `sql.go` — `BuildListAssetsQuery` and `BuildLookupAssetsQuery` matching
  `observability_assets_current_fleet_browse_idx` and primary key probes.
- `store.go` — `PostgresAssetStore` executing with
  `pgx.QueryExecModeCacheDescribe`.
- `graph_binder.go` — `AssetBinder` and `GraphAssetBinder` resolving bounded
  `(scope_id, asset_id)` keys and `OBSERVED_CALLS` edges from Neo4j.
- `handler.go` — `Handler.Mount`, validation, fail-closed scoping, graph
  binding omissions, and keyset pagination.
- `handler_tracing.go` — handler span names and local tracer seam.
- `enrich.go` — `ObservabilityEnricher` and `EnrichmentSection`.

## Dependencies

`internal/query/querycontract`, `internal/query/tracing`,
`internal/storage/postgres/array`, `internal/storage/postgres/db`,
`github.com/jackc/pgx/v5`, `go.opentelemetry.io/otel/attribute`,
`go.opentelemetry.io/otel/trace`.

## Telemetry

Emits one handler span per request (`query.observability.dashboards.list`,
`query.observability.rules.list`, `query.observability.signals.list`) via
`tracing.StartHandlerSpanWith` with `http.route` and `eshu.capability`
attributes, plus binding status/key-count span attributes when graph filters
are used. Backend failures record errors on the active span without leaking
internal text to HTTP bodies.

## Gotchas / invariants

- `BuildListAssetsQuery` and `BuildLookupAssetsQuery` are exported so live
  `EXPLAIN` proofs plan the exact shipped SQL.
- `FormatAssetID` must stay byte-identical to
  `reducer/obscoverage/assets.assetKey` (`%` -> `%25`, `:` -> `%3A`) so graph
  binding keys match `observability_assets_current.asset_id`.
- `GraphAssetBinder` checks `WHERE $all_scopes OR coalesce(n.scope_id, '') IN $grant_ids`
  before `ORDER BY ... LIMIT` so ungranted nodes never evict granted rows or
  mark a binding truncated.
- Route constants (`dashboardsRoute`, `rulesRoute`, `signalsRoute`) are
  standalone declarations so `scripts/verify-openapi.sh` resolves them.

## Verification

From `go/`, run:

```bash
go test -race -count=1 ./internal/query/observability/assets/...
go vet ./internal/query/observability/assets/...
```

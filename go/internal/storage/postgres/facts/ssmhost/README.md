# Postgres SSM Host Fact Loader

## Purpose

Loads active-generation `aws_ssm_host_application` and `aws_ssm_host_platform`
fact envelopes from Postgres and groups decoded observations by EC2 host tuple
with stream completeness, freshness, and platform-pairing verdicts. Keeping
this loader in a dedicated leaf package avoids expanding over-cap parent
directories and leaves `factimpact.Kinds()` untouched.

## Ownership boundary

This package owns parameterized active-generation Postgres fact-envelope queries,
cursor pagination over `fact_records`, repeatable-read snapshot coordination, and
typed per-host inventory indexing over `go/internal/reducer/ssmhost`. It does
not write Cypher nodes or edges, mutate `fact_records`, classify CVEs/PURLs, or
hard-code raw payload keys in Go reads outside SQL JSONB filter predicates.

## Exported surface

- `DefaultPageSize` — default `fact_id` cursor page size (`500`)
- `Filter`, `PackageFilter`, `Loader`, `NewLoader` — scoped Postgres envelope loaders
- `BuildActiveHostFactsSQL`, `BuildActiveApplicationFactsSQL` — SQL statement builders
- `HostInventory`, `InventoryIndex`, `BuildInventoryIndex`, `HostTuplesFromEnvelopes` — typed per-host inventory index and tuple extractor
- `PartitionEnvelopes` — deterministic splitter for SSM application vs platform envelopes

See `doc.go` for the full godoc contract.

## Dependencies

- `go/internal/storage/postgres/db` — `Queryer`, `Rows`, `ReadOnlyRepeatableReadBeginner`, and `ReadSnapshotBeginner` interfaces
- `go/internal/storage/postgres/array` and `filters` — Postgres `text[]` array values and input normalization
- `go/internal/storage/postgres/facts/payload` — raw JSONB envelope payload unmarshaling (`payloadstore.UnmarshalPayload`)
- `go/internal/reducer/ssmhost` and `go/internal/facts/cloud` — typed SSM application/platform decoding and stream freshness verdicts
- `go/internal/facts` and `go/internal/reducer/factdecode` — canonical `Envelope` and `QuarantinedFact` types

## Telemetry

None; callers in the reducer and API layers own spans, metrics, and dead-letter logging for any returned `QuarantinedFact` entries.

## Gotchas / invariants

- Empty instance ID, package, or host selectors fail closed with `(nil, false, nil)` and zero database queries.
- Unfiltered scans via `ListActiveHostFactEnvelopes` require explicit `AllowAll: true`; any non-SSM kind fails closed.
- Pagination enforces repeatable-read isolation when available and returns an error if a full page fails to advance `fact_id`.

## Related docs

- Package godoc: `doc.go`
- Reducer projection and freshness model: `go/internal/reducer/ssmhost/README.md`
- SSM host stream assessment contract: `go/internal/facts/cloud/ssm_host_view.go`

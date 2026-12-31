# Postgres SSM Host Fact Loader

## Purpose

Loads each host's last complete capture of `aws_ssm_host_application` and
`aws_ssm_host_platform` fact envelopes from Postgres and groups decoded observations by EC2 host tuple
with stream completeness, freshness, and platform-pairing verdicts. Keeping
this loader in a dedicated leaf package avoids expanding over-cap parent
directories and leaves `factimpact.Kinds()` untouched.

## Ownership boundary

This package owns parameterized last-capture Postgres fact-envelope queries,
cursor pagination over `fact_records`, repeatable-read snapshot coordination, and
typed per-host inventory indexing over `go/internal/contract/aws/ssmhost`. It does
not write Cypher nodes or edges, mutate `fact_records`, classify CVEs/PURLs, or
hard-code raw payload keys in Go reads outside SQL JSONB filter predicates.

## Exported surface

- `DefaultPageSize` — default `fact_id` cursor page size (`500`)
- `Filter`, `PackageFilter`, `Loader`, `NewLoader` — scoped Postgres envelope loaders
- `BuildActiveHostFactsSQL`, `BuildActiveApplicationFactsSQL` — SQL statement builders
- `CandidateColumns`, `LastCaptureSQLHead`, `LastCaptureSQLTail` — last-complete-capture resolution, shared with `ListSSMHostFactEnvelopes`
- `ListSSMHostFactEnvelopes` — instance-narrowed last-complete-capture envelope load used by `facts/store.FactStore`
- `HostInventory`, `InventoryIndex`, `BuildInventoryIndex`, `HostTuplesFromEnvelopes` — typed per-host inventory index and tuple extractor
- `PartitionEnvelopes` — deterministic splitter for SSM application vs platform envelopes

See `doc.go` for the full godoc contract.

## Dependencies

- `go/internal/storage/postgres/db` — `Queryer`, `Rows`, `ReadOnlyRepeatableReadBeginner`, and `ReadSnapshotBeginner` interfaces
- `go/internal/storage/postgres/array` and `filters` — Postgres `text[]` array values and input normalization
- `go/internal/storage/postgres/facts/payload` — raw JSONB envelope payload unmarshaling (`payloadstore.UnmarshalFactPayload`)
- `go/internal/contract/aws/ssmhost` and `go/internal/facts/cloud` — typed SSM application/platform decoding and stream freshness verdicts
- `go/internal/facts` and `go/internal/contract/fact/decode` — canonical `Envelope` and `QuarantinedFact` types

## Last complete capture

The collector emits no rows for a host whose capture is denied, stale,
incomplete, deferred, or unchanged, so these reads do not stop at the active
generation. A stream is scope, fact kind, host tuple, and
source type. It is served from the active generation when that holds a complete
capture, else from the most recently activated superseded or completed
generation that does. Activation order, not ingestion order, keeps a silent
host on the answer it was last served. A newer complete capture replaces the
older one; rows never merge across generations.

Completeness mirrors the stream verdicts in
`go/internal/facts/cloud/ssm_host_view.go`, so a capture the consumer would
drop never evicts one it accepts:

- Application and `ssm_inventory` platform captures need one RFC 3339
  `capture_time` across their live rows.
- A `describe_instance_information` platform capture needs, on every live row,
  no `capture_time` and an RFC 3339 `observation_time`. The consumer reads only
  its first row, so requiring all of them keeps the choice independent of row
  order. Conflicting platform content stays the consumer's verdict.

Other rules:

- Name, package, and cursor predicates choose which rows return, never which
  capture is current, so an uninstalled application stays gone.
- A row with a missing or blank `instance_id` names no host. It is served from
  the active generation only, so the consumer still quarantines it.
- Failed and never-activated generations, tombstoned rows, and scopes with no
  active generation serve nothing. A later tombstone-only generation does not
  withdraw an earlier capture, matching the graph.
- A terminated host looks the same as a silent one: its last capture is served
  until its scope retires or retention prunes the generation
  (`ESHU_GENERATION_RETENTION_*`).
- Freshness stays with the consumer: supply-chain host application matching
  still ignores captures past its age bound.
- Envelopes served here can carry a superseded `generation_id`.
- Cost grows with retention depth: each page materializes the matching rows of
  every retained generation before resolving which capture is current.

## Telemetry

None; callers in the reducer and API layers own spans, metrics, and dead-letter logging for any returned `QuarantinedFact` entries.

## Gotchas / invariants

- Empty instance ID, package, or host selectors fail closed with `(nil, false, nil)` and zero database queries.
- Unfiltered scans via `ListActiveHostFactEnvelopes` require explicit `AllowAll: true`; any non-SSM kind fails closed.
- Pagination enforces repeatable-read isolation when available and returns an error if a full page fails to advance `fact_id`.

## Related docs

- Package godoc: `doc.go`
- Reducer projection and freshness model: `go/internal/reducer/aws/ssm/host/README.md`
- SSM host stream assessment contract: `go/internal/facts/cloud/ssm_host_view.go`

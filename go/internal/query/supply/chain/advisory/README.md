# Advisory query read models

## Purpose

Reads the supply-chain vulnerability-intelligence surface from active
vulnerability source facts in Postgres: the browsable advisory catalog
(`GET /api/v0/supply-chain/advisories`, no anchor required) and the
source-only advisory evidence detail
(`GET /api/v0/supply-chain/advisories/evidence`, anchored to an advisory,
CVE, package, repository, service, or workload). Rows are source
intelligence only and never imply repository, image, workload, or
deployment impact. A repository, service, or workload anchor selects its
evidence through reducer impact findings (the `repo_probe` and
`impact_candidates` CTEs read `reducer_supply_chain_impact_finding` facts), so
the capability declares `fact_records_reducer` beside `fact_records_collector`;
the store audit (`internal/query/store/audit`) pins that declaration.

## Ownership boundary

This package owns the two read models: the catalog and evidence store
ports, their Postgres implementations, the bounded SQL texts, the
fact-grouping read model (`BuildEvidenceRows`), the typed
factschema decode wrappers for the four vulnerability kinds, and the
capability and limit constants. It does not own auth, the HTTP handlers,
the response envelope, or capability registration.

The HTTP handlers live in the supply-chain hub
(`internal/query/supply/chain`: `catalog_handler.go`, `evidence_handler.go`,
`vulnerability_detail_handler.go`) since hub PR3 (#6060);
the unit tests that need only hub symbols moved with them, reaching this
store directly. Root package `query` keeps the capability matrix rows
(`contract_supply_chain.go`) and the `SupplyChainHandler` compatibility alias
plus the store alias/constructor stanza (both in the single compat bucket
`compat_supply_chain.go`, #6642) `cmd/api` and `the MCP satellite` still call as
`query.NewPostgresAdvisory*`. Root performs capability registration
deliberately: root owns the router and always links into the production
binary.

## Exported surface

The store ports `CatalogStore` and `EvidenceStore`, the
Postgres implementations and their constructors, the values crossing those
ports (`CatalogFilter`, `CatalogPage`, `CatalogRow`,
`EvidenceFilter`, `EvidenceRow` and its evidence structs),
the detail projection helpers (`ParseEvidenceDetail`,
`ProjectEvidenceRows`, `EvidenceDetailDrilldown`,
`EvidenceSummaryRow`, `EvidenceHandleRow`, and their summary/handle structs),
the grouping entry point `BuildEvidenceRows` with its fact-row and
key helpers (`EvidenceFactRow`, `CanonicalKey`,
`PageEvidenceRows`, `EvidenceLookupIDs`,
`NormalizeEvidenceFilter`, `NormalizeCatalogFilter`,
`EvidenceFactCapacity`), the SQL texts (`ListCatalogQuery`,
`ListCatalogFilteredQuery`, `ListEvidenceQuery`), the capability and bound constants
(`CatalogCapability`, `EvidenceCapability`,
`CatalogMaxLimit`, `EvidenceMaxLimit`,
`EvidenceMaxFactRows`), and the shared seams other root read
models reuse (`EvidenceQueryer`, `FormatNullTime`,
`SetToSortedSlice`). Every export names a staying root caller.
See `doc.go` for the godoc-rendered
contract.

## Dependencies

Internal packages, all of them leaves that never import root package `query`:

- `internal/query/querycontract` — `StringVal`, `BoolVal`,
  `StringSliceVal` row-value decoders (root forwards to the same
  functions, so behavior is identical on both sides of the move).
- `internal/query/decode` — the classified decode failure the four
  vulnerability decode wrappers return (the registry family's precedent).
- `internal/storage/postgres/array` — the array scan/build surface the
  stores read and write through.
- `internal/storage/postgres/facts/payload` — exact-int64 fact payload
  decoding (`payloadstore.UnmarshalFactPayload`).

Plus `sdk/go/factschema` (typed vulnerability decode seams) and the
standard library. The `mapVal`/`stringMapSliceVal` payload helpers and the
`derefFloat64` nil-safe deref are family-local copies of
trivial root helpers that cannot cross the package boundary; each carries
a provenance comment naming its root source.

`NewPostgresCatalogStoreWithReadStore(db.Queryer)` routes catalog reads
through the guarded query-only connection on the live query path.
`NewPostgresCatalogStoreWithReadModel(db.Queryer, bool)` adds auto-switch
routing to `advisory_catalog_rollup` (#11492), controlled by
`ESHU_ADVISORY_CATALOG_ROLLUP_READ_ENABLED` (default `true`): when enabled and
`advisory_catalog_rollup_state` reports `backfill_complete = TRUE` at
`rollup.ContractVersion` with no higher contract present, reads execute
`BuildCatalogRollupQuery`; while unready or on SQLSTATE `42P01`, reads fall back
cleanly to `ListCatalogQuery` / `ListCatalogFilteredQuery`.

## Telemetry

`PostgresCatalogStore.ListAdvisoryCatalog` sets the `read_route` attribute
(`rollup`, `live_fallback`, or `live_forced`) on the active span
(`telemetry.SpanQueryAdvisoryCatalog`) and increments
`eshu_dp_advisory_catalog_read_route_total{route}` when `Instruments` is wired.
The advisory routes are traced in `go/internal/query/supply/chain/`
(`telemetry.SpanQueryAdvisoryCatalog`, `telemetry.SpanQueryAdvisoryEvidence`).

## Move evidence (#6060)

This package was created by moving eight files out of root package `query`
(`git mv`, no logic changes). The two assertions below are structural
rather than promissory — each names what a reader can check.

## Gotchas / invariants

- Do not import root package `query`. Root's
  `compat_supply_chain.go` already imports this package, so the
  reverse import cycles.
- The capability is registered in ROOT (`contract_supply_chain.go`), not
  here — root owns the router and always links into production.
- `EvidenceFilter` must carry an anchor (`HasScope`); the store
  rejects anchorless reads before running SQL, and the handler rejects
  them before reaching the store.
- A dropped `Sources` entry is a dead-lettered malformed fact
  (`input_invalid`), not missing data. The typed decode wrappers drop
  rather than zero-fill; see the struct-completeness note in
  `factschema_decode.go` for which fields stay on the raw path
  and why.
- `BuildEvidenceRows` collapses repeated observations inside one canonical row
  (`evidence_dedup.go`, #12485). Vulnerability-intelligence windows
  (`vuln-intel://<source>/_window/<start>-<end>`) are separate scopes, so a
  fact seen in several windows stays active once per window with a different
  `fact_id` but the same content. Source, affected-package/product, EPSS, KEV,
  and reference entries that match on every response field except fact
  provenance merge into one entry. Merged `sources` entries keep the sorted
  union in `source_fact_ids`; merged package, product, EPSS, KEV, and reference
  entries expose the lowest contributing fact id; `evidence_fact_ids` still
  lists every contributing fact. A changed severity, range, fixed version, or
  score date stays a separate entry, and `source_disagreements` still compares
  sources, so a genuine cross-source difference survives. Merged entries are
  ordered by identity key before the display sort, so output does not depend on
  fact scan order. Counts such as `source_count` and the `detail=handles`
  caps apply to the merged entries.
- `EvidenceMaxFactRows` bounds the scanned fact rows behind one
  page; `EvidenceMaxLimit + 1` is the wire limit the pagination
  tests pin. Do not conflate the two.
- The catalog's bounded single-pass SQL shape (#3389) is pinned by root
  catalog tests: per-kind `UNION ALL` legs, one `GROUP BY`, no
  `MATERIALIZED` CTEs, no rollup joins. The per-kind active-scan anchors
  are pinned too (partial-index eligibility). The #11492 filtered query
  keeps that shape and adds a candidate-key prefilter for selective
  filtered pages; unfiltered pages keep the original text. The keyset
  cursor stays post-aggregation in both texts.
- The advisory tests stay in root package `query`:
  the unit tests share helpers and fakes with the handler-driving tests
  and the cross-cutting sweeps there. Do not "reunite" them here; the hub
  package carries only the suites that need no root helpers.

## Related docs

- [HTTP API Reference](../../../../../docs/public/reference/http-api.md)
- [Telemetry](../../../../../docs/public/reference/telemetry/index.md)

## Supports-served impact anchors

With `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ` on, `PostgresEvidenceStore` (built by
`NewPostgresEvidenceStoreWithReadModel`) derives the advisory anchors of a
repository, service, or workload anchored call from
`supply_chain_impact_finding_supports` (`evidence_supports.go`) rather than from
the impact finding facts. The advisory facts themselves still read from
`fact_records`. Supports are unconditionally ready since #12921 retired the
readiness gate, so no readiness refusal remains (`ErrEvidenceSupportsUnavailable`
stays only as the handler's 503 sentinel name).

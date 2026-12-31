# storage/postgres/facts/store

`store` owns the Postgres `FactStore` used by projector, reducer, query, and
replay callers.

## Purpose

Keeps fact persistence, generation loads, kind-filtered paging, active-read
forwarding, and process-local caches in one leaf so `storage/postgres` root
can stay at the schema and adapter kernel.

## Ownership boundary

This package owns:

- `FactStore`, `NewFactStore`, and `NewFactStoreWithIdentityCache`
- batched `UpsertFacts` and generation `LoadFacts` / `ListFacts` / `CountFacts`
- kind-filtered `ListFactsByKind` paging
- fleet-wide coalescing for repository catalog and container-image SLSA loads
- identity-epoch cache wiring and Kubernetes topology reopen probes
- forwarding methods for `facts/active`, `facts/cicd`, and `facts/ssmhost`

It does not own schema bootstrap, instrumented adapters, or content-search
index lifecycle. Those stay in `storage/postgres` root.

## Exported surface

- `FactStore` — fact persistence and load methods
- `NewFactStore` / `NewFactStoreWithIdentityCache` — constructors
- `AuthorizedImpactFactStoreSeams` — factory and snapshot hooks for supply/impact
- `CrossplaneDeltaBaseRefusedError` / `ManifestDeltaBaseRefusedError` — fail-closed delta-base refusals
- `RepositoryManifestFreshness` — repository manifest freshness verdict

See `doc.go` for the full godoc contract.

## Dependencies

- `db`, `backfill`, `filters`, `array`, `internal/pgshared` — query handles and SQL helpers
- `facts/active`, `facts/overlay`, `facts/cicd`, `facts/ssmhost`, `facts/streaming` — leaf readers and writers
- `liveness`, `deltachain`, `deltaunion` — generation fetch, identity cache, and delta-chain union
- `facts`, `contract/projector`, `telemetry` — envelopes, projector contracts, and instruments

## Telemetry

- Metrics: existing `eshu_dp_projector_delta_union_*`, manifest-dependency read, and identity-cache instruments recorded by forwarded loaders
- Spans: none owned here; callers and `InstrumentedDB` own query spans
- Logs: one structured line per delta-base union decision when a logger is wired

## Gotchas / invariants

- A nil database handle fails closed.
- Fleet coalescing retains nothing after a flight finishes.
- Empty selector lists return nil without unbounded scans.
- This package never imports `storage/postgres` root.

## Related docs

- Package godoc: `doc.go`
- Active readers: `go/internal/storage/postgres/facts/active/README.md`
- CI/CD run history: `go/internal/storage/postgres/facts/cicd/README.md`
- SSM host envelopes: `go/internal/storage/postgres/facts/ssmhost/README.md`

# storage/postgres/facts/cicd

`cicd` loads retained CI/CD run-history facts from Postgres.

## Purpose

Serves exact provider/run/attempt history and scope-patch snapshot rebuilds
without keeping those SQL statements in the `storage/postgres` root kernel.

## Ownership boundary

This package owns `ListCICDRunFactsForRunKeys`, `ListCICDRunFactsForScopePatch`,
and the run-key cleaning helpers those reads use. `FactStore` in `facts/store`
forwards the two public methods. This package does not write facts, classify
runs, or import `storage/postgres` root.

## Exported surface

- `ListCICDRunFactsForRunKeys` — latest retained evidence for exact run keys
- `ListCICDRunFactsForScopePatch` — older normal snapshot plus later patch evidence

See `doc.go` for the full godoc contract.

## Dependencies

- `db` — `ExecQueryer`
- `array` — Postgres `text[]` arguments
- `backfill` — fact envelope scanning
- `facts` — envelope types and CI/CD fact kinds

## Telemetry

None. Callers and `InstrumentedDB` own query duration metrics.

## Gotchas / invariants

- Tombstones participate in latest-row ranking before they are filtered.
- Artifact tombstone keys recover a payload-bearing predecessor only as routing identity.
- Results above 12,000 facts fail closed.
- Empty scope, generation, or key sets return nil without a query.

## Related docs

- Package godoc: `doc.go`
- FactStore forwarding: `go/internal/storage/postgres/facts/store/README.md`

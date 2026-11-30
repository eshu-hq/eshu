# AGENTS.md — storage/postgres/advisory/rollup guidance

## Read first

1. `README.md` and `doc.go` in this directory.
2. `cte.go`, `sql.go`, `store.go`, `dirty.go`, `sweep.go`.
3. `../../migrations/375_advisory_catalog_rollup.sql`.
4. `go/internal/query/supply/chain/advisory/catalog_sql.go`.

## Invariants

- Never import `go/internal/query/...` from this package; `query` depends on
  `storage/postgres`, never the reverse.
- `VulnFactProjectionColumnsSQL`, `JoinedAggregateColumnsSQL`,
  `JoinedGroupByClauseSQL`, `GHSANewestCopyCTE`, and `GHSACopyKeepPredicate`
  must stay byte-identical to the live catalog query contract (pinned by
  hermetic tests in `go/internal/query/supply/chain/advisory`).
- Never delete dirty marks with `WHERE seq <= max_seq`; always delete only the
  exact `seq` slice observed in `loadDirtyScopeTargets` after all recompute
  batches commit, preventing BIGSERIAL visibility races.
- Never let an older binary overwrite a higher `contract_version` in
  `advisory_catalog_rollup_state`; `RunFullSweep` must stand down when
  `state.ContractVersion > ContractVersion`.
- Never place triggers on `fact_records`; dirty capture belongs only to the
  lightweight `ingestion_scopes` and `scope_generations` triggers in migration
  375.
- Keep each batch `fact_records` scan in `RecomputeKeysQuery` and
  `ExpandNormsFromActiveFactsSQL` inside an `AS MATERIALIZED` CTE using an
  `OFFSET 0` `LATERAL` single-key/norm lookup before joining `ingestion_scopes`
  and `scope_generations` (#11857); flattening those joins or using a bare
  `= ANY($1)` on an un-analyzed expression index regresses to active-scope or
  broad `fact_kind` scans (the `winner_has_package` `EXISTS` stays a correlated
  single-row probe by design and must not rejoin `ingestion_scopes`).

## Verification

```bash
cd go && go test -count=1 ./internal/storage/postgres/advisory/rollup/...
cd go && go vet ./internal/storage/postgres/advisory/rollup/...
```

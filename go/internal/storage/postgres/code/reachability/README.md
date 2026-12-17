# Postgres code-reachability store

## Purpose

This package owns the #5376/#5494 dead-code reachability domain: reducer-
materialized reachable-set rows and root-kind verdicts, keyed by active
generation, with per-repository completion watermarks so dead-code reads use
a standing lookup instead of a compatibility scan over completed shared
projection intents.

## Ownership boundary

This package owns the `code_reachability_rows`, `code_reachability_repository_watermarks`,
and `code_root_verdicts` tables, their DDL, batched upsert/replace, the
active-generation lookup, and the pending-input loader (roots, Ruby class
ancestry, and Rails route facts) that feeds `codeintel.BuildCodeRootVerdicts`.
It is distinct from `internal/reducer/codeintel`, which owns the verdict
walk and projection-runner domain logic that calls through the
`InputLoader`/`RowWriter` interfaces `CodeReachabilityStore` satisfies. The
applied DDL is in the `storage/postgres/migrations` package, and
`cmd/reducer` constructs the store. This package must not import the parent
`postgres` package from non-test code.

One live test, `code_reachability_upgrade_backfill_live_test.go`, stays in
the parent `postgres` package (#6693): it defines `testSuffix`,
`openUpgradeBackfillLiveDB`, and `registerUpgradeBackfillCleanup`, and
`testSuffix` is also used by unrelated root live tests
(`recovery_refinalize_*`, `reducer_queue_workload_replay_live_test.go`,
`repo_dependency_acceptance_gate_expiry_test.go`,
`recovery_claim_token_fence_live_test.go`). This package's own external live
test (`store_route_liveness_live_test.go`, package `reachabilitystore_test`,
with the #5494 route-liveness and #7547 loader-gate proofs) keeps its own
copies, in the helper-only `live_helpers_test.go`, of the same DSN-open/suffix/cleanup helpers rather than
depend on that root file's test-only symbols, which Go does not expose
across package boundaries.

## Exported surface

- `CodeReachabilityStore` with `NewCodeReachabilityStore(database db.ExecQueryer)`:
  `EnsureSchema`, `Upsert`, `ReplaceRepositoryRows`, `ListLatestByEntities`,
  `LoadPendingCodeReachabilityInputs`.
- `CodeReachabilitySchemaSQL()` returns the DDL.
- `CodeReachabilityVerdictSchemaEpoch` is the current verdict schema epoch;
  bump it whenever verdict semantics or the watermark's truncation
  semantics change so every projected repo re-projects exactly once on
  upgrade.
- `CompleteRunGateSQL` is the completeness predicate the loader applies to
  each active acceptance run. It must stay equal to the dead-code query's
  `run_gate` (`deadCodeIncomingBoundQuery` in `internal/query`);
  `TestDeadCodeRunGateMatchesReachabilityLoaderGate` there enforces it.
- `LatestCompletedIntentTime` is the #10870 idle cursor: the newest
  `completed_at` across the traversed domains, served by two backward
  LIMIT-1 index-only scans on the existing
  `shared_projection_intents_pending_idx`. `LatestCompletedIntentTimeSQL`
  exposes the exact statement to the live plan-shape proof.

See `doc.go` for the godoc contract.

## Dependencies

- `internal/storage/postgres/db` for the shared `ExecQueryer`/`Rows` contracts.
- `internal/reducer/codeintel` for the row, verdict, and projection-input types.
- Its own tests additionally import the parent `internal/storage/postgres`
  package (`postgres.ApplyBootstrap`, `postgres.SQLDB`) for the live
  route-liveness proof; that is a test-only, one-directional dependency and
  does not create an import cycle in production code.

## Telemetry

None here. The reducer's `CodeReachabilityProjectionRunner` (which this
store's `InputLoader`/`RowWriter` methods feed) owns runtime observability
for the projection cycle; see `go/internal/reducer/codeintel/README.md`.

## Loader contract

`LoadPendingCodeReachabilityInputs` schedules only complete, non-delta runs
(#7547). An active acceptance run is a candidate when its generation is
full, both `code_call_materialization` and `inheritance_materialization`
reducer work items succeeded with none in another status, and no
`code_calls` or `inheritance_edges` intent of the generation for the
repository is pending. Among those, it picks runs whose watermark is
missing, older than the run's newest completed intent, or stamped under an
older verdict-schema epoch, ordered `completed_at ASC, repository_id ASC`.
An active delta generation activated after deploy gets no snapshot; the
next full generation does. Until then, dead-code reads for its entities fall
back to the legacy one-hop incoming read. A delta generation the pre-#7547
loader already projected keeps its partial snapshot until the next
generation, because the snapshot reader does not gate on completeness. That
is conservative: rows only add reachability evidence.

The candidate statement (`loader_candidates_sql.go`) gates acceptance rows
first in a `ready` CTE, then reads one `LATERAL max(completed_at)` per run
and joins the watermark once per run. Do not fold it back into one
intent-row join with `GROUP BY`: the runner re-polls nearly back to back
(`ESHU_SHARED_PROJECTION_POLL_INTERVAL`, default 500 ms, and no wait while
inputs remain), and on the QA replica that shape took 4.7 to 8.4 s per call.
The shipped statement took 702.7 ms warm and 5,266 ms cold (`LIMIT 10`). See
(#7547).

The per-run probe (#12926) takes one `max(completed_at)` per traversed
domain, each with `projection_domain` equality, and the outer `max()` of the
two inside the aggregate `LATERAL`. With every key of
`shared_projection_intents_acceptance_completed_idx` (migration 179) bound,
the planner turns each arm into a backward `LIMIT 1` index-only tip, so a
ready run costs two index descents however many intents it holds. The
pre-#12926 `projection_domain IN (...)` form walked every completed
code-edge intent of the run and, at the QA environment's ~94% all-visible, flipped to the
`acceptance_lookup_idx` heap walk (867 GB of `DataFileRead`). The tip choice
depends on migration 522's dependency statistics: without them the run-key
selectivity collapses to `rows=1`, the tip and the heap walk price as an
exact tie, and the planner may take either. Keep the arms inside the
aggregate `LATERAL`: a `GREATEST` of scalar subqueries is flattened into the
candidate and re-evaluated in its `WHERE`, filter, and `ORDER BY`.
`TestPendingReachabilityLoaderProbesEachDomainTip` pins the text shape;
`loader_domain_tip_live_test.go` (row parity with the derived pre-#12926
statement) and `loader_domain_tip_plan_live_test.go` (two backward tips per
ready run at 480 runs) pin the behaviour on live PostgreSQL 18.

The #10870 idle probe (`codeReachabilityIntentCursorSQL`) is the cheap gate
in front of that candidate statement: two per-domain newest-`completed_at`
scans, each an Index Only Scan Backward with LIMIT 1 on the existing
`shared_projection_intents_pending_idx`, so an idle cycle costs O(1) probe
buffers however many runs are ready. Keep it parameter-free (the domains are
the same literals the gate admits) and off the watermark table; the
`TestIntentCursorProbeSQLStaysIndexFriendly` guard pins the shape, and the
live proof (`idle_probe_live_test.go`) pins the plan and the execution
buffer ceiling at fixture scale. Pickup bounds live with the runner; see
`go/internal/reducer/codeintel/README.md`.

## Gotchas / invariants

- `ReplaceRepositoryRows` always stamps the watermark, even for an empty
  (no-Ruby or zero-verdict) replacement, so the upgrade-backfill predicate in
  `LoadPendingCodeReachabilityInputs` cannot loop on it forever.
- Never edit the migration files under `../../migrations`; their checksums
  are load-bearing. Change `CodeReachabilitySchemaSQL()` only alongside a new
  migration, keeping the Go constant and migration SQL byte-identical.
- Keep the package clause as `package reachabilitystore`; callers import the
  `storage/postgres/code/reachability` path without an alias.
- Never import the parent `postgres` package from non-test code here.

## Verification

From `go/`, run:

```bash
go test ./internal/storage/postgres/code/reachability/... -count=1
go vet ./internal/storage/postgres/code/reachability/...
```

Run `scripts/verify-package-docs.sh` from the repository root.

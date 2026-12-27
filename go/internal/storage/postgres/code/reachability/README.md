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
  `LoadPendingCodeReachabilityInputs`, plus optional `DeltaLoadObserver` and
  `Logger` hooks for delta reachability load outcomes (`DeltaLoadOutcomeLoaded`,
  `DeltaLoadOutcomeBaseUnavailable`).
- `CodeReachabilitySchemaSQL()` returns the DDL.
- `CodeReachabilityVerdictSchemaEpoch` is the current verdict schema epoch;
  bump it whenever verdict semantics or the watermark's truncation
  semantics change so every projected repo re-projects exactly once on
  upgrade.
- `CompleteRunGateSQL` is the full-generation completeness predicate
  (`NOT generation.is_delta` plus the four reducer-work and zero-pending-intent
  checks). It stays byte-for-byte unchanged for `eshu-api`'s single-generation
  legacy incoming read (`deadCodeIncomingBoundQuery`) and is also reused to
  verify the base full generation `F` of a delta lineage chain.
- `ReachabilityRunGateSQL` is the loader's five-predicate completeness gate
  (the four completeness checks of `CompleteRunGateSQL` without
  `NOT generation.is_delta`, plus an exclusion for permanently unresolvable
  legacy unfenced non-incremental deltas) so active delta generations are
  scheduled and folded in `loader_delta.go`.
- `LatestCompletedIntentTime` is the #10870 idle cursor: the newest
  `completed_at` across the traversed domains, served by two backward
  LIMIT-1 index-only scans on the existing
  `shared_projection_intents_pending_idx`. `LatestCompletedIntentTimeSQL`
  exposes the exact statement to the live plan-shape proof.

See `doc.go` for the godoc contract.

## Dependencies

- `internal/storage/postgres/db` for the shared `ExecQueryer`/`Rows`/`ReadOnlyRepeatableReadBeginner` contracts.
- `internal/reducer/codeintel` for the row, verdict, and projection-input types.
- `internal/codeprovenance` for confidence ordering when deduplicating folded delta edges.
- `internal/facts` for `facts.ParseDeltaScope` when parsing delta repository facts.
- `pkg/log` for structured scope/repository/generation log attributes on fail-closed delta refusals.
- Its own tests additionally import the parent `internal/storage/postgres`
  package (`postgres.ApplyBootstrap`, `postgres.SQLDB`) for the live
  route-liveness and delta reachability proofs; that is a test-only,
  one-directional dependency and does not create an import cycle in production code.

## Telemetry

`CodeReachabilityStore` exposes `DeltaLoadObserver func(ctx context.Context, outcome string)`
(called with `DeltaLoadOutcomeLoaded` or `DeltaLoadOutcomeBaseUnavailable`) and
optional `Logger *slog.Logger` (structured WARN on fail-closed delta refusals)
so `cmd/reducer` can wire delta reachability counters without adding a
telemetry dependency here. The reducer's `CodeReachabilityProjectionRunner`
(which this store's `InputLoader`/`RowWriter` methods feed) owns runtime
observability for the projection cycle; see `go/internal/reducer/codeintel/README.md`.

## Loader contract

`LoadPendingCodeReachabilityInputs` schedules active full and delta runs
whose reducer work items succeeded, have zero pending `code_calls` or
`inheritance_edges` intents, and are not legacy unfenced non-incremental deltas
(`ReachabilityRunGateSQL`). Among those, it picks runs whose watermark is
missing, older than the run's newest completed intent, or stamped under an
older verdict-schema epoch, ordered `completed_at ASC, repository_id ASC`, and
paginates forward via keyset continuation up to a 100-page safety cap when a
page contains refused delta candidates, emitting a structured `WARN` log
(`event_name="code_reachability.pending_scan_cap_reached"`) if that cap is
exhausted while more candidates remain.

For non-delta candidates, edge loading reads the single generation's completed
`code_calls` and `inheritance_edges` intents directly. For active delta
candidates (`loader_delta.go`, `loader_delta_fold.go`), edge loading runs inside
one `READ ONLY REPEATABLE READ` transaction (logging a one-time structured WARN
if the database handle does not support snapshot transactions):

1. Re-verifies inside the snapshot that `generationID` is still `status = 'active'`
   and `ingestion_scopes.active_generation_id = generationID`, then resolves
   the ordered lineage chain `[F, D1, ..., Dk]` (bounded at 33 links):
   fenced incremental git chains walk backward via `delta_baseline_commit_sha ->
   source_commit_sha` strictly backward in `(activated_at, generation_id)` with
   a `visited` cycle guard; legacy cumulative deltas (`delta_incremental != 'true'`)
   resolve `[F, Dk]` directly at `union_base`; unfenced incremental filesystem
   deltas (`delta_incremental = 'true'` with empty commit SHAs) resolve the
   newest prior activated full `F` and intervening activated deltas by
   `(activated_at, generation_id)`.
2. Verifies `F` has an accepted run passing `CompleteRunGateSQL` (and every
   intermediate `Di` passes `ReachabilityRunGateSQL`), and probes
   `generation_retention_events` for every superseded link in `[F, D1, ..., D(k-1)]`.
   Any missing, pruned, incomplete, superseded, cyclic, or over-depth lineage
   fails closed with no projection input returned and no watermark stamped.
3. Loads repository facts (`domain_family = 'code'`) for `repo_path` and
   `delta_*_relative_paths`, loads completed non-refresh intents across the
   chain, normalizes absolute and relative paths to canonical repo-relative
   form, folds `[F, D1, ..., Dk]` by retracting prior edges whose source file
   was changed or deleted at `Di`, validates surviving source and target
   liveness against `content_entities` in one PK lookup (dropping edges with
   deleted sources even when `caller_file` is absent), unambiguously rebinds
   moved same-repo callees in modified files (by `scip_symbol` or unique
   `(relative_path, entity_name, entity_type)`, never rebinding cross-repo
   callees onto same-repo entities), drops deleted/stale/ambiguous targets,
   deduplicates, and sorts deterministically by `(source_entity_id,
   target_entity_id, relationship_type)`.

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

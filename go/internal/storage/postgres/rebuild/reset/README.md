# internal/storage/postgres/rebuild/reset

Clears the Postgres dedup state a graph rebuild-from-facts has to get past
(#4594).

## Why this package exists

Eshu's graph is a projection of Postgres facts. Disaster recovery is therefore
supposed to be: restore Postgres, wipe the graph, `POST
/api/v0/admin/recover-generations` with `all_scopes: true`, wait. That rebuilt
source-local structure — repositories, files, functions, classes, directories —
and stopped there. Everything a reducer domain owns stayed missing.

The cause is that five pieces of Postgres state survive a graph wipe, and each
one independently tells the pipeline the work is already finished:

| State | Why it blocks the rebuild |
| --- | --- |
| Succeeded reducer `fact_work_items` | The re-projection re-derives the same intent ids, and the enqueue is `ON CONFLICT (work_item_id) DO NOTHING`. Every one collides and is dropped. |
| `shared_projection_intents` with `completed_at` set | Partition workers drain only `completed_at IS NULL`, and the upsert's `COALESCE` refuses to reopen a completed row. |
| `graph_projection_phase_state` rows | They assert canonical nodes are committed. After a wipe that is false, and the edge Cypher is `MATCH`-only — so admitted work matches nothing, writes nothing, and still acks `succeeded`. |
| Active `relationship_generations` | The phase wipe does not touch them, so the re-projection's resolved read keeps serving the prior wave's rows as current truth. |
| `shared_projection_acceptance` rows (#7673) | They grant the repo_dependency lane projection authority for the refinalized generation, so it keeps writing edges for history instead of rebuilding. The re-projection's intent commits re-advance them. |

The third is the dangerous one: it fails silently and reports success. The
fourth gets a fence of its own (see `refinalize.go`): retirement commits only
over drained reducer leases, so a running resolver cannot re-activate its
generation stale.

## What it does not do

It does not change either dedup guard. Both are correct for ordinary operation,
where shard drains, reopens, and retries all depend on completed work staying
completed. The reset is scoped to the recovery path and to the generations one
refinalize is rebuilding, so ordinary indexing pays nothing for it.

## Exported surface

- `AffectedGenerationsQuery(filter) (string, []any)` — the read that materializes
  the `(scope_id, generation_id)` set one refinalize covers: an active scope
  through its active generation, and a failed scope with no active generation
  through its newest failed generation (#7116). It also classifies every scope it
  could not cover with a `skip_reason`. The caller runs it once, first, inside
  its transaction.
- `Generations` — that set, held as index-aligned arrays, including whether
  each generation is a delta (`IsDelta`, #7797). Build it with `Append` or
  `AppendSelected`; `Args` hands the pair arrays to a statement.
- `RequestDeltaActiveReindex`, `Generations.DeltaActive`, and `RequestReindex` — classify the covered
  generations that are deltas (`reindex_requested` for a git default-branch
  scope as `recovery.IsGitDefaultBranchScope` decides, `reindex_unsupported`
  otherwise) and record a per-repository reindex
  watermark for the requested ones inside the refinalize transaction.
  `RequestReindexQuery` is byte-identical to the `POST /api/v0/admin/reindex`
  upsert in `storage/postgres/maintenance`; a test there pins the two. It lives
  here because the maintenance store imports `runtime`, which the postgres root
  must not import.
- `ApplyPreRetirement(ctx, tx, generations) (Counts, error)` and
  `RetireResolutionGenerations(ctx, tx, generations) (int, error)` — run the
  reset steps inside the caller's fenced transaction, against the same bound
  generation set.
- `ReadAffectedGenerations` returns the `Generations` set plus a
  `recovery.SkippedScopes` report built from the same statement; a named scope id
  with no `ingestion_scopes` row is reported as `unknown_scope`.
- `WaitForReducerDrain`, `AcquireReducerClaimFence`,
  `AcquireReducerClaimFenceWithAdmission`, `RefinalizeReducerClaimFenceQuery`,
  `EnqueueProjectorWork`, and `AssertRetirementFenced` — the ordered
  coordination the caller runs in its transaction around `Apply`: read the set
  once, wait out in-flight reducer leases (bounded), fence claims and target
  scope enqueues, re-enqueue projector work, then confirm before commit that no
  live reducer leases remain. `InflightReducersError` is the abort signal.
  `retry.go` bounds retries on `55P03`/`40P01` until the ordered row-lock fence
  succeeds, then leaves the caller's transaction context in control through
  commit.
  `Queryer`/`Rows` are narrow local interfaces so this package never imports
  its caller.
- `Counts` — how many rows each reset touched, surfaced to the operator in the
  `recover-generations` response.
- `Execer` — the narrow `ExecContext` surface, declared here so the dependency
  runs one way: `postgres` imports `reset`, never the reverse.

## Invariants

- **Terminal state only.** The reducer delete is scoped to `succeeded`. Claimed
  and running rows hold live leases a rebuild must not yank; `dead_letter` and
  `failed` belong to the replay endpoint and contributed nothing to the pre-wipe
  graph.
- **Retire only over drained reducers.** After the lock-free drain and before
  any transaction write, recovery takes ordered `FOR NO KEY UPDATE` row locks
  (`ORDER BY work_item_id COLLATE "C"`) on non-terminal reducer
  `fact_work_items` rows for the refinalized `(scope_id, generation_id)` pairs,
  then acquires exclusive per-scope reducer-enqueue advisory locks in sorted
  order (rows before advisory lock to match `Ack -> Enqueue`), then runs a
  second row-lock pass to capture any row inserted in the gap, for the
  immediate live-lease recheck, projector re-enqueue, four dedup resets,
  relationship retirement, pre-commit live-lease assertion, and commit
  (#12919). Ordering by `work_item_id COLLATE "C"` prevents lock-order
  inversions between concurrent recoveries. Because queue claims use `FOR
  UPDATE SKIP LOCKED`, workers skip the locked target rows and keep claiming
  unrelated scopes without blocking, while claim-fenced publication's `SELECT
  FOR UPDATE` still serializes against the held `FOR NO KEY UPDATE` row lock
  and concurrent `ReducerQueue.Enqueue` for target scopes serializes on the
  per-scope advisory lock. `AssertRetirementFenced` unconditionally rechecks
  live leases before commit to also catch rolling-upgrade skew from older
  binaries without the shared enqueue advisory lock. The generation retirement
  also carries a live-lease guard: it changes rows only when no reducer row
  holds a live lease (`claimed`/`running` with `claim_until > now()`) on the
  refinalized pairs. A resolver that claimed before the refinalize would otherwise get its
  generation retired mid-flight, then re-activate it with stale rows while its
  success ack dedupes the re-emitted intent (#6184 P1 review). The caller waits
  out the drain first and aborts past its bound; the immediate recheck after
  lock acquisition rejects a claim that won after the last poll. Expired leases
  are reclaimable, not in-flight. A resolver still running after expiry cannot
  republish: relationship-generation activation locks and validates its exact
  `(work_item_id, last_attempt_at)` claim and requires the lease to remain live.
  The row-lock fence is recovery-only, scoped to the target pairs, and bounded
  by the five reset statements plus commit.
- **Delete, do not reset to pending.** A pending row is claimable before the
  projector re-run that owns its inputs has committed anything, which is the same
  silent-incompleteness defect this package exists to fix. Reset-to-pending also
  violates `fact_work_items_container_image_identity_v2_status_check` outright.
- **Reopen shared intents, do not delete them.** The payload is the drain's
  input. A domain that does not re-emit an identical intent would otherwise lose
  its edges entirely.
- **The projector re-enqueue never lowers `attempt_count`.** Every projector
  worker shares one lease owner, so `work_item_id` and `attempt_count` are the
  claim fence (#11185). The upsert keeps the count, sets
  `replay_attempt_baseline` to it, and resets both refund counters, which gives
  the row a new row's retry budget. It still displaces a worker that holds the
  row live; that worker's next Heartbeat, Fail or Ack is refused.
- **One transaction with the re-enqueue.** A refinalize must not leave the queue
  re-enqueued while its downstream state still says the work is done — that
  half-applied state is invisible until the graph comes back short.
- **All-scopes drops the clause.** It never passes an empty array:
  `scope_id = ANY('{}')` matches no rows, so a rebuild would report success and
  leave the graph empty.
- **A delta re-projection requests its own repair (#7797).** A delta
  generation restores only its changed files onto a wiped graph. The refinalize
  upserts `repository_reindex_requests` for each delta-active git default-branch
  scope after the claim fence and the projector re-enqueue, in the same
  transaction, so the request commits or rolls back with the re-enqueue. The
  upsert adds `ROW EXCLUSIVE` on that table plus row locks on the named scopes.
  Its only other writer, the admin reindex route, is one autocommit statement
  that takes no `fact_work_items` lock, and the git collector only reads the
  table with a plain `SELECT`, so the upsert adds no lock cycle
  (`TestRefinalizeDeltaActiveReindexLockContention`).
- **One read of `ingestion_scopes` per refinalize.** The transaction is READ
  COMMITTED, so every statement that reads that table gets its own snapshot. Two
  reads mean an ingester activating a generation mid-refinalize can have the
  enqueue rebuild G1 while a reset clears G2's dedup state: G1 stays
  deduplicated and never rebuilds, G2 loses state it will never replay. The read
  happens once and every statement binds its arrays.

## Known limits

The read takes no row locks, so an activation racing a rebuild wins and simply
lands outside that refinalize — the operator rebuilds the generation that was
active when the command ran. Locking `ingestion_scopes` instead would put an
ingester behind a whole-deployment rebuild and buy no truth.

Restoring projector→reducer causality does not buy every reducer→reducer
ordering guarantee. The canonical-code quiescence gates now preserve the
measured `CALLS`, `CORRELATES_DEPLOYABLE_UNIT`, `HANDLES_ROUTE`, and `RUNS_IN`
lanes in a single pass, but workload-instance deployment materialization still
has identity drift under clean and interrupted rebuilds. See
(#6184).

## Verification

Live Postgres tests live in the parent package, because they drive the whole
operation through `RecoveryStore.RefinalizeScopeProjections`:

```bash
cd go && go test ./internal/storage/postgres \
  -run 'Refinalize(RebuildReset|.*Reducer|.*Claim|DeltaActive)|RelationshipStoreClaimFencedActivation' \
  -count=1
```

End-to-end: `scripts/verify-graph-rebuild-from-facts.sh`.

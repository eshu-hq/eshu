# Postgres Crossplane cross-scope redrive store

## Purpose

 shipped the Crossplane Claim -> XRD `SATISFIED_BY` correlation ungated
within a repo, but left a cross-scope false-negative window open: if the XRD
platform repo is ingested for the first time AFTER a Claim repo's latest
generation, the Claim's own materialization pass runs with zero XRD facts
visible and produces no edge — a false negative that, for a Claim repo that
stops changing, never self-heals. This package closes that window with a
durable, bounded, paged sweep — deliberately NOT an inline fan-out inside
`ProjectorQueue.Ack`'s transaction (a rejected earlier design: unbounded
target discovery inside a fixed six-statement generation-activation
transaction risks stale-lease commits and unbounded lock hold time).

Since an XRD contributes one discovery key per non-empty kind: its
`(group, claim_kind)` for Claims and its `(group, kind)` (`spec.names.kind`)
for direct Composite Resources. A cluster-scoped-only XRD (no `claimNames`)
still yields its composite key. Both keys bind the same discovery text at
`$2` and the same ledger column (`xrd_claim_kind` holds the matched
K8sResource kind), so the query, index, and ledger fence are unchanged.

## Ownership boundary

This package owns the sweep's target-discovery queries, the claim/completion
state, the already-satisfied Claim ledger, and the per-scope Composition
target-key store (`CrossplaneSatisfiedByRedriveSweeper`,
`CrossplaneRedriveStateStore`, `CrossplaneRedriveTargetLedgerStore`, and
`CrossplaneCompositionTargetStore`). The parent `postgres` package
keeps the schema bootstrap registry (`BootstrapDefinitions`) that the
`migrations/076_crossplane_satisfied_by_redrive_state.sql` migration
registers against, and keeps `ProjectorQueue.Ack`'s post-commit trigger
(`runCrossplaneRedriveHook`), which calls `Sweep`. `cmd/projector` owns the
write wiring: it constructs the sweeper and runs
`runCrossplaneRedriveCatchUpLoop`, the periodic caller of `SweepBatch`.
`cmd/reducer` constructs the target ledger store for the materialization
handler. `internal/reducer/crossplane` owns the
`CrossplaneSatisfiedByMaterializationHandler` that writes the ledger.

## Exported surface

- `CrossplaneSatisfiedByRedriveSweeper` with `Sweep`, `SweepBatch`,
  `CrossplaneRedriveSweepResult`, and `CrossplaneRedriveIntentReplayer`.
- The discovery text `ListCrossplaneRedriveTargetScopesQuery`, its free
  placeholder `CrossplaneRedriveDeltaBaseGenerationParam`, and the delta-base leg
  contract: `CrossplaneRedriveDeltaBaseTargetLister` (the sweeper's
  `DeltaBase` field, implemented by `facts/store.FactStore`),
  `CrossplaneRedriveTargetPage`, `CrossplaneRedriveTargetScope`, and
  `QueryCrossplaneRedriveTargetScopes`.
- `CrossplaneRedriveStateStore` with `NewCrossplaneRedriveStateStore`,
  `EnsureQueued`, `ClaimExact`/`ClaimBatch`, `MarkCompleted`, and
  `CrossplaneRedriveClaim`.
- `CrossplaneRedriveTargetLedgerStore` with
  `NewCrossplaneRedriveTargetLedgerStore` and `RecordRedriven`.
- `CrossplaneCompositionTargetStore` with
  `NewCrossplaneCompositionTargetStore`, `ReplaceScopeTargets`,
  `UpdateConfirmedXRD`, and `ListCrossplaneCompositionRedriveTargetScopesQuery`.

See `doc.go` for the godoc contract.

## Files

- `query.go` — the cross-scope target-scope discovery query
  (`ListCrossplaneRedriveTargetScopesQuery`), keyset-paginated on `scope_id`,
  `LIMIT`-bounded. Exported so the parent package derives the delta-base leg
  from it.
- `state.go` — `CrossplaneRedriveStateStore`: `EnsureQueued`,
  `ClaimExact`/`ClaimBatch` (`FOR UPDATE SKIP LOCKED`, returning a bumped
  `claim_fencing_token`), `MarkCompleted` (fenced by that token, not
  `claimed_by`).
- `ledger.go` — `CrossplaneRedriveTargetLedgerStore.RecordRedriven`: durably
  marks a target scope already re-driven against one (group, claim_kind)
  identity. Called ONLY from
  `crossplane.CrossplaneSatisfiedByMaterializationHandler`, strictly after it
  commits a SATISFIED_BY edge — NEVER from the sweep. See the fence (3) entry
  below for why.
- `composition_targets.go` — `CrossplaneCompositionTargetStore`
  (`ReplaceScopeTargets`, `UpdateConfirmedXRD`) and
  `ListCrossplaneCompositionRedriveTargetScopesQuery` for the cross-scope
  Composition redrive leg (`read="composition"`).
- `sweep.go`, `sweep_batch.go` —
  `CrossplaneSatisfiedByRedriveSweeper.Sweep` (the live post-Ack trigger path)
  and `.SweepBatch` (the startup/periodic catch-up recovery path); both share
  `runClaimedFanOut`.
- `sweep_delta_base.go` — the delta-base leg contract, the leg order
  (`runLegs`), and the per-leg telemetry.

## Dependencies

- `internal/storage/postgres/db` for the shared `ExecQueryer`/`Queryer`
  contracts.
- `internal/storage/postgres/facts/payload` for exact-int64 fact payload
  decoding (`payloadstore.UnmarshalFactPayload`).
- `internal/telemetry` for the sweep instruments.

## Fences

All three fences are required by the design and enforced in
`ListCrossplaneRedriveTargetScopesQuery` / `sweepJoinKey`. The delta-base
leg (fence 4) reaches the claims the active-generation fence hides, and
the execution fence (fence 5) keeps a scheduled replay alive across a
same-scope activation that lands before the reducer runs it:

1. **Active-generation fence**: the target-discovery join requires
   `scope.active_generation_id = fact.generation_id`, and `sweepJoinKey`
   re-checks `isCrossplaneXRDGenerationStillActiveQuery` before every page —
   if the XRD's OWN generation is superseded mid-sweep, the sweep stops
   without resurrecting stale intents (the new generation's own activation
   enqueues its own fresh sweep).
2. **Active-claim fence**: the same join restricts every Claim candidate to
   the TARGET scope's current active generation.
3. **Already-satisfied-for-this-identity fence**: a `NOT EXISTS` subquery
   against `crossplane_satisfied_by_redrive_target_ledger` skips a target
   scope already recorded for this EXACT (group, claim_kind) identity.
   **This fence was originally shipped keyed on a timestamp**
   (`fact_work_items.updated_at > xrd_fact.observed_at`, "already ran with
   this exact XRD visible") **and was found ineffective in review**: an XRD
   fact's own `observed_at` is threaded per-generation at ingestion time
   (`git_content_fact_envelopes.go`/`git_source_processing.go`) and therefore
   strictly advances on every resync of the platform repo even when the
   XRD's (group, claim_kind) is completely unchanged, so `updated_at > $5`
   was false for every previously-satisfied target on every subsequent sync —
   the fence never actually skipped anything.

   The ledger table that replaced it went through TWO iterations of its own.
   **Iteration 1 (also rejected in review) had the SWEEP write the ledger
   entry immediately after `ReplayCrossplaneSatisfiedByMaterialization`
   returned.** A successful call confirms durable scheduling on the stable
   work item; it neither waits for nor establishes successful handler or edge
   completion. Because
   reducer auto-retry-on-dead-letter is disabled by default
   (`cmd/reducer/poison_liveness_wiring.go`), an intent that enqueued
   successfully but later dead-lettered (a handler bug, or an infra outage
   exceeding the retry budget) would leave the ledger PERMANENTLY and
   SILENTLY marking that (target scope, XRD identity) satisfied — the
   ledger's primary key is not generation-scoped and never expires — reopening
   the exact false-negative window exists to close, worse than the
   original bug because it is silent and permanent.

   **The shipped design instead has
   `crossplane.CrossplaneSatisfiedByMaterializationHandler` write the ledger
   entry itself, strictly after `WriteCrossplaneSatisfiedByEdges` succeeds**
   (`recordRedriveLedger`, one entry per distinct `(claim_group, claim_kind)`
   among the rows it actually wrote an edge for). The sweep's `sweepJoinKey`
   no longer touches the ledger at all — it only requests durable replay.
   If another sweep runs before the ledger is written, it can safely request
   the same target again: the stable-item replay
   in `ReplayCrossplaneSatisfiedByMaterialization` is idempotent on the
   target's own per-scope `EntityKey`, so redundant scheduling cannot create
   a second work item. A running target keeps its lease and receives durable
   replay debt; its ACK returns the same item to pending for one fresh pass.
   If the stable item is dead-lettered or otherwise terminal, scheduling
   returns false and the sweep remains claimed for catch-up or operator repair.
   Once a target scope has an
   actual edge committed for a (group, claim_kind) identity, re-running its
   materialization again for the SAME identity is a deterministic no-op (a
   pure function of that target's own unchanged facts plus the same
   active-XRD set), so skipping it forever is correct. A LATER, genuinely new
   Claim generation in the target scope needs no ledger check at all: its own
   projector-triggered SATISFIED_BY intent resolves directly against the
   already-active XRD.

4. **Delta-base leg**: a claim that lives only in the base full
   generation of a delta-active scope (the delta did not touch its file) is
   invisible to fences 1 and 2, and a quiet repository gets no new
   generation to re-run its own intent. `facts/store.FactStore` implements
   `CrossplaneRedriveDeltaBaseTargetLister` by deriving the base text from
   `ListCrossplaneRedriveTargetScopesQuery` with
   `deriveDeltaOverlayBaseQuery`, bound at `$6` to the candidate base
   generation ids of the delta-active scopes with a baseline
   (`deltaOverlayBaseGenerations(readDeltaOverlayTargets)`). It is
   never a hand-copied predicate. The base leg keeps fence 3 and returns the
   active delta id. It applies no overlay, so a scope whose delta deleted
   the claim is still scheduled. The handler is the only truth writer: it
   reads the overlaid snapshot and writes nothing for that claim. A nil
   `DeltaBase` keeps the active leg only.

   Leg order (`runLegs`): the active leg pages every join key to its end,
   then the delta-active scope lookup runs once per sweep, then the base leg
   pages every key with its own cursor. `seenTargets` schedules a scope
   found by both legs once. This order closes the race:
   - A scope that was delta-active when its active page ran was delta-active
     before the lookup, so the base leg reaches it.
   - A scope that turns delta-active after its active page ran was
     full-active at that moment, so the active leg scheduled it against
     that generation. If the delta activates before the reducer runs the
     intent, fence 5 below re-runs the intent against the delta's active
     snapshot even though a delta that touches no K8s file derives none of
     its own (closing the scheduling-to-execution window the
     first version of this list recorded).
   - A scope that turns full-active after the lookup is dropped at
     execution by the base text's `is_delta` and `status = 'active'`
     predicates. Its new full generation's own claims derive its own intent.

   Reading the lookup before the active legs would lose the first case. A
   delta that touches no K8s file derives no SATISFIED_BY intent of its own,
   because the projector builds intents only from a generation's own facts
   (`generationOwnedFacts` in `internal/projector/runtime/projection.go`).
   `TestRunLegsReadsDeltaGenerationsOnceAfterEveryActivePage` pins the order.

5. **Execution rebind**: a SATISFIED_BY intent is keyed per scope,
   not per generation — its `EntityKey` names only the scope, and the
   handler materializes the scope's active snapshot. Two mechanisms keep
   such an intent runnable when its scheduling generation is superseded
   before execution. The claim-time inactive-generation sweep spares the
   domain conditionally: a stale row is terminalized only when a
   newer pending/retrying sibling for the same scope is locked in the same
   claim and carries the debt forward, so a sole still-pending replay
   stays claimable instead of being terminalized, while a backlog of
   per-generation rows coalesces onto the newest carrier.
   `Runtime.execute` then rebinds the claimed intent to the scope's active
   generation (`ActiveGeneration`, `postgres.NewActiveGenerationID`) and
   re-checks freshness before dispatch; the handler writes under the
   successor generation and the result's evidence summary records the
   rebind. The rebind is this domain only: every other domain's intent
   carries generation-scoped facts and keeps the terminal superseded
   result. Activation churn that outruns the bounded rebind budget
   returns the retryable, non-counting `GenerationRebindExhaustedError`
   instead of dropping the intent. The same-scope conflict key still
   fences two generations' items from executing concurrently, and a
   successor that derived its own intent converges idempotently (retract,
   then the same MERGE rows). Pinned by the `quiet_delta_replay` subtest
   of `TestCrossplaneSatisfiedByRedriveClosesXRDLagWindowLive` (pending
   and claimed interleavings plus concurrent claimers over the real
   queue) and the `TestRuntimeExecuteRebind*` unit tests.

Trigger: `ProjectorQueue.Ack` calls `runCrossplaneRedriveHook` AFTER its own
transaction commits (never inside it), which calls `Sweep`. The hook is a
no-op unless `CrossplaneRedrive` is wired; a hook failure is logged and never
fails Ack — the generation is already correctly activated by that point.

**Crash/error recovery requires the catch-up loop, not just the live hook.**
A `Sweep` call that errors partway through the paged fan-out (a transient DB
blip) or whose process crashes mid-sweep leaves
`crossplane_satisfied_by_redrive_state` `'claimed'` with an expiring lease
that nothing else ever rechecks on its own — the remaining un-swept target
scopes would otherwise be stuck forever, reproducing the exact unbounded
false-negative window exists to close, now triggered by crash/error
instead of ingestion order. `cmd/projector` runs
`runCrossplaneRedriveCatchUpLoop` as a background goroutine alongside the
main projector `Service.Run` loop (started in `main.go`, sharing its
shutdown context): every `crossplaneRedriveCatchUpInterval` tick it calls
`SweepBatch`, which reclaims up to `crossplaneRedriveDefaultCatchUpBatchSize`
`'queued'` or lease-expired rows via `ClaimBatch` and re-runs the fan-out for
each. A per-tick error is logged and the loop continues — an auxiliary
recovery pass must never take down the primary projector service. `main.go`
joins the catch-up goroutine via a `sync.WaitGroup` before it returns (and
therefore before its deferred `db.Close()` fires): defers run LIFO, so the
`wg.Wait()` defer, registered after `db.Close()`'s, runs first, ensuring a
tick that is mid-`SweepBatch` at shutdown finishes against a still-open `db`
instead of racing a closed one. `cmd/projector/crossplane_redrive_catchup_test.go`
proves the tick calls `SweepBatch`, swallows its error, and that the loop
returns promptly on context cancellation, all against a fake
`crossplaneRedriveBatchSweeper` (no real Postgres needed).

## Gotchas / invariants

- Non-test code does not import the parent `postgres` package, so root can
  import this leaf without a cycle. Tests import root only for the
  `SQLDB`/`SQLQueryer` wrapper types, `ApplyBootstrap`, and the
  `ReducerQueue`/`FactStore` constructors. The shared seed and assertion
  helpers live in this package's own external test files; the private
  production symbols external tests need (the sweep outcomes) are exposed
  through `export_test.go`, never hand-copied. The discovery text is
  exported.
- `ListCrossplaneRedriveTargetScopesQuery` must keep its two active
  fragments written exactly once (`AND scope.active_generation_id =
  fact.generation_id` and `AND generation.status = 'active'`), leave `$6`
  unused, and keep its DISTINCT `(scope_id, generation_id)` branch: the
  delta-base leg is derived from this text, and
  `TestCrossplaneRedriveDiscoveryReshapeDifferentialLive` (root package)
  compares it with its per-claim and earlier forms.
- `RecordRedriven` MUST be called ONLY from
  `crossplane.CrossplaneSatisfiedByMaterializationHandler`, strictly after it
  commits a SATISFIED_BY edge — NEVER from the sweep's enqueue path.
- `ReplayCrossplaneSatisfiedByMaterialization` MUST reuse the exact same
  per-scope `EntityKey` (`"crossplane_satisfied_by_materialization:" +
  scopeID`) the projector's own trigger uses. A divergent per-XRD-generation
  identity would break the queue's natural dedupe and could double-process a
  target scope.
- A replay of a claimed or running target must set
  `cross_scope_replay_required` without changing its lease. A successful ACK
  then returns that same work item to pending. A dead-lettered target is not
  reopened by the sweep; false scheduling is an error and cannot complete the
  XRD sweep. The catch-up loop retries after lease expiry, while the
  live-hook `sweep_error` counter and structured error log expose the stalled
  target; periodic catch-up logs its error.
- `CrossplaneRedriveStateStore.MarkCompleted` is fenced by the bumped
  `claim_fencing_token`, NOT by `claimed_by`. `Owner` is a static
  per-process-class string shared by every replica and the catch-up scanner,
  so a `claimed_by`-only fence would let a stale invocation whose lease was
  reclaimed by another invocation under the SAME owner string silently
  complete a claim it no longer holds.

## Telemetry

Low-cardinality only, no per-scope/per-XRD label:
`eshu_dp_crossplane_redrive_sweeps_total` (by `outcome`:
`no_active_xrd`/`already_in_progress`/`completed`/`reclaimed_mid_sweep`/
`sweep_error`), `eshu_dp_crossplane_redrive_targets_enqueued_total` and
`eshu_dp_crossplane_redrive_pages_processed_total`, both by `read`: `active`,
`delta_base`, or `composition`, the discovery leg that found the target or ran
the page. A target multiple legs reach counts once, for the first leg that
found it. A rising `delta_base` count means delta-active Claim scopes are
being re-driven from their base. A rising `composition` count means
Composition scopes whose `confirmed_xrd_uid` differed from an activating XRD
are being re-driven. No `delta_base` series at all, while scopes are
delta-active, means the leg is not wired.

## Related docs

- [Postgres storage](../README.md)
- [Shared database contracts](../db/README.md)

## Verification

From `go/`, run `go test ./internal/storage/postgres/crossplane/... -count=1`
and `go vet ./internal/storage/postgres/crossplane/...`. From the repository
root, run `scripts/verify-package-docs.sh`.

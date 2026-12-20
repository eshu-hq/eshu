// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

# Deferred Backfill Engine

## Purpose

The backfill package owns the deferred relationship backfill engine:
corpus-wide backward-evidence discovery, bounded per-repository batch
writes, the per-partition fan-in that publishes readiness and the
partition memo, the per-commit new-repository backfill, and the
generation freshness guard the commit path consults. It was extracted
from the postgres package root (issue #7794) so the engine logic ships
separately from commit-path orchestration.

## Ownership boundary

The engine owns pure backfill logic, its SQL, and the `Store` seam. The
root `IngestionStore` owns commit-path orchestration: building a `Store`
with all seams supplied (`backfillStore`, including the #11104
`WakePhaseWaitsAfterCommit` re-wake the fan-in calls after each readiness
commit), the post-commit transaction,
the skip orchestration, the reproject transaction, and the catalog cache.
The engine never imports the parent postgres package.

The fan-in also honors an optional `PostCommitHook` on the phase store the
seam builds. A store that holds side effects until its transaction commits
(the root phase store holds its waiting-wake requeue counts) implements
`AfterCommit(ctx)`. The fan-in calls it exactly once, after `Commit` succeeds
and before the #11104 re-wake, and never for a skipped partition or a failed
commit, so a rolled-back publish counts nothing. A store without the hook is
unaffected.

The `targeted` child owns partition-scoped maintenance and its reopen
transaction. Three shipped whole-pass reopen listings and shared replay-floor
fragments live in `reopen_sql.go`; root keeps constant aliases for existing
consumers. The child derives bounded listings once from those strings. The
#8294 completion wake in the parent package is the one other composer: it
imports the exported `ScopeReplayFloorCTE` / `ScopeReplayFloorJoins`
aliases so its candidate set carries this same single floor text.

`reopen_fingerprint_sql.go` holds the `deployable_unit_correlation`
changed-evidence gate (#8283): the input-row predicate and digest both the
fused read and the reopen listing render, the gated listing
`ListDeployableUnitReopenCandidatesQuery` (the same floor fragments plus an
`input_changed` column, the stage marker exactly once), its scanner, and the
claim-fenced success write. resolved rows are immutable, so the sha256 of the
sorted `resolved_id` set identifies their content. The listing takes no lock.
The same file holds the #8316 graph-loss repair SQL: the fingerprint
invalidation for removed repositories (single `$1 = ANY(repo_ids)` and batch
overlap forms) and the bounded admitted-anchors listing feeding the gap
reconciliation, plus the anchors scanner.

## Exported surface

- `Store`, `NewStore` — engine handles plus the two seams the engine must
  not import from the parent: the catalog loader and the evidence/phase
  store constructors
- `RunAllRelationshipEvidence`, `RunDeferredBackfillBatchesWith`,
  `PublishDeferredBackfillPartitions`,
  `BackfillRelationshipEvidenceForNewRepositories`, `BackfillScopedCatalog`
  — pass and per-commit entry points
- `LoadRepositoryCatalog`, `LoadActiveRepositoryGenerations`,
  `LoadActiveGenerationForScope`, `LoadActiveScopeGenerationPartitions`,
  `LoadDeferredAnchorScopedRelationshipFacts`,
  `LoadDeferredScopedFactsAcrossPartitions`,
  `StreamAnchorScopedRelationshipFactsByPartition`,
  `StreamAnchorScopedRelationshipFactsByPartitionPaged` — loaders the root seam
  and the proofs drive
- `DecideUnchangedGeneration`, `UnchangedGenerationCandidate`,
  `GenerationNeedsDuplicateCheck`, `RecordSkippedRefresh` — the duplicate
  decision and its skip accounting (`RecordSkippedRefresh` also increments
  `eshu_dp_ingestion_generation_outcomes_total{outcome="skipped"}` by
  collector kind, #10020)
- `RefuseDestructiveSuccessor` — the #7926 successor-emptiness backstop
  predicate: refuses an empty or sharply shrunken successor over a
  content-bearing prior unless the generation carries trusted deletion.
  The shrink arm compares like for like (#8750): the root passes the
  prior's collector rows (the reducer-prefixed rows a reducer writes back
  into a generation are excluded), never every row of the generation.
- `DecideSuccessor`, `SuccessorGuardInput`, `SuccessorGuardDecision`,
  `DecideDeltaFileUnion`, `DecideNonCarriedLoaderFailure` — the #8750/#12590
  decision for one commit. A full successor goes through
  `RefuseDestructiveSuccessor` against the prior's collector rows; when that
  refuses and `HasNonCarriedLoaderFailure` is set (a full AWS successor
  recorded a transient whole-service loader failure for a non-carried service
  whose own rows are absent), `DecideSuccessor` sets `NeedsNonCarriedProbe`
  with rule `non_carried_loader_failure`, the root probes the prior's failed
  non-carried rows and `aws_warning` rows, and `DecideNonCarriedLoaderFailure`
  compares surviving non-warning facts against the remaining comparable prior
  rows (still refusing warning-only successors, zero-excluded priors, and
  surviving shrinks under half). A git delta successor is sized by its projected file
  union against its anchor, the newest projected full generation at
  `DeltaBaselineCommitSHA`, resolved by the root with the same resolver the
  projector overlays on. `DecideSuccessor` first applies the zero-query
  lower bound `anchorFiles - |touched ∪ live| + live`. A bound at or above
  half the anchor's files stores. Under half it sets `NeedsProbe`, the
  root counts the anchor files inside `touched ∪ live` with one probe, and
  `DecideDeltaFileUnion` refuses only when the exact union holds under half
  the anchor's files. A delta with no anchor stores, so the projector's
  base-missing refusal arms the reindex watermark. The `Rule` it returns is
  one of the closed `telemetry.SuccessorGuardRule*` values. Its
  `PriorCollector` and `PriorOrphan` come from the larger of the
  duplicate-check candidate and the scope's active generation (#8750 F1),
  which the root picks before calling it, and re-picks on the commit
  transaction when the scope changed after that sizing (#8750 window).
  Covered collectors (each with an explicit operator attestation surface,
  #8267, #8329): `jira` (`allow_empty_successor` target key),
  `pagerduty` (`allow_empty_successor` target key), `confluence`
  (`ESHU_CONFLUENCE_ALLOW_EMPTY_SUCCESSOR`), `aws` (`allow_empty_successor`
  scope key or `ESHU_AWS_ALLOW_EMPTY_SUCCESSOR`), `oci`
  (`allow_empty_successor` target key or
  `ESHU_OCI_REGISTRY_ALLOW_EMPTY_SUCCESSOR`), `tfstate`
  (`allow_empty_successor` runtime key or `ESHU_TFSTATE_ALLOW_EMPTY_SUCCESSOR`,
  gated on the legitimate-empty shape: snapshot only, zero body facts), and
  component extensions (SDK `Generation.trusted_deletion`, forwarded by the
  extension host).
  Uncovered collectors (for example `security_alerts/alertruntime`) have no
  attestation path: a legitimately emptied scope stays on its prior generation
  and the refusal recurs every tick under `destructive_successor_refused`
  until the scope regains content.
- `BuildDeferredScopedFactQueryParams`, `DeferredScopedFactQueryParams`,
  `BuildDeferredRepoIDRegex`, `DeferredRepoIDReferenceKeys`,
  `DeferredCatalogFingerprint`, `NewDeferredBackfillPartitionMemoStore`,
  `ApplyDeferredPartitionMemoGate`,
  `ListUnchangedPartitionsNeedingPublicationQuery` — query-arg derivation,
  memo gating, and the fan-in unchanged-partition check
- `LatestGenerationCTE`, `List*Query`, `Active*Query` constants and the
  `DeferredRelationshipFamily*SQL` fragments — the shipped SQL the root
  differential proofs derive from, never hand-copy
- `TerraformRemoteStateLoader`, `Store.LoadTerraformRemoteState`,
  `Store.LoadTerraformRemoteStateIndex`,
  `ErrTerraformRemoteStateLoaderRequired`,
  `RecordTerraformRemoteStateResolution` — the required remote-state port
  (#12701) both passes call once per pass, and its shared signal
- `TerraformRemoteStateRetraction`, `TerraformRemoteStateRetractionFor`,
  `Store.WithTerraformRemoteStateRetraction`,
  `EvidenceStore.RetractTerraformRemoteStateEvidence` — the same-generation
  remote-state retraction (#12724): readers the index observed, keyed to the
  generation it observed them in; the batch deletes the reader's stale rows
  and counts them as changed
- `ScanFactEnvelope` — shared fact-envelope row scanner;
  `ScanFactEnvelopeWithPayloadSize` also returns the raw payload byte length
  for loaders that report scanned bytes (#9567)

See `doc.go` for the full contract.

## Dependencies

- `internal/storage/postgres/db` — `ExecQueryer`, `Transaction` contracts
- `internal/relationships` — evidence discovery and merge
- `internal/scope` — scope and generation types
- `internal/telemetry` — instruments carried on `Store`
- `internal/facts` — envelopes

## Telemetry

- Logs: `deferred_backfill_batch_committed` (per batch),
  `deferred_backfill_fanin_completed` (per pass),
  `deferred_backfill_fanin_partition_skipped` (per withheld partition),
  `deferred_backfill_fanin_unchanged_checked` (per whole pass with unchanged
  candidates; `deferred_backfill_fanin_unchanged_check_failed` when the
  readiness check fails and the fan-in publishes every partition)
- Spans: `relationship.backfill_deferred` — fan-out attributes land on it;
  the root seam tests pin them. Eight child spans, one per block
  (`relationship.backfill.catalog_load`, `params_build`, `partition_list`,
  `memo_gate`, `fact_load`, `discover`, `write_batches`, `fanin`), and one
  `relationship.backfill.reopen` span per reopen domain call from the root
  package (#8082). Each ends with one log line:
  `deferred_backfill_block_completed`, or `deferred_backfill_block_failed`
  when it fails the pass, or `deferred_backfill_block_degraded` when it
  errored but the pass fell back (the memo gate). `ReopenBlockAttrs` supplies
  one fresh ordered domain/count attribute slice to both whole and targeted
  reopen blocks; the targeted block appends `pass=targeted`. See
  `block_telemetry.go`; the `Block*` constants are the closed set, and
  `docs/public/reference/telemetry/deferred-backfill-blocks.md` lists the
  attributes.
- Remote state (#12701): one `deferred_backfill_terraform_remote_state` log
  line per pass (`pass`, `reads`, `evidence`, and forward/reverse
  linked/ambiguous/unresolved counts), span attributes
  `terraform_remote_state_reads` and `terraform_remote_state_evidence`, and
  `eshu_dp_terraform_remote_state_resolution_total{direction,outcome}` from
  both passes. A rising `ambiguous` count means two repositories declare the
  same state key.
- Remote-state retraction (#12724): one
  `deferred_backfill_terraform_remote_state_retracted` log line per reader
  batch that deleted rows (`reader_repo_id`, `generation_id`, `deleted`,
  `kept`), one `deferred_backfill_terraform_remote_state_retract_skipped` line
  (`reader_repo_id`, `generation_id`, `observed_generation_id`, `reason`) when
  the index observed the reader at another generation, and
  `eshu_dp_relationship_generation_retractions_total{kind}`, recorded through
  the instruments of the pass that ran (both passes), with
  `kind=remote_state_evidence_deleted` or
  `remote_state_retract_skipped_stale_index`. A steady skip count means
  readers advance between the index load and their batch.
- Metrics: served through the `Instruments` the root supplies on `Store`.
  `eshu_dp_deferred_backfill_block_duration_seconds{block}` records one
  sample per block per whole pass (#8082); the partition-scoped pass passes
  nil instruments and records none

## Catalog read projection (#8082)

`LoadRepositoryCatalog` asks Postgres for one object per repository fact that
holds only the keys `relationships.RepositoryCatalogPayloadKeys()` declares
(`jsonb_to_record` into typed `jsonb` columns, one detoast per row, guarded by
`jsonb_typeof(payload) = 'object'`), then decodes that object in Go. The
statement text is rendered from the key list, so it cannot name a key
`RepositoryCatalogEntry` does not read. Newest-row-wins ordering
(`observed_at DESC, fact_id DESC`) and the `observedAt` freshness map are
unchanged.

## Bounded backfill reads (#11460)

The anchor-scoped and ArgoCD config loads page by the
`(observed_at, fact_id)` keyset with a bounded LIMIT (5,000 rows). Each page
runs in its own short transaction carrying `SET LOCAL statement_timeout`
(300s on the unbounded loaders, 120s per deferred partition) and a
path-distinct `application_name` (`eshu-backfill-per-commit`,
`eshu-backfill-deferred`, `eshu-backfill-targeted`), committed before the
next page begins; the overall load ctx is 330s. No read transaction is held
across client-side processing and no cursor `WITH HOLD` exists on these
paths. The per-commit fact load and discovery run on the store connection
outside the barrier transaction, which covers only the evidence write.

## Reopen storm loop, bounded wave, and owed set

On 2026-11-27 the QA deferred-maintenance pass entered a self-sustaining
reopen storm: reopen waves of 64→3→50→442→670 rows on pass cadence while the
memo table took 0 writes in 36h, so misses never healed and every pass
reopened the whole succeeded floor pool faster than the reducer could drain
it (queue depth 13109). The loop below is traced edge-to-edge in the code;
every box cites its file and line.

```text
PASS (ingester shard drain)
  RunDeferredRelationshipMaintenance
  [postgres/ingestion_reopen_deployment_mapping.go:44]
   |
   +-- Track-1 gate: ApplyDeferredPartitionMemoGate
   |   [backfill/partition_memo_gate.go:168]
   |   hit  <=> memo row exists AND catalog_fingerprint == current pass's
   |            DeferredCatalogFingerprint [partition_memo_fingerprint.go:43]
   |            (over repo IDs, anchor terms, remote URLs)
   |   miss <=> no row (bootstrap / ArgoCD-bearing /
   |            WITHHELD publication) or fingerprint changed
   |
   +-- Phase two (ArgoCD config reload) times out on the budget sentinel
   |   ==> degradePhaseTwoOnBudgetTimeout [phase_two_degrade.go:43]
   |       whole fan-in WITHHELD: no readiness, no memo row
   |       [engine.go:110-142], skip-set empty-but-non-nil
   |       [scoped_load.go:163] (nothing provably redundant once
   |       phase two is parked)
   |
   +-- Fan-in (clean pass only): publishDeferredBackfillPartition
       [fanin.go:309] commits phase row + memo row atomically, AFTER
       every evidence batch [fanin.go:401-407]; skips when the
       generation advanced under the lock [fanin.go:339-358].
       Withheld publication is the tolerated, self-healing direction —
       UNLESS every pass withholds, in which case misses never heal.
         |
         v
REOPEN (same transaction)
  reopenMaintenanceWorkItemsInTransaction
  [postgres/ingestion_reopen_deployment_mapping.go:97]
   |
   +-- deployment_mapping / code_import_repo_edge, each:
   |     list floor pool (replay floor: active generation or newer)
   |     -> applyReopenPartitionMemoGate
   |        [postgres/ingestion_reopen_partition_memo_gate.go:111]
   |        nil skip-set            ==> REOPEN ALL (bootstrap-index
   |                                    one-shot only; the periodic pass
   |                                    never passes nil, #11593)
   |        non-nil skip-set member ==> skip (provably redundant)
   |        non-nil skip-set miss   ==> REOPEN (96%-miss pass reopens
   |                                    the floor: THE STORM)
   |     -> BOUNDED WAVE [postgres/ingestion_reopen_owed_wave.go]
   |        wanted = misses UNION owed partitions (memo hit or not);
   |        pool = listed + reopen in flight; pool >= 20 ==>
   |        budget = floor(0.5 x pool) - in flight; admit whole
   |        partitions, owed oldest first; defer the rest into
   |        deferred_maintenance_reopen_owed (migration 369) in the
   |        same commit; `maintenance_reopen_circuit_breaker_open` line +
   |        eshu_dp_maintenance_reopen_parked_by_breaker_total{domain}
   |     -> reopenDeploymentMappingWorkItemsWithSkipSet [...:177] /
   |        reopenCodeImportRepoEdgeWorkItemsWithSkipSet
   |        [postgres/ingestion_reopen_code_import.go:50]
   |
   +-- correlation domains (unchanged; changed-evidence gated except
       kubernetes_correlation_materialization)
         |
         v
AMPLIFIER (reducer lane, per completion)
  each deployment_mapping completion replays workload_materialization
  ("deployment mapping resolved stronger evidence") via
  ReplayWorkloadMaterializationOutcome [postgres/reducer_queue_replay.go:240],
  triggered from repo_dependency_projection_acceptance_cycle.go:264-305.
  Replays coalesce on the stable work_item_id (reopen-matched-row else
  enqueue ON CONFLICT DO NOTHING else read-back): no code change needed,
  the dribble stops when the waves stop feeding it.
```

Why the loop sustains: one fingerprint flip (any repo onboard, rename,
removal, or `remote_url` change moves the digest) turns every partition
into a Track-1 miss, so the pass does a full load; the full load's
phase-two config pages exceed the budget and the pass degrades; the
degraded pass withholds the whole fan-in, so no memo heals; the next
pass misses again. Before the breaker, the degraded pass also reopened
the floor unconditionally (nil skip-set); the skip-set now stays
authoritative-empty so the wave applies to degraded passes too. The same
holds when the memo gate never runs (a memo lookup error, zero active
partitions, no catalog anchor): the engine returns nil there, and
`RunDeferredRelationshipMaintenance` turns that nil into an empty non-nil
set before the reopen (#11593), so no periodic pass can reopen the floor
unbounded. Only bootstrap-index's standalone `Reopen*` phases (nil skip-set,
no periodic loop) keep the unconditional contract and never touch the owed
set.

Why the owed set exists (#11728): the #11593 breaker parked a whole pass and
left the rows `succeeded` for the next pass. The pass's fan-in had already
published its memo rows, so the next pass found every parked partition a memo
hit with no new evidence and skipped it: the replay was dropped. An owed row
outlives the memo skip, and the pass that replays it deletes it in the same
transaction as the reopen.

Owed before the memo (#11728 F2): the fan-in commits memo rows before the
reopen transaction starts, so a failure in between (the reopen transaction,
a later fan-in partition, or a process death) used to leave a memo hit and no
owed row, and the next pass skipped the replay. The whole pass now writes the
owed rows first ([`reopen_owed.go`](reopen_owed.go), through
`Store.RecordReopenOwed`, which `RunDeferredRelationshipMaintenance` and the
root targeted store set):

- Site A: before the fan-in starts, one autocommit insert per domain owes
  every contributing partition the fan-in may publish (every partition not
  proven unchanged). An error fails the pass before any memo row is written.
- Site B: the last statement of each evidence batch transaction owes the
  partitions that batch inserted rows under. A memo-hit partition can gain
  evidence from another partition's facts (#7636); if a later batch fails,
  site A never runs and the next pass sees zero inserted rows, so the owed
  row has to commit with the evidence.

Both sites only insert (ON CONFLICT DO NOTHING keeps the oldest
`owed_since`), in domain order deployment_mapping then
code_import_repo_edge and in (scope_id, generation_id) order. The reopen
transaction sends its owed INSERT before its owed DELETE, so it never holds a
deleted key while it waits on a backfill writer: no lock cycle. A pass over an
unchanged corpus sends no owed statement. A pass whose memo gate failed has
an empty skip-set, so it runs the same wave in the pass itself: the site A
rows are the wave's owed input, the admitted partitions are replayed and
deleted in that pass's reopen transaction, and the rest stay owed for later
passes. No partition is replayed twice for the same evidence. The fan-in block line carries `owed_recorded` and
`owed_seconds` for site A (partitions, wall time) and the write_batches block
line carries them for site B (partitions, time summed across batch workers).

The partition-scoped (targeted) pass has the same window: it publishes memo
rows in `targeted/write.go` (`PublishDeferredBackfillPartitions`) and only
then reopens (`ReopenTargetedMaintenanceWorkItems`). It uses the same seam
(#11728 family 1b). Site B runs in its evidence batches, and
`writeTargetedMaintenanceEvidence` calls site A
(`RecordReopenOwedBeforeFanIn`) for the contributing partitions outside the
revised memo-hit set before the publish; a site A error stops the pass before
any memo row. Its reopen transaction deletes, per relationship domain and after
that domain's items, the owed rows of the affected partitions it did not gate
out (`Store.ClearReopenOwed`). A gated-out partition stays owed, and the next
whole pass's wave replays it.

bootstrap-index writes no owed rows (`backfillStore()` leaves the seam nil). A
failed bootstrap reopen still replays on the bootstrap retry, because its
standalone `Reopen*` phases pass a nil skip-set and reopen every candidate
(`TestBootstrapRetryReplaysAfterFailedReopen`). The window between a failed
bootstrap and the next periodic pass is accepted as bounded by that rerun: a
failed bootstrap-index run is rerun until it exits 0 (#11728).

Operator signals and alerts:

- `deferred_backfill_catalog_fingerprint fingerprint=... anchor_terms=...
  repo_ids=... remote_urls=...` (one line per pass, `engine.go`) with the
  same values as span attributes on `relationship.backfill_deferred`.
  ALERT when the fingerprint differs from the previous pass's line; the
  sizes say which input arm moved.
- `maintenance_reopen_circuit_breaker_open domain=... candidates=...
  parked=... miss_fraction=... admitted=... budget=... inflight=...
  owed_total=...` plus
  `eshu_dp_maintenance_reopen_parked_by_breaker_total{domain}` (rows
  deferred into the owed set this pass). ALERT on repeats: the redundancy
  signal collapsed or a large catalog change is draining.
- `eshu_dp_maintenance_reopen_owed_partitions{domain}`,
  `eshu_dp_maintenance_reopen_owed_oldest_age_seconds{domain}`, and
  `eshu_dp_maintenance_reopen_owed_replayed_total{domain}` (debt an earlier
  pass left, not this pass's own misses), recorded after every committed
  pass. The oldest age is the liveness signal: it should fall
  back to zero within a few passes once the reducer drains.
- Chronic deferral (#11594). One deferring pass is a bounded delay: deferred
  partitions are owed and replay first on later passes. If `parked > 0`
  repeats on every pass, the wave stops being a short delay and becomes a
  reopen drought: the wave itself drops no row, but owed replays wait without bound. The cause
  is a catalog that keeps changing between passes (fingerprint churn) or a
  phase-two budget that keeps timing out (the
  `deferred_backfill_completed_degraded` line below). The consecutive-pass
  alert recipe and its named parameters are in the
  [Hosted Ops Alert Pack](../../../../../docs/public/operate/hosted-ops-alert-pack.md#reopen-breaker-chronic-parking-alerts);
  the rule is not shipped yet. Investigate catalog churn and the phase-two
  budget before raising any breaker bound.
- `deferred_backfill_completed_degraded ... parked_config_repos=...
  affected_partitions=...` plus memo `max(committed_at)` going stale:
  the fan-in is being withheld (phase-two budget or generation churn).
- `deferred_backfill_completed_parked ... parked_partitions=N` (#11536):
  N partitions breached the fact-load budget (byte budget or the 120s
  per-partition statement timeout, SQLSTATE 57014) and were parked alone —
  healthy siblings published normally, the parked ones published no
  readiness and wrote no memo row, so the next pass reloads them. Find
  the scopes in the `deferred_backfill_partition_parked` lines;
  `eshu_dp_deferred_backfill_partitions_parked_total{reason="fact_load_budget_exceeded"}`
  counts them without scope labels. This is the retryable classification:
  a parked pass is NOT a `deferred_relationship_maintenance_failure`,
  which stays reserved for non-budget load errors and other fatal pass
  failures that keep the fail-loud first-error latch. A scope parked on
  every pass has outgrown its per-partition budget; that is a sizing
  investigation, not a reason to raise the budget blindly.
- Proof the storm is over: wave amplitude → ~0 across two consecutive
  passes, queue depth below high water, memo `max(committed_at)` fresh,
  zero new dead letters.

## Gotchas / invariants

- Batches publish nothing partition-wide. Readiness and memo rows come
  only from the per-partition fan-in after every batch commits; a batch
  holds only some of a partition's repositories.
- Evidence inserts stay content-addressed (`ON CONFLICT DO NOTHING`) so a
  re-run converges.
- `Store` with nil `NewEvidenceStore` or `NewPhaseStore` fails the write
  path fast. Unit tests wire recording doubles via `testStore`; durable
  assertions belong to the root live seam tests.
- The memo-hit skip set is revised from actually-inserted row counts, so a
  partition that receives new rows reopens even when the loader skipped it.
- The whole-pass fan-in uses the same revised set (#8082). An unchanged
  partition whose readiness row exists is not republished: no lock, no
  transaction, no ArgoCD probe, and the counter
  `eshu_dp_deferred_backfill_fanin_skipped_total{reason="unchanged_since_memo"}`.
  One batched `ListUnchangedPartitionsNeedingPublicationQuery` read decides.
  A missing readiness row republishes the partition; a scope that moved to a
  new generation sends it to the locked path, which declines it with
  `generation_advanced_since_batch` as before; a failed read publishes all of
  them. Memo `committed_at` then records the publication that last changed a
  partition, still in activation order (see `targetedCatalogBaselineQuery`).
- `ArgoCDManifestScopeIndexMaintainer` (#11942 Stage 2B): keeps
  `BackfillArgoCDManifestScopeIndex` (`batch=32`, 60 s `SET LOCAL statement_timeout`)
  on the advisory-lock connection `database`, while running
  `verifyArgoCDManifestScopeIndexParityBounded` (`sample=4`, 15 s server
  `SET LOCAL statement_timeout` + 5 s client headroom, cursor-after-verify with
  1-by-1 `57014` timeout bisection) and the `<5ms` zero-`fact_records`
  active-generation coverage audit on pooled `m.DB` so parity timeouts never
  taint the advisory-lock session.
- Anchor-scoped relationship fact loads (`LoadAnchorScopedRelationshipFactsBudget`,
  `LoadAnchorScopedRelationshipFactsBudgetPaged`,
  `StreamAnchorScopedRelationshipFactsByPartition`,
  `StreamAnchorScopedRelationshipFactsByPartitionPaged`) probe
  `relationship_reference_candidate_keys_backfill_markers` fail-closed before
  choosing a SQL path (#12533):
  when `relationship_reference_candidate_keys_v3` is ready, both Query A
  (unconditional markers via `um_*` partial index) and Query B (catalog
  anchors via `reference_tokens && $1::text[]` GIN index) run against
  `relationship_reference_candidate_keys` and resolve payloads by
  `fact_records_pkey`; while only `v2` is ready during rollout, Query A stays
  keyed and Query B falls back to the legacy trigram query; when neither
  marker is present or the probe errors, both fall back to the legacy
  single-query path. The partition-streaming path (#12941) k-way merges
  partition-ordered sources to deliver each partition once with deduplicated
  facts, and enforces `budget.MaxBytes` per partition, never fleet-wide.
  With v3 ready both it and the per-commit budget loader are single-pass
  (#12951, #13037, `scoped_partition_keys.go`): the budget loader
  (`loadKeyedFactsWholeLoadBudget`) charges `MaxBytes` across the whole load:
  `ListKeyedUnconditionalMarkerCandidateKeysQuery` and
  `ListKeyedCatalogAnchorCandidateKeysQuery` each run once per call, in their
  own short guarded snapshot. Each returns only `(scope_id, generation_id,
  fact_id)` triples, in `COLLATE "C"` order. The GIN or `um_*` match sits in
  its own `MATERIALIZED` CTE. The latest generation is resolved only for the
  `DISTINCT` matched scopes. Go merges and deduplicates the keys, then
  `HydratePartitionRelationshipFactRecordsQuery` loads chunks of at most
  `pageSize` consecutive keys in key order (`ORDER BY candidate.ord`) via a
  two-arm `UNION ALL` (`LIMIT 1`, no `NULL` arm) of exact `(domain_family,
  fact_id)` PK probes: `code` (`content`, `file`) then `cloud_infra`
  (`gcp_cloud_relationship`). The stream budget resets at partition boundaries, carries across chunks, and fails on the breaching row (stats
  count every scanned row, including buffered unmerged rows). Oversized anchors add a
  keyset-paged legacy LIKE ANY stream to the same merge. Below v3 the #12941
  keyset streams run unchanged: v2 keyed Query A
  (`ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartition*Query`)
  plus legacy LIKE ANY. Key memory is O(total candidate keys); payload memory is
  O(one chunk) plus the partition being merged. `WithExcludedPartitions` (#12960)
  drops excluded partitions before v3 hydration and legacy budget checks.
  Each call logs `anchor_scoped_partition_keys.loaded` (stream) or `anchor_scoped_budget_keys.loaded` (budget loader) with key/chunk counts.
- `PublishDeferredBackfillPartitions`, which the partition-scoped pass calls,
  still publishes every partition. The invariant is on
  `splitUnchangedDeferredPartitions` in `fanin_unchanged.go`. Evidence is in
  (#8082).
- Differentials derive from the shipped constants. A hand-frozen copy
  drifts and goes false-green.
- `DecideSuccessor` does no I/O and never refuses on its lower bound alone:
  the bound subtracts every touched or live path as if it were an anchor
  file, so it can only under-estimate the union. A failed bound means
  "probe", and only `DecideDeltaFileUnion` over the exact count can refuse a
  delta (#8750). The root owns the counts, the probe, the
  `successor_guard` log stage, and
  `eshu_dp_ingestion_successor_guard_decisions_total`; this package owns
  only the verdict and the closed rule names.

## Related docs

- `docs/public/architecture.md` (pipeline: sync to query surface)
- (#8750) (successor guard
  sizing)
- `docs/public/reference/cypher-performance.md` for hot-path query work

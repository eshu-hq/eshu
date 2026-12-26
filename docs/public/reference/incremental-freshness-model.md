# Incremental Freshness Model

Eshu keeps its context graph current by re-observing sources incrementally
rather than rebuilding everything on every run. This page describes how the
incremental machinery works today: how unchanged work is skipped, how webhook
triggers relate to authoritative polling, how a scope's generations move
through their lifecycle, and which surfaces answer freshness questions.

It documents currently implemented behavior only. Eshu exposes a bounded
repository-scope changed-since delta surface (`GET /api/v0/freshness/changed-since`,
the `get_changed_since` MCP tool, and `eshu freshness changed-since`) that diffs
a prior generation's fact set against the current active generation's fact set;
the lower-level freshness signal is still observed through scope generations and
status surfaces. Service-scope deltas are now **partially available**: the
ownership, deployment, runtime, dependencies, docs, incidents, and
vulnerabilities families ship
through `GET /api/v0/freshness/services/changed-since`, the
`get_service_changed_since` MCP tool, and `eshu freshness service-changed-since`,
backed by a per-service generation lineage
(`service_materialization_generations`) and generation-stable evidence snapshots
(`service_evidence_snapshots`). The incidents family's production loader is held
behind a durable PagerDuty-provider-to-Eshu-catalog service-id join that is still
a follow-up, so it materializes rows once that join exists; the remaining service
family (vulnerabilities) reuses the same lineage and snapshot foundation and is
tracked as follow-up work.

## What incremental refresh means

The normal Eshu path is incremental. A collector re-observes a source, produces
a new **scope generation** (one observed snapshot of one scope), and hands its
facts to projection. When a fresh observation matches what is already active for
that scope, Eshu skips the commit instead of reprojecting identical truth. When
it differs, the new generation is committed, projected, and promoted to active,
and the previous generation is retired into a terminal state.

A scope is the durable identity for a source-local unit of truth (a repository
snapshot, a cloud account, a region, a state snapshot, and so on). Each scope
has at most one **active** generation at a time, tracked by
`ingestion_scopes.active_generation_id`. Reads answer from that active
generation; new observations land as pending generations that are promoted only
after their projection succeeds.

The pipeline a generation flows through is the standard ingestion flow:

```text
sync -> discover -> parse -> emit facts -> enqueue work -> reducer
     -> graph/content projection -> query surface
```

## How freshness hints skip unchanged generations

A scope generation may carry a `freshness_hint`: a short, opaque token a
collector computes to summarize the observed state (for example a commit SHA for
a repository snapshot). The hint is persisted on `scope_generations.freshness_hint`.

When a collector commits a generation, `CommitScopeGeneration`
(`go/internal/storage/postgres/ingestion.go`) first compares it with the
scope's newest `pending` or `active` generation that has a freshness hint:

```sql
SELECT generation.generation_id, COALESCE(generation.freshness_hint, ''),
       COALESCE(generation.source_commit_sha, ''), generation.status
FROM scope_generations AS generation
WHERE generation.scope_id = $1
  AND generation.status IN ('pending', 'active')
  AND COALESCE(generation.freshness_hint, '') <> ''
ORDER BY generation.ingested_at DESC, generation.generation_id DESC
LIMIT 1
```

The same hint and `source_commit_sha` make a duplicate, never stored (#7978);
the git hint (v3) folds the collector, parser, and fact-schema version. The
store drains the fact stream, writes no generation, fact, document, or term
row, and logs `refresh_skipped=true` with a closed `refresh_skip_reason`. A
reconciliation that matches the `active` generation re-opens its projector work
instead and stamps `reconcile_reason` and `reconcile_requested_at` on it; an unchanged sweep reconcile can skip the parse as well ([Reconciliation Sweep](reconciliation-sweep.md#skipping-the-parse-of-an-unchanged-repository); see
(#7978)).

The hint is a fast-path optimization, not the authority. An empty hint, a
missing scope ID, or a default-branch change never triggers that skip. A retry of an already published or
terminal generation ID is also checked inside the ingestion transaction, after
the scope lock. It rolls back the scope update and drains the fact stream before
writing facts or enqueuing projector work. A pending same-ID retry may refresh
its facts, but keeps the generation's original observation and ingestion times
so it cannot reorder itself ahead of a later generation. Reprojection of a
published generation uses the explicit recovery path, not a pending re-commit.

## Generic scope cursors and live-infrastructure delta intake

Freshness hints skip duplicate snapshots after a collector finishes observing a
source. To skip redundant upstream fetches before building a full snapshot,
non-Git satellite collectors can opt into generic CAS-fenced scope cursors
stored in `collector_scope_cursors` (`go/internal/storage/postgres/collectorcursor`)
and exposed through `extensionhost` (`Request.Config["host_scope_cursor"]` and
an additive final-page `"cursor"` object on `collector-sdk/v1alpha3`):

- **`complete` and `partial` results:** cursor advances commit atomically inside
  `IngestionStore.CommitClaimedScopeGenerationWithState` with the generation's
  facts and projector enqueue; a stale `cas_version` (`ErrCASConflict`) rolls
  back the transaction and retries the claim.
- **`unchanged` results and freshness-hint skips:** `ClaimedService` persists
  cursor touches or rotated tokens through
  `IngestionStore.CommitClaimedUnchangedState` under the active claim fence
  while writing zero `fact_records`, zero `scope_generations`, and zero
  projector work items.
- **NVD and GHSA rolling windows:** `vulnerability_nvd_window_cursors` and
  `vulnerability_ghsa_window_cursors` remain unchanged and owned by their
  existing planners.

For live cloud and cluster infrastructure, coordinator freshness packages define
bounded delta contracts that fall back cleanly to full reconciliation whenever
a batch exceeds its cap or carries incomplete identity:

- **AWS (`go/internal/coordinator/aws/freshness`) and GCP (`go/internal/coordinator/gcp/freshness`):**
  `CoalesceResourceDeltas` deduplicates per-resource `upsert`/`delete` hints
  within one `FreshnessKey` up to `MaxCoalescedResourceDeltas = 64` distinct
  resources (excluding raw cloud resource bodies and IAM policy blobs), failing
  safe to `RequiresFullSliceScan = true` (`Hints = nil`) on overflow, missing
  identity, unknown actions, or same-timestamp conflicts.
- **Kubernetes (`go/internal/coordinator/kubernetes/freshness`):**
  `CoalesceWatchDeltas` coalesces watch events in stream arrival order keyed by
  object UID up to `MaxCoalescedWatchDeltas = 256` distinct UIDs using opaque
  `resourceVersion` checkpoints (`WatchCheckpoint` mapped to
  `collector_scope_cursors`), failing safe to `RequiresFullRelist = true`
  (`Events = nil`) on `410 Gone`, anomalies, overflow, or elapsed age past
  `MaxDeltaAge` (default `1h`).

See [Collector Performance Envelope](collector-performance-envelope.md) for the
exact wire schema, field bounds, `eshu_dp_collector_cursor_decisions_total`
telemetry, per-collector adoption matrix, and satellite rollout checklist.

## How git delta sync baselines on the last projected commit

For git repository scopes the collector avoids re-parsing the whole repository
on every sync: it diffs the remote branch against a baseline commit and snapshots
only the changed files (a **delta generation**). The baseline must be chosen
carefully. Using the local working-copy HEAD is unsafe — if a prior generation's
projection failed *after* its checkout advanced HEAD, the next sync would diff
from the already-advanced HEAD and silently skip the unprojected changes, leaving
stale graph state that retraction never cleans (epic #2340).

The baseline is therefore the source commit of the most recent generation that
reached a projected state, not the local HEAD. Each generation records the commit
it was observed from on `scope_generations.source_commit_sha`
(`scope.ScopeGeneration.SourceCommitSHA`), set by the snapshotter from the
checked-out HEAD. At sync time the collector reads one baseline,
`DeltaSyncBaseline` (`go/internal/storage/postgres/generation_projected_commit.go`):
the scope's **active** generation (`status = 'active' AND activated_at IS NOT
NULL`, served by `scope_generations_active_scope_idx`) and the commit of its
newest activated full generation. With the reconciliation sweep on, the same
cycle's `FullReconcileState` read carries both and no second statement runs.

The active generation is the one whose content the graph holds; Ack swaps it
in one transaction, so a reader sees exactly one. A `pending`, `failed`, or
`superseded` generation is never the active baseline, even if it wrote part of
the graph (#7389, #7317). With no active generation the sync takes a full.

A delta is cumulative (#8780): its changed set is diffed from the newest
activated full's commit F (the union base the projector overlays, recorded as
`delta_union_base_commit_sha`), its deleted set is `D(F..head) ∪ D(active..head)`,
and it records the active commit as `delta_baseline_commit_sha`, the commit the
#7319 fence compares at Ack. A sync whose remote head equals the active commit
stores nothing, so a quiet delta-active scope does not re-parse its cumulative
set. See [Delta-base union](https://github.com/eshu-hq/eshu/blob/main/docs/internal/runbooks/graph-delta-union.md#cumulative-deltas-8780).

The sync falls back to a full snapshot — re-observing the whole repository — when
no trustworthy baseline exists or a delta would be wrong:

- **First sync** for a scope, or no active generation: there is no baseline,
  so the full repository is observed (`no_projected_baseline`). An active
  generation with no activated full has no union base (`no_projected_full`).
- **Divergence / shallow-clone prune**: the active or the union-base commit is
  not reachable in the local checkout (`git cat-file -e <sha>^{commit}` fails),
  so a delta diff would be incorrect and a full snapshot is taken instead.
- **Growth valve**: the cumulative delta touches at least half of the union
  base's tracked files (`git ls-tree`), so a full is cheaper
  (`delta_exceeds_base_half`, #8780). `eshu_dp_collector_delta_touched_ratio`
  records the ratio for every cumulative diff.
- **Baseline lookup error**: the resolver read against Postgres failed; rather
  than trust the local HEAD as a delta base, the sync logs
  `git_delta_baseline_lookup_failed` and takes a full snapshot.
- **Default branch changed**: each fetch also stores the remote `HEAD` commit
  under `refs/eshu/remote-head` in the same round trip. When it differs from
  the tracked branch tip, or the tracked branch no longer exists on the remote,
  the sync re-resolves the remote default branch, repoints
  `refs/remotes/origin/HEAD` at it, logs the WARN
  `git repository default branch changed` (`previous_branch`, `branch`,
  `detection` of `moved` or `missing_ref`), and takes a full snapshot of the
  new branch (#7678). That generation carries `DefaultBranchChanged`, so a
  rename that kept the tree is still stored and re-projected, but it
  is not a reconciliation and adds no drift retractions unless a sweep
  reconciliation lands on the same cycle. The scope keeps its ID, which
  derives from the remote URL.
Each fallback increments `eshu_dp_collector_delta_baseline_fallback_total`,
labeled by `skip_reason` (`no_projected_baseline`, `no_projected_full`,
`baseline_unreachable`, `delta_exceeds_base_half`, `baseline_lookup_error`,
`default_branch_changed`), so operators can watch the
delta-skip rate and tell a fleet of cold first syncs apart from a Postgres
outage.

The projector keeps the baseline honest with a write-through contract: an
attempt records `projection_write_started_at` on its generation before its
first write, and the heartbeat never abandons a started projection write to a
newer generation, so it runs to Ack and a stale delta diffed from the old
active commit is refused before it writes. Every other retirement of a started
write (claim-path or Ack obsolete supersede, dead letter, lease expiry, Ack
refusal) is healed by a forced full: the sweep's `graph_dirty` reason (#7389)
forces the scope even when the remote head equals the active commit. See
[Reconciliation Sweep](reconciliation-sweep.md#delta-baseline-fence). In the common case where projection
succeeds, the local branch ref still pins the last projected commit, so the
baseline stays reachable and delta sync keeps applying; full snapshots are paid
only on first sync or genuine divergence.

## How the reconciliation sweep retracts drift

Even with a correct baseline, a delta sync can leave stale graph nodes: a missed
deletion or a retraction that failed after its delta was applied has no later
delta that mentions the path. A periodic reconciliation sweep forces a full
snapshot for a git scope that has gone `ESHU_REPO_RECONCILE_INTERVAL_HOURS`
(default 24) without a projected full observation, so the canonical projector
retracts the drift. The sweep does not stack a new full snapshot on top of one
still in flight, and backs off after a full snapshot that failed to project.
[Reconciliation Sweep](reconciliation-sweep.md) documents the rule, its bounds,
and its telemetry.

## How webhook triggers differ from source truth

Webhooks make refresh timely; they never substitute for source observation.

The webhook package (`go/internal/webhook`) verifies provider authentication
(GitHub, GitLab, Bitbucket, PagerDuty, Jira) and normalizes a verified delivery
into a `Trigger` or `IncidentFreshnessTrigger` decision. That decision is
persisted as a durable trigger; the webhook listener runtime then hands a
**targeted refresh** to the normal claim-driven collector path. A webhook is a
wake-up signal only.

Concretely, a webhook trigger does not write graph truth and does not shortcut
snapshotting:

- The collector still fetches source state, creates a scope generation, emits
  facts, and lets projection update graph and content state.
- Merged pull-request number, URL, and title fields on a GitHub trigger are
  provider provenance for read-model enrichment. They do not skip repository
  refresh or create graph truth directly.
- Tag events, non-default-branch events, default-branch deletes, and merge
  events without a provider merge commit are ignored with explicit decision
  reasons.
- PagerDuty and Jira deliveries are scoped refresh triggers only; they do not
  emit incident, change, work-item, pull-request, deployment, image, or code
  facts. They require a configured collector `scope_id`, and the coordinator
  rejects stale or unauthorized scope IDs before creating collector work.

Polling remains the authoritative backfill. If a webhook is missed, delayed, or
filtered, the next scheduled poll re-observes the source and produces the
generation that catches the answer up. Treat webhooks as a latency improvement
on top of polling, not as the source of record.

## How generations behave through their lifecycle

A generation's lifecycle is the `scope.GenerationStatus` enum in
`go/internal/scope/scope.go`. There are five statuses, and the allowed
transitions are enforced by `allowedGenerationTransitions`:

| Status | Meaning | Allowed next |
| --- | --- | --- |
| `pending` | Committed but not yet authoritative. | `active`, `failed` |
| `active` | Currently authoritative for the scope. | `superseded`, `completed`, `failed` |
| `superseded` | Replaced by a newer generation. | terminal |
| `completed` | Finished successfully. | terminal |
| `failed` | Finished unsuccessfully. | none in the enum; replayable (below) |

`superseded` and `completed` are terminal. `failed` has no allowed next
status in the enum, but the projector queue does not treat it as final: a
dead-lettered projector row can be replayed (operator replay or the poison
auto-retry), and its `failed` generation then projects again and activates
through Ack, which refuses only `superseded`. There is no separate "retired"
status.

A scope has at most one active generation, named by
`ingestion_scopes.active_generation_id`. Promotion happens at projection
acknowledgement, not at commit. When a projector finishes a generation's work,
`ProjectorQueue.Ack` (`go/internal/storage/postgres/projector_queue_ack.go`) runs
five ordered steps in a single transaction:

1. Update the scope's `active_generation_id` to the target, locking the scope.
2. Mark the claimed projector work item succeeded, checking owner and attempt.
3. Supersede obsolete terminal work and generations for the scope.
4. Supersede the scope's prior active generation.
5. Activate the target generation, unless it is already `superseded` (#7130): then Ack rolls back, marks the work item superseded and returns `ErrWorkSuperseded`.

If the claim check rejects a stale attempt, the transaction rolls back the
scope update. The scope lock serializes same-scope ingestion commits with Ack.

Because these run in one transaction, a reader never observes two active
generations for a scope, and supersession of the old generation and activation
of the new one are atomic. If a newer generation arrives while a projector is
still working, the heartbeat path supersedes the in-flight work
(`ErrWorkSuperseded`) so stale projection cannot overwrite newer truth. While
the newer generation's ingestion commit is still open, the heartbeat renews its
lease and supersedes on a later heartbeat that finds the scope free.

A failed first-generation attempt leaves no active generation. Projection uses
`IngestionScope.PreviousGenerationExists` (not the presence of an active
generation) to decide whether prior state needs cleanup, because a failed or
superseded prior generation may leave `active_generation_id` empty.

## How to diagnose stale answers

Query, MCP, and CLI responses carry a truth label. The freshness portion of that
label tells a consumer whether the answer is current and, when it is not, why.
See [Truth Label Protocol](truth-label-protocol.md) for the full envelope.

Freshness state is one of:

- `fresh` — the answer reflects current indexed truth.
- `stale` — the answer was correct at `observed_at` and has a known reason for
  lagging.
- `building` — indexing for the scope is in progress.
- `unavailable` — the capability cannot be answered from current state.

A `stale`, `building`, or `unavailable` answer is not a wrong answer. It reflects
truth that was correct at `freshness.observed_at` and has a named reason for
lagging. Correctness is governed by `level` and `basis`; freshness explains
timing, not validity.

When a handler holds the evidence, it attaches a bounded `cause` and a
`next_check`. The cause enumeration and the cause-to-next-check mapping live in
`go/internal/apicontract/freshness.go`. Causes are wired into handlers
incrementally and a handler that cannot prove a cause leaves it unset. The closed
cause set is:

| Cause | Meaning |
| --- | --- |
| `pending_repo_generation` | A repo's graph generation has not yet completed. |
| `reducer_backlog` | Queued reducer projection has not yet drained. |
| `dead_lettered_domain` | A domain's projection failed and is parked for repair. |
| `missing_collector_completion` | A collector has not reported a completed run for the coverage. |
| `content_coverage_unavailable` | Content coverage is not yet indexed for the scope. |
| `unsupported_profile` | The active profile cannot serve authoritative truth for the capability. |

Each cause carries a `next_check` pointing at a status, generation, coverage, or
queue surface (for example `GET /api/v0/status` or the `get_index_status` MCP
tool) where a consumer can learn when the answer will catch up.

A typical diagnosis path:

1. Read the truth label on the answer. If `freshness.state` is not `fresh`, read
   the `cause` and `next_check`.
2. Follow the `next_check` to a status surface and inspect generation and queue
   state for the affected scope.
3. Confirm whether a generation is `pending` (waiting on projection) or `failed`
   (parked for repair), and whether a domain is dead-lettered.

For local diagnosis, see [Local Testing](local-testing.md) for the gates and
harnesses that exercise these surfaces. For the metrics, spans, and logs behind
freshness and generation progress, see [Telemetry](telemetry/index.md), which
covers the structured `refresh_skipped` log line emitted on skipped generations.

## How changed-since deltas are computed

The changed-since surface answers "what changed in this repository scope since a
prior generation or instant?" without re-indexing. It diffs two generations of
one scope:

- Exactly one mutually exclusive scope selector is accepted: an exact
  `scope_id` or a canonical `repository`. Supplying both fails closed instead of
  intersecting potentially stale scope state.

- The **prior generation** is the generation named by `since_generation_id`, or
  the generation observed at or before `since_observed_at` for the scope.
- The **current generation** is the scope's current
  `active_generation_id`.

The diff runs over `fact_records`, keyed by `(scope_id, generation_id,
stable_fact_key)`. Each stable fact key falls into exactly one verdict, grouped
into evidence categories (files, content entities, and the remaining facts):

| Verdict | Meaning |
| --- | --- |
| `added` | Key present in the current generation, absent in the prior. |
| `updated` | Key present in both; the sorted multiset of SHA-256 payload digests differs. |
| `unchanged` | Key present in both; the sorted multiset of SHA-256 payload digests matches. |
| `retired` | Key active in the prior generation, explicitly tombstoned in the current generation. |
| `superseded` | Key active in the prior generation, absent entirely from the current generation. |

Retired and superseded are never collapsed into `unchanged`.

Two normalizations keep the verdicts about repository change (#7127):

- **`content_entity.indexed_at` is ignored.** The git collector stamps each
  `content_entity` payload with the snapshot time
  (`go/internal/collector/git/content/envelopes.go`), which changes every run.
  The digest input drops that one field for `content_entity` rows, so an
  entity whose other fields are identical is `unchanged`. Other kinds and every
  other content-entity field still count.
- **Reducer-derived facts are excluded.** Rows whose `fact_kind` starts with
  `reducer_` are written into a generation after it activates, so they exist
  only in generations the reducer has processed. They never appear in any
  category, matching the route's "persisted fact truth, not graph-materialized
  correlation" envelope.

The `repository` fact carries a per-run `source_run_id` that reducers consume, so
it is not normalized: the `repository` key reports `updated` on every new run.

Counts are exact per category; the per-classification sample handles are bounded by `sample_limit`
(default 25, max 200) and carry a per-classification `truncated` flag, ordered by `stable_fact_key`.
When generation retention proves the prior baseline was pruned, changed-since returns `unavailable=true`
with `unavailable_reason=retention_expired`; the freshness cause is `retention_expired` and its next check
points to `get_generation_lifecycle`. A delta generation (`is_delta`, an incremental resync) holds only the
changed files' facts plus tombstones, so a window with one at either end returns `unavailable=true` with
`unavailable_reason=baseline_not_comparable` and `since_is_delta` or `current_is_delta`, never a raw diff
that reports untouched keys as removed or added (#7282). No freshness cause applies. A delta generation
strictly between two full generations is diffed normally, because both ends are full snapshots.

The response carries the resolved canonical repository identity even for a legacy scope-id request.
Resolution failures are explicit, never confident emptiness. An unknown scope/repository returns `scope_not_found`; a since reference that resolves to no generation returns `not_found`;
a scope with no current active generation returns an `unavailable` diff (and a `building`/`unavailable` freshness state) rather than all-zero deltas.

Service-scope deltas are now **partially available**. A service is a
reducer-materialized correlation spread across many source scopes and
generations, not a single ingestion scope with one generation lineage, so the
repository-scope diff above does not apply directly. The fix (issue #1943) is a
versioned per-service materialization snapshot with a generation-independent
per-evidence diff key:

- `service_materialization_generations` is the per-service generation lineage
  (one active generation per ingestion scope and `service_id`, enforced by a
  partial unique index on `(scope_id, service_id)`; `scope_id` is the scope of
  the reducer intent that wrote the generation, so two scopes that correlate
  one service id keep separate lineages, issue #6475). The reducer commits a new generation on each
  service re-materialization; an identical re-materialization is a no-op.
- `service_evidence_snapshots` holds generation-stable evidence rows keyed by a
  generation-independent `service_evidence_key` (for example
  `ownership:<service_id>:<owner_ref>`, `deployment:<service_id>:<identity>`
  (where the deployment identity is a digest of the resolved deployment
  relationship's generation-independent natural key — its `resolved_id` embeds
  the resolution generation and is therefore not a stable diff key), or
  `runtime:<service_id>:<platform_kind>:<environment>:<workload_ref>` (where
  `workload_ref` is the durable `WorkloadInstance` id
  `workload-instance:<workload_name>:<environment>`, which carries no resolution
  or materialization generation id), or `dependencies:<service_id>:<identity>`
  (where the dependency identity is a digest of the resolved dependency
  relationship's generation-independent natural key — `DEPENDS_ON` /
  `USES_MODULE` / `READS_CONFIG_FROM`, the complement of the deployment family
  from the same `resolved_relationships` source — and, like deployment, its
  `resolved_id` embeds the resolution generation and is therefore not a stable
  diff key), or
  `docs:<service_id>:<source_system>:<source_record_id>:<document_id>` (the
  durable external identity of a documentation fact that references the service —
  a documentation entity mention, claim candidate, or semantic documentation
  observation — read from `fact_records`; `source_system` and `source_record_id`
  are durable fact columns and `document_id` is a durable payload field, none of
  which embed the generation-bearing `fact_id` or `generation_id`), or
  `incidents:<service_id>:<provider>:<provider_incident_id>:<slot>:<evidence_kind>:<evidence_id>`
  (the durable routing identity of an exact PagerDuty incident-routing evidence
  row, one per routing slot `intended_routing` / `applied_routing` /
  `live_routing`; `evidence_id` is the source fact's generation-independent
  `StableFactKey` or durable content-entity id, never the routing graph row's
  envelope `FactID`, which digests the generation), with a
  Go MD5 `payload_hash` over canonical JSON for service updated-vs-unchanged
  detection. Repository-scope changed-since separately uses SHA-256 over
  persisted JSONB text. An `is_tombstone` flag ensures a
  dropped evidence row is retired explicitly rather than silently absent. The
  rows carry an `evidence_family` column, so the delta groups by family and a new
  family appears once its rows are written without a delta-SQL change.

`GET /api/v0/freshness/services/changed-since` (the `get_service_changed_since`
MCP tool and `eshu freshness service-changed-since`) diffs a prior service
generation against the current active generation over these snapshot rows, using
the same FULL OUTER JOIN classification (added/updated/unchanged/retired/
superseded), bounded `sample_limit`, deterministic ordering, and `unavailable`
handling as the repository-scope surface. An unknown `service_id` returns
`service_not_found`; an unresolved `since_generation_id` returns `not_found`; a
service with no current active generation returns an explicit `unavailable` diff
rather than zero deltas.
Each scope keeps its own lineage per service id; see
[lineage selection](http-api/status-admin.md#service-scope-changed-since) (#6475).

The **ownership** (#1943), **deployment** (#1985), **runtime** (#1986),
**dependencies** (#1987), **docs** (#1988), **incidents** (#1989), and
**vulnerabilities** (#1990) families ship, completing the six service evidence
families. The incidents family's production loader is held behind a durable
PagerDuty-provider-to-Eshu-catalog service-id join (a tracked #1989 follow-up),
and the vulnerabilities family's loader is held behind a durable
service-to-repository-to-package-to-advisory join (a tracked #1990 follow-up), so
their rows materialize once those joins exist. The
investigation, the reason each evidence family needed this foundation, and the
recommended snapshot contract are recorded in the internal design note for issue
#1943.

## How hosted teams verify freshness without full re-index churn

Hosted teams do not need to re-index a repository to confirm it is current. The
incremental path already avoids churn, and the status surfaces report freshness
directly:

- Webhook-driven targeted refresh keeps active generations current as sources
  change, while scheduled polling backfills anything a webhook missed.
- Unchanged re-observations are skipped by the freshness-hint fast path, so a
  poll over an unchanged source does no projection work.
- To verify a scope is current, read its generation status from a status surface
  rather than forcing a re-index. A scope whose latest generation is `active`
  (or `completed`) with no `pending` successor and no `failed` generation is
  current. A `pending` generation indicates projection is still catching up.

The CLI scan-readiness path applies the same logic: a `failed` generation in the
generation history is treated as terminal, and a `pending` generation reports
that generations are still catching up
(`go/cmd/eshu/scan_status.go`).

For hosted runtime layout (which service owns each surface), see
[Service Runtimes — Core Services](../deployment/service-runtimes.md#core-runtime-map) and
[Runtime Admin API](health-readiness.md#mounted-runtime-admin-endpoints).

## Which surfaces answer each freshness question

All routes are namespaced under the HTTP API. The pipeline status report is
rendered from Postgres, not from the graph backend.

| Question | Surface | Notes |
| --- | --- | --- |
| Is indexing healthy and how many repos are indexed? | `GET /api/v0/index-status` (alias `GET /api/v0/status/index`) | Returns `status`, `reasons`, `repository_count`, `queue`, `coordinator`, and `scope_activity`. |
| What is the full pipeline state, including generation lifecycle? | `GET /api/v0/status/pipeline` | Adds `generation_history` and `generation_transitions` to `scope_activity`, queue, and coordinator state. |
| What does the admin status report show end to end? | `GET /admin/status` | Includes `scope_activity`, `generation_history`, `generation_transitions`, `scopes`, and `generations`. See [Runtime Admin API](health-readiness.md#mounted-runtime-admin-endpoints). |
| Why is this specific answer not fresh? | Truth label `freshness.cause` and `freshness.next_check` on the answer envelope | The `next_check` points at the status, generation, coverage, or queue surface to follow. See [Truth Label Protocol](truth-label-protocol.md). |
| Which MCP tool reports index progress? | `get_index_status` (the `next_check` target for most causes) | Bounded follow-up call carried on freshness causes. |
| Is a scope current from the CLI? | `eshu` scan-status readiness | Treats `failed` generations as terminal and reports `pending` generations as still catching up. |
| What changed in a repository scope since a prior generation or instant? | `GET /api/v0/freshness/changed-since` (`get_changed_since` MCP tool, `eshu freshness changed-since`) | Diffs the prior generation's fact set against the current active generation's fact set by `stable_fact_key`. Returns per-category (files, content entities, facts) added/updated/unchanged/retired/superseded counts with bounded sample handles. A scope with no current active generation returns an explicit unavailable diff, never zero deltas; a pruned prior generation returns `unavailable_reason=retention_expired` with `get_generation_lifecycle` as the bounded next check; a delta generation at either end returns `unavailable_reason=baseline_not_comparable`. |
| What changed for a service since a prior service generation? | `GET /api/v0/freshness/services/changed-since` (`get_service_changed_since` MCP tool, `eshu freshness service-changed-since`) | Diffs a prior service materialization generation against the current active generation over `service_evidence_snapshots`, keyed by generation-independent `service_evidence_key`. Reports the ownership (#1943), deployment (#1985), runtime (#1986), dependencies (#1987), docs (#1988), incidents (#1989), and vulnerabilities (#1990) families; per-family added/updated/unchanged/retired/superseded counts with bounded sample handles. Unknown `service_id` returns `service_not_found`; no current active generation returns an explicit unavailable diff, never zero deltas. |

`scope_activity` summarizes per-scope observation activity. `generation_history`
summarizes generation counts by status (including pending and failed).
`generation_transitions` records recent status transitions. Use the pipeline or
admin report when you need generation lifecycle detail; use `index-status` for a
fast health-and-coverage check.

## Related references

- [Collector Performance Envelope](collector-performance-envelope.md)
- [Service Runtimes — Core Services](../deployment/service-runtimes.md#core-runtime-map)
- [Runtime Admin API](health-readiness.md#mounted-runtime-admin-endpoints)
- [Truth Label Protocol](truth-label-protocol.md)
- [Telemetry](telemetry/index.md)
- [Local Testing](local-testing.md)

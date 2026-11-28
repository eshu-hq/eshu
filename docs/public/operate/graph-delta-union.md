# Delta-base union (#7797)

Delta-active scopes project delta-only: `LoadFacts` read one
(scope, generation), so every from-empty projection of a delta (bootstrap,
refinalize, rebuild) restored only the delta's files. The delta-base union
fixes the read: a delta generation with a projected base loads overlaid on
that base, the delta winning per stable key with touched paths dropped, so
writes carry the full set while retracts stay file-scoped.

## Base rule

For a delta generation, the base is the newest projected full generation in
the scope at its union-base commit,
`COALESCE(delta_union_base_commit_sha, delta_baseline_commit_sha)`:
`is_delta = false`, `activated_at IS NOT NULL`, status
active/completed/superseded, intact statuses first. A delta stored before
#8780 has no union-base column, so it resolves at its baseline, which was then
always its base full's commit. A superseded base with any retention prune event refuses, as
does a base row with no facts (a stored full always carries at least its
repository fact) and a delta with no projected base at all.

A refused delta fails closed through the fence as `refused_base_missing`
(`projector_delta_base_missing` failure class): the generation is marked
superseded, nothing is projected, and a per-repository reindex watermark
routes the next selection to the forced-full path, which restores the base.
The watermark write retries on the next sync's refusal, so a transient
failure self-heals.

## Projection boundary (#8779)

Base rows in a union keep the base generation's id. The fact load that built
the overlay also returns that base id and the union outcome
(`FactStore.LoadProjectionFacts`), and both projection loops, the projector
service and the bootstrap-index projector, set it on the generation they hand
to `Project` as `DeltaUnionBaseGenerationID`. Nothing resolves the base a
second time, so the check always uses the base the facts came from.

- The fact boundary accepts a fact when it belongs to the projected scope and
  either to the delta or to the named base. A fact from any other generation
  or scope still fails the whole projection before any write, and a base id on
  a non-delta generation, or one that names the delta itself, is an error.
- Canonical and content materialization read the full union, stamped with the
  delta generation, with file-scoped retracts.
- Reducer intents, per-fact and scope-generation, derive only from the delta's
  own facts. The git collector withholds the whole-repository follow-ups and
  the value-flow marker on a delta. A base row would fire those domains under
  the delta against handlers that load only the delta's facts and retract the
  whole scope.
- A union whose outcome is `union_scope_mismatch` (the delta carries no
  `delta_generation` repository fact, so the overlay ran additively) is
  refused before any write and fails through the generic path.
- The `build_projection` stage log carries `generation_fact_count`,
  `union_base_fact_count`, and `reducer_intent_count`.

## Cumulative deltas (#8780)

A git delta is cumulative from the scope's newest activated full generation F,
so a delta over an active delta still has a full base. The collector diffs the
changed set from F's commit, deletes `D(F..head) ∪ D(active..head)`, records
the active commit as `delta_baseline_commit_sha` (the #7319 fence commit, which
keeps its meaning), and records F's commit as `delta_union_base_commit_sha`.
The second deleted term matters: a file the active chain added that the head
no longer has is in neither F nor `F..head`, and without it no retract would
name it. A cumulative delta that touches at least half of F's tracked files
takes a full instead (`delta_exceeds_base_half`). Retention keeps the same F
for a delta-active scope (#7802), provided no activated full carries a status
outside active, completed, or superseded. Retention's `delta_base` has no
status filter and the collector's read has one, so if the two ever disagreed
the union read would refuse base-missing and force a full.

A legacy delta whose baseline is another delta's commit and that records no
union base still resolves at that commit, finds no full, and refuses as
`refused_base_missing`. A burst delta diffed from a commit that is no longer
active refuses at preflight (`refused_active_differs`, no watermark); the
next sync re-diffs it as a cumulative delta fenced on the new active commit.
The search-document and `changed-since` windows of a delta-active scope last
longer under cumulative deltas; that gap is #8801. A delta-active scope never
takes the reconcile parse skip (`delta_active`), so a churning repository pays
one real full parse per reconcile interval, which re-roots the chain on the
new full; quiet repositories still skip.

## Successor guard anchor (#8750)

The ingestion commit's destructive-successor guard (#7926) sizes a git delta
by the same union the projector will build, not by the delta's own stream. It
finds the delta's anchor with the base rule above (the newest projected full
generation at the delta's union-base commit, COALESCEd to its baseline,
#8780), through the same resolver, so the guard and the projection agree
about the base. A delta with no anchor stores;
the projector then refuses it as `refused_base_missing` and arms the reindex
watermark, which a store-side refusal would not.

The guard stores a delta unless its union would hold under half of the
anchor's files. It checks a zero-query lower bound first
(`anchorFiles - |touched ∪ live| + live`). Only a delta that may remove most
of the anchor's files reads the anchor's file paths once to get the exact
union. Paths are matched the way the overlay matches them, so a rename nets to
zero and a deleted path that was never indexed removes nothing. Every guarded
commit logs the `successor_guard` stage and counts
`eshu_dp_ingestion_successor_guard_decisions_total` by `kind`, `rule`, and
`outcome`; a refused delta leaves the prior generation active and the next
sync recollects. The sizing evidence is in
(#8750).

## Reducer manifest dependency read (#9991)

`ListActivePackageManifestDependencyFacts`, the manifest pin read behind
package-source correlation, security-alert reconciliation, and supply-chain
impact, used to join only the active generation, so a delta-active
repository showed only its changed pins. It now overlays the delta on the
same base the projector uses: `resolveDeltaBases` picks the base (the same
batched base lookup and retention probe the projector runs for one scope) and
`facts.OverlayDeltaBase` applies the delta's stable keys, tombstones, and
touched paths. A refused base, a legacy delta with no baseline, or a delta
with no `delta_generation` fact keeps the delta-only rows. The read counts
each decision on
`eshu_dp_package_manifest_dependency_read_delta_union_total` and logs a WARN
line for a refused base or a mismatch. Other `facts_active_*` readers that
join only the active generation still see delta-only rows (#10003; listed in
(#9991)).

## Security-alert reconciliation on a refused base (#10193)

Security-alert reconciliation is the one manifest-read consumer that stays
on the default delta-only fallback by design. Its writer is upsert-only
(`BatchInsertFacts`, `CanonicalWrites=0`, no DELETE, no graph edge), so a
partial view cannot retract anything. The residual is accuracy, not
retraction: when a delta-active repository's base is refused
(`union_base_missing` or `union_scope_mismatch`) and an alert's package pin
exists only in that base, the reconciliation commits `provider_only`
("provider alert has no matching owned dependency evidence") for that one
alert. `provider_only` never waits on impact evidence, so it commits on the
first attempt. The blast radius is that single alert's status value.

Nothing re-runs the reconciliation when the base heals. The only facts that
create `security_alert_reconciliation` intents are provider-alert
observations (`security_alert.repository_alert`) and package-identity
observations (`package_registry.package`); a git full generation creates
neither. The wrong `provider_only` therefore stands until the next
provider-alert collection or package-identity observation for that
repository re-derives it, or an operator re-drives it with the steps below.
This leave-as-is choice holds only while refused bases stay rare; if the
alert below fires repeatedly, reopen #10193 and take the expected-wait
option instead.

### Alert

Alert on the refusal counter the read already emits. Any sustained nonzero
rate means delta-active repositories are losing their unchanged pins, and
security-alert reconciliations in that window may have committed the wrong
`provider_only`:

```promql
sum by (outcome) (
  rate(eshu_dp_package_manifest_dependency_read_delta_union_total{
    outcome=~"union_base_missing|union_scope_mismatch"}[15m])
) > 0
```

Severity: warning. Proposed name:
`EshuManifestDependencyReadDeltaBaseRefused`. No such rule exists in the
eshu-deploy checkout yet: when it lands as a proposed addition to
`observability/hosted-operations-alerts.yaml` in that checkout, its
`runbook` annotation must point at this section
([Hosted Ops Alert Pack](hosted-ops-alert-pack.md)). The metric names no
scope (scope and generation ids never become labels), so the proposed alert
says a refusal happened, not where. The WARN line below says where.

### Find the affected alerts

1. Find the refusal. Search the reducer logs for the WARN line starting
   `manifest dependency read delta base missing` (or `... delta carries no
   delta_generation repository fact`). It carries `scope_id`,
   `generation_id`, `delta_baseline_commit_sha`, and
   `delta_union_base_commit_sha`. Note the scope and the timestamp.
2. Join to the committed facts. The affected rows are
   `reducer_security_alert_reconciliation` facts with
   `reconciliation_status = provider_only` for the same repository,
   committed after the refusal timestamp. The handler's success line is the
   second join key: its evidence summary carries `provider_only=1` with the
   intent's scope and generation.
3. Security-alert reconciliation never takes a refusing read, so the
   reconciliation emits no refusal signal of its own. A post-refusal
   `provider_only` for the refused scope with no refusal signal from the
   reconciliation itself is the signature.

### Re-drive after heal

1. Confirm the base healed: the refused scope's next full generation
   landed (reconcile sweep, growth valve, or the reindex watermark the
   projector's own refusal arms; `POST /api/v0/admin/reindex` with
   `scope: repository` forces one). The refusal counter for that scope's
   reads stops rising and the manifest read returns `union_base_found`.
2. Re-drive the affected alerts. The reconciliation intent succeeded, so
   admin replay (which requeues failed work) and admin reopen (which does
   not cover this domain) do not apply. Re-derive through a real trigger
   instead: run or wait for the next security-alert collection generation
   for the repository, or the next package-registry observation of the
   alert's package. Either enqueues a fresh reconciliation that reads the
   healed base pin and upserts the corrected status.
3. Verify. The alert's newest reconciliation row no longer reads
   `provider_only` with the no-matching-owned-dependency-evidence reason;
   with impact evidence present it reads `matched` and carries a
   `dependency_evidence_id`. If it still reads `provider_only`, the base
   pin genuinely does not exist and the original value was correct.

Proof: `TestSecurityAlertReconciliationHandlerRefusedBaseStoreRead` drives
a real `FactStore` refusal (no full generation at the delta's union-base
commit: `union_base_missing` counted once, WARN emitted, delta-only rows)
into the real handler, which commits exactly one upserted `provider_only`
row (`CanonicalWrites=0`, no DELETE; the writer stays a recording execer,
so the live write itself is asserted by row shape, not by a second
database). The reducer-root stub tests pin both handler directions on the
simulated refused base:
`TestSecurityAlertReconciliationHandlerRefusedBaseCommitsProviderOnly`
(refused base commits `provider_only`) and
`TestSecurityAlertReconciliationHandlerHealedBaseRederivesMatched` (the
same alert re-derives to `matched` once the base pin is visible again).
The read half underneath both suites is pinned by the manifest overlay
live suite (`TestListActivePackageManifestDependencyFactsDeltaBaseUnavailableLive`
and the delta-union cases).

No-Observability-Change: #10193 adds no metric, label, span, or log key.
The alert and the join use signals that already exist:
`eshu_dp_package_manifest_dependency_read_delta_union_total` by `read` and
`outcome`, the manifest-dependency-read refusal WARN (`scope_id`,
`generation_id`, both commit SHAs), the reconciliation success line's
`provider_only=<n>` evidence summary, and the committed
`reducer_security_alert_reconciliation` fact payload
(`reconciliation_status`, `reason`, `dependency_evidence_id`).

## Golden-corpus delta readers (#10022)

The golden `delta-union` phase compares file sets only, so it cannot catch a
reducer reader that loses unchanged base rows. The opt-in `delta-readers`
phase checks reducer outputs for one delta-active git repository instead.
Every other corpus repository is collected in filesystem mode, which never
produces a delta. Cassette replay can't produce one either, because it never
sets `ScopeGeneration.IsDelta`. So the orchestrator
(`scripts/lib/golden-corpus-delta-reader.sh`) does the following:

1. It stages `tests/fixtures/golden_delta_union/base` as the bare git origin
   `acme/golden-delta-reader`.
2. It collects that origin with `eshu-collector-git` in explicit mode,
   through a private `GIT_CONFIG_GLOBAL` whose `insteadOf` maps
   `https://github.com/` to the origin. This runs after the first drain,
   because a new repository changes the repository catalog. The reducer's
   activation-obligation consumer then refuses partition-scoped maintenance
   (`catalog_changed`), so only the corpus-wide maintenance passes publish the
   repository's backward evidence and activate its full generation.
3. After the maintenance drains, it runs `-delta-reader-stage=full`. Every
   edge in `graph.delta_reader_assertions` must be present, including the
   ones marked `expected_failure`, so a marker can't pass an edge that no
   generation produced.
4. It commits `delta/` on top of the base. Today that is a trailing comment in
   `app/main.go`, so no function moves; inserted lines in `app/moved.go`, so
   its function moves; and one spec value in `deploy/claim.yaml`. A second sync then produces a real cumulative delta,
   which is drained once.
5. The final gate invocation runs the phase at stage `delta`. Plain edges
   must survive. Edges marked `expected_failure` (with `#N` and a reason) must
   stay lost. An edge that survives anyway is a required failure that tells
   the fixing PR to delete its marker.

The leg brackets itself out of the `graph_query` timing phase.

To capture the RED of the open defects, run the gate with
`GATE_DELTA_READER_IGNORE_EXPECTED_FAILURES=1`. That flag asserts every edge
as plainly required. To change the fixture, edit `base/` or `delta/` and update
the snapshot section in the same change. Keep `delta/` under half of `base/`'s
files, or the growth valve turns the second sync into a full snapshot.
`scripts/lib/test-golden-corpus-delta-reader.sh` checks that rule and the
repository id against the synthesized remote. Readers the fixture cannot
express are listed under `unexpressed_readers`, each with its defect and the
reason, and every run reports them.

## Reducer Crossplane SATISFIED_BY reads (#10003, #10005)

The Crossplane SATISFIED_BY materialization retracts every edge of its scope
and then rewrites the edges it can resolve. It used to load the delta's own
claims and every scope's active-generation XRDs, so a delta lost two kinds
of edges: those of claims it did not touch, and those of claims whose XRD
sits in a file it did not touch. `ListActiveCrossplaneSatisfiedByFacts`
now reads the scope's claims and every scope's XRDs on one read-only
snapshot, each delta-active scope overlaid on its base through the same
helper as the manifest read. Decisions count on
`eshu_dp_crossplane_satisfied_by_read_delta_union_total` by `read` (`claim`
or `xrd`) and `outcome`.

Unlike the manifest read, these reads never fall back to the delta-only
rows, because the handler would retract the edges those rows miss. When the
claim leg's own scope, or any delta-active scope the XRD leg reached, has a
missing or pruned base (`union_base_missing`) or a delta without a
`delta_generation` fact (`union_scope_mismatch`), the read counts the
decision and logs the WARN line starting "crossplane satisfied-by read".
Then it fails the intent before the retract with the non-retryable
`crossplane_satisfied_by_delta_base_refused` class. The intent dead-letters
and the scope's edges stay as they were. They catch up at the refused
scope's next full generation (the reconcile sweep, the growth valve, or the
reindex watermark).

A failed retention-probe statement is not a lost base, so the read fails
with a retryable error and the intent retries; the decision still counts as
`union_base_missing`. A legacy delta with no baseline (`union_no_baseline`)
keeps its delta-only rows, as the projector loads it.

## Crossplane redrive sweep, delta-base leg (#10094)

When an XRD activates, the cross-scope redrive sweep re-enqueues the
SATISFIED_BY materialization of every other scope with a matching claim. It
used to find only claims in each scope's active generation. A claim living
only in the base of a delta-active repository was never re-driven, and a
quiet repository kept no edge until its next commit that touched a K8s or
XRD file. The sweep now runs a second leg after the active one. One
delta-active scope lookup per sweep is followed by a base page derived from
the same discovery text, through the same base rule the readers use. That
leg schedules each scope against its active delta. Discovery applies no
overlay; the materialization reads the overlaid snapshot and is the only
writer. Watch `eshu_dp_crossplane_redrive_targets_enqueued_total` and
`eshu_dp_crossplane_redrive_pages_processed_total` by `read` (`active` or
`delta_base`). A failed lookup or base page fails the sweep, counts
`sweep_error` on `eshu_dp_crossplane_redrive_sweeps_total`, and leaves the
claim for the catch-up loop. A scope scheduled while full-active keeps its
intent when a delta that touches no K8s file activates before the reducer
runs it (#10106): the claim-time supersede sweep exempts this scope-keyed
domain, and the reducer rebinds the claimed intent to the delta's active
generation before dispatch, so the materialization reads the delta's
overlaid snapshot. The completion record's evidence summary names the
rebind (`rebound from superseded generation ...`).

## Operator signals

- `eshu_dp_projector_delta_union_total` by closed `outcome`
  (`union_base_found`, `union_base_missing_refused`, `union_resolve_failed`,
  `union_scope_mismatch`). A non-refusal lookup error counts
  `union_resolve_failed` and retries through the generic fail path; a
  resolved union whose delta carries no `delta_generation` fact counts
  `union_scope_mismatch` with a WARN, and the projector refuses it before any
  write (#8779).
- `eshu_dp_projector_delta_union_facts` histogram of base/delta/union fact
  counts by `outcome` and `kind`. Counts are values, never labels; commit
  SHAs, scope ids, and generation ids never become labels.
- One `projector.delta_union` span event and one INFO log per union decision,
  carrying `delta_baseline_commit_sha`, `delta_union_base_commit_sha`, and
  `chained` (the delta was diffed over a prior delta: its fence commit is not
  its union base's commit). The `build_projection` stage log carries `chained`
  too. Chained deltas projecting show as `union_base_found` rising while
  `eshu_dp_projector_delta_baseline_fence_total{outcome="refused_base_missing"}`
  and `eshu_dp_collector_reconciliation_full_snapshots_total{reason="repository_reindex_requested"}`
  stay flat.
- `GET /api/v0/admin/delta-union/completeness` returns the read-only
  completeness report: per repository, the graph's file set against the
  ACTIVE set (base-full overlaid with the active delta), with per-path
  entity counts, outcome `complete`, `mismatch`, or `skipped`, and the
  base/active generations behind each verdict. Repeat the `scope` query
  parameter to name scopes; at least one scope is required, and an empty
  filter is rejected with 400 instead of fanning out over every active
  generation. Past the repository cap the call fails loudly instead of
  paging silently, and a filter wider than the cap fails before the ACTIVE
  fact fan-out. A graph outage answers the retryable `503` with `Retry-After`
  and a graph deadline answers `504`, both with fixed verdict text (#8292).
  Any other failed ACTIVE or graph read answers `500` with the fixed
  detail `delta-union completeness check failed`, or `499` when the client
  canceled; the body never carries the backend error (#7674). Per-path counts cover Function entities only, matching the
  graph readers. A mismatch names the diff for a forced full re-parse;
  the check never repairs. Empty delta-active repositories pass, scopes
  without an active generation skip with a reason, scopes whose active
  generation is not a delta skip without a graph read, and
  tombstoned-only rows are excluded on both sides.

## Performance Evidence

Base lookup on PostgreSQL 16, 60,000 `scope_generations` rows (40 scopes x
1,500 generations, mixed full/delta and five statuses), `EXPLAIN (ANALYZE,
BUFFERS)`: 0.328 ms and 56 buffers with 898 rows removed by filter on the
pre-existing status bitmap, which serves the lookup with no dedicated
index. A partial index over projected full generations was evaluated
(one seek, 0.132 ms, 19 buffers, byte-identical row) and dropped: it
deterministically flipped the retention prescreen plan to sequential
scans, failing that lane's blocking gate, while its own win was small
and mainly growth protection. The blocking gate plus accuracy outrank
an unproven growth-protection index. A plain
`(scope_id, is_delta, source_commit_sha)` index is never chosen by the
planner and was not shipped. The lookup runs once per delta fact load and
once per delta fact count. Per-load cost is one target-row read, one base
bitmap probe, one prune-event probe only for superseded bases, plus the
base fact pages the projection would have skipped before: a delta
projection now loads base plus delta facts, and `CountFacts` reports that
upper bound so the large-generation semaphore classifies on the union.

## Observability Evidence

Union decisions emit the counter, the histogram, the span event, and the log
line above; refusals add the fence counter outcome, the WARN log, and the
watermark write (WARN on watermark failure). The golden-corpus `delta-union`
phase and the admin check compare GRAPH against ACTIVE on every run.

## Repair-load measurement plan

Measurement itself is owner-authorized; this note ships the plan and the
decision rule. Per delta-active scope under repair, record: base fact count,
delta fact count, union fact count, base-seek time (`EXPLAIN (ANALYZE,
BUFFERS)` on the scope), load stage duration, projection stage duration,
large-generation semaphore holds and wait time, and the union outcome counts
from the counter.

Decide against the last known-good full timings for the same scope: the
repair load should land within the full-projection band for the union fact
count (same rows, file-scoped retracts instead of full retracts). A scope
whose repair load exceeds its full band by more than the base-seek plus
overlay cost regresses the repair path: hold the scope on full generations
and file an issue with the per-scope table. The 161-scope production repair
stays an owner act; this change only makes each scope's delta projectable.

## Dialect status

The union is Postgres-side; no new Cypher was added for it. The
completeness check's per-repo Cypher anchors on `Repository {id}` with a file
fan-out plus an optional Function containment count, the same vocabulary the
deadcode surface runs in production. Validated 2026-10-15 against the
NornicDB image then pinned (`nornicdb-amd64-cpu:fix-500-e022384c`, v1.3.3,
digest `sha256:74a8ed7b36f37bdd1a7e32d8bc6aa3fa88908b7207bfa6568567ab94e4a4b3b1`;
own container on moved ports, removed after): the exact statement returns
evaluated `rel` strings and `entities` int64s, with `a.go -> 2` and an
uncontained `b.go -> 0`, so the single-OPTIONAL-MATCH-plus-count shape is
safe on that build (the #6262 hazard needed a second chained OPTIONAL
MATCH or call-expression projections; neither appears here). The current pin
is `nornicdb-amd64-cpu:v1.5.2-hotfix`
(`sha256:ece888de07a150a353f8fbf4755bb92f1126b3878828b81b964fcefaec956ac5`);
this check was not re-run on it. Neo4j runs the identical statement unchanged.

Depends on #7802 (retention guard) staying open: retention may still prune a
union base, which this change answers with a refusal plus forced full, not
with retention restraint.

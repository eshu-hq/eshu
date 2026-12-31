# Formal queue and lease models

These TLA+ specs model the Postgres queue state machines that multi-worker
interleavings have broken before (#8932, #10855, #11728). TLC checks them in
CI through `scripts/verify-formal-specs.sh` (gate `formal-tlc`, #12040).
The queue contract is listed in `specs/queue-contract-coverage.v1.yaml`; all
twelve contract rows are formally modelled across seven TLC modules (see "What
a passing run does not prove" for residual abstractions).

| Module | Models | Properties |
| --- | --- | --- |
| `ReducerLease` | reducer single-row claim, two-clock lease expiry, heartbeat, ack with the replay trigger, retry, dead letter, replay schedule, recovery replay | no-double-claim, fencing-monotonic, no-lost-reopen |
| `ReducerBatch` | reducer batch claim (`claimReducerWorkBatchQuery` / `reducerClaimBatchFunnelQuery`), rank-once CTE chain, cross-domain/cross-source fairness, search-doc reservation, whole-batch 23505 rollback | no-double-claim, rank-once-equivalence, batch-fairness-order, batch-atomicity, no-batch-starvation |
| `ReducerFailBatch` | `FailBatch` sequential loop (`failReducerWorkQuery`, `retryReducerWorkQuery`), narrowed wait-key prefix cut under the btree row limit, `Unrepresentable` skip, 54000 handling, backstop wake | no-fatal-54000, btree-limit-bound, wide-wait-parks, unrepresentable-clean, stale-write-never-accepted, no-stranded-item |
| `ProjectorGeneration` | projector claim (sweep, pool, scope claim fence), heartbeat supersede, Ack supersession and activation, Fail with the #7978 spare, reproject, recovery replay, generation retention | no-double-claim, fencing-monotonic, no-orphan-activation, no-lost-reopen |
| `ProjectorRefinalize` | the refinalize writer and the sibling `refinalize_` row beside the canonical projector row; reproject; claim with its expired-sibling reclaim, heartbeat and ack on two rows of one generation | no-double-claim (per row, and one live lease per scope), fencing-monotonic (stale write, attempt never lowered) |
| `ProjectorDuplicateEnqueue` | `enqueueProjectorWorkQuery` concurrent duplicate collapse (`ON CONFLICT DO NOTHING`), disjoint generation concurrency, claim/ack preservation | at-most-one-row-per-key, no-enqueue-error, no-double-claim, existing-row-preserved, requested-keys-eventually-land |
| `NonCountingDeferral` | projector split budgets (`admission_wait_attempts`, `source_paced_waits`, `replay_attempt_baseline`, reopen resets) and reducer non-counting readiness classes (`nonCountingReducerRetryFailureClasses`, `reducerClaimAttemptCountCaseSQL`) | no-double-claim, stale-write-never-accepted, accounting-sound, attempt-never-lowered, non-counting-refund-preserved |
| `TraceReducerLease` | trace validation over `ReducerLease`: a recorded live-Postgres NDJSON execution must be a behavior of its next-state relation (#12387) | the base safety invariants on the recorded path, plus token-monotonic |
| `TraceProjectorGeneration` | trace validation over `ProjectorGeneration`, same discipline | the base safety invariants on the recorded path, plus scope-fence-monotonic and superseded-is-terminal |

The projector models describe the queue after the #11185 fix (#12067): the
projector fence names `work_item_id`, and neither reproject nor refinalize
lowers `attempt_count`. The pre-fix behaviours stay as seeded mutants (below),
so the gate shows they are caught.

Each `.tla` header names the SQL statement behind every action, defines the
properties, and lists what the model abstracts away. Each `<Module>.cfg` or
`<Module>.<variant>.cfg` is a TLC model of `<Module>.tla` that the gate
checks. The property definitions are part of the contract:
change one only with the trace that motivated it in the PR.

## Running the gate

```sh
bash scripts/verify-formal-specs.sh            # every specs/formal/*.cfg
bash scripts/verify-formal-specs.sh --list     # the models it would run
bash scripts/verify-formal-specs.sh specs/formal/ReducerLease.cfg  # one model
bash scripts/tests/test-verify-formal-specs.sh       # seeded RED/GREEN mirror
bash scripts/verify-formal-specs.sh --trace-validate TraceReducerLease trace.ndjson
```

### Trace validation (#12387)

Model checking holds the spec to its properties, not to the SQL. Trace
validation closes that gap for two modules: the live Postgres tests in
`go/internal/storage/postgres/tla_trace_*_test.go` record the queue
statements they drive as canonical NDJSON when `ESHU_TLA_TRACE_OUT` names
an output file. The reducer test drives claim, heartbeat, expire, a
takeover claim, a refused stale heartbeat, ack, reopen, a reclaim and ack
of the reopened row, and a claim and non-retryable fail (to `dead_letter`)
on a second row. The projector test drives claim, heartbeat, ingest of a
newer generation, a heartbeat on the older held claim that ends
superseded, and a claim and ack of the newer generation. The trace format
and models also admit the remaining actions (reducer `retry`; projector
`retry`, `fail`, `expire`, `reproject`, `recovery_replay`, and
`retention`); the committed example executions and the mirror's NDJSON
fixtures exercise some of those, but no live SQL drives them yet:

```sh
ESHU_POSTGRES_DSN=... ESHU_POSTGRES_DISPOSABLE=1 ESHU_TLA_TRACE_OUT=/tmp/trace \
  go test ./internal/storage/postgres/ -run TLATrace -count=1
bash scripts/verify-formal-specs.sh --trace-validate TraceReducerLease /tmp/trace.TraceReducerLease.ndjson
bash scripts/verify-formal-specs.sh --trace-validate TraceProjectorGeneration /tmp/trace.TraceProjectorGeneration.ndjson
```

`ESHU_TLA_TRACE_OUT` is a path prefix: each spec writes its own
`<prefix>.<Spec>.ndjson`, so one run never interleaves two specs' sequence
numbers into one file.

Each record names the model worker and row or generation (`w1`/`w2` by
claim order, `r1`/`r2` and `g1`/`g2` by first-seen order), the observed
post-statement status, the observed fence value (reducer: an ordinal over
distinct `last_attempt_at` values, so a claim that fails to advance the
token reuses an ordinal; projector: raw `attempt_count` and scope claim
fence), and whether the SQL fence accepted the write. Emission is
test-only code gated by the env var; production paths never see it.

`--trace-validate` converts the NDJSON (fail-closed: exact fields,
allowlisted actions and statuses, integer contiguous `seq`, and
environment steps carrying worker `none` with `accepted` true) into the
`TraceLog` definition of a temp copy of the trace spec and runs TLC on it.
Every record must run the named base action with a matching post-state and
fence verdict. A record the model cannot take fails with its 1-based index
(`trace rejected at record N`); a step that breaks a base invariant fails
with that invariant's name. Trace models keep `CHECK_DEADLOCK TRUE` and
check the base safety invariants plus the trace cfg's listed properties
(`TokenMonotonic` for the reducer; `ScopeFenceMonotonic` and
`SupersededIsTerminal` for the projector), but no liveness property,
because a recorded trace may end mid-flight. The committed `TraceLog` in
each trace spec is a small
example execution, so the plain gate also exercises the trace specs. The
mirror proves GREEN on valid traces and RED on the seeded
`mutants/MutantTraceSQLDrift*.ndjson` stale-Ack traces, and the seeded
`MutantTraceSQLDrift*` mutants show the ghost epoch still names
`StaleWriteNeverAccepted` when a drifted fence would have accepted.

The mirror also holds the list of invariants and properties each clean cfg
must check, outside the cfgs. It fails when a cfg drops or comments one out,
adds a `CONSTRAINT` or `<-` override, or has no list. It does not check the
budgets in `CONSTANTS`, or what a property's definition says; reviewers do.

CI runs each model in its own job (`TLC <model>`), listed by `--list`, and
the `Formal TLC model check` job passes only when every one of them passed.

The gate downloads the pinned TLC (`tla2tools.jar` v1.7.4) and Temurin JRE
21.0.9+10 through `scripts/ci/install-tla-toolchain.sh`, which verifies each
file's sha256 and fails closed. It never uses a `java` from `PATH`. The one
exception to the checksum: setting `ESHU_TLC_JAVA` and `ESHU_TLA2TOOLS`
runs those two files as given, unverified. The mirror sets them to the
installer's output to hash it once, and no workflow sets them. The JRE tree
unpacked from a verified archive is not hashed again either. Set
`ESHU_TLA_TOOLS_DIR` to choose the cache directory and `ESHU_TLC_LOG_DIR` to
keep the TLC output. TLC runs with one worker so that liveness checking is
sound (tlaplus/tlaplus#971).

The RED/GREEN mirror runs the seeded mutants under `mutants/`. Each one
extends a spec here and overrides the guard the SQL relies on through its
`.cfg` (`Op <- Mutant`), so the spec text itself is never edited:

| Mutant | Guard removed | TLC must report |
| --- | --- | --- |
| `MutantReducerNoUniqueIndex` | `fact_work_items_reducer_live_lease_uniq` | `NoDoubleClaim` |
| `MutantReducerNoTokenCheck` | `last_attempt_at = $token` on holder writes | `StaleWriteNeverAccepted` |
| `MutantReducerTokenNotAdvanced` | the claim advancing `last_attempt_at` | `TokenMonotonic` |
| `MutantReducerTriggerDropsReplay` | the 093/365 flagged-ACK trigger | `NoLostReopenSafety` |
| `MutantProjectorAttemptReset` | `attempt_count` kept on reproject (pre-#11185 reset to 0) | `NoDoubleClaim` |
| `MutantRefinalizeGenerationFence` | `work_item_id` in the projector fence (pre-#11185) | `StaleWriteNeverAccepted` |
| `MutantRefinalizeAttemptReset` | `attempt_count` kept on the refinalize re-enqueue (pre-#11185 reset to 0) | `NoDoubleClaim` |
| `MutantRefinalizeAttemptReset.property` | the same reset, checked against the property alone | `AttemptNeverLowered` |
| `MutantRefinalizeNoSiblingReclaim` | the claim reclaiming expired siblings | `NoDoubleClaim` |
| `MutantProjectorNoScopeFence` | the claim's scope fence recheck (#7115) | `NoDoubleClaim` |
| `MutantProjectorFenceNotBumped` | the claim bumping the scope fence | `ScopeFenceMonotonic` |
| `MutantProjectorNoSupersededFence` | both #7130 fences: the superseded sweep branch and the Ack refusal | `SupersededIsTerminal` |
| `MutantProjectorNoAttemptFence` | `attempt_count` in the projector fence | `NoOrphanActivation` |
| `MutantProjectorNoAttemptFence.stale` | the same fence, checked against the property alone | `StaleWriteNeverAccepted` |
| `MutantProjectorRetentionDropsPending` | failed-class `pending` protection in retention `live_work` (#12049) | `NoLostReopenSafety` |
| `MutantProjectorRetentionDropsPending.liveness` | the same guard, checked against liveness alone (#12049) | `Temporal properties were violated` |
| `MutantBatchRankOnceNaiveRowNumber` | `SUM(peer_flag) - peer_flag` replaced by naive `row_number() - 1` (#3624) | `RankOnceEquivalence` |
| `MutantBatchConflatesSameAndFairSame` | `claimed_running_first` dropped from `w_same` (#4137) | `RankOnceEquivalence` |
| `MutantBatchLiveFenceUnexpiredOnly` | `live_fence_keys` filtered by `claim_until > $1` (#11916) | `RankOnceEquivalence` |
| `MutantBatchSourceHeadsUnfiltered` | `source_heads` without admitted-representative filters (#11891) | `RankOnceEquivalence` |
| `MutantBatchNoUniqueIndex` | `fact_work_items_reducer_live_lease_uniq` on `ClaimBatch` | `NoDoubleClaim` |
| `MutantBatchPartialRollback` | whole-batch rollback on `23505` replaced by partial commit | `BatchAtomicity` |
| `MutantBatchFairnessDropsDomainRank` | `reducer_domain_fair_rank` omitted from batch `ORDER BY` (#3385) | `BatchFairnessOrder` |
| `MutantBatchFairnessDropsSourceRank` | `reducer_source_inflight_count` and `reducer_source_fair_rank` omitted (#11891) | `BatchFairnessOrder` |
| `MutantBatchFairnessNoSearchDocReserve` | `locked_search_doc_reserved` omitted (#10568) | `BatchFairnessOrder` |
| `MutantDeferralAdmissionConsumesProjection` | admission wait checked against shared projection budget (#10671) | `AccountingSound` |
| `MutantDeferralSourcePacedSpendsAdmission` | source-paced wait increments `admission_wait_attempts` (#10882) | `NonCountingRefundPreserved` |
| `MutantDeferralReopenDropsBudgetReset` | reopen sets `replay_attempt_baseline` without zeroing refund counters (#11182) | `AccountingSound` |
| `MutantDeferralReducerClassUnregistered` | reducer readiness class omitted from `nonCountingReducerRetryFailureClasses` (#5046) | `AccountingSound` |
| `MutantDeferralReducerSQLDrift` | `reducerClaimAttemptCountCaseSQL` omits class Go `retryable()` exempts (#5046) | `NonCountingRefundPreserved` |
| `MutantDeferralUnfencedAdmissionFail` | `attempt_count` dropped from projector `Fail` fence | `StaleWriteNeverAccepted` |
| `MutantEnqueueNoOnConflict` | `ON CONFLICT (work_item_id) DO NOTHING` dropped from `enqueueProjectorWorkQuery` | `NoEnqueueError` |
| `MutantEnqueueClobbersOnConflict` | `ON CONFLICT DO UPDATE` resets existing claimed/succeeded row | `ExistingRowPreserved` |
| `MutantEnqueueSwallowsConflict` | conflict swallow drops concurrent disjoint enqueues | `Temporal properties were violated` |
| `MutantFailBatchNoPrefixBound` | wide wait inserted unbounded without SQLSTATE `54000` catch (#11297) | `NoFatal54000` |
| `MutantFailBatchUnrepresentableHitsInsert` | `Unrepresentable` blocking key sent to SQL `INSERT` instead of refused | `UnrepresentableClean` |
| `MutantFailBatchUnrepresentableCoarseFallback` | `Unrepresentable` falls back to spinning coarse key (#11297) | `UnrepresentableClean` |
| `MutantFailBatchDropsLeaseFence` | `claim_until > clock_timestamp()` and token dropped from `FailBatch` writes | `StaleWriteNeverAccepted` |
| `MutantTraceSQLDriftReducer` | `last_attempt_at = $token` dropped under trace validation, fed the stale Ack it accepted (#12387) | `StaleWriteNeverAccepted` |
| `MutantTraceSQLDriftProjector` | `attempt_count = $attempt` dropped under trace validation, fed the stale Ack it accepted (#12387) | `StaleWriteNeverAccepted` |

`MutantProjectorNoSupersededFence` removes two guards because either one alone
keeps every property: with the sweep branch in place, no run of the as-built
model reaches the Ack refusal.

The mirror fails unless TLC names the expected property for every mutant, so
a parse error or a TLC crash cannot pass as a caught violation. It also runs
the committed `ProjectorRefinalize` model and expects it to pass, and checks
the expected-fail verdicts on a synthetic module. No budget is lowered anywhere to
make a model green or fast: a model too slow for one CI job gets its own job.

## Known violations

A known defect is pinned by a strict expected-fail model, never by dropping or
weakening a property. The gate passes that model only when TLC reports exactly
the named violation on the named trace. It fails if the model passes, so the
fix has to retire the pin.

There are currently no open expected-fail pins: eshu-hq/eshu#12049 shipped
failed-class `pending` work protection plus post-work-lock recheck, so
`ProjectorGeneration.cfg` now checks all four properties with
`RetentionSparesPendingWork = TRUE`, and `MutantProjectorRetentionDropsPending`
(safety and liveness) pins the pre-fix regression.

The Ack in `ProjectorGeneration` discharges the reopen debt of every
generation it supersedes. Without that rule, TLC reported a false lost reopen.
A scratch run with `MaxFails = 0` (so the #12049 path cannot occur and only
supersession can reach retention, an isolation run, not a gate model) gave: claim and Ack
g1, ingest and claim g2, reproject g1 (pending, owed), Ack g2 (g1 superseded,
still owed), and `Retention` deletes superseded g1. With the rule, the same
bounds pass (148,593 distinct states).

That rule makes the property weaker than "every reopen gets a run that starts
after the request". In the trace above, g2 was claimed before g1 was
reprojected, so the Ack that discharges g1's debt belongs to an older run.
The claim sweep and the heartbeat supersede discharge the debt in the model
too, and neither requires a later run. The SQL keeps a superseded generation
terminal (`activateProjectorGenerationQuery` and the recovery replay's
superseded fence refuse it), but nothing here shows that the newer
generation's run covers what the reopen asked for.

## Required: update the state diagram with the transition

A PR that changes a modeled queue or lease transition must update, in the
same PR:

1. the TLA+ action that models the statement, and its `.tla` header if the
   property or abstraction changes;
2. the Mermaid `stateDiagram-v2` below for that module.

The modeled transitions are the statements named in each spec header. Far
more files select the `formal-tlc` gate than the models cover, by this rule:

- every non-test Go file under `go/` (not test fixtures) whose SQL inserts,
  updates or deletes `fact_work_items`, `scope_generations`,
  `ingestion_scopes` or `projector_scope_claim_fences`, including payload-only
  updates;
- the files that hold SQL text spliced into a claim statement or into one of
  those writes from elsewhere: claim gates, lock arms, stale gate, readiness
  and attempt-count SQL, the lease mirror, the NVD drain ordering, supersede
  sweep arms, set clauses, row predicates and trigger function SQL (plain
  string constants such as payload keys do not count);
- the migrations that create a trigger or unique index on `fact_work_items`,
  replace a trigger function that writes it, or create the projector claim
  fence;
- the files already named by the spec headers, `retention/statements/**`, the
  queue contract and the gate's own files.

The lists are in `specs/ci/gates.d/gates-19.yaml`,
`specs/ci/pr-workflows.d/formal-tlc.yml` and
`.github/workflows/formal-tlc.yml`. They are kept by hand: no check finds a
new writer, fragment or migration that is missing from them, so the PR that
adds one must add it. A change to a listed file needs a reviewer to decide whether a
model must change. The gate fails when a spec loses its diagram marker below.
It cannot tell whether a model or diagram matches the SQL, so reviewers check
that.

## What a passing run does not prove

A pass means no property fails in any run of the model within its budgets:
two workers, one scope, at most two generations or two rows, and a bounded
number of stalls, crashes, retries, replays and re-opens. It says nothing
about larger bounds. For `ReducerLease` and `ProjectorGeneration`, trace
validation (above) additionally ties recorded SQL executions to the model;
for the other modules no check ties a model to the statement it names.

- Each statement is one atomic step, except the claim's snapshot and lock in
  `ReducerLease`, `ReducerBatch`, and `ProjectorGeneration`, and the sequential
  loop in `ReducerFailBatch` and `ProjectorDuplicateEnqueue`'s snapshot/insert
  split. Row locks, deadlocks, and `SKIP LOCKED` misses are not modelled.
- `ReducerBatch` models `BatchLimit = 3`, two workers, and six representative
  rows across `d1`, `d2`, and `search_doc`; the `semantic_entity_materialization`
  global cap, `gate_waited_generations` boost, `#12143` advisory lock
  contention, and worker crash (so `AbandonedExpire` is inert and leases
  expire via `Stall`) are abstracted away.
- `NonCountingDeferral` abstracts away exponential backoff wall-clock delays
  and models bounded budgets (`MaxAttempts = 2`, `AdmissionMaxAttempts = 2`).
- `ReducerFailBatch` represents the 64-intent batch cap with three items
  covering fit, wide-cut, and unrepresentable blocking sets.
- `ProjectorRefinalize` lets a claim pick any ready row. It does not model
  reclaim-rank order, the generation lifecycle or the scope claim fence.
- Delta generations, the write-start marker, the zombie heal, generation and
  poison liveness recovery, the producer-terminal, winners, and completion wake
  writers (beyond `ReducerFailBatch`'s bounded wait park and abstract
  `BlockerWake` edge), fan-out and retrigger reopens, repository retirement
  and rebuild reset are not modelled.
- Reducer `attempt_count` is abstracted out of `ReducerLease` (whose fence is
  `last_attempt_at`), and modelled separately in `NonCountingDeferral`.
- `TypeOK` and `ReducerLease`'s `NoLostReopenLiveness` have no seeded
  mutant. The gate checks them, but nothing shows it can turn red on them.

## ReducerLease

<!-- state-diagram: ReducerLease -->
```mermaid
stateDiagram-v2
    [*] --> pending: enqueue
    pending --> claimed: claim (token + 1)
    retrying --> claimed: claim (token + 1)
    claimed --> claimed: reclaim after app-clock expiry (token + 1)
    claimed --> claimed: heartbeat (token match, DB clock live)
    claimed --> succeeded: ack (token match, DB clock live)
    claimed --> pending: ack while replay flagged (trigger 093/365)
    claimed --> retrying: retry (flag cleared)
    claimed --> dead_letter: fail (flag cleared)
    claimed --> claimed: replay schedule sets the flag
    succeeded --> pending: replay schedule
    dead_letter --> pending: recovery replay
```

## ProjectorGeneration

Work row (one per generation):

<!-- state-diagram: ProjectorGeneration -->
```mermaid
stateDiagram-v2
    [*] --> pending: collector commit
    pending --> claimed: claim (attempt + 1, scope fence + 1)
    retrying --> claimed: claim (attempt + 1, scope fence + 1)
    claimed --> claimed: reclaim after expiry (attempt + 1)
    claimed --> retrying: expired sibling reclaimed by a claim
    claimed --> succeeded: ack (owner and attempt match, generation activated)
    claimed --> superseded: ack refused on a superseded generation
    claimed --> superseded: heartbeat on a superseded or stale generation
    claimed --> retrying: retry
    claimed --> dead_letter: fail
    pending --> superseded: claim sweep or Ack obsolete supersede
    retrying --> superseded: claim sweep or Ack obsolete supersede
    dead_letter --> superseded: claim sweep or Ack obsolete supersede
    dead_letter --> superseded : retention predrain fence (#12049)
    succeeded --> pending: reproject (attempt kept, at least 1)
    dead_letter --> pending: reproject (attempt kept, at least 1)
    claimed --> pending: reproject of an expired claim (attempt kept)
    dead_letter --> pending: recovery replay (attempt at least 1)
    pending --> [*]: retention prunes superseded generation only (failed spared, #12049)
    succeeded --> [*]: retention prunes its generation
    superseded --> [*]: retention prunes its generation
    dead_letter --> [*]: retention prunes its generation
```

Generation:

```mermaid
stateDiagram-v2
    [*] --> pending: collector commit
    pending --> active: ack
    failed --> active: ack of a replayed row (#11183)
    active --> superseded: ack of another generation
    pending --> superseded: claim sweep, Ack obsolete supersede, heartbeat
    failed --> superseded: claim sweep, Ack obsolete supersede
    failed --> superseded : retention predrain fence (#12049)
    pending --> failed: fail
    active --> failed: fail (unless a #7978 re-open is spared)
    superseded --> [*]: retention
    failed --> [*]: retention (never activated only)
```

## ProjectorRefinalize

Two projector rows of one generation. The fence names the row
(`work_item_id`), so a holder of one row never writes the other. A claim moves
the other row's expired claim to retrying.

<!-- state-diagram: ProjectorRefinalize -->
```mermaid
stateDiagram-v2
    state "canonical row" as canon {
        [*] --> pending: collector commit
        pending --> claimed: claim (attempt + 1)
        claimed --> claimed: reclaim after expiry (attempt + 1)
        claimed --> claimed: heartbeat (row and attempt match)
        claimed --> retrying: expired, the sibling is claimed
        retrying --> claimed: claim (attempt + 1)
        claimed --> succeeded: ack (row and attempt match)
        succeeded --> pending: reproject (attempt kept, at least 1)
        claimed --> pending: reproject of an expired claim (attempt kept)
    }
    state "refinalize_ sibling row" as refin {
        [*] --> pending: refinalize inserts (attempt 0)
        pending --> claimed: claim (attempt + 1)
        claimed --> claimed: reclaim after expiry (attempt + 1)
        claimed --> claimed: heartbeat (row and attempt match)
        claimed --> retrying: expired, the canonical row is claimed
        retrying --> claimed: claim (attempt + 1)
        claimed --> succeeded: ack (row and attempt match)
        claimed --> pending: refinalize rerun displaces the holder (attempt kept)
        retrying --> pending: refinalize rerun (attempt kept)
        succeeded --> pending: refinalize rerun (attempt kept)
    }
```

## ReducerBatch

<!-- state-diagram: ReducerBatch -->
```mermaid
stateDiagram-v2
    [*] --> pending: seeded batch items
    pending --> claimed: ClaimSnapshot + ClaimCommit (rank-once + fairness order, atomic batch UPDATE)
    claimed --> claimed: Stall + reclaim (reclaim_rank = 0)
    claimed --> succeeded: AckBatch (holder match)
    pending --> pending: MakeReady / MakeProjDone / SupersedeRow / 23505 whole-batch rollback
```

## NonCountingDeferral

<!-- state-diagram: NonCountingDeferral -->
```mermaid
stateDiagram-v2
    state "projector split budgets" as proj {
        [*] --> pending: init
        pending --> claimed: Claim (attempt + 1)
        retrying --> claimed: Claim (attempt + 1)
        claimed --> claimed: Claim reclaim after Stall / AbandonedExpire (attempt + 1), or stale write rejected
        claimed --> retrying: ProjFail projection_retryable (projAttempts < Max)
        claimed --> retrying: ProjFail admission_timeout (admWaits + 1 < AdmMax, admWaits + 1)
        claimed --> retrying: ProjFail source_paced (always, pacedWaits + 1)
        claimed --> dead_letter: ProjFail projection or admission budget exhausted
        claimed --> succeeded: Ack (attempt match)
        succeeded --> pending: ProjReopen reproject / refinalize (baseline = attempt, admWaits/pacedWaits = 0)
        retrying --> pending: ProjReopen refinalize (baseline = attempt, admWaits/pacedWaits = 0)
        dead_letter --> pending: ProjReopen recovery_replay / reproject / refinalize (baseline = attempt, counters = 0)
        claimed --> pending: ProjReopen reproject expired live (counters kept) / refinalize (counters = 0)
    }
    state "reducer non-counting classes" as red {
        [*] --> pending: init
        pending --> claimed: Claim (attempt + 1)
        retrying --> claimed: Claim (non-counting keeps attempt; counting + 1)
        claimed --> claimed: Claim reclaim after Stall / AbandonedExpire (keeps attempt if non-counting, else + 1), or stale write rejected
        claimed --> retrying: RedFail non-counting (always, readiness_wait) / counting (< Max, retry_backoff)
        claimed --> dead_letter: RedFail counting (attempt >= Max)
        claimed --> succeeded: Ack (attempt match)
    }
```

## ProjectorDuplicateEnqueue

<!-- state-diagram: ProjectorDuplicateEnqueue -->
```mermaid
stateDiagram-v2
    [*] --> pending: EnqueueSnapshot + EnqueueCommit (rowCount = 0, notify)
    pending --> pending: duplicate EnqueueCommit (ON CONFLICT DO NOTHING, no error)
    pending --> claimed: Claim (attempt + 1)
    claimed --> claimed: duplicate EnqueueCommit (ON CONFLICT DO NOTHING, preserved)
    claimed --> succeeded: Ack
    succeeded --> succeeded: duplicate EnqueueCommit (ON CONFLICT DO NOTHING, preserved)
```

## ReducerFailBatch

<!-- state-diagram: ReducerFailBatch -->
```mermaid
stateDiagram-v2
    [*] --> claimed: ClaimBatch holds batch items
    claimed --> dead_letter: FailBatchStep counting_exhausted (failReducerWorkQuery, fenced)
    claimed --> retrying: FailBatchStep narrow_fit / narrow_wide (retryReducerWorkQuery + bounded wait parked <= 2000B)
    claimed --> retrying: FailBatchStep unrepresentable (retryReducerWorkQuery, skips park, 10m backstop)
    claimed --> claimed: Stall + ReclaimByOther (tok + 1) / FailBatchStep rejected
    claimed --> succeeded: ReclaimAndAck (reclaimed by other worker)
    retrying --> pending: BlockerWake / BackstopExpire
    pending --> succeeded: ReclaimAndAck
```

## TraceReducerLease

One recorded execution replayed through `ReducerLease`'s actions; `tpos`
is the record being consumed, and a record with no enabled step deadlocks.

<!-- state-diagram: TraceReducerLease -->
```mermaid
stateDiagram-v2
    [*] --> consuming: TraceInit (tpos = 1)
    consuming --> consuming: claim (ClaimSnapshot + ClaimCommit, post-state and token match)
    consuming --> consuming: heartbeat / ack / retry / fail (observed fence verdict = FenceAccepts)
    consuming --> consuming: expire (AbandonedExpire / Stall on both clocks)
    consuming --> consuming: reopen (ScheduleReplay / RecoveryReplay)
    consuming --> done: tpos past the last record
    done --> done: tflip sink (a consumed trace is not a deadlock)
```

## TraceProjectorGeneration

One recorded execution replayed through `ProjectorGeneration`'s actions,
same discipline as `TraceReducerLease`.

<!-- state-diagram: TraceProjectorGeneration -->
```mermaid
stateDiagram-v2
    [*] --> consuming: TraceInit (tpos = 1)
    consuming --> consuming: claim (ClaimSnapshot + ClaimCommit with its sweep)
    consuming --> consuming: heartbeat / ack / retry / fail (observed fence verdict = FenceAccepts)
    consuming --> consuming: supersede (Heartbeat or Ack ending superseded)
    consuming --> consuming: ingest / expire / reproject / recovery_replay / retention
    consuming --> done: tpos past the last record
    done --> done: tflip sink (a consumed trace is not a deadlock)
```

# Ingester and Bootstrap Index

The repository ingestion path has two runtimes that share the same collector
and source-local projector building blocks:

- **Ingester (`eshu-ingester`)**: the long-running StatefulSet that
  continuously syncs repositories, commits facts, projects source-local graph
  records, and enqueues reducer intents until stopped via `SIGTERM`.
- **Bootstrap Index (`eshu-bootstrap-index`)**: the one-shot helper for seeding
  an empty or recovered environment, running bootstrap-only post-collection
  passes, and exiting.

## Ingester Runtime

**Binary**: `/usr/local/bin/eshu-ingester`
**Kubernetes shape**: StatefulSet + PVC
**Source**: `go/cmd/ingester/`

### Workflow

```text
1. Initialize telemetry
2. Open Postgres and the configured graph backend connection
3. Build collector service (GitSource + IngestionStore)
4. Build projector service (ProjectorQueue + ProjectionRunner)
5. compositeRunner.Run() — starts both concurrently:

   collector.Service.Run()          projector.Service.Run()
   ────────────────────             ─────────────────────
   loop forever:                    loop forever (N workers):
     poll GitSource.Next()            claim from projector queue
     if work available:               load facts
       commit facts to Postgres       project → Cypher graph write
       enqueue projector work         write content to Postgres
     else:                            enqueue reducer intents
       sleep PollInterval (1s)        ack work item
                                    if no work:
                                      sleep PollInterval (1s)
```

### Concurrency Model

- **compositeRunner**: Runs `collector.Service` and `projector.Service` as
  concurrent goroutines. First error cancels all runners.
- **Collector**: Single-threaded poll loop calling `GitSource.Next()`. The
  GitSource internally uses N snapshot workers with size-tiered scheduling
  (two-lane channels for small/large repos, semaphore-limited large repo
  concurrency).
- **Projector**: N workers (default `min(NumCPU, 8)`) competing for queue items
  via Postgres `FOR UPDATE SKIP LOCKED`. A claim also locks the scope's row in
  `projector_scope_claim_fences` with `SKIP LOCKED` and bumps its fence, so two
  workers never hold live leases in one scope at once even when their snapshots
  disagree about which generation is ready. The claim never locks
  `ingestion_scopes`, so ingestion holding a scope row does not delay its
  projection claim. Long-running projection renews its lease by heartbeat, and
  superseded same-scope work exits without acking stale graph state.
- **Key difference from Bootstrap Index**: The ingester runs indefinitely.
  After draining the current batch, `GitSource.Next()` resets and triggers a
  fresh discovery cycle on the next poll.

### Backing Stores

| Store | Usage |
| --- | --- |
| Postgres | Facts, projector queue, content store, reducer intents |
| Graph backend | Source-local graph records via backend-neutral Cypher writers |

### Configuration

| Env Var | Default | Purpose |
| --- | --- | --- |
| `ESHU_PROJECTOR_WORKERS` | `min(NumCPU, 8)` | Concurrent projection workers |
| `ESHU_PROJECTOR_RETRY_DELAY` | `30s` | Retry delay for failed source-local projection work |
| `ESHU_PROJECTOR_MAX_ATTEMPTS` | `3` | Max projector attempts before terminal failure |
| `ESHU_NEO4J_BATCH_SIZE` | `500` | Records per UNWIND batch |
| `ESHU_SNAPSHOT_WORKERS` | `min(NumCPU, 8)` | Snapshot workers in GitSource |
| `ESHU_PARSE_WORKERS` | `min(NumCPU, 8)` | Parser concurrency per snapshot |

Do not use single-worker settings as a shipped fix for a concurrency problem;
use them only as diagnostic baselines. For the full environment variable
contract, use [Environment Variables](../reference/environment-variables.md) and
[Ingestion Queue Environment](../reference/environment-variables.md#subsystem-contracts).

### Telemetry

Both runtimes emit OpenTelemetry traces, metrics, and structured logs. The
ingester adds continuous service-level metrics for queue claim latency, queue
depth, oldest queue age, projector stage duration, and projection
success/failure counters so operators can distinguish collector pressure from
graph-write or queue-drain pressure.

### Reducer Admission (Global Ceiling Plus Opt-In Per-Source Leg)

Before the projector runtime enqueues reducer intents, an admission writer
(`go/internal/reduceradmission/`, shared by the ingester and the standalone
projector) defers the enqueue while either global signal below is hot. Both
signals are totals across **all sources**, so one source can consume the whole
allowance while another starves. An opt-in per-source leg layers on top: when
all `ESHU_SOURCE_BACKPRESSURE_*` thresholds are set, intents whose source is
latched slowed — at least the floor's worth of its claimable reducer rows older
than the engage age — defer under reason `source_behind` while other sources'
intents in the same batch admit immediately. Unset (the default) disables the
per-source leg. The standalone projector wraps its intent writer with the
per-source leg so committed hosted generations cannot bypass pacing at the last
hop; its global gates stay off (marks default to `0`) unless you set
`ESHU_REDUCER_ADMISSION_HIGH_WATER_MARK` or the retrying marks for that
process.

| Signal | Engage | Release | Env |
| --- | --- | --- | --- |
| Total outstanding reducer depth (`pending\|claimed\|running\|retrying`, active generations) | At or above `ESHU_REDUCER_ADMISSION_HIGH_WATER_MARK` (default `10,000`) | Below the mark | `ESHU_REDUCER_ADMISSION_HIGH_WATER_MARK`, `ESHU_REDUCER_ADMISSION_POLL_INTERVAL` |
| Graph-write pressure: retrying reducer rows with `failure_class='graph_write_timeout'` | At or above `ESHU_REDUCER_ADMISSION_RETRYING_HIGH_WATER_MARK` (default `500`) | Below `ESHU_REDUCER_ADMISSION_RETRYING_LOW_WATER_MARK` (default `100`) | `ESHU_REDUCER_ADMISSION_RETRYING_HIGH_WATER_MARK`, `ESHU_REDUCER_ADMISSION_RETRYING_LOW_WATER_MARK` |

While deferring, `Enqueue` poll-waits (the projector heartbeat keeps the claim
alive) until the signals release or `ESHU_REDUCER_ADMISSION_MAX_WAIT` (default
`5m`) expires. On expiry the item fails retryable with an incremented attempt
(`ErrReducerAdmissionTimeout`); it becomes a terminal `admission_timeout` dead
letter only if the attempt budget is exhausted.

While the gate defers, scheduled git collection keeps committing generations
and the projector-stage queue grows instead — intake slows rather than
stopping. The per-source leg also stretches the git repo-selection schedule:
while the git source is latched slowed, each repository is selected at most
once per `ESHU_GIT_SELECTION_MIN_RESYNC_INTERVAL` times
`ESHU_GIT_SELECTION_STRETCH_MULTIPLIER` (default `4`). Deferred repos stay
pending and are visited once the interval elapses or the latch releases; forced
reindex runs and webhook-triggered selection bypass the stretch. Unset (the
default) keeps every-cycle selection.

The stretch applies only in `ESHU_REPO_SOURCE_MODE` `explicit`, `githubOrg`,
and `gitlabGroup`, where a skipped repository keeps durable per-repository
state and is found again. `filesystem` mode compares one whole-root fingerprint
and would never select a deferred repository again, so setting
`ESHU_GIT_SELECTION_MIN_RESYNC_INTERVAL` with it stops startup with an error
that names both variables. Filesystem mode keeps the admission and pre-write
pacing legs.

## Bootstrap Index (One-Shot Seeding)

`eshu-bootstrap-index` is the one-shot runtime for seeding an empty or
recovered Eshu environment. It collects a finite repository set, writes facts to
Postgres, runs source-local projection, triggers the bootstrap-only
post-collection passes, and exits.

It is not a steady-state service in the public Helm chart. Use it for
cold-start seeding, recovery validation, or known-scope end-to-end indexing
proofs. Use the ingester, hosted collectors, workflow coordinator, and
resolution engine for normal freshness.

| Field | Value |
| --- | --- |
| Binary | `/usr/local/bin/eshu-bootstrap-index` |
| Source | `go/cmd/bootstrap-index/` |
| Storage | Postgres facts, queues, content, status; configured graph backend |
| Lifecycle | one-shot local or operator helper |
| Admin HTTP surface | none (does not mount `/healthz`, `/readyz`, `/metrics`, or `/admin/status`) |
| Telemetry | OpenTelemetry export plus structured logs; optional pprof with `ESHU_PPROF_ADDR` |

### Bootstrap Workflow

```text
collect repository facts
project source-local graph and content state
backfill relationship evidence
wait for source-local projector drain
materialize IaC reachability
reopen deployment_mapping reducer work
enqueue config_state_drift reducer work
exit
```

After bootstrap exits, the steady-state reducer drains the reducer work that
needs cross-repository evidence or shared materialization.

`enqueue config_state_drift reducer work` is a one-shot sweep over every
`state_snapshot:*` scope active at the moment bootstrap runs; it does not
repeat after exit. A `terraform_state_snapshot` that lands later through
`collector-terraform-state` and the ingester's steady-state projector is
drift-evaluated by a separate runtime delta-trigger the ingester fires when
that scope's generation activates. Both producers enqueue into the same
`config_state_drift` reducer domain and dedupe against each other by
`(scope_id, generation_id)`.

**Known gap:** if that runtime evaluation runs before the Terraform config repo
owning the backend has been added to Eshu and synced, the handler rejects the
snapshot generation with "no config repo owns this backend." That rejection is
not durably recorded anywhere queryable: the reducer work item is marked
succeeded with no failure payload, and the only trace is a
`drift candidate rejected` structured WARN log line at evaluation time. In
practice this self-heals on the next `terraform apply`, because a new apply
produces a new snapshot generation evaluated independently. Two convergence
paths cover states that do not change again after racing once:

- Re-running `eshu-bootstrap-index` sweeps every currently active
  `state_snapshot:*` scope on demand.
- The reducer's `config_state_drift` catch-up sweep
  (`go/cmd/reducer/config_state_drift_catchup_sweeper.go`) re-scans active
  `state_snapshot:*` scopes on a bounded interval (default `5m`) and
  re-enqueues through the same idempotent `(scope_id, generation_id, domain)`
  work item.

### Bootstrap Operator Notes

- The binary exits with `0` only after every bootstrap step completes.
- Re-running it on an already-seeded environment re-indexes the selected corpus.
- Running `eshu-bootstrap-index` with the resolution engine and no projector or
  ingester is a bootstrap-only shape. The reducer's generation-liveness sweep
  can re-open a succeeded source-local projector row there with nothing to
  claim it, leaving `index-status` `stalled`. Run a projector, or set
  `ESHU_GENERATION_LIVENESS_ENABLED=false` on the resolution engine for the
  run (which also disables the orphan-supersede statement). The sweep holds off
  while shared intents are draining (`ESHU_GENERATION_LIVENESS_PROGRESS_WINDOW`),
  so this only matters for a genuinely stuck generation.
- For noisy-repository tuning, see the discovery advisory report setting in
  [Ingestion Queue Environment](../reference/environment-variables.md#subsystem-contracts).
- Use `eshu scan` when you need the local CLI to launch bootstrap and wait for
  readiness evidence, or `eshu index` to launch bootstrap for a local path.

## Related Docs

- [Bootstrap Runtime Services](../deployment/service-runtimes-bootstrap.md)
- [CLI Indexing](../reference/cli-reference.md#indexing-and-watch)
- [Local Testing](../reference/local-testing.md)
- [Profiling And Concurrency](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/profiling-and-concurrency.md)

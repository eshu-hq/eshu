# Runtime

## Purpose

`runtime` owns the shared process wiring used by every Eshu binary at startup.
It provides: admin HTTP muxes, health and readiness probes, status metrics
endpoints, data-store configuration and connection helpers, retry policy
defaults, memory limit tuning, orphan zombie reaping, API key resolution, and
recovery admin routes.
No binary implements this wiring on its own; each calls the helpers here.

## Where this fits in the pipeline

```mermaid
flowchart TB
  subgraph Binaries
    A["cmd/api"]
    B["cmd/ingester"]
    C["cmd/reducer"]
    D["cmd/projector"]
    E["cmd/workflow-coordinator"]
  end

  subgraph runtime["internal/runtime"]
    LC["LoadConfig\nNewLifecycle"]
    DS["OpenPostgresForWorkload\nOpenNeo4jDriver\nLoadGraphBackend"]
    AS["NewStatusAdminServer\nNewStatusAdminMux\nNewAdminMux"]
    RP["LoadRetryPolicyConfig"]
    AK["ResolveAPIKey"]
    ML["ConfigureMemoryLimit"]
  end

  A & B & C & D & E --> LC
  B & C & D --> DS
  B & C & D & E --> AS
  B & C & D --> RP
  A --> AK
  B & C --> ML
```

Every binary that hosts long-running work also passes through `internal/app`
which calls `NewLifecycle` and optionally `NewStatusAdminServer` on behalf of
the binary's main function.

## Internal flow

The call sequence for a typical long-running binary (`cmd/ingester`,
`cmd/reducer`, `cmd/projector`):

```mermaid
flowchart TB
  A["main: telemetry.NewBootstrap"] --> B["LoadConfig(serviceName)"]
  B --> C["ConfigureMemoryLimit(logger)"]
  C --> D["OpenPostgresForWorkload(ctx, os.Getenv, PostgresWorkloadRuntime)"]
  D --> E["OpenNeo4jDriver(ctx, os.Getenv)\nor LoadGraphBackend + nornicdb path"]
  E --> F["LoadRetryPolicyConfig(os.Getenv, stage)"]
  F --> G["app.NewHostedWithStatusServer\n  -> NewLifecycle(cfg)\n  -> NewStatusAdminServer(cfg, reader, opts...)"]
  G --> H["Application.Run(ctx)\n  -> Lifecycle.Start\n  -> Runner.Run blocks\n  -> Lifecycle.Stop on exit"]
```

`NewStatusAdminServer` delegates to `NewStatusAdminMux`, which calls
`NewAdminMux` to mount `/healthz`, `/readyz`, `/admin/status`, and `/metrics`.
When `WithRecoveryHandler` is passed, `RecoveryHandler.Mount` adds
`/admin/replay`, `/admin/refinalize`, and
`/admin/replay-collector-generations` to the same mux. `WithLegacyWorkloadRetirement`
adds `POST /admin/retire-legacy-workloads` (#8795); only the reducer passes it. The
handler maps `legacyworkload.ErrInvalidRequest` to 422,
`legacyworkload.ErrBackendUnvalidated` (any backend other than Neo4j, for dry
runs and execute alike) to 501, `legacyworkload.ErrWriterUnavailable` (Neo4j,
but no graph writer wired, execute only) to 503, and any other failure to a
fixed 500 message that never carries the cause. The request, response, and
error types come from `internal/graph/legacy/workload`, so this package never
imports the reducer's retirement runner.

## Lifecycle / workflow

`Lifecycle` (from `lifecycle.go:20`) holds `ServiceName` and a
`telemetry.Bootstrap`. Its `Start` method validates the bootstrap contract;
its `Run` method blocks until the context is canceled via `ContextRunner`.
`HTTPServer` (from `http_server.go:23`) also satisfies the Lifecycle
interface defined in `internal/app` — `Start` opens the TCP listener and
serves in the background; `Stop` gracefully drains with a configurable
`ShutdownTimeout` (default 5 s).

ComposeLifecycles in `internal/app` chains multiple Lifecycle values
(including `HTTPServer` instances) into one ordered start/stop chain.

## Exported surface

### Config and env helpers

- `Config` — `ServiceName`, `Command`, `ListenAddr`, `MetricsAddr`; built by
  `LoadConfig(serviceName)` which reads `ESHU_LISTEN_ADDR` (default
  `0.0.0.0:8080`) and `ESHU_METRICS_ADDR` (default `0.0.0.0:9464`)
- `LoadConfig(serviceName)` — validates and returns a `Config`; fails if any
  field is blank

### Data-store helpers

- `GraphBackend` — string type; constants `GraphBackendNeo4j` (`"neo4j"`) and
  `GraphBackendNornicDB` (`"nornicdb"`); `LoadGraphBackend` reads
  `ESHU_GRAPH_BACKEND`, empty defaults to `nornicdb`, invalid values fail at
  startup
- `PostgresConfig` / `PostgresPoolSetter` — config struct and interface for
  pool tuning; loaded by `LoadPostgresConfig` from `ESHU_FACT_STORE_DSN`,
  `ESHU_CONTENT_STORE_DSN`, or `ESHU_POSTGRES_DSN` plus optional pool knobs
- `Neo4jConfig` — driver and pool tuning; loaded by `LoadNeo4jConfig` from
  `ESHU_NEO4J_URI` / `NEO4J_URI`, `ESHU_NEO4J_USERNAME` / `NEO4J_USERNAME`,
  `ESHU_NEO4J_PASSWORD` / `NEO4J_PASSWORD`, and optional pool knobs
- `OpenPostgres(ctx, getenv)` — opens, tunes via `ConfigurePostgresPool`, and
  pings a Postgres connection for legacy callers; rejects a configured role
  contract before connecting
- Every connection `OpenPostgres*` opens carries the dead-client bound
  (`PostgresConfig.DeadClient`, `ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT`), and each
  pool open logs `postgres.session.dead_client_bound`; see
  `storage/postgres/deadclient`.
- `OpenBoundedPostgres(ctx, getenv, logger)` — opens, tunes via
  `ConfigurePostgresPool`, and pings a Postgres pool whose connector is wrapped
  with `boundederr.NewConnector` (preserving the derive-aware writer connect
  hooks while bounding driver error text for OTel spans and HTTP responses,
  #12064). Used by serving binaries such as `cmd/core-api` that never assert
  `*stdlib.Conn` for bulk `CopyFrom`; rejects a configured role contract before
  connecting
- `OpenPostgresForWorkload` / `OpenPostgresForWorkloadWithSessionHooks` — bind a
  compiled workload and writer, control, bootstrap, or advisory producer route to the protected
  database contract on each physical connection before hooks or application
  SQL; nil contract preserves the legacy path except an explicit coordinator
  scanner policy or the advisory producer route, which require authority attestation.
  The advisory producer uses only `ESHU_POSTGRES_PRODUCER_DSN`; it never falls
  back to the ordinary runtime writer credential.
- `LoadPostgresRoleContract` / `PostgresRoleContract.Attest` — parse expected
  revision, database, login/effective roles, and contract ID from
  `ESHU_POSTGRES_ROLE_CONTRACT_JSON`; the security-invoker database checker
  verifies actual session identity and the bootstrap-owned privilege profile
- `ESHU_POSTGRES_ROLE_BOUNDARY_REQUIRED=true` is a required-mode assertion
  emitted by Helm; an empty contract Secret value then fails before any dial
- `OpenNeo4jDriver(ctx, getenv)` — opens a Neo4j/NornicDB Bolt driver,
  applies `ApplyNeo4jConfig`, verifies connectivity; returns
  `neo4jdriver.DriverWithContext`
- `ConfigurePostgresPool(target, cfg)` — applies `PostgresConfig` to any
  `PostgresPoolSetter`
- `ApplyNeo4jConfig(target, cfg)` — applies `Neo4jConfig` to a
  `*neo4jconfig.Config`

### Admin and HTTP surfaces

- `AdminMuxConfig` / `NewAdminMux` — builds `/healthz`, `/readyz`,
  `/admin/status`, `/metrics` routes; optionally mounts a
  `RecoveryHandler`; service name required
- `HTTPServer` / `HTTPServerConfig` / `NewHTTPServer` — one HTTP server with
  Start/Stop lifecycle; `Addr()` returns the bound address after Start
- `NewStatusAdminMux` and `NewStatusMetricsHandler` fail when the reader reports
  a startup error through `StartupError()` (`status.ReaderStartupError`), so a
  runtime with an invalid reader setting fails at startup (#7009).
- `NewStatusAdminServer(cfg, reader, opts...)` — admin `HTTPServer` backed by
  the status reader; used by all long-running binaries
- `NewStatusMetricsServer(cfg, reader, opts...)` — optional dedicated metrics
  `HTTPServer` when `MetricsAddr` differs from `ListenAddr`; returns `nil`
  when `MetricsAddr` is empty
- `NewPprofServer(getenv)` — opt-in `net/http/pprof` `HTTPServer` gated by
  `PprofAddrEnvVar` (`ESHU_PPROF_ADDR`); returns `(nil, nil)` when unset;
  port-only inputs (`:6060`) are rewritten to `127.0.0.1:6060` so the
  default cannot reach beyond the local host
- `NewStatusAdminMux` — lower-level mux builder; combines status handler,
  metrics handler, optional recovery routes, and optional app handler
- `NewStatusMetricsHandler(serviceName, reader)` — Prometheus-style text handler
- `NewCompositeMetricsHandler(statusHandler, prometheusHandler)` — merges
  hand-rolled runtime gauges and OTEL Prometheus output at `/metrics`
- `StatusAdminOption` — option type; constructors: `WithRecoveryHandler`,
  `WithPrometheusHandler`, `WithReadinessProbes`
- `ReadinessProbe` / `ReadinessProbesForDependencies(db, driver)` /
  `PostgresReadinessProbe(db, timeout)` / `GraphReadinessProbe(driver, timeout)`
  — dependency-aware `/readyz` checks. `ReadinessProbesForDependencies` returns
  only the probes for wired (non-nil) dependencies; each probe runs concurrently
  under a bounded timeout and contributes its cause to the `/readyz` failure
  body. The core status-schema probe always runs as the baseline. The reader
  must implement `status.ReadinessChecker`; construction fails if it does not.

### Recovery admin

- `RecoveryHandler` / `NewRecoveryHandler(handler)` — mounts `/admin/replay`
  (POST), `/admin/refinalize` (POST), and
  `/admin/replay-collector-generations` (POST) on the admin mux; delegates to
  `recovery.Handler`; replaces the Python write-plane admin surface.
  Request bodies use a closed field set (#11766): an unknown field answers
  400 naming the field and trailing data after the request object answers
  400, matching `querycontract.ReadJSON` through the local
  `decodeStrictJSONBody` (the runtime must not import the query plane).
  Failure answers: a bad request body is 400, and a body over the 64 KiB
  decode cap (`maxRecoveryRequestBodyBytes`, #10203) is 413; a filter rejection keeps its
  caller-actionable text with 422; a store failure answers the fixed message
  `replay failed` / `collector generation replay failed` / `refinalize failed`
  with 500 and never the store error text (SQL, hosts, and constraint names
  stay server-side on the request span and in the log); a caller that cancels
  its own request answers the same fixed message with 499, not a server fault;
  refinalize claim-fence contention answers `blocked/claim_fence_busy` with
  409, matching `/api/v0/admin/refinalize` (#8394). Like the other admin
  routes these endpoints have no authentication and must stay on the admin
  port, never on the public API port.

### Lifecycle and observability

- `Lifecycle` / `NewLifecycle(cfg)` — validates `Config`, initializes
  `telemetry.Bootstrap`, provides Start / Run / Stop
- `ContextRunner` — zero-value struct; blocks until context is canceled;
  used when a binary has no long-running body of its own
- `Observability` / `NewObservability()` — snapshots `telemetry.MetricDimensionKeys`,
  `telemetry.SpanNames`, `telemetry.LogKeys` at construction time

### Retry policy

- `RetryPolicyConfig` — `MaxAttempts` and `RetryDelay`
- `LoadRetryPolicyConfig(getenv, stagePrefix)` — reads
  `ESHU_{STAGE}_MAX_ATTEMPTS` (default `3`) and `ESHU_{STAGE}_RETRY_DELAY`
  (default `30s`); both must be positive; stage prefix is required

### Memory limits

- `ConfigureMemoryLimit(logger)` — sets `GOMEMLIMIT` from cgroup memory ×
  `DefaultMemLimitRatio` (0.70), floor `MinMemLimit` (512 MiB);
  unconditionally sets `GODEBUG=madvdontneed=1`; respects explicit
  `GOMEMLIMIT` env var as highest priority

### Process reaping

- `OrphanReaper` / `NewOrphanReaper(minAge, interval, logger)` — periodic
  reaper for adopted zombie children no `os/exec` Cmd tracks (collector git
  helpers orphan one per fetch/clone; without an init process they accumulate
  until fork fails). `ScanOnce` reaps only zombies observed for at least
  `minAge` (`DefaultOrphanReaperMinAge`, 2 minutes — tracked children are
  reaped by Go within milliseconds, so the age gate cannot race a legitimate
  `Wait`); `Run(ctx)` scans every `interval` (`DefaultOrphanReaperInterval`,
  30 seconds)
- `EnableChildSubreaper(logger)` — best-effort `PR_SET_CHILD_SUBREAPER` so
  orphans reparent here (Linux only; no-op elsewhere)
- `StartOrphanReaper(ctx, logger)` — enables the subreaper and starts the
  background reaper with defaults; wired by `cmd/ingester`,
  `cmd/collector-git`, and `cmd/collector-component-extension`, the
  long-running binaries whose child processes can orphan helper
  grandchildren (collector git fetch/clone churn; detached component
  sidecars)
- `NewProcessGroupCommand(ctx, name, args...)` — builds a cancellable command
  as a process-group leader whose group is SIGKILLed on context cancel, so
  cancelled operations never strand helper grandchildren (collector git's
  remote-https wrapper strands this way); the cancel-path companion to the
  orphan reaper, which stays the backstop for the success-path race. Cancel
  re-sends SIGKILL to the group until it is empty (at most 20 x 5ms, on the
  context watcher goroutine) because a single killpg can miss a child being
  forked at that instant (#7066). `WaitDelay` is intentionally unset: Go also
  applies it after a zero exit and would turn a successful command into
  `exec.ErrWaitDelay`, which git callers treat as a failed clone

### API key

- `ResolveAPIKey(getenv)` — resolution order: explicit `ESHU_API_KEY` env,
  then persisted `ESHU_HOME/.env`, then auto-generated 32-byte hex token when
  `ESHU_AUTO_GENERATE_API_KEY` is truthy; writes generated tokens back to the
  env file under `.env.lock` so follow-on CLI and service processes reuse the
  same token

### Status requests

- `StatusRequestStore` — interface for the durable scan lifecycle and the
  reindex watermark
- `StatusRequestHandler` / `NewStatusRequestHandler(store)` — manages
  `RequestScan`, `ClaimScan`, `CompleteScan`, `RequestReindex`
- `RequestState` — `idle`, `pending`, `running`, `completed`, `failed`
- `ScanRequest` / `ReindexRequest` — lifecycle state structs
- `ReindexIngesterRepository` — the only ingester name the reindex route
  accepts. `RequestReindex` returns the stored fleet reindex watermark (#7620):
  git ingester shards force a full re-parse of every scope whose newest
  activated full predates it. Nothing claims or completes a reindex request; it
  is satisfied scope by scope.

## Dependencies

| Package | Used for |
| --- | --- |
| `internal/buildinfo` | `AppVersion()` in runtime metrics labels |
| `internal/recovery` | `recovery.Handler` backing `RecoveryHandler` |
| `internal/status` | `statuspkg.Reader` for admin and metrics handlers |
| `internal/telemetry` | `Bootstrap`, `MetricDimensionKeys`, `SpanNames`, `LogKeys`, `SkippedRefreshCount`, `DefaultServiceNamespace` |

## Telemetry

This package emits no OTEL spans or traces of its own. The metrics endpoint
at `/metrics` exposes hand-rolled Prometheus-style gauges derived from the
`statuspkg.Reader`. Metric names (all `eshu_runtime_` prefix):

- `eshu_runtime_info` — binary identity labels (service name, namespace, version)
- `eshu_runtime_status_snapshot_available` — unlabelled availability for each composite `/metrics` scrape (1 on success, 0 on failure or timeout); failed status values are omitted while OTEL metrics remain available
- `eshu_runtime_status_summary_stale` and `eshu_runtime_status_summary_age_seconds` — labeled `service_name` and `model_key`; rendered only while `ESHU_STATUS_SUMMARY_READ_ENABLED=true`. The scrape reads the stored active-work summary row and the stored `coordinator_snapshot` row (#8828; each gets its own `model_key` series, the coordinator one covering the `eshu_runtime_coordinator_*` gauges) and never the live statements (`metricsSnapshotSelection`): a stale, missing, or unservable row serves the newest row the process can decode (a stale row included, aged to the read), or the empty summary (age `NaN`), and sets stale to `1`
- `eshu_runtime_scope_active`, `eshu_runtime_scope_changed`, `eshu_runtime_scope_unchanged`
- `eshu_runtime_refresh_skipped_total`
- `eshu_runtime_refresh_skipped_by_reason_total{reason}` (closed
  `telemetry.RefreshSkipReasons` set, #7978)
- `eshu_runtime_retry_policy_max_attempts`, `eshu_runtime_retry_policy_retry_delay_seconds`
- `eshu_runtime_health_state` — labeled `state` (healthy/progressing/degraded/stalled)
- `eshu_runtime_queue_total`, `eshu_runtime_queue_outstanding`, and queue depth gauges
- `eshu_runtime_provenance_edge_identity_upgrade_applied` and
  `eshu_runtime_provenance_edge_identity_upgrade_required` — migration 096
  compatibility-fence state and active replay-required work
- `eshu_runtime_stage_items` — labeled by `stage` and `status`
- `eshu_runtime_domain_outstanding` and per-domain backlog gauges
- `eshu_runtime_collector_generation_dead_letter`,
  `eshu_runtime_collector_generation_replay_requested`,
  `eshu_runtime_collector_generation_replay_attempts`, and
  `eshu_runtime_collector_generation_dead_letter_oldest_age_seconds`
- `eshu_runtime_coordinator_*` — coordinator claim and completeness counters;
  `eshu_runtime_coordinator_collector_terminal_failure_instances` is a gauge of
  registered instances with an unresolved, recent terminal fetch failure
  (inside 3 x `scan_interval`, 30 minute floor), by `collector_kind` and
  bounded `failure_class` (#8803; at most 43 values, per collector kind and
  instance through `collector.BoundedFailureClassForInstance`, which reads
  the kind-only form for an instance that is not extension-hosted, #8896,
  #8951); every runtime exports the same value, so
  read it with `max by (collector_kind, failure_class)`. It counts only
  unacknowledged failures; `eshu_runtime_coordinator_collector_terminal_failure_acknowledged_instances`
  counts instances with a failure an operator acknowledged (#8830), with the
  same labels and bounds; an instance with both kinds of failure counts in both

When `WithPrometheusHandler` is set, `NewCompositeMetricsHandler` appends OTEL
Prometheus output after the hand-rolled gauges at the same `/metrics` endpoint.

## Operational notes

- `/healthz` (liveness) returns `200 OK` unconditionally when no `AdminCheck`
  is wired; it is intentionally dependency-free so a transient Postgres or graph
  outage never restarts an otherwise healthy process.
- `/readyz` (readiness) runs the bounded migration-receipt and core
  status-schema probe plus any probes registered via `WithReadinessProbes`. The API and MCP server
  register `PostgresReadinessProbe` (bounded `PingContext`) and
  `GraphReadinessProbe` (bounded Bolt `VerifyConnectivity`, covering both Neo4j
  and NornicDB). Each probe runs concurrently under its own bounded timeout; a
  failure returns `503` with a cause body naming every failing dependency
  (e.g. `graph: ...; postgres: ...`). A nil graph driver (local lightweight
  profile) reports ready so readiness is not gated on an unused dependency.
- Readiness anti-flap is handled at the Kubernetes probe layer
  (`readinessProbe.failureThreshold`), not by in-process state, so the endpoint
  always reports true current dependency state. See
  [Health And Readiness Probes](../../../docs/public/reference/health-readiness.md).

- Adopted zombie reaping (`StartOrphanReaper`, wired by `cmd/ingester`,
  `cmd/collector-git`, and `cmd/collector-component-extension`) exists
  because orphaned helper grandchildren reparent to PID 1: every collector
  git fetch/clone orphans one short-lived helper grandchild, and detached
  component sidecars (`setsid` telemetry processes outliving their parent)
  do the same under the component-extension worker; with no init
  process in the image those zombies accumulated (~45/min in the QA environment, pids
  cgroup saturation at 75,412 with pod-wide fork failures) until this fix.

- `eshu_runtime_queue_oldest_outstanding_age_seconds` (age of the oldest
  outstanding item from `COALESCE(reopened_at, created_at)`; every
  terminal-to-outstanding transition, including dead-letter replays, the
  poison sweep, and projector re-drives, restarts the age at the reopen, #9320)
  aging means workers
  cannot keep up with ingest rate; investigate worker count and graph backend
  latency before changing pool sizes.
- `eshu_runtime_health_state{state="stalled"}` = 1 means the pipeline is not
  making progress; check structured logs and failure_class before restarting.
- `eshu_runtime_provenance_edge_identity_upgrade_required` > 0 after an old
  reducer reports successful ACKs means migration 096 is deliberately
  requeuing incompatible terminal transitions. Roll the reducer forward; do
  not disable the fence triggers.
- `eshu_runtime_collector_generation_dead_letter` > 0 means a collector commit
  failed before normal projector work items existed. Fix the commit failure,
  then use `/admin/replay-collector-generations` with a collector kind and
  bounded limit to request source-level replay.
- Admin endpoints have no authentication. They must be bound to the admin port
  (default `0.0.0.0:9464`) and not exposed on the public API port.
- `compose_defaults_test.go` enforces that `docker-compose.yaml` sets
  `ESHU_GRAPH_BACKEND=nornicdb` for all graph runtime services and that the
  telemetry overlay is never mixed into a run without an explicit base file.
- `compose_nornicdb_image_test.go` enforces that Compose pulls the immutable
  eshu-hq self-built NornicDB image by default, keeps Compose, Helm, and R-5 on the same
  digest, uses the `missing` pull policy, defaults to the live-proven amd64
  platform, and mounts fresh version-specific graph storage.

## Extension points

- `StatusAdminOption` — add new admin mux behavior by defining a new
  `WithPrometheusHandler`-style constructor returning a `StatusAdminOption`;
  do not mutate `AdminMuxConfig` directly
- `PostgresPoolSetter` — any `*sql.DB`-like type satisfies the interface;
  use `ConfigurePostgresPool` to apply shared defaults without forking the
  tuning logic
- `AdminMuxConfig.Health` and `AdminMuxConfig.Ready` — supply custom
  `AdminCheck` functions to gate the probes on domain-specific invariants

## Gotchas / invariants

- `/admin/replay`, `/admin/refinalize`, and `/admin/replay-collector-generations`
  answer a failed store call with a fixed JSON message (`replay failed`,
  `refinalize failed`, `collector generation replay failed`, 500) and never
  the store error text; a canceled request answers the same fixed message with
  499. The error is recorded on the request span and logged server-side
  through `writeRecoveryFailure`, which mirrors `status.WriteReadFailure` but
  keeps the routes' JSON error envelope (#8394). A filter rejection keeps its
  caller-actionable text with 422, and refinalize claim-fence contention keeps
  its 409 `blocked/claim_fence_busy` verdict, matching `/api/v0/admin/refinalize`.

- `/metrics` answers a failed status read with the fixed body
  `load runtime metrics failed` (500) and never the reader's error text; a
  canceled scrape answers 499. The error is recorded on the request span and
  logged server-side through `status.WriteReadFailure` (#8287). The composite
  handler already folds any non-200 status answer into
  `eshu_runtime_status_snapshot_available 0`, so Prometheus sees a 200 scrape.

- `LoadGraphBackend` with an unrecognized value fails at startup, not at
  first use. `data_stores.go:90` is the only valid switch for the backend
  env var; do not add new backend strings without updating this switch and
  the NornicDB ADR.
- `OpenNeo4jDriver` returns an error when `ESHU_GRAPH_BACKEND` is not
  `neo4j` or `nornicdb` (`data_stores.go:290`). Both backends use the same
  Bolt driver path.
- `NewStatusMetricsServer` returns `(nil, nil)` when `MetricsAddr` is empty.
  Callers must handle the nil return; MountStatusServer in `internal/app`
  checks this.
- `NewPprofServer` returns `(nil, nil)` when `ESHU_PPROF_ADDR` is unset or
  whitespace-only, matching the `NewStatusMetricsServer` precedent. Callers
  must check the nil return before calling Start. Port-only inputs are
  rewritten to `127.0.0.1` to keep the default exposure on loopback;
  explicit hosts (`0.0.0.0`, named hosts) are preserved.
- `ConfigureMemoryLimit` is a no-op when `GOMEMLIMIT` is already set as an
  env var; it logs the existing value and returns 0. Do not call it twice.
- Admin routes are not authenticated by this package. If the admin port is
  exposed outside a pod, the operator is responsible for network controls.

## Related docs

- `docs/public/deployment/service-runtimes.md`
- `docs/public/run-locally/docker-compose.md`
- `docs/public/reference/telemetry/index.md`
- `docs/public/reference/local-testing.md`
- ADR: `docs/public/reference/backend-conformance.md`
- ADR: `docs/public/reference/graph-backend-operations.md`

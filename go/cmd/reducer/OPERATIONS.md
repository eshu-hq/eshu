# Reducer operations and telemetry

This companion to the [`cmd/reducer` overview](README.md) collects the
operator-facing signals, scaling guidance, and runtime invariants for the
`resolution-engine` service.

## Telemetry

- Logger scope: `reducer`, component `reducer`.
- Tracer: `providers.TracerProvider.Tracer(telemetry.DefaultSignalName)`.
- Postgres instrumentation: `postgres.InstrumentedDB{StoreName: "reducer"}`.
- Graph instrumentation: `sourcecypher.InstrumentedExecutor`.
- Queue depth: `postgres.NewQueueObserverStore` → `telemetry.RegisterObservableGauges`.
- Cross-scope completion: the same queue gauges report
  `queue=cross_scope_completion.<producer_domain>`; successful cycles log the
  producer domain, coalesced producer item count, scheduled canonical consumer
  count, and fanout duration, while failures log the fenced retry error.
- Generation retention: bounded cleanup cycles emit generation, row, skip-reason,
  duration, batch-size, oldest-eligible-age, and failure metrics without raw
  scope or generation identifiers.
- Graph-backed gauges (`eshu_dp_graph_orphan_nodes`,
  `eshu_dp_edges_by_source_tool`, `eshu_dp_files_by_language`) are served from a
  background snapshot, never read from the graph during a `/metrics` scrape
  (#7062). `ESHU_GRAPH_GAUGE_REFRESH_INTERVAL` (default `5m`) and
  `ESHU_GRAPH_GAUGE_REFRESH_TIMEOUT` (default `30s`) tune it;
  `eshu_dp_gauge_snapshot_refreshes_total{gauge,outcome}` and
  `eshu_dp_gauge_snapshot_age_seconds{gauge}` show whether the values are fresh.
- Postgres-backed gauges (queue depth/age, shared acceptance rows, workflow
  family queue depth, active generations, poison liveness, and the #7115
  projector claim invariants `eshu_dp_projector_scopes_multiple_live_leases` and
  `eshu_dp_projector_scopes_missing_claim_fence`) are likewise served
  from a background snapshot, never querying Postgres during a `/metrics`
  scrape (#7064). `ESHU_POSTGRES_GAUGE_REFRESH_INTERVAL` (default `5m`) and
  `ESHU_POSTGRES_GAUGE_REFRESH_TIMEOUT` (default `30s`) tune it; the same
  refresh/age signals apply under `reducer_*` gauge names. Scalar gauges
  report nothing (not zero) until the first successful refresh.
- Graph orphan sweep: `eshu_dp_graph_orphan_nodes` reports bounded
  zero-relationship node counts by closed `node_label`; cycle logs include
  lease acquisition, counts, marks, deletes, duration, and failure class.
- Search vector build: opt-in local vector build cycles log scanned scopes,
  attempted scopes, document counts, vector counts, failed documents, duration,
  and `failure_class=search_vector_build_error` on build or pending scan
  failures.
- Admission decisions: mapped reducer domains persist bounded explainability
  rows in `admission_decisions` after their existing canonical writers succeed;
  the path adds no raw provider locators or graph writes.
- Admin surface: `/healthz`, `/readyz`, `/metrics`, `/admin/status` via
  `app.NewHostedWithStatusServer`.

## Operational notes

- The graph backend is selected via `ESHU_GRAPH_BACKEND` (default `neo4j`; set
  `ESHU_GRAPH_BACKEND=nornicdb` explicitly for local embedded NornicDB
  development), and invalid values fail at startup. The Postgres DSN is
  configured via `ESHU_POSTGRES_DSN`.
- Scale the `resolution-engine` Deployment when queue age rises and workers
  remain busy. Do not scale it to fix Postgres saturation — fix database
  pressure first.
- Version probes are pre-startup checks. Keep `buildinfo.PrintVersionFlag` at
  the top of `main` so operators can inspect the reducer binary without opening
  queues or graph drivers.
- In Kubernetes, size the Postgres connection pool to accommodate
  `ESHU_REDUCER_WORKERS × replica_count` concurrent connections.
- On NornicDB, the default reducer worker count now matches host CPU count.
  Lower it only when queue, conflict-key, and graph-write telemetry show
  backend saturation or unsafe overlap.
- Worker leases renew at `LeaseDuration / 2`; a retry delay shorter than
  the lease TTL causes claims to churn.
- No-Regression Evidence (#11306): the stale-reader startup retry is
  startup-only and adds no steady-state cost. The resweep tick SQL, cadence,
  and maintainer path are byte-identical before and after; only the process
  entry opens differently (wait up to 5 minutes at a 250 ms pace, about 1200
  dial attempts worst case, each closing its pools on failure). Past the
  bound the process exits with the same loud prefixed error as the old
  fail-fast, so the failure mode is unchanged, only delayed.
  Observability Evidence: each wait logs `winners stale access waiting for
  reader` with attempt, delay, and redacted reason, and `/readyz` reports
  not-ready on the `winners_stale_access` probe; no new metric or stage.
  Focused reducer tests pass, including under `-race`.
- The projector drain gate (ESHU_QUERY_PROFILE=local-authoritative +
  ESHU_GRAPH_BACKEND=nornicdb) delays semantic-entity claims until
  source-local projectors have finished.
- Local semantic/hybrid search needs the reducer build flag and API/MCP read
  flag enabled independently. Enabling the reducer flag alone builds ready
  sidecar rows but does not change public route behavior.
- In that same local-authoritative NornicDB profile, `CodeCallProjectionRunner`
  is wired with `NewReducerGraphDrain` so code-call edge projection waits until
  reducer-owned graph domains have drained. Keep this as a scheduling gate, not
  a graph-truth shortcut. Separately (#6184), the runner always carries a
  `CanonicalQuiescence` checker on every backend/profile so cross-repository
  edges wait for every code scope's canonical-nodes phase — the DR gate stack
  runs non-authoritative with the drain off, which is where the loss was measured.
  Only code-bearing scopes hold that gate (#7133): collectors whose contract
  requires the `code_entities_uid` canonical-nodes phase (git), excluding
  `repository_ref` overlays. When the lane is blocked, look for
  `eshu_dp_shared_projection_lane_blocked_total{domain,reason}` and the WARN
  line `code call projection lane blocked`, which names the blocking scope ids.

## Gotchas and invariants

- Invalid ESHU_GRAPH_BACKEND values fail at startup via
  `runtimecfg.LoadGraphBackend`.
- ESHU_NORNICDB_CANONICAL_GROUPED_WRITES=true is only for conformance
  validation; grouped canonical writes on NornicDB are not promoted to
  production default.
- Handler code must not branch on graph backend type directly; backend
  differences belong in `storage/cypher` narrow seams only.
- Handlers depend on `graph_projection_phase_state` rows published by the
  projector; missing phase publications cause edge domains to block.

## Retiring leftover name-only Workload nodes

The admin listener serves `POST /admin/retire-legacy-workloads` (#8795), wired in
`run.go` (`legacyWorkloadRetirementHandler`) from the retrying Cypher executor
(`ExecuteCypherCountingNodeDeletes`), the raw session reader, and the governance
audit store. It is validated on Neo4j only: on any other graph backend it
answers 501 to dry runs and execute alike. If the Cypher executor does not
offer `ExecuteCypherCountingNodeDeletes`, execute answers 503 and dry runs
still read. Send execute requests to one reducer
pod, in a quiet window; the in-process mutex does not span replicas. Nothing in
the queue path calls it. See
`docs/internal/runbooks/legacy-workload-retirement-runbook.md`.

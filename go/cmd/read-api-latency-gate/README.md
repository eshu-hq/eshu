# Read API Latency Gate

## Purpose

Backend-backed p95 latency benchmark for every no-arg GET read route. It is
run by hand: no CI job runs it (the workflow was deleted in `c77c2630aa`). It
catches a regression like #6793 (infra resource aggregate full-graph scan) or
#6794 (status/readiness routes paying an expensive per-scope
`activeFactWorkItemsCTE` query) by going red.

Two budget tables gate it, with different jobs. The latency ceilings
(`testdata/benchmarks/read-api-route-budgets.txt`) are the SLO contract and
catch catastrophic regressions; at this seed scale they do NOT fail a
plan-shape regression (the #6794 fix moves latency only 1.3x-7.6x, mostly
under the ceiling). The regression-sensitive check is the per-request Postgres
work budget (`testdata/benchmarks/read-api-route-work-budgets.txt`): buffers per
request differ 10.7x-12.7x between the pre- and post-fix status routes, and do
not depend on runner CPU speed.

## Ownership boundary

Owns: the synthetic seed corpus (scope/generation/fact-work-item and infra
graph node distribution), the route sweep, and the budget comparison. Does
not own the routes themselves (`go/internal/query`), the surface inventory
(`go/internal/capabilitycatalog`), or the reducer/status queries it exercises
(`go/internal/storage/postgres`).

## Exported surface

For a diagnostic run, `-diagnostic-client-report <path>` retains bounded status
GET client samples with dispatch indexes and the API's `X-Eshu-Diagnostic-ID`.
Enable `ESHU_STATUS_DIAGNOSTIC_REPORT` on the API and keep the ordinary corpus,
request counts, worker count and budgets. Missing or duplicate IDs, overflow,
or absent concurrent indexes fail diagnostic validation. The client artifact
contains no URLs, bearer tokens or response payloads and is written with mode
0600. This mode requires the concurrent pilot and does not replace ordinary
uninstrumented acceptance or matched mode-off/on overhead proof.

- `BuildSeedPlan` — pure, deterministic scope/generation/work-item
  distribution across every `scope.AllCollectorKinds` entry
- `SeedPostgres`, `SeedGraph`, `SeedIaCFacts` — bulk-write a `SeedPlan` (plus
  `BuildIaCFacts`' IaC content_entity facts) into a live Postgres/Neo4j
  pair
- `BuildWinnersFindingFacts`, `SeedWinnersFactRecords`,
  `RebuildWinnersReadModel`, `VerifyWinnersSeeded` — seed synthetic
  `reducer_supply_chain_impact_finding` facts across every scope's active
  generation (issue #11170), reconcile them into
  `supply_chain_impact_canonical_winners` through the maintainer's own full
  resweep (never hand-written), and prove the table is populated and
  watermarked, so the winners leg measures the real read model
- `runInfraBackfillStandIn`, `backfillSeededInfraReadModel` — run the
  product `inventory.Backfiller` in the seed phase and prove the infra read
  model is installed, marked, and has no dirty repository before any core
  starts. This is a permanent stand-in (#11226): the reducer owns the backfill
  since #11210, but a real reducer cannot run on the seeded corpus (measured: it
  supersedes 7,680 seeded work items and polls Postgres at about 45 statements
  per second), so the gate calls the same `Backfiller.Run` through the shared
  `inventory.NewBackfiller` constructor. Both legs' reports carry
  `infra_backfill: gate_stand_in`, and the infra route numbers describe an
  install that holds the marker. That the reducer process records the marker is
  proved by a live test in `go/cmd/reducer`, not by the gate
- `runSupportsBackfillStandIn`, `backfillSeededSupportsReadModel` — run the
  product `pgstore.SupplyChainImpactSupportsBackfill` to Complete in the seed
  phase, after the relational count proofs and before the winners rebuild, and
  prove the serving readiness predicate reads true before any core starts.
  This is a permanent stand-in (#11658): the reducer owns the backfill in
  production, but no reducer runs beside this gate, so the seed drives the
  same `RunStep` the reducer drives and stamps only through its fenced
  completion statement — never a hand-written marker. Both legs' reports carry
  `supports_backfill: gate_stand_in`, and the findings route numbers describe
  an install that holds the marker
- `SeedIaCGraphNodes` — bulk-writes uid-bearing graph nodes correlated with
  `BuildIaCFacts`' `entity_id`/`entity_name`/`generation_id`, so
  `/api/v0/iac/resources`' Postgres-then-graph hydration finds a matching row
  for every candidate instead of 500ing ("current inventory and graph
  projection disagree"); additional to, not a replacement for, `SeedGraph`'s
  anonymous bulk `infraLabels` nodes
- `NoArgGetRoutes` — the no-arg GET routes to sweep, derived from
  `capabilitycatalog.LoadSurfaceInventory`
- `PilotOperations` — seeded representative parameterized GET and query POST
  requests plus a real MCP `tools/call` request. The runner starts a separate
  MCP HTTP server for this operation. Each pilot must return its seeded
  result shape; an empty, unrelated, or inconsistent 200 payload fails.
  An MCP JSON-RPC error or `result.isError` also fails.
  The MCP pilot accepts both the one-block (`structured`) and two-block
  (`dual`) result layouts and asks the server for no result shape, so this gate
  cannot catch a `dual` server that drops its embedded resource.
- `SweepConcurrentOperations` — optional bounded worker proof over the pilots
  after the required sequential metered sweep. It rejects a work meter because
  overlapping requests cannot be attributed to one operation. Its report
  requires observed overlap (at least two client requests in flight) and
  includes exact request/success counts, peak in-flight requests, wall time,
  throughput, samples, and p95. Set `GATE_CONCURRENT_WORKERS=2..16` and
  `GATE_CONCURRENT_REQUESTS` in the runner.
- `SweepRoutes` — measures true nearest-rank p95 latency per route against a
  running eshu-api, over a warmup-discarded counted sample; flags any 5xx
  response as `HardFailed` regardless of latency (the one exception: the four
  GitHub and OIDC login and callback routes whose every counted sample is the
  product's exact provider-unconfigured 503 become
  `NOT_EXERCISED(503 provider-unconfigured)`, counted and summarized on
  stderr, since the gate does not enable sign-in providers) and captures the first
  counted-sample 5xx body (capped) as `HardFailedBody` so an operator can see
  the error envelope without re-running. `RouteQueryArgs` supplies
  representative selectors (seeded ids) so a route that needs one runs its
  real query instead of 400ing. `SweepOptions.Runs` (`-runs`, default 1) adds
  independent repeat passes per route. The first counted pass
  (`RouteLatency.Samples`) follows warmup probes and is not a cold-cache
  measurement. Later passes have no additional warmup and populate
  `RouteLatency.WarmSamples` and `WarmRunP95s`.
- `BuildLatencyReport`, `WriteLatencyReport` — the `-latency-report` JSON
  report (schema version 1): an identity block (backend, best-effort eshu
  commit/api/core binary sha256, the `-winners-read` leg marker, the
  `infra_backfill` and `supports_backfill` stand-in markers, seed sizing
  including winners facts, runs/iterations/warmups) plus every
  route's first/later samples and later distribution stats (n/p50/p95/min/max/
  stddev, and the per-run p95 min..max). Written before budget evaluation, so
  a breaching leg still yields a report. `scripts/compare-backend-latency.sh`
  is the reader: it renders a per-route markdown comparison table between two
  reports and refuses to compare legs whose identity disagrees
- `WorkMeter`, `NewPgxWorkMeter`, `EnsureWorkMeterExtension`,
  `MeasureBackgroundCallRate`, `CheckMeterQuiet` — the `pg_stat_statements`
  meter (calls, rows, buffer blocks per request), its idle-noise guard, and the
  interface the hermetic RED/GREEN tests fake
- `WorkSnapshotMeter`, `WorkSnapshot`, `StatementWork` — for the serial
  `MCP search_entity_content` pilot only, retain bounded numeric statement
  counters in the work report. The route uses a reset timestamp token and
  checks the global epoch and zero deallocations before and after one captured
  row set. The official work totals are folded from those same rows. This is
  database-interval evidence across the counted requests, not per-request SQL
  ownership; the fixture must own resets exclusively. A selective reset may
  escape the global epoch check. Numeric query IDs only correlate within a
  compatible database, catalog, platform, and PostgreSQL version. Capture
  failures abort the gate rather than falling back to aggregate work.
  A bounded PostgreSQL 18.6 check for #8682 measured 0.134562–0.212742 ms
  of added capture time across three valid ABBA rounds over direct
  `ContentReader` calls. This synthetic search proof does not include full
  gate or MCP transport time. The
  [read API latency gate reference](../../../docs/public/reference/local-testing/read-api-latency-gate.md)
  records its controls and limits.
- `ParseRouteWorkBudgets`, `EvaluateWorkBudgets`, `UnmeteredExercisedRoutes`,
  `WriteWorkReport` — the work budget table, the breach check (any of calls,
  blks, rows over budget), the guard against an exercised-but-unmetered route,
  and the JSON report `scripts/refresh-read-api-work-budgets.sh` renders the
  table from
- `BuildSSMHostFacts`, `seedSSMHostCorpus`, `checkSSMHostCorpus` — seed
  `aws_ssm_host_application` and `aws_ssm_host_platform` facts (4,000 hosts, 20,000
  active rows by default, over every 8th scope; `-ssm-host-count`) so
  `GET /api/v0/cloud/ssm-host-inventory` reads ranked rows and its page limit
  truncates (issue #11808). Payloads and stable keys come from the reducer's own
  `ssmhost` contract; a few prior-generation rows prove the active-generation
  join. The seed refuses a fleet no larger than the page prefix
- `VerifyGraphNodeCounts`, `VerifyGraphDimensions`, `VerifyContentEntityCounts`,
  `VerifyRelationalCounts` — read back what was seeded (graph node counts and
  distinct dimensions, `content_entities` and the four seeded Postgres tables'
  row counts) and fail the run when anything is short, so a shrunken corpus can
  never read as GREEN
- The synthetic search repositories use the `seed-gate-search-` prefix so
  their 300 token-bearing entity rows sort into the first 1,000-row ordered
  probe before the bulk `seed-infra-repo-` rows. `SeedSearchRepoID` supplies
  both file and entity rows; `ExpectedContentFileCounts` uses the same prefix
  for the file count check. Historical work-counter variance in #8682 remains
  unexplained. Keep measurements from before and after the prefix change in
  separate fixture cohorts; they do not form an identical-workload comparison.
- `ParseRouteBudgets`, `EvaluateBudgets` — the budget table and breach check
  (a `HardFailed` route always breaches); `RouteBudgets.WithCatalog`
  tightens a mapped route's budget to the capability catalog's declared
  production p95 when that is stricter
- `ExercisedCoverage`, `CheckCoverageFloor` — the vacuity guard: a route this
  gate could not really exercise (a 4xx) must not silently count as a pass,
  and the exercised-route count must not silently shrink
- `RequireNamedRoutesExercised` — the stricter companion guard: a route this
  table *explicitly* budgets must not silently drop out of coverage even if
  the overall floor still holds

See `doc.go` for the full contract.

## Dependencies

- `internal/scope` — `AllCollectorKinds`, the seed distribution's source of
  truth for collector kinds
- `internal/capabilitycatalog` — the generated surface inventory that drives
  route selection
- `internal/query` — the routes and queries this gate measures (exercised
  over HTTP against a running `eshu-api`, not imported directly)
- `internal/storage/postgres` — imported only for the winners resweep port
  (`SupplyChainImpactWinnersStore.ResweepWinners`), the same production call
  the reducer maintainer and the ifa advisory-group drive use, for the
  infra read model backfill (`infra/inventory.Backfiller`), and for the
  supports read model backfill (`SupplyChainImpactSupportsBackfill`,
  `SupplyChainImpactSupportsReady`); every other
  query this gate measures is exercised over HTTP

## Telemetry

None. This is a CI-only benchmark binary; it reports through stdout/stderr
and its process exit code, not through the runtime telemetry surface.

## Gotchas / invariants

- `BuildSeedPlan` is pure and must stay deterministic — the live gate's
  RED/GREEN evidence depends on being able to reproduce the same seeded
  corpus across runs.
- The budget table (`testdata/benchmarks/read-api-route-budgets.txt`) must
  keep its `default` row: `ParseRouteBudgets` refuses to load a table
  without one, so a newly added route can never silently go unchecked.
- `NoArgGetRoutes` filters on `Category == SurfaceAPIRoute`,
  `Readiness == ReadinessImplemented`, method `GET`, and no `{` in the path.
  A route with a path parameter needs its own fixture and is out of scope
  for this gate.
- A route whose first probe returns a 4xx is reported `Exercised=false` and
  is not budget-checked — a fast validation rejection is not latency
  evidence. `RouteQueryArgs` is a manually-curated, partial table of
  representative selectors for routes this gate's own seeded corpus can
  satisfy; a route needing a selector from an unseeded domain (package
  registry, secrets/IAM, ...) is left not-exercised on purpose rather than
  given a fabricated argument. `ExercisedCoverageFloor` (`coverage.go`) is a
  ratchet on the exercised count — raise it when coverage improves, never
  lower it to paper over a regression. `CoverageFloor` adds the selected
  pilot operations to it, so a run that selects them cannot hide dropped
  routes behind the extra passes.
- `RouteCapability` (`budget.go`) maps a route to its capability id for the
  catalog-tighter-wins budget check. It is not derivable automatically — the
  capability matrix's declared "tools" name is sometimes the route itself
  and sometimes an unrelated MCP/API tool name — so each entry is verified
  by reading the handler's own `XCapability = "..."` Go constant.
- Both work tables are rendered by `scripts/refresh-read-api-work-budgets.sh`,
  which ratchets each row against its committed table (`--accept-regression`,
  `--accept-drop`) and keeps a route's committed blocks with
  `--hold-blks 'ROUTE=#ISSUE'` when the 3x formula would loosen a steady reading.
  The winners impact rows are held at 2,403 blocks (1,605 measured since #10880
  route V). See the
  [work budget tables reference](../../../docs/public/reference/local-testing/read-api-latency-gate-budgets.md).

## Related docs

- `docs/public/reference/local-testing.md` (Compose live-gate pattern)
- `docs/public/reference/ci-gates.md` (`read-api-latency-gate`,
  `read-api-work-budget-mirror`, `backend-latency-compare-mirror` registry
  entries)
- `docs/public/reference/local-testing/read-api-latency-gate.md` (cross-backend
  comparison recipe)

The runner enables these artifacts with `GATE_STATUS_DIAGNOSTIC_DIR` set to a
new directory whose parent exists. It creates that directory atomically after
acquiring the live gate lock, rejects existing directories and symlinks, and
refuses diagnostic settings exceeding 256 target requests (two warmups plus
`iterations * runs` plus concurrent requests). Cleanup waits up to 30 seconds
for the owned API process, validates both reports, and preserves a gate failure.

Diagnostics cover the legacy leg only. The winners leg restarts the core and the
satellite, so the runner stops the diagnostic satellite (and the resource
sampler) after the legacy leg, which writes `server.json`, and starts the winners
satellite without the diagnostic wrapper. A second wrapped satellite would
overwrite that report at shutdown and break the correlation with `client.json`.
The runner waits up to `GATE_CORE_STOP_TIMEOUT` and `GATE_API_STOP_TIMEOUT`
seconds (both default 30) for the core and the satellite to exit between legs.

Resource diagnostics require this runner's Compose stack; `--no-compose` is
rejected before seeding in this mode. A bounded readiness barrier requires the
first resource sample before the sweep starts. The sampler pins process start
ticks and cgroup membership, then rejects replacement or migration. Cgroup
totals may include unrelated processes; they do not alone prove throttling.

Client diagnostic mode also writes `statements.json` beside the client report.
A separate connection takes bounded numeric `pg_stat_statements` snapshots
before and after the status burst, outside the serial work-meter windows,
request samples, and pilot wall time. The report excludes query text and meter
statements, compares each identity’s collection-start timestamp to reject reset
and repopulation, refuses disappearing identities and overflow, and records
database aggregate deltas without per-request SQL attribution. Capture failures
are joined with the ordinary gate failure after the burst; they cannot make
a failed gate pass. Full-run validation checks the snapshot boundaries and
recomputes the deltas independently.

After the final statement snapshot, diagnostic mode writes `plan.json` with a
supplementary `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)` of the compiled active-work
summary SELECT. The bound timestamp and source digest identify that read. Only
closed operator names, numeric timings and buffer counters survive sanitization;
relation names, filters and literals are removed. This separate execution has a
30-second deadline and is outside all measured request and counter intervals.
Parent buffer counts include child work; do not sum the tree or infer request,
network or row-decoding latency from this plan. Missing or malformed plan
evidence fails diagnostic validation.

The status diagnostic mode (`GATE_STATUS_DIAGNOSTIC_DIR`) enables these
artifacts and is off by default. The workflow that used to expose it was deleted
in `c77c2630aa`; the mode remains available through the environment variable
only, and no CI job exercises it.
The local proof compared OFF/ON/ON/OFF on one retained full seeded database,
with fresh API processes and identical request/work settings. That comparison
provides local observations for the touched status path; it does not establish
a quantitative overhead bound, hosted performance, or overhead on other routes.

## Impact route coverage (#10880 PR-C2 n)

The impact reads are answered from several read models and count the one they took on
`eshu_dp_supply_chain_impact_read_route_total{route}`. The generic sweep runs one unscoped call per
route, so it reaches only some labels. `route_coverage.go` declares, per label, the one sweep request
that reaches it (`routeCoverageRows`). The hermetic test calls the stores' own pure route functions
(`impact.RouteForCall`, `impact.ExplainRoutesForCall`) and requires each request to route to its declared
label, every `impact.AllReadRoutes` label except `legacy` to have a request, and a planted new label or a
request that routes elsewhere to fail.

With `-metrics-url` set (on the winners leg the verify script passes eshu-api's `/metrics` on its API
listener, because eshu-api answers the impact reads and records the counter; it first fails the leg as
not measured, naming the endpoint and the process, when that endpoint is missing or carries no counter
series), `SweepRouteCoverage` scrapes the counter before and after each request in the
metered sequential sweep and fails the run when a declared label does not rise by at least one, when
any other label rises, when the `supports_grant` request has no granted key (`-granted-api-key` /
`GATE_GRANTED_API_KEY`), or when `legacy` rises over the whole sweep. Each request has its own latency
and work row (`route:<label>`); regenerate the work table from a GREEN run to name them.

Every findings-list request names a scope filter (`cve_id` of seed group 0): the handler answers 400
to an unscoped page before any read, and a grant is not a scope filter. The hermetic
`TestRouteCoverageRequestsReachTheImpactStore` runs each request through the real supply-chain handler
and fails on a 400 or a request that reaches no store (#11801). The granted caller is the gate's own:
the seed writes a scoped-token registry (`-scoped-tokens-file`, loaded by both API processes through
`ESHU_SCOPED_TOKENS_FILE`) that grants `-granted-api-key` the repository of seed group 0
(`WriteGrantedTokenRegistry` in `route_coverage_run.go`). The seed writes the file, so `-scoped-tokens-file` with `-skip-seed` is refused at startup. The verify script defaults `GATE_GRANTED_API_KEY` and always passes it.

## Winners watermark keeper

The winners count and inventory calls refuse with 503 when the winners watermark is older than
`impact.WinnersFreshnessWindow` (2 minutes). Production stays inside it because the reducer
maintainer runs a keyed tick every 30 s, and each tick stamps the watermark. No reducer runs beside
this gate, so on the winners leg `sweepWithCoverage` opens `winnersWatermarkKeeper`
(`seed_winners.go`), which runs the production keyed tick
(`SupplyChainImpactWinnersStore.ResweepWinnersKeyed`) from `SweepOptions.BeforeRoute` at most once
per 30 s. The hook runs before a route's warmup, so the tick's statements are outside every metered
window. A tick that skips, stays bounded, or stamps nothing fails the sweep.

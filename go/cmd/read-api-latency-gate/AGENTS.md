# read-api-latency-gate — Agent Instructions

LLM-assistant companion to `README.md`. Read this before editing any file in
`go/cmd/read-api-latency-gate/`.

## Read first

- `README.md` — exported surface, ownership boundary, gotchas.
- `doc.go` — the godoc contract.
- `scripts/verify-read-api-latency-gate.sh` — the orchestrator that brings up
  Compose, builds this binary plus `eshu-api`, runs the seed+sweep, and tears
  down. Changes here often need a matching change there.
- `testdata/benchmarks/read-api-route-budgets.txt` — the per-route latency
  budgets this binary enforces.

## Invariants

- **`BuildSeedPlan` (`seed_plan.go`) must stay pure and deterministic.** No
  clock reads, no randomness, no map-iteration-order dependence in its
  output ordering. The live gate's RED/GREEN evidence and any future
  `SeedPlan` diffing depend on this.
- **Collector kind enumeration comes from `scope.AllCollectorKinds()`, never
  a hardcoded list.** A new collector kind must be picked up automatically
  (issue #6797's explicit requirement) — do not special-case kinds here.
- **Route enumeration comes from `capabilitycatalog.LoadSurfaceInventory()`,
  never a hardcoded route list.** A new no-arg GET route must be swept, and
  budgeted (via the `default` row), automatically.
- **`ParseRouteBudgets` requires a `default` row.** Do not make it optional —
  that is what keeps a newly added route from going unchecked.
- Bulk writes (`seed_postgres.go`, `seed_graph.go`) use `pgx.CopyFrom` and
  one `UNWIND CREATE` per graph label, not per-row `INSERT`/`CREATE`. Row
  counts here run into the tens of thousands; per-row writes would blow the
  run's time budget.
- The row-shaping logic (`seed_rows.go`: `scopeRows`, `generationRows`,
  `workItemRows`) is deliberately split from the `pgx.CopyFrom` calls
  (`seed_postgres.go`) so it stays unit-testable without a live Postgres.
  Keep that split when extending either file.
- `scope_generations_active_scope_idx` (migration `002_scope_generations.sql`)
  enforces at most one `status = 'active'` generation per scope. If you
  change the churn logic in `seed_plan.go`, keep `generationRows`
  (`seed_rows.go`) emitting exactly one active row per scope's generation
  set — the seeder will hit a unique-constraint violation otherwise.
- **`fact_work_items_reducer_live_lease_uniq` (migration `005_fact_work_items.sql`)
  allows at most one row per scope with `stage='reducer' AND status IN
  ('claimed','running')`, across every generation of that scope, not
  distinguishing which of the two statuses it is** — this seeder never sets
  `conflict_key`, so every reducer row for a scope collides on the same
  index key. `injectOneReducerLease` (`seed_plan.go`) is what keeps this
  invariant; `TestBuildSeedPlanRespectsReducerLiveLeaseUniqueness`
  (`seed_plan_test.go`) is a regression test for a real bug this hit live.
  Do not add `"claimed"`/`"running"` back into `factWorkItemStatuses`'s
  weighted cycle.
- **`SeedIaCGraphNodes` (`seed_graph.go`) must stay correlated with
  `BuildIaCFacts` (`seed_iac.go`) via `buildIaCGraphNodeRows`
  (`seed_iac_graph_rows.go`).** `/api/v0/iac/resources`
  (`go/internal/query/iac/resources.go`) selects candidates from Postgres
  (`entity_id`/`entity_name`/`generation_id`) and hydrates them from the graph
  with `MATCH (n:<label>) WHERE n.uid IN $candidate_ids`; `searchHydrationMatches`
  then 500s ("current inventory and graph projection disagree") unless every
  candidate has a graph row whose `uid`, `id`, `name`, and `generation_id`
  all match. `SeedGraph`'s anonymous bulk `infraLabels` nodes carry no `uid`
  on purpose (they exist only to give the #6793 per-label scan cost realistic
  volume), so they can never satisfy that query on their own — this is a real
  gate-environment gap that HardFailed the route on every run until closed.
  `TestBuildIaCGraphNodeRowsCorrelateWithFacts` pins the correlation.
- **`BuildIaCFacts`'s `EntityName` is zero-padded (`%06d`) on purpose.**
  Postgres `SearchActive` orders `entity_name, entity_id` as text, so an
  unpadded `seed_%d` sorts `seed_1`, `seed_10`, `seed_2` — the "first page"
  would then be an unpredictable subset of build order.
  `TestBuildIaCFactsEntityNameIsLexicographicallySortPredictable` guards it.
- **`ESHU_COMPONENT_HOME` is exported by `verify-read-api-latency-gate.sh`.**
  `GET /api/v0/component-extensions` 503s unconditionally without it
  (`go/internal/query/component_extensions.go`), a gate-environment gap that
  HardFailed the route on every run until set. An empty directory is a
  supported registry state (zero installed components, not an error).
- **`HardFailedBody` (`sweep.go`) captures only the FIRST counted-sample 5xx
  body, capped at `hardFailedBodyCap` bytes.** The first failure is the most
  informative; overwriting it with a later repeat discards the evidence an
  operator needs to root-cause a HardFailed route.
- **The sequential work meter is never skipped.** `SweepRoutes` resets the meter after the
  warmup requests and reads it after the counted ones; a meter error aborts the
  run, and `UnmeteredExercisedRoutes` fails the run on any exercised route the
  meter never read. Catching a meter/extension failure and continuing on
  latency alone is the exact failure the work budget exists to prevent.
  The optional `SweepConcurrentOperations` runs only after that metered stage,
  refuses a meter, validates every pilot response, and reports its own
  request/success counts, worker count, and peak in-flight count.
- **`testdata/benchmarks/read-api-route-work-budgets.txt` is generated.**
  Render it with `scripts/refresh-read-api-work-budgets.sh` from GREEN
  `-work-report` files (from the runner class the gate enforces on, not a local
  run); never edit a number by hand. `scripts/test-refresh-read-api-work-budgets.sh`
  pins the formulas (`calls = ceil(max*1.25)+5`, `blks = ceil(max*3.0)`,
  `rows = ceil(max*2.0)`).
- **The renderer ratchets.** It refuses a per-route counter (`calls`, `blks`,
  or `rows`) above 1.5x the committed row unless you pass
  `--accept-regression 'ROUTE=#ISSUE'`, one flag covering all three counters
  for the named route, and it prints what it accepted rather than hiding it.
  This exists because a GREEN-derived budget regenerated from an
  already-regressed run is not a guard:
  #6843 raised `/infra/resources/{count,inventory}` from 74739 to 663066 blks in
  the same PR that caused the 8.9x increase, so the work gate kept passing while
  the route went from 145ms to 2.1s and only the latency ceiling fired, looking
  like runner flakiness. If the ratchet fires, fix the regression first; reach
  for the flag only when the new cost is intended, and say why in the PR.
  It also refuses a COLLAPSE past 20x below the committed row
  (`--accept-drop 'ROUTE=#ISSUE'`). A budget that falls off a cliff usually
  means the corpus shrank, not that the route got faster, and it disarms that
  route's guard without failing anything at the time it lands.
- **`--hold-blks 'ROUTE=#ISSUE'` keeps a committed blks value.** When a route's
  reading is steady and the committed row already has headroom, the 3x formula
  re-derived from a reading that just doubled would let the next doubling pass.
  The hold renders the committed blks instead, refuses (exit 3) a measured max
  above it or a committed value below the default row, and refuses (exit 2) a
  route absent from the baseline or the reports. The winners impact rows are
  held at 2,403 (1,605 measured since #10880 route V, `c2954693da`);
  `TestImpactWorkBudgetsNeverLoosen` pins both legs at that ceiling.
- **The default work row is tight on purpose.** A work breach on a route with no
  named row prints how to name it (latency table row, GREEN `-work-report`,
  `scripts/refresh-read-api-work-budgets.sh`); `TestReportWorkResultsTellsADeveloper...`
  pins the hint. Loosen the default only by re-rendering, never by hand.
- **`docker-compose.read-api-latency-gate.yaml` repeats the base postgres
  command.** Compose replaces `command` rather than appending, so the override
  carries the whole base list plus the four `pg_stat_statements` flags;
  `TestComposeOverrideIsBasePostgresCommandPlusMeterFlags` fails when they
  drift. The run script passes the override with `-f` on every compose call.
- **Never write `UNWIND range(0, $count - 1)`.** NornicDB evaluates a parameter
  expression as the bound to one element, so a bulk seed silently created one
  node per label. Compute the bound in Go (`bulkNodeRanges`), batch it, and let
  `VerifyGraphNodeCounts` read the counts back
  (`docs/public/reference/nornicdb-write-shape-pitfalls.md`).
- **A route's status code does not decide whether `sweepOne` fails** — see
  `sweep.go`'s doc comments. A 4xx means "not exercised," not "sweep error";
  only a connection-level failure aborts the run. Do not reintroduce a
  non-2xx check that returns an error.
- **`p95` (`sweep.go`) is true nearest-rank (`ceil(0.95*n)-1`), not
  `int(n*0.95 + 0.9999)`.** The latter is the max for n=20 and off-by-one for
  larger n — a real bug this gate shipped and a live review caught. `TestSweepRoutesComputesTrueNearestRankP95` pins this
  with a single-outlier-among-20 case; do not "simplify" the formula back to
  a ceiling-via-float trick.
- **`warmupRequests` (`sweep.go`) discarded probes run before the counted
  sample.** A cold connection/cache makes the first request(s)
  unrepresentative; do not fold them into the p95 sample set.
- **A 5xx always sets `HardFailed=true` and always breaches** (`sweep.go`,
  `EvaluateBudgets`), regardless of how fast it answered. Do not let a fast
  failure read as a fast pass. There is exactly one exception: the
  provider-unconfigured class (`provider_unconfigured.go`). The four routes in
  `providerUnconfiguredRoutes` (GitHub and OIDC login and callback) answer 503
  with their own detail message when the core is not configured with that
  provider; when EVERY counted sample of one of them is that exact 503 and
  body, the route is `Exercised=false`, `NotExercisedClass=provider-unconfigured`,
  printed as `NOT_EXERCISED(503 provider-unconfigured)`, summarized on stderr
  with a count, and recorded per route in the latency report. Any other status,
  body, or a mixed sample set stays `HardFailed`, and the same body on a route
  outside the table stays `HardFailed`. Never widen it to a body pattern, a
  prefix, or another route without a ruling. The gate does not enable
  providers. `TestProviderUnconfiguredMessagesMatchTheProduct` builds the
  product handlers with no service and pins the messages.
- **The route table's status column must agree with every gate verdict**
  (`printReport`, `main.go`): BREACH for a `HardFailed` route, a p95 over the
  latency ceiling, a route over its work budget (`EvaluateWorkBudgets`), an
  exercised route the meter never read (`UnmeteredExercisedRoutes`) and a route
  the latency table budgets by name that came back not-exercised
  (`RequireNamedRoutesExercised`, printed `NOT_EXERCISED(N) BREACH`). A route
  that fails the run must never print `OK`; `TestPrintReportMarksWorkOnlyBreachAsBreach`
  pins the work case. Each run also logs the path and sha256 of both budget
  tables it enforced; `readTable` (`tables.go`) hashes the same bytes it hands
  to the parser, so an artifact says which tables it used.
- **`LatencyExemptions` (`latency_exemption.go`) is the only way a route's
  latency ceiling stops being blocking, and it is scoped to that ceiling
  alone.** `EvaluateBudgets` skips a listed route's non-`HardFailed` latency
  breach; it never touches `EvaluateWorkBudgets`, so an exempt route's work
  budget and any 5xx still fail the run (`TestExemptRouteStillBreachesOnWorkBudget`,
  `TestEvaluateBudgetsStillBreaksExemptRouteOnHardFailed`). `printReport` marks
  the row `BREACH-EXEMPT(<issue>)` only when nothing else about the route
  failed -- its `switch` checks `HardFailed` and `workBreached` before the
  exemption case for exactly this reason: checking `workBreached` after it let
  a work-budget breach on an exempt route print as advisory instead of
  `BREACH` (`TestPrintReportShowsPlainBreachWhenExemptRouteAlsoBreaksWorkBudget`
  pins the fixed order). It never prints `OK`. `ValidateLatencyExemptions`
  refuses to start the gate if any entry lacks its issue reference or reason,
  so an exemption can never be silent or permanent by omission
  (`TestValidateLatencyExemptionsRejectsMissingIssue`). Do not add an entry to
  loosen a ceiling that is merely inconvenient. The map is empty today, and
  that is the healthy state: both entries it has ever held were removed once
  the regression behind them was fixed rather than lived with.
  `/api/v0/iac/resources` (#6858) went when `ecde40e52` served it from
  `infra_resource_entities`; `/infra/resources/{count,inventory}` (#6909) went
  when `7f0b3e0dd` reverted #6843's workaround and the route returned to
  24,913 Postgres blocks. An exemption that outlives its fix is the failure
  mode this map is watched for.
- **`RequireNamedRoutesExercised` must run on every named budget row, not
  just the overall floor.** A route this table explicitly budgets losing its
  selector/auth scope must fail the gate loudly even while
  `ExercisedCoverageFloor` still holds on the aggregate count.
- **`RouteQueryArgs` (`route_args.go`) must only name a route this gate's own
  seeded corpus can actually satisfy.** Do not add an entry whose selector
  has no matching seeded data — that would trade a honest `NOT_EXERCISED`
  for a query that runs but proves nothing more than the 400 it replaces.
- **`RouteBudgets.WithCatalog`'s catalog value only ever tightens the
  effective budget (`min(catalog*catalogCIMultiplier, configured)`), never
  loosens it.** If you add a `RouteCapability` entry, verify the mapping
  against the handler's own `XCapability = "..."` constant in
  `go/internal/query` — do not guess from the capability matrix's `tools`
  field alone (see `RouteCapability`'s doc comment for why).
- **`ExercisedCoverageFloor` (`coverage.go`) is a ratchet.** Raise it only
  after a change (a new `RouteQueryArgs` entry, an auth fix) measurably
  increases the exercised count; never lower it. The run checks
  `CoverageFloor(operations)`, which adds the selected pilot operations to it.
- **The winners corpus (`seed_winners.go`) must stay anchored, derived, and
  proven.** Anchor finding facts on the plan's active generations only (the
  rebuild's active-facts join drops anything else); derive the
  `supply_chain_impact_canonical_winners` table exclusively through
  `SupplyChainImpactWinnersStore.ResweepWinners` (the maintainer's own full
  resweep — never hand-write winners rows, or the leg drifts from what
  production derives); `VerifyWinnersSeeded` must prove the table non-empty
  and watermarked before any sweep runs. A zero-winner rebuild fails the
  seed instead of sweeping an empty read model.
- **The SSM host corpus (`seed_ssm_host_facts.go`) must keep the route reading
  a fleet larger than its page (#11808).** `GET /api/v0/cloud/ssm-host-inventory`
  reads `aws_ssm_host_application` and `aws_ssm_host_platform` facts through the
  active-generation join and keeps the first offset+limit+1 hosts. With no such
  facts it read zero rows and its work budget (#11170, #11208) guarded nothing.
  Keep payloads and stable keys derived from `internal/reducer/ssmhost`, anchor
  served rows on active generations only, keep the host count above the page
  prefix (`checkSSMHostCorpus` refuses less, so `-ssm-host-count=0` fails the
  seed instead of silently emptying the route), and put the facts in
  `fact_records` before the closing `VACUUM (ANALYZE)`.
- **The winners leg keeps the watermark fresh only through the production
  keyed tick, between routes (#11801).** `winnersWatermarkKeeper` runs
  `ResweepWinnersKeyed` from `SweepOptions.BeforeRoute`, before a route's
  warmup and so outside every metered window, at most once per 30 s (the
  maintainer's cadence). Never stamp the watermark row by hand, never run the
  tick from a background goroutine (its statements would be charged to
  whichever route is metered), and never relax the 2 minute window to make a
  long sweep pass.
- **Coverage requests must pass the handler's validation.** A findings-list
  request names a scope filter, and the granted caller is the gate's own
  scoped-token registry (`WriteGrantedTokenRegistry` in `route_coverage_run.go`).
  `TestRouteCoverageRequestsReachTheImpactStore` is the guard.
- **The seed ends with one `VACUUM (ANALYZE)` over every bulk-written table
  (`seed_analyze.go`), after the last bulk Postgres write.** The list is the
  seven counted relational tables plus `infra_resource_entities` (the backfill
  stand-in) and `supply_chain_impact_canonical_winners` (the winners rebuild):
  budgeted routes read all of them. It sets the visibility map the way
  autovacuum does in production; without it an Index Only Scan (the entity search
  walk) read 32 to 512 buffers depending on how far autovacuum had got when the
  sweep started (#11224; the EXPLAIN figures are in
  #11170 (retired evidence record)). Never run it before a
  bulk write, never make it `VACUUM FULL`, keep it in the seed phase, and add a
  newly seeded table to `analyzedSeededTables`.
  `TestSeedVacuumsAfterEveryPostgresWriteAndBeforeTheSweep` fails on any later call
  in `seed` that takes the Postgres pool or DSN as an argument, or is a method on
  the pool, under the name `pool` or a simple alias of it (not a handle passed
  through a struct field or returned from another function), and
  `TestSeedPropagatesTheVacuumError` pins that a failed step returns its error.
- **The seed runs the product infra read model backfill, labelled a permanent
  stand-in (`seed_infra_backfill.go`).** The reducer owns the backfill since
  #11210 (it runs `inventory.RunBackground`, which wraps `Backfiller.Run`), but a
  real reducer cannot run on the seeded corpus: measured on the full corpus it set
  7,680 seeded `fact_work_items` rows to `superseded` (its stale-generation sweep,
  across 320 superseded generations), the config-artifact walker wrote its own
  derive, and it polls Postgres at about 45 statements per second against the
  gate's idle limit of 2. So the gate calls `inventory.NewBackfiller`, the
  constructor `RunBackground` uses, and runs it once after the content seeds and
  before any core starts, failing the seed if it errors or leaves the read model
  uninstalled, unmarked, or with a dirty repository. Parity with the product is by
  that shared constructor, not by a copy of its output.
  Never hand-write the marker or copy the derive SQL, and never relax
  `awaitInfraReadModel` or `assertInfraServedFromReadModel`: they are the
  outside guard on the same outcome. Both legs' reports carry
  `infra_backfill: gate_stand_in`; the infra route numbers describe an install
  that holds the marker. The proof that the reducer process records the marker is
  `TestInfraInventoryBackfillRunnerRecordsTheMarkerLive` in `go/cmd/reducer`; do
  not try to start the reducer in the gate, and never restore the seeded work-item
  statuses after one (that would hide the mutation).
- **The seed runs the product supports read model backfill, labelled a permanent
  stand-in (`seed_supports_backfill.go`).** The reducer owns the backfill in
  production, but no reducer runs beside this gate, so the seed drives
  `pgstore.SupplyChainImpactSupportsBackfill.RunStep` to Complete after the
  relational count proofs and before the winners rebuild (marker completed_at
  precedes the winners watermark, matching the production order), then proves
  `SupplyChainImpactSupportsReady` reads true. The step budget is
  `supportsBackfillMaxSteps`; exceeding it fails naming DirtyScopes/Missing.
  Never hand-write the marker row: a stamp is not proof, and only the
  readiness predicate decides. Both legs' reports carry
  `supports_backfill: gate_stand_in`; the findings route numbers describe an
  install that holds the marker. If a later winners-leg route 503s on state
  beyond this marker, that is a new finding, not license to stamp more markers.
- **The gate measures two legs, legacy then winners, never merged.** The
  winners flag is read once at core mux build, so the legs are separate core
  processes against one seed; the winners findings oracle proof
  (`-verify-winners-oracle`, supports-table counts checked against the relayed
  snapshot) and the grouped-inventory 503/200 negative/positive controls gate
  the second leg, while the legacy findings page is labelled measured/vacuous
  (`findings_page_status`) instead of compared; each leg writes its own
  latency/work/concurrent reports (the winners paths derive via
  `winners_report_path`), told apart by the `-winners-read` identity marker.
- **`-runs` defaults to 1 and preserves the single-pass sample selection.**
  `sweepRoute` (`sweep.go`) runs the warmup once, before run 1; run 1 alone
  backs `RouteLatency.P95`/`Samples` when there is no later pass. Do not move
  the warmup inside the per-run loop. The methodology pilot adds operations,
  response checks and output; do not claim unchanged default output.
  `TestSweepRoutesRunsDefaultLeavesWarmDataEmpty` pins it.
- **`RouteLatency.P95` uses pooled later-pass samples when any exist, and
  the first counted pass alone otherwise.** Both follow the initial warmups.
  The legacy `cold_samples_ms` report field means the first counted pass;
  it proves no cold-cache behavior. Keep first and later passes separate.
- **`-latency-report` is written BEFORE budget evaluation** (`main.go`'s
  `run`, right after `writeWorkReportFile`). A breaching leg must still yield
  a report — the report is measurement, not a verdict. Do not move the write
  after the budget-evaluation block.
- **`scripts/compare-backend-latency.sh`'s identity-match list is
  deliberate: `seed_options`, `iterations`, `warmups`, `eshu_commit`,
  `api_binary_sha256` — never `backend`.** The two legs are SUPPOSED to
  differ on backend; adding it to the match list would make the comparator
  refuse the one comparison it exists to make. Work-counter equality
  (`work_key` in the script) is compared rounded to 2 decimal places, not
  exactly — per-request Postgres work averages are invariant to `runs` by
  construction but can differ in the last float bit between two
  independently computed averages of the same integers, which is not the
  "did different work" signal the check exists to catch.

## Verification

```bash
cd go && go test ./cmd/read-api-latency-gate/... -v
cd go && go vet ./cmd/read-api-latency-gate/...
gofumpt -l go/cmd/read-api-latency-gate/
```

The Postgres/NornicDB-backed paths (`SeedPostgres`, `SeedGraph`, and the full
`scripts/verify-read-api-latency-gate.sh` run) are not exercised by
`go test` alone — they need the Compose stack. See
`docs/public/reference/local-testing.md` for the live-gate pattern this
mirrors (`scripts/verify-golden-corpus-gate.sh`).

# Local Performance Envelope and SLO Contract

This page defines Eshu's local performance envelope, scale-lab SLO targets (`specs/scale-lab-corpus.v1.yaml`), and next-phase Postgres/reducer scaling boundaries. Reference laptop hardware: Apple Silicon or mid-range x86 with >= 4 cores and 16 GB RAM. For per-collector claim/ingest/project budgets (896-repo git gold point), see [Collector Performance Envelope](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/collector-performance-envelope.md).

## Target Profiles

| Profile | Runtime shape | Target |
| --- | --- | --- |
| `local_lightweight` | Eshu plus embedded Postgres | cold start under `5s`; warm restart under `2s`; exact symbol lookup p95 under `500ms`; content search p95 under `800ms`; complexity query p95 under `1500ms`; single-file reindex to visible search update under `2s`. |
| `local_authoritative` | Eshu plus embedded Postgres and embedded NornicDB | cold start under `15s`; warm restart under `5s`; transitive caller and call-chain p95 under `2s` on an active repo; active-repo dead-code scan under `10s`; reducer bulk write batch under `10s` for `50K` facts; single-file reindex to visible graph update under `5s`. |
| `eshu local` (SQLite code-graph) | Single-process pure-Go (`CGO_ENABLED=0`) embedded SQLite (`ncruces/go-sqlite3`), zero Docker | Tier-1 (~5K files): 1-file incremental rebuild under `500ms`; steady-state RSS under `200 MiB`; `get_repo_map` under `6,000` bytes (`~1,500` est. tokens via `bytes/4`); MCP `shape=structured` hard cap `64 KiB`. Single-machine code-graph only; hosted/Compose Neo4j+Postgres owns org-wide multi-repo/SDLC queries. |

### Zero-Docker SQLite Local Code-Graph Dogfood Measurements

Measured on Apple M4 Pro (`darwin/arm64`, `github.com/ncruces/go-sqlite3` v0.35.6, WAL + 32 MiB page cache) comparing `CGO_ENABLED=0` (pure-Go lexical extractor) vs `CGO_ENABLED=1` (direct `go-tree-sitter` AST extractor across 12 non-Go languages + TSX):

| Corpus | `CGO_ENABLED=0` (Lexical) | `CGO_ENABLED=1` (Tree-Sitter AST) | Notes |
| --- | --- | --- | --- |
| `apps/console` (`1,563` TS/TSX/JS files) | `8,008` nodes / `10,506` edges / `699ms` / `98.8 MiB` RSS | `8,441` nodes (`+5.4%`) / `16,217` edges (`+54.4%`) / `1,101ms` / `101.0 MiB` RSS (`+2.2 MiB`) | Direct AST extraction increases TS/TSX/JS edge recall by `+54.4%` with `+2.2 MiB` RSS |
| `tests/fixtures/ecosystems` (`224` multi-language files) | `902` nodes / `253` edges / `145ms` / `25.3 MiB` peak footprint | `990` nodes (`+9.8%`) / `281` edges (`+11.1%`) / `157ms` / `24.9 MiB` peak footprint | Multi-language AST extraction with bounded parser free-lists |
| Tier 1 (`eshu/go/internal/storage`, `4,943` files) | Cold `7,283ms`, 1-file incremental `455ms` | Cold `7,350ms`, 1-file incremental `490ms` | Meets `<500ms` 1-file incremental target; `get_callers` p95 `95ms`, `find_dead_code` p95 `78ms` |

Measured on Apple M4 Pro (`darwin/arm64`, `CGO_ENABLED=0`, `github.com/ncruces/go-sqlite3` v0.35.6, WAL + 32 MiB page cache, 10 query iterations per tool, OS memory via `/usr/bin/time -l`):

| Tier & Input | Files / Nodes / Edges | Cold Index | 1-File Incremental | Peak Memory / Max RSS |
| --- | --- | --- | --- | --- |
| Tier 1 (`eshu/go/internal/storage`) | `4,920` / `33,645` / `139,902` | `6.81s` (`6,809ms`) | `360ms` (`1` affected file) | `109.5 MiB` footprint / `153.8 MiB` RSS (`0.8 MiB` Go heap) |
| Tier 2 (full `eshu` repo) | `18,586` / `122,066` / `502,882` | `40.32s` (`40,317ms`) | `1,197ms` (`1` affected file; no-op `441ms`) | `146.7 MiB` footprint / `217.1 MiB` RSS |

MCP `tools/call` latency and wire payload (`shape=structured`, `compact=true` vs `shape=dual`; token counts are `bytes / 4` estimates):

| Tool | Tier-1 p95 | Tier-2 p95 | Tier-2 `structured` bytes (est. tokens) | Tier-2 `dual` bytes |
| --- | --- | --- | --- | --- |
| `get_repo_map` | `510ms` | `1,646ms` | `5,688` (`~1,422`) | `12,021` |
| `find_symbol` (`IndexWorktree`) | `135ms` | `251ms` | `1,088` (`~272`) | `2,322` |
| `get_callers` (depth 3) | `157ms` | `338ms` | `14,105` (`~3,526`) | `29,464` |
| `find_dead_code` (`limit=25`) | `144ms` | `183ms` | `13,923` (`~3,480`) | `29,151` |
| `detect_changes` (20-file `HEAD~1` diff, budget-trimmed) | — | `2,515ms` | `65,369` (`budget_cut=true`, `<= 64 KiB` cap) | `63,513` |

Historical note: these measurements were collected against the temporary
in-tree stdio MCP prototype before local SQLite MCP serving retired to the
standalone `eshu-mcp` repository (`eshu-mcp --local-sqlite --transport stdio`).
Reproduce local SQLite indexing directly with `eshu local index --worktree .`
and stdio MCP tool timings against `eshu-mcp`.

- **`eshu mcp start` owner default:** Selects `local_authoritative` when starting an ephemeral owner (so graph-backed MCP queries work immediately; `eshu index` keeps `local_lightweight`).
- **`make prove` common-path budget:** For `scripts/dev/prove.sh` (Ifá contract-layer test, hermetic determinism/dead-letter mirrors, `ifa coverage` reconcile — excluding Layer 2 Docker matrix), measured `4s` x3 on Apple Silicon with warm Go cache (`max * 1.25`, operator-gated warning): the `make prove` credential-free common path stays under `5s`.
- **Compose semantic-search default:** API, MCP, and reducer default to `ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER=auto_hash` (deterministic no-network `local-hash-v1` vectors when no governed provider profile is configured; yields to one governed profile if configured; bootstrap/ingester make no provider calls).

## Incremental Indexing v2 (`O(changed files)`)

Single-file edits and single-file pull-request merges stay proportional to
changed files rather than repository size across three paths:

- **Local filesystem mode:** `collector/repo/git/fsmanifest` stores a per-repo
  stat-first manifest (`<ReposDir>/.eshu-fs-manifest.v2/<repo-key>.json`),
  updates managed copies in place, skips unchanged repositories via a clean-git
  or stat-first fast path, and pairs with `collector/repo/git/prescancache`
  (`<ReposDir>/.eshu-prescan-cache/<repo-key>.json`) to re-scan only changed
  files and affected Go packages.
- **Webhook and hosted Git deltas:** Remote sync diffs `activeCommit..newRef`
  (`delta_incremental: true`) and re-roots to a full snapshot at 32 hops
  (`delta_chain_depth_exceeded`) or when a metadata-only diff from the base full
  reaches 50% of base files (`delta_exceeds_base_half`).
- **Steady-state projector fast path:** For pending deltas over a live active
  prior generation, `FactStore.LoadProjectionFacts` verifies chain metadata
  without scanning base `fact_records` rows and projects only touched files and
  entities, falling back to full chain union when Helm or Flux cross-file
  canonical rules apply.

Micro-benchmark envelopes measured at HEAD on `linux/arm64` (16 cores,
`-benchtime=500ms`):

| Benchmark | Full / Union path | Incremental / Fast path |
| --- | --- | --- |
| `BenchmarkFilesystemIncrementalSingleFileEdit` (200-file repo, 1-file edit) | `112.5 ms/op`, `201` parsed & prescanned files, `20.9 MB/op` | `9.79 ms/op`, `1` parsed & prescanned file, `2.14 MB/op` |
| `BenchmarkFactStoreLoadProjectionFactsUnion` vs `BenchmarkFactStoreLoadProjectionFactsFastPath` (2,000-file base, fake queryer) | `3.98 ms/op`, `8.42 MB/op`, `74,642 allocs/op` | `10.3 us/op`, `10.1 KB/op`, `152 allocs/op` |
| `BenchmarkBuildMaterializationDeltaFastPathVsUnion` (2,000-file base vs 1 changed file) | `4.60 ms/op`, `13.9 MB/op`, `32,310 allocs/op` | `4.58 us/op`, `4.14 KB/op`, `49 allocs/op` |

Reproduce from `go/`:

```bash
go test -run='^$' -bench='^BenchmarkFilesystemIncrementalSingleFileEdit$' -benchmem ./internal/collector/repo/git
go test -run='^$' -bench='^Benchmark(FactStoreLoadProjectionFactsUnion|FactStoreLoadProjectionFactsFastPath)$' -benchmem ./internal/storage/postgres
go test -run='^$' -bench='^BenchmarkBuildMaterializationDeltaFastPathVsUnion$' -benchmem ./internal/projector/canonical
```

## Scale-Lab SLO Contract (`runtime_no_regression`)

Governing default rule: **same-shape performance must not regress by more than 10 percent or 60 seconds without a tracked owner-approved exception and follow-up issue.** (Note: `reducer_drain_seconds` is further governed by the stricter Projection-Tail Backlog Target in [Reducer Claim-Latency Gate](reducer-claim-latency-gate.md), which stops on *either* >10% *or* >60s.) Never cite schema fixture `specs/scale-benchmark-artifact.sample.json` as measured evidence.

| Metric | Stage | Target | Enforcement | Evidence / Notes |
| --- | --- | --- | --- | --- |
| `fact_rows_per_second` | ingestion | Nonzero, within 10% of same-shape baseline | operator-gated | No committed baseline yet (do not divide fact count by projection wall-clock). |
| `queue_claim_latency_p95_ms` | queue | p95 within 10% of same-shape baseline | operator-gated | No committed baseline yet. |
| `reducer_drain_seconds` | reducer | Spec: within 10% or 60 s; projection-tail contract governs | operator-gated | No committed baseline yet. |
| `graph_write_p95_ms` | graph | p95 within 10% of same-backend baseline | operator-gated | No committed baseline yet. |
| `api_p95_ms` / `mcp_p95_ms` | api / mcp | Within per-capability/tool budgets, bounded | operator-gated | `specs/capability-matrix.v1.yaml`. |
| `retry_count` / `dead_letter_count` | queue | **Zero** unexpected retries and **Zero** dead letters | operator-gated | Spec absolute (`queue_terminal_state`). |
| `memory_high_water_mb` | runtime | Within profile budget per measured runtime | operator-gated | No committed budget yet. |
| `correlation_fanout_candidates_p95` | correlation | p95 within fixture budget, no fabricated links | operator-gated | No committed budget yet. |
| `graph_query_plan_regression_count` | graph | **Zero** accepted regressions | hermetic gate | `go/internal/queryplan` validator in CI. |
| `graph_rebuild_seconds` | recovery | Within 10% of accepted same-corpus baseline (no absolute target) | operator-gated | Measured on Compose fixture corpus (`scripts/verify-graph-rebuild-from-facts.sh`; see below). |

### Graph Rebuild from Facts (`graph_rebuild_seconds`)

Measured from `POST /api/v0/admin/recover-generations` (`all_scopes: true`) until both `fact_work_items` and `shared_projection_intents` reach clean terminal state (wipe and schema reapply sit outside the timer). On the 1.4 MB Compose fixture corpus (`tests/fixtures/ecosystems`, 67 scopes, 3,866 facts, Apple M4 Pro), the single full-drain measurement including the shared edge backlog was `341 s` (work queue alone 20-25 s). Fleet-wide canonical quiescence converged all 116 `CALLS`, 8 `CORRELATES_DEPLOYABLE_UNIT`, 4 `HANDLES_ROUTE`, and 4 `RUNS_IN` edges across clean and interrupted runs (`EXTENDS_BASE` and workload-instance deployment identities remained differing).

Recorded decision: the fixture-scale number is all this metric carries. Reason: a bound needs repeated runs on one fixed definition at scale-lab size, and that measurement is a scale-lab task, not something a fixture corpus on a developer laptop can answer. A future scale-lab-slot measurement published from that environment replaces this paragraph; until then, do not read the 341 s single sample as a bound.

Named 896-repo git Tier-4 reference phases (pipelined — do not sum): bootstrap projection complete `1,245 s`, deferred relationship backfill `882 s`, parse stage total `~675 s`.

Other lockstep-bound budget surfaces: [Reducer Claim-Latency Gate](reducer-claim-latency-gate.md), [Hybrid Retrieval Production Gate](hybrid-retrieval-production-gate.md), [Demo TTFA Benchmark](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/demo-ttfa-benchmark.md), and [First Five Minutes Benchmark](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/first-five-minutes-benchmark.md).

## Dogfood Tiers and Evidence Rules

- **Tiers:** `0` synthetic fixtures; `1` active repo (<5K files / 50K entities); `2` large repo (<25K files / 300K entities); `3` stress repo (>25K files / 300K entities); `4` multi-repo corpus.
- **Rules:** Apply schema before indexing; record collector complete, projection/bootstrap complete, and queue-zero separately; walk the proof ladder in order; treat timeouts as symptoms (never ship serialization/batch-size-1 as a permanent perf fix); record `Performance Evidence:` / `Benchmark Evidence:` / `No-Regression Evidence:` and `Observability Evidence:` / `No-Observability-Change:` in the PR description (never committed ephemeral files).

## Next-Phase Scale Envelope

Promote across `local/dev` -> `hosted-small` -> `hosted-growth` only with matching runtime proof:

- **Reducer conflict domains & partition keys:** Safe whole-scope domains (`code_graph`, source-local gates, readiness-gated cloud relationships, retention) and file-partitioned `CALLS` (`partition_hash` indexed selection) keep correctness first. High-cardinality shared edge domains (`inheritance_edges` -> child file, `sql_relationships` -> source file, `rationale_edges` -> target file; `documentation_edges` requires `scope_id`-vs-`repo_id` retract alignment first) require the `UpsertIntents` pipeline with invariant: **emit partition-key dimension == delta retract anchor**. Scope-wide cloud/IAM/K8s resource relationship and posture domains stay on whole-scope `resource_scope` until partition-filtered proof lands.
- **`fact_records` 8-family LIST partitioning (migration 524):** Fixed 8 leaves (`code`, `documentation`, `cloud_infra`, `identity_secrets`, `kubernetes_runtime`, `supply_chain`, `operations`, `reducer_derived`, no `DEFAULT`), composite `PRIMARY KEY (domain_family, fact_id)`, 6 parent + 48 leaf extended statistics (run `ANALYZE fact_records` post-cutover). Hot readers must carry explicit `domain_family` predicates for pruning; post-soak cleanup (migration 531) removed shadow/rollback artifacts.
- **Queue claim-path scaling:** Exclusive table locks replaced by ordered per-scope `FOR NO KEY UPDATE` + scope advisory fences; `fact_work_item_leases` dropped (migration 529); `Claim` delegates to `ClaimBatch`; funnel census (`ESHU_REDUCER_BATCH_CLAIM_FUNNEL_ENABLED`, default `false`) moved to async gauge snapshots; single-scan `active_reducer_work` + single-window `reps_ranked` cut 10K-row warm median claim latency to `~31 ms`. Physical hot/cold split (`fact_work_items_history`) remains deferred.
- **4+1 stateless reducer lanes & `*maintgate.Gate`:** Four stateless worker lanes (`ESHU_REDUCER_MAINTENANCE_ENABLED=false`) plus one maintenance lane (`ESHU_REDUCER_WORKERS=0`, `ESHU_REDUCER_MAINTENANCE_ENABLED=true`; see [Service Runtimes](../deployment/service-runtimes.md#resolution-engine-lane-topology-41)), coordinated via `*maintgate.Gate` (`MaxConcurrent=2`, replica `replay_lag > 60s` pause, index-build pause, `60s` statement timeout; `eshu_dp_reducer_maintenance_gate_pauses_total`).
- **Search term-skew & standby separation:** 64-leaf hash-partitioned `eshu_search_index_terms` uses symmetric code+prose stopword filtering preserving domain/security tokens and `MaxBodyTerms = 128` (keeping `Title`/`Path`/`Labels` uncapped), plus opt-in online `REINDEX INDEX CONCURRENTLY` (`ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_ENABLED`, >= 4 GiB PK, >= 8 KiB/row, 24h cooldown). API/MCP standby routing and reducer `ESHU_POSTGRES_READ_ROUTING=lsn-fenced` isolate heavy reads ([PostgreSQL Read Routing](postgres-operations.md#postgresql-read-routing)).
- **Collector fairness & backpressure:** `FamilyFairnessScheduler`, `MultiSourceCollectorHost`, `Retry-After` propagation, and metrics `eshu_dp_workflow_claim_lease_age_seconds`, `eshu_dp_workflow_claim_retries_total`, `eshu_dp_workflow_claim_provider_throttle_total`, and `eshu_dp_workflow_family_queue_depth`.

## Manual Gates and Open Evidence

```bash
ESHU_LOCAL_AUTHORITATIVE_PERF=true go test -tags nolocalllm ./cmd/eshu -run TestLocalAuthoritativeStartupEnvelope -count=1 -v
ESHU_LOCAL_AUTHORITATIVE_PERF=true go test -tags nolocalllm ./cmd/eshu -run TestLocalAuthoritativeCallChainSyntheticEnvelope -count=1 -v
ESHU_LOCAL_AUTHORITATIVE_PERF=true go test -tags nolocalllm ./cmd/eshu -run TestLocalAuthoritativeTransitiveCallersSyntheticEnvelope -count=1 -v
ESHU_LOCAL_AUTHORITATIVE_PERF=true go test -tags nolocalllm ./cmd/eshu -run TestLocalAuthoritativeDeadCodeSyntheticEnvelope -count=1 -v
```

Open targets pending accepted perf gates: active-repo dead-code scan, `50K`-fact reducer bulk write throughput, host+graph memory budgets, active-repo transitive-caller/call-chain latency, and full-corpus `local_authoritative` queue-zero drain.

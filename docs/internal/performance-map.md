# Performance Map

The performance engineer's index. Load this and you know **where everything
is** — the metrics, the tuning knobs, the proof harnesses — without hunting.

This map is a **pointer index, not a fact sheet.** It names the sources of
truth and the knobs; the exact metric names, knob values, and thresholds live
in the linked docs and code so this file cannot go stale. When a number
matters, read it from the cited source — never trust a copy.

Used by the `perf-eshu` agent. The discipline is always
the same: **define comparable metric boundaries → measure → locate → prove one
hypothesis with the cheapest shim → tune one knob → re-measure → prove no
regression.** Accuracy, performance, concurrency — in that order. The binding
workflow is the `eshu-performance-rigor` skill.

## Pipeline → owning packages → where time goes

Flow: `sync → discover → parse → emit facts → enqueue → reducer → projection →
query`. Ownership table: `docs/public/reference/source-layout.md`.
The performance-critical stages:

| Stage | Owning package(s) under `go/internal/` | Watch (metric family) |
| --- | --- | --- |
| parse | `parser/<lang>/` | fact emit duration, per-language counts |
| emit facts | `go/internal/collector/repo/git/source_processing.go` | `*_facts_*_total`, fact emit duration |
| enqueue / claim | `projector/`, `storage/postgres` queue | queue depth, queue wait, oldest age |
| reducer | `reducer/` | reducer run duration, queue wait |
| shared projection | `reducer/intents/shared/worker/telemetry.go` | intent wait, processing/step seconds |
| graph write | `storage/cypher/` | canonical/phase duration, backpressure, batch size, deadlock retries |
| query / read | `query/`, `mcp/` | API request duration (p95/p99), errors |

## Telemetry: the metric index

**Sources of truth — read these, do not memorize metric names:**

- `docs/internal/observability/telemetry-coverage.md` — the X1 contract: a
  machine-parseable `stage | file:line | metric | category` table. This is the
  authoritative stage→metric map.
- `go/internal/telemetry/instruments.go` — every `eshu_dp_*` definition and the
  histogram bucket boundaries.
- `go/internal/telemetry/contract.go` (+ `contract_*.go`) — span names, log
  keys, dimensions (closed label sets — watch cardinality).
- `docs/public/reference/telemetry/index.md` — operator interpretation (queue
  age = freshness, not completion; signal order metrics → logs → traces).

Perf-critical metric **families** (exact names in the X1 doc): `*_duration_seconds`
histograms (latency), `*_total` counters (throughput), queue depth / wait /
oldest-age, graph-write backpressure, batch sizes, deadlock retries, and the
generation-liveness / active-generations gauges.

**Dashboard:** `docs/public/observability/dashboards/eshu-operator-overview.json`
(regenerate via `scripts/generate-operator-dashboard.sh` +
`scripts/lib/operator-dashboard-*.sh`). The headline "is Eshu healthy?" signal
is stuck-generation age — the 3 AM alarm.

## The tuning stack — what to turn, where the knobs live

Neo4j is the canonical graph backend; NornicDB is secondary and not supported
for deployment (see `AGENTS.md` and
`docs/internal/design/7331-neo4j-primary-graph-backend-decision.md`).

- **NornicDB knobs (secondary / unsupported for deployment)** → `docs/public/reference/nornicdb-tuning.md`. The knobs
  (values in the doc): `ESHU_CANONICAL_WRITE_TIMEOUT`,
  `ESHU_NORNICDB_PHASE_GROUP_STATEMENTS`,
  `ESHU_NORNICDB_FILE_PHASE_GROUP_STATEMENTS`, `ESHU_NORNICDB_FILE_BATCH_SIZE`,
  `ESHU_NORNICDB_STRUCTURAL_EDGE_PHASE_GROUP_STATEMENTS`,
  `ESHU_NORNICDB_ENTITY_PHASE_CONCURRENCY`, plus per-entity-label phase-group
  caps and batch sizes. Pitfalls (constraint recreation on a live store,
  concurrent MERGE at commit-time uniqueness) →
  `docs/public/reference/nornicdb-pitfalls.md`. Runtime mode (embedded vs
  process) → `docs/public/reference/graph-backend-installation.md`.
- **Cypher (both backends)** → `docs/public/reference/cypher-performance.md`:
  hot-path eligibility, selectivity, index/constraint presence, batch + deadline
  budgets, and the proof ladder. Query-plan guardrail:
  `go/internal/queryplan/validator.go` + the fixture
  `go/internal/queryplan/testdata/hot-cypher.yaml`. Skill: `cypher-query-rigor`.
- **Postgres** → `docs/public/reference/postgres-tuning.md`: pool knobs,
  queue/table/index diagnostics, autovacuum signals, and proof evidence for
  `storage/postgres`. Owning package: `go/internal/storage/postgres` (+ its
  `README.md`); design inventory:
  #1286.
- **Performance doctrine** → skill `eshu-performance-rigor`: theory-first proof,
  exactness/concurrency, built-binary and corpus ladder, remote preflight,
  comparable operator-local manifests, metric boundaries, and honest target
  classification.
- **Diagnostic doctrine** → skill `eshu-diagnostic-rigor`: attribution,
  instrumentation, "queue wait ≠ need more concurrency", conflict-domain
  correctness, and NornicDB query-shape sensitivity. Concurrency surfaces →
  `concurrency-deadlock-rigor`.

## Proof harnesses — prove it, no regression

| Harness | Asserts | Run |
| --- | --- | --- |
| `scripts/verify-performance-evidence.sh` | Hot-path file changes carry a `Performance`/`Benchmark`/`No-Regression Evidence:` marker + an observability marker in the PR description (CI gate). | `ESHU_PERFORMANCE_EVIDENCE_BASE=origin/main bash scripts/verify-performance-evidence.sh --pr-body <pr-body-file>` |
| `scripts/verify-query-plan-regression.sh` | Hot Cypher fixture obeys the canonical Neo4j graph schema and query-plan contract (no unbounded traversals, unlabeled anchors, unordered pagination). | `cd go && go test ./internal/queryplan -count=1` |
| `scripts/verify-scale-corpus-suite.sh` | The scale-lab corpus contract (`specs/scale-lab-corpus.v1.yaml`): slots, domains, and the metric set. | `bash scripts/verify-scale-corpus-suite.sh --spec specs/scale-lab-corpus.v1.yaml` |
| `scripts/verify-scale-benchmark-artifact.sh` | A benchmark result JSON (`specs/scale-benchmark-artifact.v1.yaml`): schema, before/after, backend matrix, privacy. | `bash scripts/verify-scale-benchmark-artifact.sh --spec specs/scale-benchmark-artifact.v1.yaml --artifact <file>` |

**Go benchmarks** (start here for materialization hot spots):
`go/internal/reducer/*_bench_test.go`,
`go/internal/collector/repo/git/snapshot_delta_bench_test.go`.

## Evidence rules (binding)

Performance work MUST have **before/after measurements on the same backend**,
using the same metric boundaries, corpus, topology, storage state, and runtime
profile. Record the measured CPU, memory, storage, OS, and container limits.
Name the human machine profile too, such as the EC2 instance type and RAM tier
or the MacBook Pro RAM tier.
Capture configured Compose replicas and resource limits as comparison inputs,
then report phase-tagged per-service peak CPU, memory, block I/O, restarts, OOM
state, and host pressure as outcomes. A single final `docker stats` snapshot is
not representative.
Absolute targets apply only to their named reference profile; different or
smaller contributor machines can prove same-machine relative improvements but
must not be classified as regressions for missing the reference duration. Name
the baseline, render seconds plus human durations, and carry a
`Performance`/`No-Regression Evidence:` marker plus an observability marker —
`verify-performance-evidence.sh` enforces this in CI for hot-path changes.
Never claim a speedup without pasted numbers. Never "optimize" code not yet
proven correct. Never serialize to hide a concurrency defect — partition by
conflict key or make the write idempotent.

## Known gaps (honest — these are where you propose new docs)

1. **No committed accepted scale-benchmark artifact** — the SLO contract is
    published (`docs/public/reference/performance-slo-contract.md`), but six
    metrics still have no committed baseline or budget to measure against,
    because no accepted `scale-benchmark-artifact` run is committed. They do
    not all carry the same kind of bar:

    - fact rows/sec, queue-claim p95, and graph-write p95 are
      baseline-relative at "within 10 percent" of an accepted same-shape
      baseline, with no seconds clause.
    - reducer drain is baseline-relative at "within 10 percent or 60 seconds,
      whichever is larger", and the stricter projection-tail band governs it
      in practice.
    - memory high-water and correlation-fanout p95 are budget-relative
      ("within profile budget", "within accepted fixture budget") and have no
      percent-delta concept at all.

    Absolute per-slot targets land when the #3171 harness produces and commits
    an accepted artifact, for the nine metrics its contract covers.
    Correlation fanout is not one of them and needs that contract extended
    first.

## Operator-only

Remote full-corpus validation is a **user-local** skill (`eshu-remote-validation`),
not committed to this repo — the user authorizes it and supplies local
configuration. In-repo, use the proof harnesses above; do not assume a remote
host, key, checkout, or corpus path is available to a committed agent. The
operator-local workflow owns accepted baseline state, manifest scaffolding and
comparison, stall snapshots, and label-scoped retention/cleanup; none of that
machine-specific state belongs in this repository.

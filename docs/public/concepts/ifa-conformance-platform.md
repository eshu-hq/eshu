<!-- docs-catalog
title: The Ifá Conformance Platform
description: Explains how Eshu proves accuracy, performance, and concurrency — the proof landscape, Odù scenarios, Ifá's four layers, and CI scale limits.
type: concept
audience: practitioner, maintainer
entrypoint: true
landing: false
-->

# The Ifá conformance platform and how Eshu proves itself

Eshu's first engineering rule is blunt: a wrong graph is a product failure, a
slow correct answer is fixable, and a correct fast answer that breaks under
concurrent load is not done. Every proof system in the repository enforces
that fixed order — **accuracy, then performance, then concurrency** — before a
change ships.

Serialization (dropping worker counts or batching writes down to size 1) is
never an acceptable substitute for fixing a race. Each proof system owns a
distinct failure mode and shares the same production seams instead of parallel
test doubles.

## The proof landscape

Four connected systems back every Eshu change:

- **Ifá** is the conformance platform: one recorded or synthetic scenario (an
  *Odù*) pushed through contract checks, a worker-count matrix, load and
  saturation, and injected faults.
- **The golden-corpus gate (B-7/B-12)** proves projected truth. A cassette is a
  recorded or synthetically generated stream of `facts.Envelope` values
  replayed through the production `cassette.Source` seam — no network call, no
  credentials, byte-identical every run. The golden corpus is a fixed
  20-repository cassette set plus a committed snapshot
  (`testdata/golden/e2e-20repo-snapshot.json`) naming expected node/edge counts
  and required correlations; B-7 drives the cassettes through the real pipeline
  and asserts the graph, HTTP API, MCP surface, and pinned playbooks agree.
- **perfcontract** binds every published performance claim in docs to the code
  that measures it (`hermetic_gate` runs on every CI pass; `operator_gated`
  requires controlled hardware).
- **Telemetry coverage and security lanes** verify every metric, span, and
  pipeline stage against documented contracts alongside `gosec`,
  `govulncheck`, and Trivy.

### One door: `make prove` and `make pre-pr`

Two commands driven by the shared gate registry (`specs/ci-gates.v1.yaml`) let
contributors run the exact checks their diff requires before pushing:

- `make pre-pr` selects and runs the credential-free CI gates for your changed
  paths (formatting, lint, build, targeted race lane, and mapped exactness
  gates).
- `make prove` runs Ifá's credential-free mirror: contract-layer tests,
  hermetic structural mirrors for Docker-backed determinism matrices, coverage
  reconcile, and the real Docker matrix when Docker is present and selected.

CI remains authoritative and re-checks every gate, including Docker-backed
matrices a laptop without Docker cannot run locally.

## Odù: one scenario, expectations derived

An *Odù* is one conformance case: a set of `facts.Envelope` inputs loaded from
a recorded v1 cassette or produced by a synthetic generator. Expectations are
never hand-authored; the platform derives them from:

- `specs/fact-kind-registry.v1.yaml` (fact kinds with payload schemas and
  query-truth bindings),
- the B-12 golden snapshot (required correlations narrow enough to form a
  distinct Ifá surface), and
- the replay-coverage manifest (read surfaces with an existing proof).

The same fixture flows unchanged through all four Ifá layers.

## The four Ifá layers

```mermaid
flowchart TD
    A[Odù: one conformance case] --> B[Canonicalize: shared canonicalizer]
    B --> C[Contract layer -- accuracy]
    B --> D[Determinism under load -- concurrency]
    B --> E[Load and saturation -- perf + concurrency]
    B --> F[Fault injection -- concurrency]
    C --> G[Six hermetic CI gates, blocking]
    D --> G
    E --> G
    F --> G
```

- **Contract layer (accuracy)**: Validates an Odù against the payload schema,
  typed struct round-trip, and graph evidence discovered by the production
  correlation extractor.
- **Determinism under load (concurrency)**: Replays the same Odù through the
  real reducer and graph pipeline at worker counts N ∈ {1, 2, 4} against fresh
  Postgres and graph backends, asserting byte-identical canonicalized graphs.
  Also drives a disjoint multi-scope synthetic cassette (proven
  worker-sensitive by a build-tag-gated counter) and a schema-major-mutated Odù
  that must dead-letter the identical durable set across every N.
- **Load and saturation (performance + concurrency)**: Amplifies one Odù across
  disjoint synthetic scopes in a named scale-lab slot and asserts perfcontract
  thresholds. The saturation half oversubscribes the graph-write permit pool
  and asserts that backpressure engages, work retries without spurious dead
  letters, and the queue drains once pressure releases.
- **Fault injection (concurrency)**: Proves lease-expiry reclaim, retry with
  backoff, and idempotent replay converge together. Across 134 cells; the other 133
  are sharded across 15 CI jobs (the fault-free baseline repeated per shard, so
  CI executes 148 cell runs for the 134-cell matrix), each live-reducer run
  injects a fault — mid-claim worker kill, forced lease expiry, transient
  graph-write failure, backend restart mid-drain, redelivery of a completed
  unit, plus per-family variants — and must converge to the identical
  fault-free canonical graph with zero durable dead letters (except the
  delta-retract cell, which asserts an exact changed edge set).

## Odù and cassettes

Ifá reuses `cassette.Source` deliberately instead of inventing a second format:

- Determinism replays one unchanged cassette across N ∈ {1, 2, 4}.
- `ifa mutate-cassette` deterministically clones and corrupts facts (missing
  required field or unsupported schema major) for failure-path testing.
- `odu:demo-org-roundtrip` is seeded from the synthetic GCP generator
  (`go/internal/synth/gcp`).

**Cassette privacy**: Recorded cassettes stay maintainer-private for real
provider parity checks because key-name redaction cannot sanitize every
provider shape. Shareable public corpora use seeded synthetic generators
(`synth/gcp`) that emit byte-identical schema-valid payloads with zero real
data.

## Honesty about scale

Only the `smoke` and `small` scale-lab slots are hermetic and run on every CI
pass. `medium`, `large`, and `pathological` slots are `operator_gated` — they
require controlled hardware and calibrated thresholds rather than a shared CI
runner. See
[Scale slots and the perf contract](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/scale-slots-and-perf-contract.md).

## Why "Ifá"

Following Eshu's Yoruba naming convention (Èṣù, the orisha of crossroads and
messages), Ifá is the Yoruba divination system recognized by UNESCO as
Intangible Cultural Heritage
([UNESCO: Ifa divination system](https://ich.unesco.org/en/RL/ifa-divination-system-00146)).
Its literary corpus has 256 *Odù*, each holding many verses (*ẹsẹ*). Ifá holds
Eshu's conformance cases, and each *Odù* bundles many derived expectations
from one input set.

## Where to go next

- [CI gates reference](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/registry.md) — generated from `specs/ci-gates.v1.yaml`.
- [Ifá CLI reference](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/ifa-cli.md) — the seven `ifa` verbs and flags.
- [Scale slots and the perf contract](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/scale-slots-and-perf-contract.md).
- [Local testing reference](../reference/local-testing.md).
- Maintainer guides:
  [`run-the-proof-suite.md`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/run-the-proof-suite.md),
  [`add-an-odu.md`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/add-an-odu.md),
  [`debug-a-failing-gate.md`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/debug-a-failing-gate.md),
  and [`prove-a-change.md`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/prove-a-change.md).

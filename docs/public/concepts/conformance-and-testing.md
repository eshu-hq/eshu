<!-- docs-catalog
title: Conformance & Testing
description: Explains how Eshu proves accuracy, performance, and concurrency across its five-layer polyrepo testing pyramid, fixture packs, and CI scale limits.
type: concept
audience: practitioner, maintainer
entrypoint: true
landing: false
-->

# Conformance & Testing

Eshu's first engineering rule is blunt: a wrong graph is a product failure, a
slow correct answer is fixable, and a correct fast answer that breaks under
concurrent load is not done. Every proof layer in the repository enforces that
fixed order — **accuracy, then performance, then concurrency** — before a
change ships.

Serialization (dropping worker counts or batching writes down to size 1) is
never an acceptable substitute for fixing a race. Each testing layer owns a
distinct failure mode and runs through the same production seams instead of
parallel test doubles.

## The proof landscape

Eshu ships as a polyrepo ecosystem: core data-plane services live in this
repository, shared schemas and conformance helpers live in `eshu-sdk`, and
collectors, parsers, API, MCP, and CLI services live in their own repositories.
Testing matches that architecture through a **five-layer polyrepo testing
pyramid**:

```mermaid
flowchart TD
    L1["Layer 1: Unit & Contract Tests (in-repo Go tests, factschema, typed decoders)"]
    L2["Layer 2: Collector Producer Conformance (per-collector repo CI via eshu-sdk)"]
    L3["Layer 3: Determinism Matrix & Fault-Injection Conformance (real Postgres + Neo4j)"]
    L4["Layer 4: End-to-End Integration Suite (full pipeline + pinned API, MCP, CLI)"]
    L5["Layer 5: Scale, Performance Contracts & Operational Signals (perfcontract, telemetry, security)"]
    L1 --> L2
    L2 --> L3
    L3 --> L4
    L4 --> L5
```

- **Layer 1: Unit & Contract Tests** prove local correctness and wire
  compatibility fast and credential-free.
- **Layer 2: Collector Producer Conformance** runs inside each standalone
  `eshu-collector-*` repository so every collector proves its own binary and
  emitted fixtures directly.
- **Layer 3: Determinism Matrix & Fault-Injection Conformance** proves
  worker-count invariance, durable dead-letter determinism, backpressure, and
  crash/retry recovery against real Postgres and Neo4j stacks.
- **Layer 4: End-to-End Integration Suite** drives the assembled pipeline from
  source fixtures through Postgres, Neo4j, API, MCP, and CLI against a
  committed expected snapshot.
- **Layer 5: Scale, Performance Contracts & Operational Signals** binds
  published performance targets, telemetry contracts, and security scanners to
  executable CI gates.

### One door: `make prove` and `make pre-pr`

Two commands driven by the shared gate registry (`specs/ci-gates.v1.yaml`) let
contributors run the exact checks their diff requires before pushing:

- `make pre-pr` selects and runs the credential-free CI gates for your changed
  paths (formatting, lint, build, targeted race lane, and mapped exactness
  gates).
- `make prove` runs the Conformance Suite's credential-free local mirror:
  contract-layer tests, hermetic structural mirrors for Docker-backed
  determinism matrices, coverage reconciliation, and the real Docker matrix
  when Docker is available and selected.

CI remains authoritative and re-checks every gate, including Docker-backed
matrices a laptop without Docker cannot run locally.

## The five testing layers

### Layer 1: Unit & Contract Tests

Every package in core carries focused Go unit and race tests alongside strict
contract gates:

- **Fact payload schemas (`eshu-sdk/factschema`)**: every emitted fact kind is
  validated against its versioned payload schema and typed struct round-trip.
- **Typed decoders & boundary checks**: parsers, relationship extractors,
  reducers, and graph writers prove positive, negative, and ambiguous cases
  without fabricating missing links.
- **Derived conformance expectations**: scenario expectations are derived from
  `specs/fact-kind-registry.v1.yaml`, the expected end-to-end snapshot, and the
  replay-coverage manifest rather than hand-authored assertions.

### Layer 2: Collector Producer Conformance

Each standalone `eshu-collector-*` repository owns and tests its own collector
binary in its own CI workflow against pinned `eshu-sdk/collector/conformance`
and `eshu-sdk/factschema/fixturepack` contracts.

Core never pretends to test live external collector binaries through stale
static JSON copies. Producer repositories validate envelope structure,
required identity fields, pagination/retry behavior, and schema-valid fixture
packs at the source; core consumes those curated or producer-verified fixture
packs to test downstream reduction, projection, and query truth.

### Layer 3: Determinism Matrix & Fault-Injection Conformance

This layer exercises real concurrency and failure recovery against fresh
Postgres and Neo4j instances using production seams:

- **Worker-count determinism**: replays the same scenario through the real
  reducer and graph pipeline at worker counts N in {1, 2, 4} and asserts
  byte-identical canonicalized graphs. A disjoint multi-scope synthetic
  scenario (proven worker-sensitive by a build-tag-gated counter) and a
  schema-major-mutated scenario prove identical durable dead-letter sets across
  every N.
- **Permit-pool saturation & backpressure**: oversubscribes the graph-write
  permit pool and asserts that backpressure engages, work retries without
  spurious dead letters, and the queue drains once pressure releases.
- **Fault injection**: proves lease-expiry reclaim, retry with backoff, and
  idempotent replay converge together. Across 134 cells; the other 133 are
  sharded across 15 CI jobs (the fault-free baseline repeated per shard, so CI
  executes 148 cell runs for the 134-cell matrix), each live-reducer run
  injects a fault — mid-claim worker kill, forced lease expiry, transient
  graph-write failure, backend restart mid-drain, redelivery of a completed
  unit, and per-family variants — and must converge to the identical
  fault-free canonical graph with zero durable dead letters (except the
  delta-retraction cell, which asserts an exact changed edge set).

### Layer 4: End-to-End Integration Suite

The End-to-End Integration Suite (`scripts/verify-golden-corpus-gate.sh`) runs
the full assembled pipeline — Postgres, Neo4j, `bootstrap-index`, ingester,
reducer, pinned HTTP API, pinned MCP server, and CLI — over the representative
multi-repository fixture corpus and recorded/synthetic fixture collectors.

It diffs live queue drains, materialized graph truth, required cross-repo
correlations, HTTP API responses, MCP tool readbacks, and CLI outputs against
the committed expected end-to-end snapshot
(`testdata/golden/e2e-20repo-snapshot.json`). Unit tests can pass while the
assembled pipeline breaks; this layer catches integration regressions across
every service boundary.

### Layer 5: Scale, Performance Contracts & Operational Signals

- **Performance contracts (`perfcontract`)**: binds every published performance
  claim in documentation to the code that measures it. Hermetic `smoke` and
  `small` scale-lab slots run on every CI pass alongside Go micro-benchmarks
  and per-handler latency budgets; `medium`, `large`, and `pathological` slots
  are `operator_gated` and require controlled hardware with calibrated
  thresholds rather than shared CI runners.
- **Telemetry coverage**: verifies that every registered metric, span, log
  contract, and pipeline stage stays aligned with operator dashboards and
  reference documentation.
- **Security scans**: runs `gosec`, `govulncheck`, and Trivy on pull requests
  and release paths.

## Scenarios and cassettes

A conformance scenario (or fixture pack) is a deterministic stream of
`facts.Envelope` values loaded from a v1 cassette or produced by a seeded
synthetic generator and replayed through the production `cassette.Source`
seam — no network call, no cloud credentials, byte-identical on every run:

- **Determinism replay** drives one unchanged cassette across worker counts
  N in {1, 2, 4}.
- **Failure-path mutation** deterministically clones and corrupts facts
  (missing required fields or unsupported schema majors) without modifying the
  source cassette.
- **Public synthetic corpora** use seeded generators (`go/tools/internal/synth/gcp`)
  that emit byte-identical, schema-valid payloads with zero real provider data.

**Cassette privacy**: Recorded cassettes from real providers stay
maintainer-private for parity checks because key-name redaction cannot sanitize
every provider shape. Shareable public fixture packs always use seeded
synthetic generators or sanitized fixture repositories.

## Where to go next

- [Local testing reference](../reference/local-testing.md) — local commands,
  Compose environment, and verification entry points.
- [End-to-End Integration Suite reference](../reference/local-testing/golden-corpus-gate.md) —
  full-pipeline snapshot verification details.
- [Local performance envelope](../reference/local-performance-envelope.md) —
  published local latency targets and scale-lab SLO contract.
- [Proof and validation](../reference/proof-and-validation.md) — generated
  reference and documentation truth checks.
- Maintainer guides in the repository under `docs/internal/testing/` and
  `docs/internal/gates/` cover CI gate definitions, scale slots, scenario
  authoring, and debugging failing gates.

*Historical note: internal conformance binaries and maintainer runbooks retain
the suite's original Yoruba-derived command names for backward compatibility
while public documentation describes each verification layer in plain English.*

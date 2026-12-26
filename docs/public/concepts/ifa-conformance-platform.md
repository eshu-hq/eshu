<!-- docs-catalog
title: The Ifá Conformance Platform
description: Explains what an Odù is, the four proof layers Ifá runs over it, and which scale slots are hermetic versus operator-gated.
type: concept
audience: practitioner, maintainer
entrypoint: true
landing: false
-->

# The Ifá conformance platform

Ifá is Eshu's conformance platform: one recorded or synthetic scenario, pushed
through four layers of proof, using machinery the repo already had. It does
not replace the golden-corpus gate, perfcontract, or record/replay — it binds
them into one contract surface and extends what they cover.

## Odù: one scenario, expectations derived

An *Odù* is one conformance case: a set of `facts.Envelope` inputs, either
loaded from a recorded v1 cassette or produced by a synthetic generator.
Nothing about what an Odù is expected to prove is hand-written. Expectations
are *derived*:

- from the fact-kind registry (`specs/fact-kind-registry.v1.yaml`), which
  fact kinds carry a payload schema and a query-truth binding;
- from the B-12 golden snapshot, which required correlations carry an
  evidence-kind filter narrow enough to be a distinct Ifá surface;
- from the replay-coverage manifest, which read surfaces already have a
  proof.

A contributor never writes "this Odù should produce these three nodes." The
platform computes what an Odù touches and checks whether that surface is
covered, the same discipline the golden-corpus gate already applies to its
own snapshot.

The same fixture flows through every layer below unchanged: the contract
layer validates its payloads and graph evidence, the determinism layer
replays it at different worker counts, the load layer amplifies it across
synthetic scopes, and the fault layer injects failures into its own drive.
One input, four kinds of pressure.

## The four layers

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

**Contract layer** validates an Odù against the payload schema, the round-trip
of its typed struct, and the graph evidence the production correlation
extractor actually discovers from its facts — never a hand-authored
classifier. This is the accuracy axis: does this input produce the graph
truth the registry and the snapshot say it should.

**Determinism under load** replays the same Odù through the real reducer and
graph pipeline at worker counts N ∈ {1, 2, 4}, each against a fresh Postgres
and graph backend, and asserts the canonicalized graph is byte-identical
across every N. A single scope gives the driver one work unit regardless of
worker count, so this layer also drives a disjoint multi-scope synthetic
cassette specifically to make the matrix worker-sensitive — proven by a
build-tag-gated counter that is measured inert on the single-scope fixture and
measured divergent on the multi-scope one. The failure path gets the same
treatment: a schema-major-mutated Odù must dead-letter the identical durable
set across every N.

**Load and saturation** amplifies one Odù across a named scale-lab corpus slot
— disjoint synthetic scopes generated so they can never collide on the same
graph node — and asserts perfcontract thresholds for that slot's class. The
saturation half deliberately drives more writes than the graph-write permit
pool admits and asserts the failure *shape*: backpressure engages, work
retries, nothing dead-letters spuriously, and the queue drains once pressure
releases. This is the permanent regression proof for issue #3560, where an
oversubscribed backend used to dead-letter perfectly recoverable work.

**Fault injection** proves the platform's three recovery mechanisms —
lease-expiry reclaim, retry with backoff, and idempotent replay — actually
converge together, not just in isolation. 134 cells; the other 133
are sharded across 15 CI jobs
(the fault-free baseline repeated in every shard, so CI executes 148
cell runs for the 134-cell matrix), each run against a live reducer
with zero durable dead letters. Most inject
a fault — killing a worker mid-claim, forcing a lease expiry, failing one graph
write then succeeding, restarting the backend mid-drain, redelivering a
completed unit, plus per-family variants of those — and must recover to the
identical fault-free canonical graph. The rest are the fault-free baselines
those cells compare against, and the delta-retract cell, which asserts an exact
edge set instead because generation 2 deliberately changes the graph.

## Odù and cassettes

An Odù's facts are usually cassette-backed: a recorded or synthetically
generated cassette loaded through the production `cassette.Source` seam,
the same seam a live collector feeds. Ifá reuses this deliberately instead
of inventing a second fixture format.

- The determinism driver replays a cassette source at worker counts
  N ∈ {1, 2, 4} through the real reducer and graph pipeline — the cassette
  itself never changes between cells, only the worker count does.
- `ifa mutate-cassette` deterministically corrupts one or more facts of a
  chosen kind (a missing required field, or an unsupported schema major) to
  produce the failure-path matrix's input, always returning a clone and
  never touching the source cassette.
- The typed round-trip Odù (`odu:demo-org-roundtrip`) is seeded entirely from
  a synthetic GCP cassette (`go/internal/synth/gcp`), not a hand-authored
  fixture.

Cassette privacy follows a deliberate split, decided in the platform's design
(`docs/internal/design/4389-ifa-conformance-platform.md`, "Public corpora
without provider access"): a recorded cassette can carry real provider shapes
that key-name-only redaction cannot fully sanitize, so recorded cassettes
stay maintainer-private, used only for parity checks against real providers.
The shareable, public path is synthetic generation — a seeded generator like
`synth/gcp` that emits schema-valid payloads with nothing sensitive to redact
in the first place, byte-identical for the same seed.

## Honesty about scale

Only the smoke and small scale-lab slots are hermetic and run in every CI pass.
Medium, large, and pathological slots are `operator_gated`: they need
consistent hardware and a controlled environment, not a laptop, so they are
not exercised by hermetic CI today. The mechanism that would run them exists;
the calibrated thresholds for running them as a blocking gate do not yet.
[Scale slots and the perf contract](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/scale-slots-and-perf-contract.md)
says exactly which slots run where.

## Why "Ifá"

The name follows the repository's Yoruba naming convention: the product is
named for Èṣù, the orisha of crossroads and messages. Ifá is the Yoruba
divination system, recognized by UNESCO as Intangible Cultural Heritage. Its
literary corpus, the *Odù*, has 256 parts, and each Odù holds many verses,
called *ẹsẹ*. An Ifá priest, the *babaláwo*, reads them.
([UNESCO: Ifa divination system](https://ich.unesco.org/en/RL/ifa-divination-system-00146).)
"Ifá" is also a name of Ọ̀rúnmìlà, the deity of wisdom.

The platform is named Ifá because it is the system that holds the cases. Each
case is an Odù because, like an Odù holding many verses, one case bundles many
expectations derived from its inputs. The name refers to the divination system,
not to Ọ̀rúnmìlà, and no component is named after him.

## Where to go next

- [How Eshu proves itself](how-eshu-proves-itself.md) — the umbrella story:
  where Ifá fits next to the golden-corpus gate, perfcontract, and telemetry
  coverage.
- [CI gates reference](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/ci-gates.md) — every registered gate,
  generated from `specs/ci-gates.v1.yaml`.
- [Ifá CLI reference](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/ifa-cli.md) — the seven `ifa` verbs, their
  flags, and one real invocation each.
- [Scale slots and the perf contract](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/scale-slots-and-perf-contract.md)
  — the scale-lab taxonomy Ifá adopts and which slots are hermetic.
- Maintainer conformance guides in the repository:
  [`docs/internal/testing/run-the-proof-suite.md`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/run-the-proof-suite.md),
  [`docs/internal/testing/add-an-odu.md`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/add-an-odu.md),
  [`docs/internal/testing/debug-a-failing-gate.md`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/debug-a-failing-gate.md),
  and [`docs/internal/testing/prove-a-change.md`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/prove-a-change.md).

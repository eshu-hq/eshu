<!-- docs-catalog
title: Reducer Plugin Authoring
description: How to write, prove, and trust a Tier-3 out-of-process reducer plugin over reducer-sdk/v1alpha1.
type: how-to
audience: contributor, maintainer, operator
entrypoint: false
landing: false
-->

# Reducer Plugin Authoring

Use this guide when you need reducer logic that a correlation pack cannot
express and you want it outside core. A reducer plugin is a separate program
that reads one claim's facts and proposes graph writes. Core checks every
proposal and does the writing itself.

Start from the [reducer template](https://github.com/eshu-hq/eshu/tree/main/templates/reducer)
and read the worked
[IAM role-chain example](https://github.com/eshu-hq/eshu/tree/main/examples/reducers/iam-role-chain)
alongside this page.

## What ships today

| Piece | State |
| --- | --- |
| `reducer-sdk/v1alpha1` protocol and `eshu-sdk/reducer` `v0.1.0` | Published |
| Core extension host (`go/internal/reducer/extensionhost`) with `process` and digest-pinned `oci` runners | Built and tested |
| Three-gate grants, quotas, fail-closed admission, operator metrics and spans | Built and tested |
| End-to-end pilot with golden, retraction, and retry proof on Neo4j | Built and tested |
| Template repository and CI gate | Shipped |
| Wiring the host into a core reducer runtime | Not shipped |
| `componentType: reducer` installs through the package manager | Not shipped; manifests fail closed |
| A command that issues reducer grants | Not shipped; grants are recorded by hand |
| Signed provenance for reducer packages | Not shipped |
| Storing namespaced nodes, edges, and findings | Not shipped; admitted and counted only |

Build and prove a plugin today. Running one against a production graph waits on
the runtime wiring and the install path.

## Choose the right tier

| Tier | Use it when | Example |
| --- | --- | --- |
| Tier 1, built-in reducer | The domain is core-owned and its logic belongs in core | Workload materialization |
| Tier 2, correlation pack | A join over fact keys with fixed shape describes the output | One `CAN_ASSUME` edge per trust-policy principal |
| Tier 3, reducer plugin | The output needs iteration, search, or state across facts | Every role reachable through a chain of trust, with hop count |

A correlation pack matches one extracted key against another, with hard caps
on fan-in and matches. It cannot follow a chain of edges to a fixed point. If
your output is a transitive closure, a shortest path, or a score over many
facts, use a plugin. If a pack can express it, write a pack: it needs no
separate binary and core runs it in process.

## How a plugin runs

```mermaid
sequenceDiagram
  participant H as extension host
  participant P as plugin (process or OCI)
  participant W as core graph writers
  H->>H: activation gate (manifest, grants, domain)
  H->>P: one JSON request on stdin (claim + facts)
  P-->>H: NDJSON frames on stdout, one terminal frame
  H->>H: strict read, admission plan, emission gate
  H->>W: generic node and edge writes
```

- The plugin has no database handle, network, or file access. Under the
  `oci` runner the host starts the image by digest with `--network none`,
  `--read-only`, `--cap-drop ALL`, `--security-opt no-new-privileges`, and a
  non-root user.
- The host owns the claim, its deadline, and its fencing token. It refuses an
  expired claim, a claim for a built-in reducer domain, and output that
  exceeds the stdout or frame bounds.
- Any error before the write step commits nothing. A partial run never reaches
  the graph.

## Write the plugin

1. Copy `templates/reducer/` into a new repository and rename the identity
   (module path, producer id, claim domain, label prefix, metric names). The
   template README lists every file that carries it.
2. Declare what you read and write in `manifest.yaml`: `inputFacts`, each
   label or edge type under `spec.graph`, and `quotas`.
3. Replace `Reduce` with your logic. Keep it a pure function of the fact set.

Rules the host and the SDK enforce:

| Rule | What happens if you break it |
| --- | --- |
| Output depends only on the fact set, not its order | Conformance fails with `nondeterministic_output` |
| Every intent has a unique idempotency key and a retraction key | Conformance and the host reject the run |
| Only declared surfaces appear in output | The SDK guard rejects the intent (`ErrUndeclaredSurface`) and the run commits nothing |
| No raw queries or secret-like values in properties | The SDK content scan rejects the frame |
| Intent count stays under `maxIntentsPerClaim` | End with a `failure` status and zero intents |
| Do not set `writer_key` on an edge | The host refuses the intent |

When the answer would exceed a quota or a bound, fail closed: emit a failure
status with a bounded reason label and no intents. Truncating silently asserts
a wrong graph, and the next run cannot tell it apart from a complete one.

## Surfaces and grants

| Surface class | Example | Needs |
| --- | --- | --- |
| Namespaced | `dev_acme_widgets_Widget` for producer `dev.acme.widgets` | Manifest declaration only |
| Core | `CloudResource`, `CAN_ASSUME` | A live grant row per surface |
| Anything else | An unregistered label | Always denied |

A grant row binds one producer id, version, claim domain, scope kind, surface
kind, and name, with an expiry. The host checks grants at three points: the
install check over the manifest's declared surfaces, activation at the start
of each claim, and emission over the surfaces the plugin's output actually
uses. A missing grant store means zero grants. A corrupt store
denies the whole run. See `grant.example.json` in the template and the
[Plugin Trust Model](../reference/plugin-trust-model.md).

### Core edges and `writer_key`

The host stamps every core edge with `writer_key = reducer/plugin/<producer id>`
and merges on it. A core writer of the same edge type that keys on its own
`writer_key` keeps a separate relationship between the same two nodes, so your
plugin never overwrites or retracts another writer's edge. The bundled
`iam_can_assume` pack keys on `iam_can_assume`; the pilot's
`writers_test.go` fails if any core `CAN_ASSUME` writer stops keying.

Ask for a core edge-type grant only when every core writer of that type is
keyed this way. Otherwise the two writers would merge into one relationship
and one retract would remove both.

## Prove it

Run the template's local gate before every push:

```bash
bash scripts/run-conformance.sh
```

It runs `go mod tidy -diff`, build, vet, and `go test -race`. The tests cover:

- The SDK conformance harness: manifest validity, guard admission, idempotent
  re-emission, and determinism across fact permutations, plus a negative
  control that proves the harness catches an order-dependent reducer.
- The stdio path, read back with the same `stream.Read` the host uses.
- The grant example, decoded in the registry's shape.
- The module boundary: published SDK only, no core imports, no `replace`, no
  cgo.
- A tripwire that fails a renamed manifest still carrying the placeholder
  digest.

The IAM role-chain example goes further, as a model for core-surface plugins:
a golden corpus with digests of the expected edge set, retraction parity
between generations, concurrent retries that converge to one edge set (eight
in memory and four on Neo4j 5), and the same golden proof through a
digest-pinned image.

## Release

Build and push the image, then pin its digest in the manifest:

```bash
bash scripts/pin-digest.sh ghcr.io/<org>/<reducer>:<tag>
```

The host and the SDK refuse a tag, a short digest, or the all-zero placeholder.
Pin the Dockerfile's base images by digest too.

## Operator signals

| Signal | What it tells you |
| --- | --- |
| `eshu_dp_reducer_extension_runs_total{outcome}` | Each claim's final result: `complete`, `grant_denied`, `timeout`, `protocol_violation`, `admission_refused`, `write_failed`, and others |
| `eshu_dp_reducer_extension_grant_decisions_total{stage,decision,reason,surface}` | Every allow and deny at each gate |
| `eshu_dp_reducer_extension_intents_total{intent_type,outcome}` | Intents committed, and intents admitted but not written |
| `eshu_dp_reducer_extension_run_duration_seconds` | Wall time per claim |
| `reducer.extension.run` span | Component id, domain, scope kind, attempt, and outcome |

Your plugin's own counters arrive in its terminal telemetry, under its
`metricsPrefix`, and the host replays them. Document them in the repository's
`docs/reference/telemetry.md`. The full host list is in
[Ingestion And Collector Metrics](../reference/telemetry/metrics-ingestion-collectors.md).

## Cost

On the pilot's 134-fact corpus (70 resources, 1,331 role chains), one claim
through the process runner took about 153 ms more than replaying the same
frames in process, with a 16.7 MiB child process. A profile puts most of the
host's time in the content-safety scan on each intent; process start-up was
not measured on its own. These figures come from one macOS machine. Measure
your own plugin with a benchmark modeled on the pilot's before you depend on a
latency budget.

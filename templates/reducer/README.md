# Reducer Plugin Repository Template

Starter template for a standalone Tier-3 reducer plugin: a repository that
turns facts into candidate graph writes with logic a correlation pack cannot
express. Copy this directory as the root of a new repository, rename its
identity once, and build against the published SDK without changing anything
inside `eshu` core.

Before you start, check that you need a plugin at all. A correlation pack
(Tier 2) covers joins between facts with fixed shape, and core writes its
output directly. Reach for a plugin when the logic needs iteration, search,
or state across facts: a transitive closure, a shortest path, or scoring. See
[Reducer Plugin Authoring](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/reducer-plugin-authoring.md).

## How a plugin runs

- The plugin imports only published SDK modules: no `replace` directive, no
  core internals. [boundary_test.go](boundary_test.go) enforces both.
- Core's reducer extension host runs the plugin out of process, one claim at a
  time, over `reducer-sdk/v1alpha1`: one JSON request on `stdin`, NDJSON frames
  on `stdout`.
- The plugin never opens a database, a network connection, or a file. It
  returns intents. The host checks every intent against the manifest, the
  grants, and the quotas, then writes through core's own graph writers.
- Under the `oci` adapter the host runs the image by digest with
  `--network none --read-only --cap-drop ALL --security-opt no-new-privileges`
  as a non-root user.

## Pinned SDK modules

| Module | Pinned version | Role |
| --- | --- | --- |
| `github.com/eshu-hq/eshu-sdk/reducer` | `v0.1.0` | Request, intent, and guard types; `stream` stdio protocol; `conformance` harness |
| `github.com/eshu-hq/eshu-sdk/runtimecontract` | `v0.6.1` | Truth layers and provenance |

## Quickstart

1. Copy `templates/reducer/` as the root of your new repository.
2. Rename the placeholder identity once and keep every file in sync:
   - Module path in [go.mod](go.mod) and the import in
     [cmd/reducer/main.go](cmd/reducer/main.go).
   - `ProducerID`, `ClaimDomain`, `NodeLabel` (its prefix follows the
     producer id), and the metric names in [reduce.go](reduce.go) and
     [handler.go](handler.go).
   - `metadata.id`, `metadata.name`, `spec.inputFacts`, `spec.graph`, and
     `spec.telemetry.metricsPrefix` in [manifest.yaml](manifest.yaml).
   - Every row in [grant.example.json](grant.example.json) and
     [docs/reference/telemetry.md](docs/reference/telemetry.md).
3. Replace `Reduce` in [reduce.go](reduce.go) with your logic. Keep it pure
   and deterministic, and fail closed instead of truncating.
4. Run the local gate from the repository root:

```bash
bash scripts/run-conformance.sh
bash scripts/test-helpers.sh
```

5. Build and push the image, pin its digest with
   [scripts/pin-digest.sh](scripts/pin-digest.sh), and add a root `AGENTS.md`
   before turning on `require-agents-md: true` in
   [.github/workflows/ci.yml](.github/workflows/ci.yml).

## The template plugin

[reduce.go](reduce.go) proposes one node per live `aws_resource` fact, with
label `dev_eshu_template_reducer_Resource` and identity `id` (the fact's stable
key), and a retract for each key whose facts are all tombstoned. The label is
namespaced under the producer prefix, so it needs no grant; the host admits and
counts namespaced intents but does not store them yet. It is a working skeleton,
not a useful reducer.

Rules every plugin keeps:

- Output depends only on the fact set, never on fact order.
- Every intent carries a unique idempotency key and a retraction key.
- A claim that would exceed `maxIntentsPerClaim` ends with a `failure` status,
  a terminal state, and zero intents. A partial answer asserts a wrong graph.
- The plugin honors context cancellation and refuses an expired claim.

## Tests

| File | What it proves |
| --- | --- |
| [reduce_test.go](reduce_test.go) | Upserts, tombstone retracts, key ordering, the quota, cancellation |
| [handler_test.go](handler_test.go) | The stdio path read back with the host's `stream.Read`, the fail-closed terminal, and expired-claim refusal |
| [conformance_test.go](conformance_test.go) | The SDK harness: manifest validity, guard admission, idempotent re-emission, determinism across fact permutations, and a negative control |
| [manifest_test.go](manifest_test.go) | The manifest names this plugin, and a renamed plugin cannot ship the all-zero placeholder digest |
| [grant_test.go](grant_test.go) | `grant.example.json` is in the registry's shape and bound to this plugin |
| [cmd/reducer/main_test.go](cmd/reducer/main_test.go) | The binary's entry point serves one claim, and malformed input exits 1 with no frames |
| [scripts/test-helpers.sh](scripts/test-helpers.sh) | `pin-digest.sh` and `run-conformance.sh`, with fake `docker` and `go` binaries |
| [boundary_test.go](boundary_test.go) | No core import, no cgo, published SDK pinned, no `replace` |

## Grants

Each core surface the manifest declares (a core label, edge type, or finding
kind) needs a live grant row bound to the producer id, the version, the claim
domain, and the scope kind. Namespaced surfaces (names that start with the
producer prefix) need none. The host checks grants three times: when it
installs the manifest, when it activates the plugin, and for each intent.

[grant.example.json](grant.example.json) shows the row an operator records for
a core label. To write core edges, declare the edge type in `spec.graph` and
ask for an `edge_type` row too. The host stamps each core edge with
`writer_key = reducer/plugin/<producer id>`, so your edge never merges with, or
suppresses, another writer's edge between the same nodes.

## CI workflow and public hygiene

[.github/workflows/ci.yml](.github/workflows/ci.yml) is a thin caller of the
SHA-pinned reusable workflows in `eshu-hq/.github`:

- **`go-collector-ci.yml`** is a generic single-module Go lane set despite its
  name: lint (including `gofumpt`), unit tests, race detector, shellcheck,
  image build, `govulncheck`, `gosec`, `actionlint`, and `docs-check`.
- **`check-no-tracker-leaks.yml`** keeps internal tracker references out of
  public Markdown and Go doc comments.
- **`ci-complete`** aggregates everything into one required status check.

Keep the caller thin: express per-repository differences as inputs. Ratchet
`coverage-floor` from `0` to your measured coverage on the first green run.

## Digest-pinned releases

The manifest artifact must be pinned by digest (`@sha256:...`), and the host
refuses the all-zero placeholder. After pushing a release image:

```bash
bash scripts/pin-digest.sh ghcr.io/<org>/<reducer>:<tag>
```

Base images in [Dockerfile](Dockerfile) are pinned the same way; re-pin both
stages when you upgrade Go or distroless.

## Worked example

[`examples/reducers/iam-role-chain`](https://github.com/eshu-hq/eshu/tree/main/examples/reducers/iam-role-chain)
in the core repository is a full plugin built from this layout: the transitive
closure of IAM trust, with core `CAN_ASSUME` edges, grants, a golden corpus, and
end-to-end proofs through the host, live Neo4j, and a digest-pinned image.

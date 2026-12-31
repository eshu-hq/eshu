# End-to-End Integration Suite

!!! note "Neo4j is the sole supported graph backend"
    Neo4j is the sole supported graph backend. The End-to-End Integration Suite
    (`go/tools/cmd/eshu-e2e`) runs against isolated Docker PostgreSQL and Neo4j
    containers on ephemeral local ports and blocks PR merges in
    `.github/workflows/e2e-integration.yml`.

The End-to-End Integration Suite is the headline guard against "Eshu stops
working end to end." One Go-native command runs the full pipeline — `sync →
discover → parse → collect → reduce → query` — over a curated, digest-verified
repository and producer-contract corpus, then diffs the live result against a
committed expected snapshot (`testdata/e2e/expected-snapshot.json`).

It exists because unit tests pass while the assembled pipeline silently breaks:
a queue that never drains, a correlation edge that stops being written, or an
HTTP/MCP/CLI query surface that drifts. The suite asserts the whole assembly.

## What it proves

The suite asserts four end-to-end integration pillars:

| Pillar | Assertion |
| --- | --- |
| Drains | `fact_work_items` residual rows, `shared_projection_intents` nonterminal rows, cross-scope completion events, dirty triggers, and quarantined intents all reach their snapshot bounds. The drain check is **populated-then-drained**: it passes only after required reducer domains have been emitted, preventing an unreduced pipeline from reading `0/0` and passing vacuously. |
| Graph truth | Required correlations, node properties, edge properties, and node/edge count tolerances match `testdata/e2e/expected-snapshot.json`. No node or edge property may hold an unresolved `row.<key>` token. |
| Query truth | Live HTTP API (`eshu-api`), MCP (`eshu-mcp` `tools/list` and `tools/call`), and CLI (`eshu-cli`) readbacks return their required shapes and agree on repository counts (CLI-vs-HTTP parity). |
| Timing | Total pipeline wall time stays within the snapshot budget multiple. |

## Moving parts

- **Curated, producer-verified corpus** (`testdata/e2e/fixture-manifest.json`):
  14 curated in-repo ecosystem fixtures staged into deterministic Git
  repositories, 7 producer-contract scopes generated directly from
  `github.com/eshu-hq/eshu-sdk/factschema/fixturepack`, and 156 seeded synthetic
  GCP facts from `go/tools/internal/synth/gcp`. Every scope's SHA-256 digest is
  pinned and verified fail-closed before ingestion.
- **Expected end-to-end snapshot** (`testdata/e2e/expected-snapshot.json`): the
  contract the live run is diffed against. Update it only under review when
  graph or query behaviour changes intentionally.
- **`eshu-e2e`** (`go/tools/cmd/eshu-e2e`): the Go-native orchestrator that
  verifies the fixture manifest, starts isolated Docker Postgres + Neo4j
  containers on ephemeral `127.0.0.1` ports, builds core binaries and pinned
  satellite services (`eshu-collector-git-satellite`, `eshu-api`, `eshu-mcp`,
  `eshu-cli`), provisions the least-privilege `eshu_api_read` Postgres role,
  runs the full pipeline, evaluates all four pillars, and tears down its
  containers on exit.
- **Shared assertion engine** (`go/tools/internal/goldengate` and
  `go/tools/internal/e2e/evaluate`): typed, unit-tested evaluators for drains,
  graph truth, HTTP/MCP/CLI query truth, and wall-time budgets.

## Running it

Static, unit, and fixture-manifest checks (no Docker):

```bash
(cd go/tools && go test -race ./cmd/eshu-e2e/... ./internal/e2e/... -count=1)
(cd go/tools && go run ./cmd/eshu-e2e -verify-corpus-only)
```

Full live run (needs Docker):

```bash
(cd go/tools && go run ./cmd/eshu-e2e)
# -keep              retain Postgres/Neo4j containers and work dir for debugging
# -json              emit machine-readable JSON verdict
# -skip-satellites   skip HTTP/MCP/CLI satellite checks (drains + graph only)
```

To verify or run the conformance suite (replay, determinism matrix,
fault-injection, and scale-lab load):

```bash
(cd go/tools && go run ./cmd/eshu-conformance replay)
(cd go/tools && go run ./cmd/eshu-conformance correlation-dsl)
(cd go/tools && go run ./cmd/eshu-conformance load -slots smoke,small)
(cd go/tools && go run ./cmd/eshu-conformance determinism -workers 1,2,4 -dead-letters)
(cd go/tools && go run ./cmd/eshu-conformance fault-injection -shard 1/4)
```

## Updating the fixture manifest

When an in-repo ecosystem fixture, SDK `fixturepack` version, or synthetic
generator changes intentionally, refresh the pinned SHA-256 digests with:

```bash
(cd go/tools && go run ./cmd/eshu-e2e -verify-corpus-only -update-manifest)
```

`-update-manifest` is restricted to `-verify-corpus-only` so a gating E2E run
can never rewrite its own digest pin.

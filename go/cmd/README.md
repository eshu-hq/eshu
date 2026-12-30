# Commands

Each subdirectory builds one shipped Eshu executable. This directory is a
navigation root, not a Go package. Each child has its own `README.md` and
`doc.go`.

Seven binaries build from this tree. Developer, CI, gate, and mock binaries
(`ci-gates`, `golden-corpus-gate`, `fact-kind-registry`, and the rest) live in
the separate `go/tools` module. See [`../tools/README.md`](../tools/README.md).

## Binaries in this tree

| Binary | Directory | Lifecycle | What it does |
| --- | --- | --- | --- |
| `eshu-ingester` | `ingester/` | Long-running | Syncs repositories, parses them, emits facts, and runs source-local projection. `--role=collect\|project\|all` (or `ESHU_INGESTER_ROLE`) picks the collector, the projector, or both. Also hosts the optional CommitClaimFacts (`ESHU_COMMIT_LISTEN`) and webhook intake (`ESHU_WEBHOOK_INTAKE_LISTEN` plus a token) listeners |
| `eshu-reducer` | `reducer/` | Long-running | Drains the reducer queue and materializes cross-domain results into the graph and read models |
| `eshu-derived-planner` | `derived-planner/` | Long-running | Plans runs for collector families whose targets are derived from facts, and submits them to the `eshu-workflow` satellite over `workflow.v1` |
| `eshu-collector-component-extension` | `collector-component-extension/` | Long-running | Hosts trusted, claim-capable component extension collectors from the local component registry |
| `eshu-bootstrap-data-plane` | `bootstrap-data-plane/` | One-shot | Applies Postgres migrations and graph schema DDL, then exits |
| `eshu-bootstrap-index` | `bootstrap-index/` | One-shot | Runs one end-to-end indexing pass, then exits when the queue drains |
| `eshu-admin` | `eshu-admin/` | One-shot CLI | Administrative, repair, component, and status commands |

Installed binaries carry the `eshu-` prefix. `scripts/install-local-binaries.sh`
builds this set, plus the pinned `eshu-api` and `eshu-mcp-server` satellites,
onto `PATH`.

### `bootstrap-data-plane` and `bootstrap-index`

Both are one-shot and both start with `bootstrap`, but they do different jobs:

| | `eshu-bootstrap-data-plane` | `eshu-bootstrap-index` |
| --- | --- | --- |
| Purpose | Prepare empty stores | Fill them with data |
| Touches | Postgres migrations and graph schema DDL | Repositories, the fact queue, and the graph |
| Data written | Schema objects, migration receipts, and the graph schema marker | Facts and projections, plus relationship-evidence backfill, IaC reachability, deployment-mapping reopen, and drift intent enqueue |
| Typical use | Run first, before any service starts, so the API, ingester, and reducer find a valid schema | Run after the schema exists, to seed a deployment or local stack without waiting for steady-state runtimes |
| Exit | Immediately after the schema is applied | When the work queue drains |

Run `eshu-bootstrap-data-plane` before `eshu-bootstrap-index` on an empty
database. `eshu-bootstrap-index` checks the graph schema marker and only
initializes the schema itself on a direct bootstrap path where the marker is
missing.

### `eshu-admin`

`eshu-admin` is a Cobra CLI for operators. Its visible top-level commands are
`collector-failure`, `component` (install, verify, enable, grant, and inspect
component extensions), `facts`, `initial-credential`, `nvd-baseline`,
`reindex`, `reopen-setup`, `repository`, `reset-initial-credential`, `scope`,
`status`, `tuning-report`, and `version`. The legacy `eshu-admin admin ...`
prefix remains registered as a hidden compatibility alias.

`eshu-admin status` renders the shared status report from Postgres. It
replaces the retired `eshu-admin-status` binary, which no longer builds from
`go/cmd/`.

User-facing query, onboarding, and analysis commands live in the standalone
`eshu-cli` repository, not here.

## Binaries that live in other repositories

| Binary | Where it builds |
| --- | --- |
| `eshu-api` | `eshu-hq/eshu-api` satellite |
| `eshu-mcp-server` | `eshu-hq/eshu-mcp` satellite |
| `eshu-console` | `eshu-hq/eshu-console` satellite |
| `eshu-webhook` | `eshu-hq/eshu-webhook` satellite, served through the intake listener that `eshu-ingester` hosts |
| `eshu-collector-document-import`, `eshu-collector-media-import` | Their own `eshu-hq` satellite repositories |

## Pipeline shape

```mermaid
flowchart LR
  ingester[ingester] --> postgres[(postgres facts/queue)]
  postgres --> reducer[reducer]
  reducer --> graph[(graph backend)]
  dataplane[bootstrap-data-plane] -.one-shot schema.-> postgres
  dataplane -.one-shot schema.-> graph
  bootstrap[bootstrap-index] -.one-shot.-> ingester
  bootstrap -.one-shot.-> reducer
  planner[derived-planner] --> postgres
  component[collector-component-extension] --> postgres
  webhook[eshu-webhook satellite] --> ingester
  api[eshu-api satellite] --> postgres
  api --> graph
  mcp[eshu-mcp-server satellite] --> api
```

For the full lifecycle of any one binary, open its `README.md`.

## Per-package documentation convention

Every Go package directory under `go/cmd/` carries two files:

- `doc.go`: the godoc contract.
- `README.md`: the architectural and operational view.

## Dependencies

Each `cmd/` subdirectory wires internal packages into a binary. See the
`main.go` in each for the exact set. Shared process wiring lives in
`internal/runtime` and `internal/app`.

## Telemetry

`internal/runtime` and `internal/telemetry` set up the service namespace, OTEL
exporter, and log sinks. Each long-running binary inherits that contract.
Packages do not register their own meter providers. The `eshu-admin` CLI does
no OTEL bootstrap.

## Related docs

- `docs/public/deployment/service-runtimes.md`
- `docs/public/reference/cli-reference.md`
- `docs/public/reference/local-testing.md`

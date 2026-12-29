# Commands

Each subdirectory builds one Eshu executable. This directory is a navigation
root, not a Go package — each child has its own rich `README.md`. Internal CI
and repository developer helper binaries (`ci-gates`, `dirgate`,
`doc-comment-lint`, `heredoc-budget`, `naming-glue-gate`, `pr-watch`) live
under `go/tools/internal/devcmd/`.

The core administrative CLI command is `eshu-admin`. The service binaries use ESHU-prefixed names
when installed for local runtime work, such as `eshu-api`, `eshu-mcp-server`,
`eshu-ingester`, and `eshu-reducer`. Provider webhook intake is served by the
extracted `eshu-webhook` satellite into the intake surface hosted by
`eshu-ingester` (the dedicated `eshu-webhook-intake` host retired into it);
the in-tree `eshu-webhook-listener` was retired in favor of that satellite. Use
`scripts/install-local-binaries.sh` from the repository root when you need that
exact binary set on `PATH`.

## Binary-to-runtime map

### Runtime Binaries

| Binary | Subdirectory | Lifecycle |
| --- | --- | --- |
| `eshu-admin` (CLI) | `eshu-admin/` | One-shot administrative and component commands plus subcommand dispatch |
| `eshu-api` | External satellite (installed via `scripts/install-local-binaries.sh`) | Long-running HTTP API dispatch |
| `eshu-mcp-server` | External satellite (installed via `scripts/install-local-binaries.sh`) | Long-running MCP tool server |
| `eshu-console` | External satellite (`eshu-hq/eshu-console`) | Static HTTP server for the built Eshu Console SPA; the in-tree `console/` command left with the frontend extraction |
| `eshu-ingester` | `ingester/` | Long-running git sync + parse + fact emission + source-local projection; `--role=collect|project|all` (or `ESHU_INGESTER_ROLE`) selects the collector, projector, or both; also hosts the dark-by-default CommitClaimFacts (`ESHU_COMMIT_LISTEN`) and webhook intake (`ESHU_WEBHOOK_INTAKE_LISTEN` + token) listeners |
| `eshu-reducer` | `reducer/` | Long-running cross-domain materialization |
| `eshu-bootstrap-index` | `bootstrap-index/` | One-shot multi-phase orchestration |
| `eshu-bootstrap-data-plane` | `bootstrap-data-plane/` | One-shot data-plane schema migration and graph DDL setup |
| `eshu-collector-component-extension` | `collector-component-extension/` | Long-running process-backed component extension collector |
| `eshu-collector-document-import` | External satellite ([eshu-collector-document-import](https://github.com/eshu-hq/eshu-collector-document-import)) | One-shot disabled-by-default reviewed-image OCR drain (no deployment) |
| `eshu-collector-media-import` | External satellite ([eshu-collector-media-import](https://github.com/eshu-hq/eshu-collector-media-import)) | One-shot disabled-by-default QA-tier-only reviewed-audio transcript drain (no deployment) |
| `eshu-derived-planner` | `derived-planner/` | Long-running core derived-target workflow planner over `workflow.v1` |
| `eshu-admin-status` | `admin-status/` | Local admin/status report renderer |

### Developer & CI Tools

| Binary | Subdirectory | Purpose |
| --- | --- | --- |
| `capability-inventory` | `capability-inventory/` | Generate and verify the reconciled capability catalog artifact |
| `docs-cli-env-refs` | `docs-cli-env-refs/` | Verify `ESHU_*` variables and CLI flags in public docs against source |
| `fact-envelope-adapter` | `fact-envelope-adapter/` | Generate and verify the shared fact-envelope adapter |
| `fact-kind-registry` | `fact-kind-registry/` | Generate and verify the core fact-kind registry from Go contract declarations |
| `factschema-diff` | `factschema-diff/` | Diff generated fact JSON Schemas against a baseline ref for compatibility |
| `golden-corpus-gate` | `golden-corpus-gate/` | Typed assertion runner for the golden end-to-end corpus gate |
| `ifa` | `ifa/` | Run Ifá conformance Odù contract checks |
| `payload-usage-manifest` | `payload-usage-manifest/` | Generate and verify the Contract System v1 payload-usage manifest |
| `read-api-latency-gate` | `read-api-latency-gate/` | Backend-backed p95 latency gate for no-arg GET read routes |
| `replay-coverage-gate` | `replay-coverage-gate/` | Replay coverage manifest and lockstep gate |
| `tagged-vet-cache` | `tagged-vet-cache/` | Stdlib-only `-vettool` cache wrapper for `scripts/verify-tagged-builds.sh` |
| `token-diff` | `token-diff/` | Token-level Go equivalence checker for parser/relationship kit exemptions |

### Test Mocks

| Binary | Subdirectory | Purpose |
| --- | --- | --- |
| `mock-openai-compatible` | `mock-openai-compatible/` | Credential-free OpenAI-compatible provider for Ask Eshu gate runs |
| `mock-prometheus-mimir` | `mock-prometheus-mimir/` | Deterministic Prometheus `query_range` stand-in for golden-corpus runs |

## Pipeline shape

```mermaid
flowchart LR
  ingester[ingester] --> postgres[(postgres facts/queue)]
  postgres --> reducer[reducer]
  reducer --> graph[(graph backend)]
  bootstrap[bootstrap-index] -.one-shot.-> ingester
  bootstrap -.one-shot.-> reducer
  workflow[eshu-workflow satellite] --> postgres
  component[collector-component-extension] --> postgres
  webhook[eshu-webhook satellite] --> ingester
  api[eshu-api satellite] --> postgres
  api --> graph
  mcp[eshu-mcp-server satellite] --> api
```

For the full lifecycle of any one binary, open its `README.md`.

## Per-package documentation convention

Every Go package directory under `go/cmd/` carries two files:

- `doc.go` — godoc contract.
- `README.md` — architectural and operational lens with mermaid flow
  diagrams and runbook-shape operational notes.

## Dependencies

Each `cmd/` subdirectory wires together internal packages into a binary;
see the per-binary `main.go` for the exact set. Shared process wiring
lives in `internal/runtime` and `internal/app`.

## Telemetry

Process-level telemetry bootstrap (service namespace, OTEL exporter, log
sinks) is configured by `internal/runtime` and `internal/telemetry`. Each
binary inherits that contract; packages do not register their own meter
providers.

## Related docs

- `docs/public/deployment/service-runtimes.md`
- `docs/public/reference/cli-reference.md`
- `docs/public/reference/local-testing.md`

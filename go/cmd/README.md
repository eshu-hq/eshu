# Commands

Each subdirectory builds one Eshu executable. This directory is a navigation
root, not a Go package — each child has its own rich `README.md`. Internal CI
and repository developer helper binaries (`ci-gates`, `dirgate`,
`doc-comment-lint`, `heredoc-budget`, `naming-glue-gate`, `pr-watch`) live
under `go/internal/devcmd/`.

The public CLI command is `eshu`. The service binaries use ESHU-prefixed names
when installed for local runtime work, such as `eshu-api`, `eshu-mcp-server`,
`eshu-ingester`, and `eshu-reducer`. Provider webhook intake is served by the
extracted `eshu-webhook` satellite through the core `eshu-webhook-intake` host;
the in-tree `eshu-webhook-listener` was removed after the `#8876` cutover. Use
`scripts/install-local-binaries.sh` from the repository root when you need that
exact binary set on `PATH`.

## Binary-to-runtime map

### Runtime Binaries

| Binary | Subdirectory | Lifecycle |
| --- | --- | --- |
| `eshu` (CLI) | `eshu/` | One-shot CLI commands plus subcommand dispatch |
| `eshu-api` | External satellite (installed via `scripts/install-local-binaries.sh`) | Long-running HTTP API dispatch |
| `eshu-mcp-server` | External satellite (installed via `scripts/install-local-binaries.sh`) | Long-running MCP tool server |
| `eshu-core-api` | `core-api/` | Headless Postgres lifecycle daemon (admin bootstrap, OIDC refresh, probes, optional commit-claim intake) |
| `eshu-console` | `console/` | Static HTTP server for the built Eshu Console SPA |
| `eshu-ingester` | `ingester/` | Long-running git sync + parse + fact emission |
| `eshu-projector` | `projector/` | Long-running source-local projection (local profiles) |
| `eshu-reducer` | `reducer/` | Long-running cross-domain materialization |
| `eshu-bootstrap-index` | `bootstrap-index/` | One-shot multi-phase orchestration |
| `eshu-bootstrap-data-plane` | `bootstrap-data-plane/` | One-shot data-plane schema migration and graph DDL setup |
| `eshu-collector-git` | `collector-git/` | Local git-collector verification runtime |
| `eshu-collector-component-extension` | `collector-component-extension/` | Long-running process-backed component extension collector |
| `eshu-collector-document-import` | `collector-document-import/` | One-shot disabled-by-default reviewed-image OCR drain (no deployment) |
| `eshu-collector-media-import` | `collector-media-import/` | One-shot disabled-by-default QA-tier-only reviewed-audio transcript drain (no deployment) |
| `eshu-webhook-intake` | `webhook-intake/` | Long-running core intake host for the extracted webhook satellite |
| `eshu-derived-planner` | `derived-planner/` | Long-running core derived-target workflow planner over `workflow.v1` |
| `eshu-admin-status` | `admin-status/` | Local admin/status report renderer |

### Developer & CI Tools

| Binary | Subdirectory | Purpose |
| --- | --- | --- |
| `audit-preflight` | `audit-preflight/` | Validate competitive-audit issues against the preflight contract |
| `capability-inventory` | `capability-inventory/` | Generate and verify the reconciled capability catalog artifact |
| `collector-synth-zero` | `collector-synth-zero/` | Zero-fact synthetic stdio emitter for enabled-window activation proof |
| `docs-cli-env-refs` | `docs-cli-env-refs/` | Verify `ESHU_*` variables and CLI flags in public docs against source |
| `fact-envelope-adapter` | `fact-envelope-adapter/` | Generate and verify the shared fact-envelope adapter |
| `fact-kind-registry` | `fact-kind-registry/` | Generate and verify the core fact-kind registry from Go contract declarations |
| `factschema-diff` | `factschema-diff/` | Diff generated fact JSON Schemas against a baseline ref for compatibility |
| `golden-corpus-gate` | `golden-corpus-gate/` | Typed assertion runner for the B-7 golden end-to-end corpus gate |
| `ifa` | `ifa/` | Run Ifá conformance Odù contract checks |
| `parser-admission-doc` | `parser-admission-doc/` | Regenerate the parser admission table in `docs/public/languages/admitted-files.md` |
| `payload-usage-manifest` | `payload-usage-manifest/` | Generate and verify the Contract System v1 payload-usage manifest |
| `proof-of-value` | `proof-of-value/` | Operator entrypoint for the proof-of-value evaluation harness |
| `read-api-latency-gate` | `read-api-latency-gate/` | Backend-backed p95 latency gate for no-arg GET read routes |
| `replay-coverage-gate` | `replay-coverage-gate/` | C-1/C-8/C-9/C-10 replay coverage manifest and lockstep gate |
| `search-bench` | `search-bench/` | Operator entrypoint for the search-lane benchmark |
| `skillgen` | `skillgen/` | Render and drift-check host skill files from `skill-fragments/` |
| `tagged-vet-cache` | `tagged-vet-cache/` | Stdlib-only `-vettool` cache wrapper for `scripts/verify-tagged-builds.sh` |
| `token-diff` | `token-diff/` | Token-level Go equivalence checker for parser/relationship kit exemptions |

### Test Mocks

| Binary | Subdirectory | Purpose |
| --- | --- | --- |
| `mock-github` | `mock-github/` | Local/CI stand-in for GitHub OAuth2 and REST identity endpoints |
| `mock-oidc-idp` | `mock-oidc-idp/` | Local/CI OpenID Connect Authorization Code identity provider |
| `mock-openai-compatible` | `mock-openai-compatible/` | Credential-free OpenAI-compatible provider for Ask Eshu gate runs |
| `mock-prometheus-mimir` | `mock-prometheus-mimir/` | Deterministic Prometheus `query_range` stand-in for golden-corpus runs |
| `mock-saml-idp` | `mock-saml-idp/` | Local/CI SAML 2.0 identity provider for browser-auth E2E suites |

## Pipeline shape

```mermaid
flowchart LR
  ingester[ingester] --> postgres[(postgres facts/queue)]
  projector[projector] -.local profiles.-> postgres
  postgres --> reducer[reducer]
  reducer --> graph[(graph backend)]
  bootstrap[bootstrap-index] -.one-shot.-> ingester
  bootstrap -.one-shot.-> reducer
  workflow[eshu-workflow satellite] --> postgres
  component[collector-component-extension] --> postgres
  intake[webhook-intake host] --> postgres
  coreapi[eshu-core-api] --> postgres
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

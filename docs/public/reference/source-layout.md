# Source Layout

Eshu is organized around runtime and domain packages.
Fixture inputs under `tests/fixtures/` exist to exercise parser behavior and
ecosystem relationships.

Pair this page with the [Collector Authoring Guide](../guides/collector-authoring.md).
That guide explains boundary rules; this page explains where those boundaries
live in the repository today.

## Top-Level Map

| Path | Responsibility |
| :--- | :--- |
| `go/` | The runtime Go module (`github.com/eshu-hq/eshu/go`): binaries in `go/cmd/`, packages in `go/internal/`, and shared helpers in `go/pkg/` |
| `go/tools/` | A nested Go module (`github.com/eshu-hq/eshu/go/tools`) for CI gates, generators, verifiers, and test mocks. The `go` module never imports it |
| `tools/` | Four small standalone Go modules: `codemod`, `go-mutate`, `golangci-lint-eshu`, and `golangci-lint-filelength` |
| `scripts/` | Installers, git hooks, generators, and verification and proof runners written in shell and Python |
| `docs/` | Public documentation (`docs/public/`), internal notes (`docs/internal/`), and the MkDocs configuration |
| `specs/` | Machine-readable contracts consumed by tests and documentation (capability matrix, fact-kind registry, CI gate definitions) |
| `testdata/` | Golden-corpus snapshots, cassettes, and benchmark inputs |
| `tests/fixtures/` | Parser and ecosystem fixture corpora only |
| `examples/` | Collector extension and supply-chain demo examples |
| `templates/collector/` | Starting point for a standalone collector repository |
| `.github/` | Workflows, reusable actions, and issue templates |

Deployment assets (the Helm chart, Compose files, and GitOps manifests) live in
the `eshu-hq/eshu-deploy` repository, and the public extension SDK modules live
in `eshu-hq/eshu-sdk`. Neither is part of this tree.

## Runtime Binaries

Seven binaries build from `go/cmd/`:

- `bootstrap-data-plane/`: one-shot Postgres migration and graph schema DDL setup
- `bootstrap-index/`: one-shot indexing seed
- `collector-component-extension/`: long-running process-backed component extension collector
- `derived-planner/`: long-running derived-target workflow planner
- `eshu-admin/`: operator admin CLI (`status`, `component`, `facts`, `reindex`,
  `collector-failure`, `nvd-baseline`, `reopen-setup`, `repository`, `scope`,
  `initial-credential`, `reset-initial-credential`, `tuning-report`, `version`,
  plus a hidden `admin` compatibility alias). `eshu-admin status` renders the
  status report that the retired `eshu-admin-status` binary used to print
- `ingester/`: deployed ingestion runtime
- `reducer/`: deployed reduction and repair runtime

The developer, CI, and gate binaries that used to sit beside them now live in
`go/tools/cmd/`, and the repository-helper commands (`ci-gates`, `dirgate`,
`doc-comment-lint`, `heredoc-budget`, `naming-glue-gate`, `pr-watch`) live in
`go/tools/internal/devcmd/`.

The HTTP API, the MCP server, the Console, the user CLI, workspace-local mode,
and the collector binaries build from their satellite repositories
(`eshu-api`, `eshu-mcp`, `eshu-console`, `eshu-cli`, `eshu-local`, and the
`eshu-collector-*` repos), not from this tree.

The normal runtime contract is implemented through these binaries. Do not
reintroduce service logic in an alternate shell, bridge process, or secondary
runtime tree outside these binaries.

## Internal Packages

`go/internal/` has 30 top-level directories (capped at 35 by a structural test). They
sit in four layers plus two support directories, and imports point downward only. The full catalog with each
directory's role is in `go/internal/README.md`.

| Layer | Directories |
| :--- | :--- |
| Entrypoints and CLI | `app/` (service lifecycle and host composition, including `app/reducer`), `cli/` (admin, repair, and component-host command logic) |
| Pipeline and domain services | `collector/`, `projector/`, `reducer/`, `correlation/`, `relationships/`, `workflow/`, `runtime/`, `discovery/`, `content/`, `search/`, `semantic/`, `status/`, `recovery/`, `replay/`, `conformance/`, `env/`, `security/`, `telemetry/` |
| Storage | `storage/` with `postgres/` and `cypher/`, which import nothing from the layers above |
| Contracts and leaf types | `contract/`, `facts/`, `factenvelope/`, `scope/`, `graph/`, `ssmhost/`, `tfstate/` |
| Test and rule support | `invariants/` (repository-wide structural tests) and `testutil/` (shared test helpers) |

Notable subpackages:

| Path | Responsibility |
| :--- | :--- |
| `go/internal/collector/` | Collection runtime: `githost/` (Git host orchestration and workspace sync), `gitsatellite/` (client and `collector-sdk/v1alpha4` adapter for the external `eshu-collector-git` satellite), `github/`, `oci/`, `extensionhost/`, `claim/`, and `sdk/` |
| `go/internal/workflow/` | Coordinator-side planning: `cicd/`, `component/`, `planner/`, and `webhook/` |
| `go/internal/runtime/` | Probes, admin and status surfaces, retry policy, lifecycle hooks, plus `apicontract/` (HTTP and MCP response DTOs, tool catalog metadata, OpenAPI snapshot), `profile/` (query profile and graph backend parsers), `schedule/` (shared scheduling substrate), and `freshness/` |
| `go/internal/conformance/` | `backend/` (graph-backend conformance corpora), `catalog/` (capability catalog), and `extension/` |
| `go/internal/contract/` | Dependency-neutral domain contracts, ports, and IDs, including `build/`, `invariant/`, and `truth/` |
| `go/internal/graph/` | Graph schema vocabulary and shared models, including `edgetype/` and `readport/` |
| `go/internal/storage/postgres/` | Facts, queues, content store, recovery, decisions, status, and lifecycle metadata, split into concern subpackages |
| `go/internal/storage/cypher/` | Backend-neutral Cypher write contracts, canonical graph writers, edge helpers, and retry wrappers |

### Projector

`go/internal/projector/` owns source-local projection. Its own files hold the
stage runner and failure classification, and its subdirectories hold one
reducer-intent family builder per domain. Open a family's `README.md` for its
exact contract.

| Subdirectory group | Family builders for |
| :--- | :--- |
| `cloud/`, `cloudflare/`, `kubernetes/`, `container/` | Cloud resources and relationships (AWS, Azure, GCP), Cloudflare, Kubernetes workloads and namespaces, and container image identity |
| `code/`, `semantic/`, `documentation/` | Code analysis evidence (function summaries, interprocedural and taint evidence), semantic entities, and documentation |
| `cicd/`, `workload/`, `service/`, `package/`, `workitem/` | CI/CD run correlation, workload cloud relationships, service-catalog correlation, package-source correlation, and the work-item read model |
| `security/`, `supply/`, `sbom/`, `access/`, `incident/`, `observability/` | Security alerts and groups, supply-chain impact, SBOM and attestation attachment, secrets and IAM trust chains, incident routing, and observability coverage |
| `terraform/`, `crossplane/` | Terraform and Crossplane evidence families |
| `runtime/`, `stage/`, `canonical/`, `intent/`, `decode/`, `failure/` | The projection machinery: `runtime/` drives one projection of one scope generation end to end, `stage/` holds the per-family projection stages, `canonical/` builds the canonical materialization, `intent/` and `decode/` hold shared reducer-intent values and typed fact decoding, and `failure/` classifies projection failures |

## Collector, Parser, And Projection Ownership

The write path is intentionally split:

- `go/internal/collector/` (including `githost/` and `gitsatellite/`) owns
  Git host orchestration, workspace preparation, and `collector-sdk/v1alpha4`
  satellite streaming; tree-sitter parsing and repository snapshotting live
  out-of-tree in `eshu-parser` and `eshu-collector-git`
- `go/internal/projector/` owns source-local projection stages for entities,
  files, relationships, and workloads
- `go/internal/reducer/` owns cross-domain materialization, shared projection
  intents, platform materialization, dependency projection, and repair flows
- `go/internal/relationships/` owns relationship extraction, including
  Terraform schema-driven evidence backed by the provider schemas in
  `github.com/eshu-hq/eshu-sdk/terraformschema`

This is the normal-path ownership. If a new collector or parser feature is
added, it belongs under these Go packages.

## Query And Admin Ownership

HTTP query handlers, authentication, Ask Eshu, and canonical OpenAPI assembly
are owned by the standalone `eshu-api` satellite repository; MCP transport and
tool execution are owned by the standalone `eshu-mcp` satellite repository.

This core repository keeps only the pure contract and metadata slices and the
core runtime lifecycle surfaces:

- `go/internal/runtime/apicontract/`: pure HTTP/MCP response DTOs, evidence/answer/packet
  shapes, playbook metadata, result-shape helpers, tool-catalog metadata, and
  the checked-in OpenAPI snapshot used by the CLI and capability-inventory gates
- `go/internal/runtime/`: `/healthz`, `/readyz`, `/metrics`, `/admin/status`,
  retry policy, runtime lifecycle, and `profile/` parsers
- `go/internal/status/`: request lifecycle and indexing completeness reporting

The CLI delegates read requests to `eshu-api` over HTTP rather than embedding
a second query server.

## Storage Ownership

All durable state is accessed through Go storage adapters:

- `go/internal/storage/postgres/`: facts, queues, content store, recovery,
  decisions, status, and lifecycle metadata
- `go/internal/storage/cypher/`: backend-neutral Cypher write contracts,
  canonical graph writers, edge helpers, retry wrappers, and write telemetry
- `go/internal/content/`: content shaping and persistence helpers layered over
  the Postgres store

## Terraform Provider Schemas

Terraform provider schema assets are first-class runtime inputs, not leftover
artifacts:

- the bundles and their resolver live in the
  `github.com/eshu-hq/eshu-sdk/terraformschema` module that `go/go.mod` pins
- `go/internal/relationships/` reads parser-emitted
  `parsed_file_data.terraform_resources` and related structured buckets
- runtime relationship extraction uses the schema resolver through
  `go/internal/relationships/`

If provider schemas move or change format, update both the runtime code and the
operator docs so the dependency remains explicit.

If another note disagrees with this page, treat this page and the published
runtime/workflow docs as the current architecture.

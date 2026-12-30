# Internal Packages

Internal packages own Eshu core runtime behavior behind the command binaries.
Keep package boundaries narrow and document the contract at the package or
exported identifier where another package depends on it.

This directory is a navigation root, not a Go package. Each child package has
its own `README.md` (architectural lens) and `doc.go` (godoc contract). Start
there.

Repository developer and CI helper binaries live in the separate nested tooling
module (`go/tools/go.mod`, under `go/tools/cmd/` and `go/tools/internal/devcmd/`);
shipped runtime services, verifier gates, and E2E mocks live under `go/cmd/`.
`TestParentModuleNeverImportsToolsModule` enforces that `go/` never imports
`go/tools/`.

## 4-layer acyclic architecture

Dependencies flow strictly downward from Layer 3 to Layer 0. Structural tests
in `go/internal/invariants/` enforce the boundaries:
`TestContractPackagesStayDependencyNeutral` keeps Layer 0 dependency-neutral,
`TestStorageHasNoUpwardImports` keeps Layer 1 at zero upward imports into
Layer 2/3, and `TestInternalTopLevelDirCount` caps top-level directories under
`go/internal/` at 35 (30 today).

```mermaid
flowchart TB
  subgraph "Layer 3 — Entrypoints & CLI"
    app[app]
    cli[cli]
  end
  subgraph "Layer 2 — Pipeline, Domain Services & Cross-Cutting"
    collector[collector]
    projector[projector]
    reducer[reducer]
    correlation[correlation]
    relationships[relationships]
    workflow[workflow]
    runtime[runtime]
    discovery[collector/discovery]
    content[content]
    search[search]
    semantic[semantic]
    status[status]
    recovery[recovery]
    replay[replay]
    conformance[conformance]
    env[env]
    security[security]
    telemetry[telemetry]
  end
  subgraph "Layer 1 — Storage (0 upward imports)"
    postgres[storage/postgres]
    cypher[storage/cypher]
  end
  subgraph "Layer 0 — Dependency-Neutral Contracts & Leaf DTOs"
    contract[contract/*]
    facts[facts + facts/envelope]
    scope[scope]
    graph[graph]
    leaf[contract/aws/ssmhost + tfstate]
  end

  app --> collector
  app --> projector
  app --> reducer
  app --> workflow
  cli --> app
  collector --> postgres
  projector --> postgres
  projector --> cypher
  reducer --> postgres
  reducer --> cypher
  workflow --> postgres
  postgres --> contract
  postgres --> facts
  postgres --> scope
  cypher --> contract
  cypher --> graph
```

## Directory catalog (30 top-level roots)

| Directory | Layer | Role |
| --- | --- | --- |
| `app/` | Layer 3 | Service lifecycle wiring, process runners, and host composition |
| `cli/` | Layer 3 | Core admin, repair, component host, and local supervisor commands |
| `collector/` | Layer 2 | Ingestion runtime, `gitsatellite/`, `github/`, `oci/`, and collector SDK host |
| `conformance/` | Layer 2 | Extension conformance suites and `catalog/` (capability catalog and surface inventory) |
| `content/` | Layer 2 | Content-store projection, dependency identity, and document shaping |
| `contract/` | Layer 0 | Strict dependency-neutral domain contracts, ports, IDs, `build/`, `invariant/`, `pkg/identity/`, `vulnsource/`, `iac/reachability/`, `crossplane/chain/`, `code/divergence/suppress/` |
| `correlation/` | Layer 2 | Correlation engine, rules, admission, `exposure/`, `extraction/`, and `reachability/` |
| `collector/discovery/` | Layer 2 | Source and target discovery helpers |
| `env/` | Layer 2 | Environment and configuration loading |
| `facts/envelope/` | Layer 0 | Canonical fact-envelope encoding and schema adapters (package `factenvelope`) |
| `facts/` | Layer 0 | Fact envelope types, domain fact models, and supply-impact snapshot DTOs |
| `graph/` | Layer 0 | Graph edge types (`edgetype/`), schema vocabulary, and shared graph models |
| `invariants/` | Gate | Repository-wide structural, layering, import-ban, and directory-cap tests |
| `projector/` | Layer 2 | Fact-to-graph and content projection workers and builders |
| `recovery/` | Layer 2 | Queue recovery, dead-letter replay, and repair routines |
| `reducer/` | Layer 2 | Cross-scope reduction, supply-chain impact, SBOM/attestation, and canonical graph materialization |
| `relationships/` | Layer 2 | Cross-plane and IaC relationship extractors and tfstate backend resolvers |
| `replay/` | Layer 2 | Deterministic replay harness and fixture drivers |
| `runtime/` | Layer 2 | Process runtime config, `apicontract/` (OpenAPI/MCP tool catalog), `freshness/`, and `schedule/` |
| `scope/` | Layer 0 | Collector scope identifiers, org/selection models, and `membership/` |
| `search/` | Layer 2 | Search indexing and text-matching helpers |
| `security/` | Layer 2 | Security helpers, `redact/`, and `cipher/` (secret encryption and detection) |
| `semantic/` | Layer 2 | Semantic code-entity extraction and projection |
| `contract/aws/ssmhost/` | Layer 0 | SSM host platform identity and attribute models |
| `status/` | Layer 2 | Operational status reporting and queue diagnostics |
| `storage/` | Layer 1 | Persistence adapters (`storage/postgres/`, `storage/cypher/`) with zero upward imports (`maxStorageUpwardImportPairs = 0`) |
| `telemetry/` | Layer 2 | OpenTelemetry metrics, spans, structured logging, and invariant reporter |
| `testutil/` | Gate | Shared Go test fixtures, repo-root locator, and Postgres proof helpers |
| `tfstate/` | Layer 0 | Terraform state parsing and resource models |
| `workflow/` | Layer 2 | Workflow orchestration, `cicd/`, `component/`, `planner/`, and `webhook/` |

## `storage/postgres` concern subpackage layout

`go/internal/storage/postgres/` organizes relational persistence into focused
concern subpackages under the permanent zero-upward-import storage layering
invariant (`maxStorageUpwardImportPairs = 0`, enforced by
`TestStorageHasNoUpwardImports` in `go/internal/invariants/storage_layering_test.go`):
no production file under `go/internal/storage/**` may import Layer 2 or Layer 3
packages, and leaf subpackages never import the `storage/postgres` root package.

| Subpackage | Responsibility |
| --- | --- |
| `storage/postgres/supply/winners` | Supply-chain impact canonical winners store, writer transaction composing `supply/fanout`, keyed/sharded/full-sweep maintenance, enrichment carry, and advisory/CVE winner reads |
| `storage/postgres/supply/fanout` | Supply-chain impact holder reopen/enqueue, supports upserts (`TxView`), asset-dirty trigger claims, and first-seen claims |
| `storage/postgres/supply/evidence` | Authorized supply-chain impact evidence loader, advisory-group projection enqueuer, holder reads, owner-scope/key-presence backfills, and fact-write-stop watch |
| `storage/postgres/queue/projector` | Projector work queue claim, lease heartbeat, atomic generation activation (`Ack`), fail/supersede, and post-commit wake |
| `storage/postgres/queue/reducer` | Reducer work queue claim/batch claim, conflict fencing, readiness gating, waiting-item parking/wakes/audit, and phase-wait wakes |
| `storage/postgres/facts/active` | Active-generation fact reads, security-alert reconciliation/partition/keyed loaders, and container-image identity streaming |
| `storage/postgres/facts/overlay` | Delta-chain overlay and union fact read models |
| `storage/postgres/status/store` | Operational `/admin/status` store, generation lifecycle, changed-since delta, and coordinator summary readers |
| `storage/postgres/identity` | Hosted user-management, credentials, MFA, memberships, sessions, and service-principal identity store |
| `storage/postgres/retention/generation` | Bounded superseded-generation retention pruning, delta-base protection, and retention event recording |
| `storage/postgres/aws/drift` | AWS and multi-cloud runtime drift admission writer, evidence loader, and finding stores |
| `storage/postgres/workflow/control` | Workflow coordinator run/work-item planning, claim lease fencing, and baseline plan persistence |
| `storage/postgres/retirement/store` | Operator repository and derived-scope retirement fencing, purge, and tombstone gating |
| `storage/postgres/content` | Content-store file, entity, and repository-ref writers and readers |
| `storage/postgres/intents` | Shared projection intent persistence, acceptance guards, and partition leases |
| `storage/postgres/search` | Curated search-document BM25 and write-fenced vector scope-state stores |
| `storage/postgres/internal/pgshared` | Shared Postgres SQL expression builders, backfill markers, snapshot/paging helpers, and wake-requeue deferral primitives |

## Where to start by intent

| If you want to ... | Start in |
| --- | --- |
| Understand how a repo becomes graph nodes | `collector/` (including `collector/gitsatellite/`), `facts/`, `projector/` |
| Find Layer 0 contracts, IDs, clock, queue models, or truth types | `contract/` (`actions/ref`, `build`, `clock`, `cpu`, `invariant`, `pkg/identity`, `queue`, `repo/identity`, `source/tool`, `str`, `truth`, `vulnsource`, `workload/id`) |
| Diagnose a stuck queue | `contract/queue/`, `recovery/`, `status/` |
| Add a new HTTP endpoint or query handler | `eshu-hq/eshu-api` satellite repository |
| Add a new MCP tool | `eshu-hq/eshu-mcp` satellite repository (and `runtime/apicontract/toolcatalog/` metadata) |
| Add or update user-facing CLI commands | `eshu-hq/eshu-cli` (core admin, repair, component host, and local supervisor commands live in `go/cmd/eshu-admin/` and `cli/`) |
| Work on external collector SDK contracts | `github.com/eshu-hq/eshu-sdk/*` |
| Work on internal repo/CI developer tools | `go/tools/internal/devcmd/` and `go/tools/cmd/` (shipped binaries live in `go/cmd/`) |
| Add a new IaC extractor | `relationships/`, then `correlation/rules/` |
| Add a new metric or span | `telemetry/` (then thread through callers) |
| Reason about correlation truth | `correlation/`, `correlation/engine/`, `correlation/admission/` |

## Per-package documentation convention

Every Go package directory under `go/internal/` carries two files:

- `doc.go` — the godoc contract (`go doc ./internal/<pkg>` prints it).
- `README.md` — architectural and operational lens for human readers,
  including pipeline-position and internal-flow mermaid diagrams.

Container directories without Go source (such as this directory, `contract/`,
`discovery/`, `env/`, `search/`, `semantic/`, and `storage/`) keep
`README.md` only.

## Dependencies

This directory has no Go source of its own; package-level dependencies follow
the 4-layer acyclic graph above and are documented in each child `README.md`
and `doc.go`.

## Telemetry

The OTEL contract for every internal package lives in `internal/telemetry`.
Packages that do not emit their own metrics or spans inherit it through the
callers that do. See `go/internal/telemetry/README.md` for the full metric,
span, and log-key catalog.

## Related docs

- `docs/public/architecture.md`
- `docs/public/reference/telemetry/index.md`
- `docs/public/deployment/service-runtimes.md`

# Internal Packages

Internal packages own Eshu core runtime behavior behind the command binaries.
Keep package boundaries narrow and document the contract at the package or
exported identifier where another package depends on it.

This directory is a navigation root, not a Go package. Each child package has
its own `README.md` (architectural lens) and `doc.go` (godoc contract). Start
there.

Repository developer and CI helper binaries live under `go/tools/internal/devcmd/`;
shipped runtime services, verifier gates, and E2E mocks live under `go/cmd/`.

## High-level layout

```mermaid
flowchart LR
  subgraph "Ingestion"
    gitsat[eshu-collector-git / eshu-parser satellites]
    collector[collector + collector/gitsatellite]
  end
  subgraph "Pipeline runtime"
    projector[projector]
    reducer[reducer]
    coordinator[coordinator]
    workflow[workflow]
  end
  subgraph "Contracts & Layer 0"
    contract[contract/*]
    apicontract[apicontract]
    bootstrapauth[core/bootstrapauth]
  end
  subgraph "State"
    facts[facts]
    scope[scope]
    recovery[recovery]
  end
  subgraph "Storage"
    cypher[storage/cypher]
    postgres[storage/postgres]
    localgraph[storage/localgraph]
  end
  subgraph "Cross-cutting"
    runtime[runtime]
    app[app]
    telemetry[telemetry]
    status[status]
  end

  gitsat --> collector
  collector --> facts
  facts --> projector
  projector --> reducer
  projector --> cypher
  reducer --> cypher
  facts --> postgres
  contract --> postgres
  contract --> cypher
  bootstrapauth --> postgres
  coordinator --> workflow
```

## Where to start by intent

| If you want to ... | Start in |
| --- | --- |
| Understand how a repo becomes graph nodes | `collector/` (including `collector/gitsatellite/` invoking `eshu-hq/eshu-collector-git` and `eshu-hq/eshu-parser`), `facts/`, `projector/` |
| Find Layer 0 contracts, IDs, clock, queue models, or truth types | `contract/` (`actions/ref`, `clock`, `cpu`, `queue`, `repo/identity`, `source/tool`, `str`, `truth`, `workload/id`) |
| Diagnose a stuck queue | `contract/queue/`, `recovery/`, `status/` |
| Add a new HTTP endpoint or query handler | `eshu-hq/eshu-api` satellite repository |
| Add a new MCP tool | `eshu-hq/eshu-mcp` satellite repository (and `apicontract/toolcatalog/` metadata) |
| Add or update user-facing CLI commands | `eshu-hq/eshu-cli` (core admin, repair, component host, and local supervisor commands live in `go/cmd/eshu/` and `cli/`) |
| Work on external collector SDK contracts | `github.com/eshu-hq/eshu-sdk/*` |
| Work on internal repo/CI developer tools | `go/tools/internal/devcmd/` (shipped binaries live in `go/cmd/`) |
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

This directory has no Go source of its own; package-level dependencies are
documented in each child `README.md` and `doc.go`.

## Telemetry

The OTEL contract for every internal package lives in `internal/telemetry`.
Packages that do not emit their own metrics or spans inherit it through the
callers that do. See `go/internal/telemetry/README.md` for the full metric,
span, and log-key catalog.

## Related docs

- `docs/public/architecture.md`
- `docs/public/reference/telemetry/index.md`
- `docs/public/deployment/service-runtimes.md`

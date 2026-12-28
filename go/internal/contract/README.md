# contract

Dependency-neutral Layer 0 domain contracts, value types, and port interfaces
shared across storage, projector, reducer, collector, and coordinator layers.

This directory is a navigation root, not a Go package. Every child package
under `go/internal/contract/` is a strict Layer 0 leaf enforced by
`TestContractPackagesStayDependencyNeutral` in `go/internal/invariants/`:
production code under `contract/` may import only the Go standard library,
`github.com/eshu-hq/eshu-sdk/...`, sibling `contract/` packages, and Layer 0
leaf peers (`scope`, `invariant`, `graph/edgetype`).

## Subpackages

| Package | Role |
| --- | --- |
| `actions/ref` | GitHub Actions workflow and action reference parsing and pinning checks |
| `canonical` | Canonical graph materialization rows and index-key bounds for Wave 1B inversion |
| `clock` | Injectable `Clock` seam (`System`, `NowFunc`, `Simulated`) for deterministic replay |
| `cpu` | Container-quota-aware `UsableCPUs` worker sizing |
| `domain` | Reducer domain vocabulary and generation freshness checks |
| `evidence` | Shared evidence-source tokens for graph writes |
| `failure` | Shared failure classes and sentinels for graph writes |
| `graph/write` | Cypher statement, executor, and write contracts for Wave 1B inversion |
| `intent` | Shared-intent rows, reports, and refresh/retract contracts |
| `model/advisory` | Advisory group DTOs and writers |
| `model/doc` | Documentation graph DTOs and writers |
| `model/incident` | Incident finding DTOs and writers |
| `model/kube` | Kubernetes topology DTOs |
| `model/ownership` | Cloud ownership DTOs |
| `model/semantic` | Semantic entity DTOs and writers |
| `model/supply` | Supply-chain graph DTOs and writers |
| `model/tfaddr` | Terraform address normalization and resource rows |
| `model/workitem` | Work-item graph DTOs and writers |
| `queue` | Durable work-item status, retry state, and failure record models |
| `repo/identity` | Canonical repository identity and remote URL normalization |
| `source/tool` | Closed canonical `source_tool` provenance vocabulary |
| `str` | Shared blank-aware string helpers (`FirstNonEmpty`) |
| `truth` | Evidence truth model aliases and deployment truth tier classification |
| `workload/id` | Canonical workload and workload-instance identifiers and selectors |

## Dependencies

Layer 0 only: zero imports into `storage/`, `reducer/`, `projector/`,
`collector/`, `coordinator/`, `runtime/`, or `testutil/`.

## Telemetry

Layer 0 contract packages emit no metrics or spans directly. Callers in higher
layers own OTEL instrumentation via `go/internal/telemetry`.

## Related docs

- `go/internal/README.md`
- `go/internal/invariants/README.md`

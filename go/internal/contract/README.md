# contract

Dependency-neutral Layer 0 domain contracts, value types, and port interfaces
shared across storage, projector, reducer, collector, and coordinator layers.

This directory is a navigation root, not a Go package. Every child package
under `go/internal/contract/` is a strict Layer 0 leaf enforced by
`TestContractPackagesStayDependencyNeutral` in `go/internal/invariants/`:
production code under `contract/` may import only the Go standard library,
`github.com/eshu-hq/eshu-sdk/...`, sibling `contract/` packages, and Layer 0
leaf peers (`scope`, `graph/edgetype`).

## Subpackages

| Package | Role |
| --- | --- |
| `advisory` | Advisory-group winner DTOs, winners reader port, and watermark failure classes |
| `aws/carry` | AWS carry-forward evidence slices and non-carried fact-kind predicates |
| `aws/drift` | AWS cloud runtime drift transaction and readiness failure classes |
| `aws/iam` | AWS IAM CAN_PERFORM cross-scope target lookup DTOs and loader port |
| `aws/ssmhost` | AWS SSM host inventory decoding, `EnvelopeView`, and stream-assessment helpers |
| `build` | Build version metadata (`Version`, `AppVersion`) and CLI buildinfo formatting |
| `cicd` | CI/CD completion-change gate constants, recorder port, and emit predicate |
| `cloud/inventory` | Cloud inventory and evidence records with loader ports and attribute allowlists |
| `cloud/join` | AWS sibling-target, global exposure, Cloudflare WAF, and ECS tfstate lookup ports |
| `cloud/tfstate` | Terraform state-to-cloud ARN match and Phase 2 cross-stack lookup DTOs and port |
| `code/call` | Code-call projection partition-key version and file-prefix helpers |
| `code/divergence` | Code-drift candidate DTOs and per-entity budgets |
| `code/divergence/suppress` | Code-divergence suppression types and matching helpers |
| `code/intel` | Code-reachability projection and code-root verdict DTOs |
| `code/value` | Interprocedural program-assembly DTOs (`ProgramInput`, `CallEdge`) |
| `code/value/affected` | Value-flow refresh signal key and emit gate |
| `code/value/cleanup` | Current-generation vocabulary for stale value-flow cleanup |
| `collector` | Collector crawl state, admission disposition, and dead-letter DTOs |
| `content` | Content projection result DTOs |
| `crossplane/chain` | Crossplane composition chain path helpers |
| `crossplane/targets` | Crossplane composition target key and store port |
| `cross/repo` | Cross-repo dependency projection row and refresh DTOs |
| `cross/scope` | Cross-scope readiness wait, dependency catalog, and completion DTOs |
| `drift/cloud` | AWS cloud runtime drift classification, image extraction, and attribute allowlists |
| `drift/multi` | Multi-cloud drift classification vocabulary |
| `drift/tf` | Terraform config-vs-state drift classification and address normalization |
| `fact/decode` | Quarantined-fact DTOs, `FactDecodeError`, partition helper, and writer port |
| `fact/load` | Scoped fact-loading ports, scope-generation pair keys, and workload signal key tables |
| `fact/write` | Fact-write execer port, batch bound, dedupe helper, and versioned rows |
| `freshness/aws` | AWS freshness trigger types and service-kind vocabulary |
| `freshness/gcp` | GCP freshness trigger types and parent-scope-kind enum |
| `iac/reachability` | Dead-IaC reachability analyzer and Kustomize/Terraform/Compose reference extraction |
| `incident` | Incident routing declared/raw evidence, repository correlation, and incident URL DTOs |
| `incident/finding` | Incident-to-security-finding evidence and key-row DTOs |
| `invariant` | Closed runtime invariant assertion names (`Always`, `Never`) and reporter hook |
| `maint/accepted` | Relationship-generation lookup func types |
| `maint/backstop` | Relationship-backstop DTOs, store ports, and bounds |
| `maint/obligation` | Activation-obligation DTOs, ports, defaults, and hold errors |
| `maint/producer` | Producer-activation DTOs, store port, and sentinels |
| `maint/request` | Scan/reindex request DTOs and the status request store port |
| `oci/identity` | Container image identity support-set transaction, prior support, publish verdict, and gate |
| `phase` | Graph-projection phase/keyspace vocabulary and publisher port |
| `pkg/identity` | Canonical package identity normalization, visibility, and alert reconciliation keys |
| `pkg/owner` | In-tree manifest package owner declaration DTO |
| `projector` | Projector work item, delta baseline, sweeper, and generic reducer intent contracts |
| `readiness` | Readiness-gate failure classes and producer-state DTOs |
| `reducer` | Reducer queue/batch ack superseded errors and execution-claim hooks |
| `relationship` | Relationship evidence models, catalog, stats, dedupe, and canonicalization |
| `retirement` | Repository/standalone retirement table census |
| `scanner` | Go-module reachability DTOs and stale-evidence fence types |
| `schedule` | Collector schedule derivation, budget, scan-interval, and exact-version contracts |
| `secrets/iam` | Secrets/IAM load stats, graph-projection follow-up writer, and readiness failure class |
| `service/catalog` | Service catalog readiness classes, lineage transaction ports, and evidence records |
| `actions/ref` | GitHub Actions workflow and action reference parsing and pinning checks |
| `canonical` | Canonical graph materialization rows and index-key bounds for the inversion |
| `clock` | Injectable `Clock` seam (`System`, `NowFunc`, `Simulated`) for deterministic replay |
| `cpu` | Container-quota-aware `UsableCPUs` worker sizing |
| `domain` | Reducer domain vocabulary and generation freshness checks |
| `evidence` | Shared evidence-source tokens for graph writes |
| `failure` | Shared failure classes and sentinels for graph writes |
| `graph/write` | Cypher statement, executor, and write contracts for the inversion |
| `intent` | Shared-intent rows, reports, and refresh/retract contracts |
| `model/advisory` | Advisory group DTOs and writers |
| `model/doc` | Documentation graph DTOs and writers |
| `model/fenced` | Generation-aware write `Fence` ordering, equality, and cell rendering |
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
| `str` | Shared blank-aware string and payload helpers (`FirstNonEmpty`, `PayloadStr`) |
| `truth` | Evidence truth model aliases and deployment truth tier classification |
| `vulnsource` | Shared vulnerability-source freshness, checkpoint, retry-state, and status enums |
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

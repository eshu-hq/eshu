# `go/internal/reducer/cloud`

## Ownership

Owns canonical cloud resource and cloud relationship materialization across AWS,
Azure, and GCP, cloud resource retraction, infrastructure platform extraction
and graph materialization, platform identity inference, and projected-source
edge ledger backfilling.

See `doc.go` for the package contract.

## Dependencies

- Depends on leaf reducer contracts (`contract`, `facts/payload`, `intents/readiness`,
  `facts/load`, `facts/decode`, `facts/schema`, `aws/cloud`, `aws/endpoint/join`,
  `engine/cross/scope`, `aws/exposure`, `toxic/combo`, `code/value`) and canonical
  graph/telemetry contracts.
- Never imports `go/internal/reducer` or higher-layer reducer subpackages
  (`workload`, `correlation`, `registry`).
- Update `fact_bindings.go` and regenerate `specs/fact-kind-registry.v1.yaml`
  when cloud fact-kind consumption changes.

## Telemetry & Operations

- Emits handler execution metrics, structured logs, and GCP materialization
  counters/histograms via `internal/telemetry` and `pkg/log`.
- Normalizes `region` on AWS, GCP, and Azure `:CloudResource` node rows with
  lowercase + trim (`normalizeToken`) so region facets collapse case variants
  while keeping empty regions blank.
- Publishes `canonical_nodes_committed` and endpoint-presence milestones so
  downstream relationship and secrets/IAM domains wait safely on committed
  cloud nodes.

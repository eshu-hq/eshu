# internal/reducer/aws/ec2/instance

## Purpose

Materializes EC2 instances as canonical `:CloudResource` graph nodes.
Identity property augmentation (`DomainEC2InstanceIdentityMaterialization`)
now runs as the bundled correlation-pack/v1 pack
`aws/ec2_instance_identity.yaml`.

- `DomainEC2InstanceNodeMaterialization` (PR-A): projects
  `ec2_instance_posture` facts into deterministic node rows keyed by the
  canonical `cloud_resource_uid`. The EC2 scanner deliberately emits no
  `aws_resource` inventory fact for instances, so this is the only path that
  materializes an EC2 instance as a node. After the write succeeds (or is a
  legitimate no-op for an empty generation) it publishes the
  `cloud_resource_uid` / `canonical_nodes_committed` phase under the distinct
  `ec2_instance_node_materialization:<scope>` entity key.

This package moved out of the flat `internal/reducer` root.

## Ownership boundary

This package owns the node additive domain definition and its handler, the
node-row extractor (with its tally and skip vocabulary), and the node
contract (one node per uid, lowercase-trimmed `region` property with raw
posture `region` preserved on retract liveness candidates, never a fabricated
endpoint, never user-data content / raw public IP / per-volume block devices).
The identity pack lives under `go/internal/correlation/pack/bundled/aws/`.

It does **not** own the `aws_resource`/`ec2_instance_posture` decoders
(`schema`), the CloudResource uid derivation (`join`),
quarantine (`decode`), the scoped fact read (`load`), or readiness
phases (`readiness`). Registration lives in `internal/reducer/registry`
(`defaults_additive_domains_cloud_nodes.go`,
`defaults_additive_domains_cloud_relationships.go`), the domain constants live
in `internal/reducer/domain.go` (with the dual-domain commentary in this
package's `doc.go`), and the Cypher node writers live under
`internal/storage/cypher`.

## Exported surface

- `NodeMaterializationDomainDefinition` — the root node registry
  (`defaults_additive_domains_cloud_nodes.go`)
- `EC2InstanceNodeMaterializationHandler` — the root registry above
- `EC2InstanceNodeWriter` — `cmd/reducer`; `defaults.go` declares
  `DefaultHandlers.EC2InstanceNodeWriter` with this type directly — no root
  compat file
- `ExtractEC2InstanceNodeRows`, `ExtractEC2InstanceNodeRowsWithSkips` — no
  cross-package caller today; kept exported for symmetry with the sibling
  extraction seams

See `doc.go` for the godoc-rendered contract.

## Dependencies

`reducer/contract`, `reducer/aws/endpoint/join`, `reducer/facts/decode`,
`reducer/facts/load`, `reducer/intents/readiness`, `reducer/facts/payload`,
`reducer/facts/schema`, `internal/facts`, `internal/telemetry`,
`internal/truth`, `pkg/log`, `sdk/go/factschema/aws/v1`. Never
`internal/reducer`, never a sibling family package.

## Telemetry

Two package instruments, both on the node domain: `eshu_dp_ec2_instance_nodes_total`
(dimensioned by `domain`) and `eshu_dp_ec2_instance_nodes_skipped_total`
(dimensioned by `skip_reason`). The nodes counter is recorded even at zero —
a zero count for a non-empty generation is itself a signal (every posture
fact lacked an identity) — while the skip tally is map-driven and emits only
nonzero skip reasons (`missing_identity` / `tombstone`), so a quiet
generation emits no per-reason series; the completion log is the
always-present record. Each node run's completion log carries `fact_count`,
`node_count`, `skipped_missing_identity`, `skipped_tombstone`, and per-stage
`load_facts` / `extract` / `graph_write` / `phase_publish` /
`total_duration_seconds` fields — the same fields the pre-move root file
logged. The identity domain now runs as a bundled rule pack covered by
`eshu_dp_rule_pack_outputs_total`, `eshu_dp_rule_pack_skipped_total`, and
`eshu_dp_rule_pack_stage_duration_seconds`.

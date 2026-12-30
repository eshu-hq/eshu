# internal/reducer/aws/ec2/profile

## Purpose

Projects `ec2_instance_posture` `instance_profile_arn` into canonical
`USES_PROFILE` edges from EC2 `:CloudResource` nodes to the IAM
instance-profile `:CloudResource` nodes they use. This is PR-B
(design doc). This
package moved out of the flat `internal/reducer` root.

## Ownership boundary

This package owns the USES_PROFILE edge-row extraction
(`ExtractEC2UsesProfileEdgeRows`, its tally, and its skip vocabulary), the
additive domain definition and its handler, and the edge contract (one edge
per source/target pair, never a fabricated endpoint, never a dangling node).

It does **not** own the `aws_resource`/`ec2_instance_posture` decoders
(`schema`), the CloudResource uid derivation (`join`), quarantine
(`decode`), the scoped fact read (`load`), or readiness phases
(`readiness`). Registration lives in `internal/reducer/registry`
(`defaults_additive_domains_cloud_posture.go`), the domain constant is folded
into `internal/reducer/domain.go` (with the edge-only contract commentary in
this package's `doc.go`), and the Cypher edge writer lives under
`internal/storage/cypher`.

## Exported surface

- `MaterializationDomainDefinition` — the root additive-domain registry
  (`defaults_additive_domains_cloud_posture.go`)
- `EC2UsesProfileMaterializationHandler` — the root additive-domain registry
- `EC2UsesProfileEdgeWriter` — `cmd/reducer`; `defaults.go` declares
  `DefaultHandlers.EC2UsesProfileEdgeWriter` with this type directly --
  no root compat file
- `ExtractEC2UsesProfileEdgeRows` — no cross-package caller today; kept
  exported for symmetry with the sibling extraction seams
  (`posture.ExtractRDSPostureRows`,
  `grant.ExtractS3ExternalPrincipalGrantRows`)
- `EC2UsesProfileNodesNotReadyFailureClass` —
  `internal/storage/postgres`'s readiness claim gate -- a storage contract
  literal, not just a Go identifier -- called directly, no root compat alias

See `doc.go` for the godoc-rendered contract.

## Dependencies

`reducer/contract`, `reducer/aws/endpoint/join`, `reducer/facts/decode`,
`reducer/facts/load`, `reducer/intents/readiness`, `reducer/facts/payload`,
`reducer/facts/schema`, `internal/facts`, `internal/graph/edgetype`,
`internal/telemetry`, `internal/truth`, `pkg/log`. Never `internal/reducer`,
never a sibling family package.

## Telemetry

Two package instruments: `eshu_dp_ec2_uses_profile_edges_total` (dimensioned
by `resolution_mode`) and `eshu_dp_ec2_uses_profile_skipped_total`
(dimensioned by `skip_reason`). Both tally maps are map-driven — `resolved`
emits only observed resolution modes and `skipped` emits only nonzero skip
reasons (`source_unresolved` / `target_unresolved`) — so a generation with no
projectable edges emits no per-mode series; the completion log is the
always-present record. Each handler run's completion log carries
`resource_fact_count`, `posture_fact_count`, `edge_count`,
`resolved_by_mode`, `skipped_by_reason`, `skip_retract`, and per-stage
`load_facts` / `resolve` / `retract` / `graph_write` /
`total_duration_seconds` fields — the same fields the pre-move root file
logged. The run is also covered by the shared
`reducer.ec2_uses_profile_materialization` span.

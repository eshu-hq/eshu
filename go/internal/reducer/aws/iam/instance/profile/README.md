# internal/reducer/aws/iam/instance/profile

## Purpose

Projects IAM instance-profile `aws_resource` `role_arns` into canonical
`HAS_ROLE` edges from instance-profile `:CloudResource` nodes to the IAM
role `:CloudResource` nodes they attach. This is. The family is
the middle edge in Eshu's EC2 blast-radius chain (EC2 → instance-profile →
role → `CAN_ESCALATE_TO`): the profile target nodes it resolves against are
materialized by `DomainAWSResourceMaterialization`, and the source
profile nodes are the same `aws_iam_instance_profile` resources the
`reducer/aws/ec2/profile` edge points at (PR-B). This package moved out of the
flat `internal/reducer` root.

## Ownership boundary

This package owns the HAS_ROLE edge-row extraction
(`ExtractIAMInstanceProfileRoleEdgeRows`, its tally, its skip vocabulary,
and the role ARN join index), the additive domain definition and its
handler, the edge contract (one edge per profile/role pair, never a
fabricated endpoint, never a dangling node), the evidence-source constant
(plus its exported alias for the Ifá materialized-edge offline guard), and the readiness-miss failure class.

It does **not** own the `aws_resource` decoder (`schema`), the
`role_arns` typed-attribute accessor (`sdk/go/factschema/aws/v1`),
the CloudResource uid derivation (`join`), quarantine (`decode`),
the scoped fact read (`load`), readiness phases (`readiness`), or the IAM
role resource-type token (`reducer/aws/iam/policy`, a shared IAM-vocabulary leaf
per the `permissions` precedent). Registration lives in
`internal/reducer/registry` (`defaults_additive_domains_cloud_posture.go`),
the domain constant is folded into `internal/reducer/domain.go` (with the
edge-only contract commentary in this package's `doc.go`), the
`DefaultHandlers.IAMInstanceProfileRoleEdgeWriter` field type lives in
`internal/reducer/registry/defaults.go`, and the Cypher edge writer lives under
`internal/storage/cypher`.

## Exported surface

- `MaterializationDomainDefinition` — the root additive-domain registry
  (`defaults_additive_domains_cloud_posture.go`)
- `IAMInstanceProfileRoleMaterializationHandler` — the root
  additive-domain registry
- `IAMInstanceProfileRoleEdgeWriter` — `cmd/reducer`; `defaults.go`
  declares `DefaultHandlers.IAMInstanceProfileRoleEdgeWriter` with this type
  directly — no root compat file
- `ExtractIAMInstanceProfileRoleEdgeRows` — no cross-package caller today;
  kept exported for symmetry with the sibling extraction seams
  (`profile.ExtractEC2UsesProfileEdgeRows`,
  `posture.ExtractRDSPostureRows`)
- `IAMInstanceProfileRoleEvidenceSource` — the Ifá materialized-edge
  offline guard; an alias of the unexported constant so the two
  cannot drift
- `IAMInstanceProfileRoleNodesNotReadyFailureClass` —
  `internal/storage/postgres`'s readiness claim gate — a storage contract
  literal, not just a Go identifier — called directly, no root compat alias

See `doc.go` for the godoc-rendered contract.

## Dependencies

`reducer/contract`, `reducer/aws/endpoint/join`, `reducer/facts/decode`,
`reducer/facts/load`, `reducer/intents/readiness`, `reducer/aws/iam/policy`,
`reducer/facts/payload`, `reducer/facts/schema`, `internal/facts`,
`internal/graph/edgetype`, `internal/telemetry`, `internal/truth`,
`pkg/log`. Never `internal/reducer`, never a sibling family package
besides the shared `policy` vocabulary leaf.

## Telemetry

Two package instruments: `eshu_dp_iam_instance_profile_role_edges_total`
(dimensioned by `resolution_mode`) and
`eshu_dp_iam_instance_profile_role_skipped_total` (dimensioned by
`skip_reason`). Both tally maps are map-driven — `resolved` emits only
observed resolution modes and `skipped` emits only nonzero skip reasons
(`source_unresolved` / `target_unresolved`) — so a generation with no
projectable edges emits no per-mode series; the completion log is the
always-present record. Each handler run's completion log carries
`resource_fact_count`, `edge_count`, `resolved_by_mode`,
`skipped_by_reason`, `skip_retract`, and per-stage `load_facts` / `resolve`
/ `retract` / `graph_write` / `total_duration_seconds` fields — the same
fields the pre-move root file logged. The run is also covered by the shared
`reducer.iam_instance_profile_role_materialization` span.

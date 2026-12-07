# Terraform state cloud materialization projector intents

## Purpose

This package recognizes AWS cloud resource observation (`aws_resource` or
`ec2_instance_posture`) for one scope generation and builds the
`DomainTerraformStateCloudMaterialization` reducer intent that drives exact
`(:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource)` graph projection.
Triggering on persistent AWS resource/posture presence guarantees retract-first
cleanup runs even when active state links disappear.

## Ownership boundary

This package owns only the trigger selection and `ReducerIntent` value. Root
`internal/projector/runtime` owns lookup construction, call order, queue writes,
and telemetry. The reducer's `cloud/tfstate.Handler` owns readiness gating,
migration-180 active state ARN matching, ambiguity suppression, and graph
write/retract execution.

## Exported surface

- `BuildTerraformStateCloudMaterializationReducerIntent` builds the
  `terraform_state_cloud_materialization` intent anchored to the earliest
  `aws_resource` fact (keyed on `aws_resource_materialization:<scope>`) or, if
  only `ec2_instance_posture` is present, the earliest posture fact (keyed on
  `ec2_instance_node_materialization:<scope>`).
- `BuildTerraformCatalogProjectionReducerIntent` builds the
  `terraform_catalog_projection` intent whenever a scope generation contains an
  active `file` fact carrying Terraform provider/module buckets or an active
  `terraform_state_provider_binding` fact (`#12225`).

## Dependencies

Depends only on `internal/facts`, `internal/facts/cloud`,
`internal/projector/intent`, and `internal/reducer`. Must not import
`internal/projector` or `internal/projector/runtime`.

## Telemetry

Root intent enqueue uses `eshu_dp_reducer_intents_enqueued_total`; the reducer
handler records `reducer.terraform_state_cloud_materialization` spans and
`eshu_dp_tfstate_cloud_edges_total{outcome}`.

## Gotchas / invariants

- `EntityKey` matches the upstream node builder's acceptance unit
  (`aws_resource_materialization:<scope>` or
  `ec2_instance_node_materialization:<scope>`) so the durable Postgres claim
  gate and `Handler.ReadinessLookup` wait on `PhaseCanonicalNodesCommitted`.

## Verification

Run `go -C go test -count=1 ./internal/projector/...`.

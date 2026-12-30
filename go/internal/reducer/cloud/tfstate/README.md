# Terraform state cloud materialization (`reducer/cloud/tfstate`)

`cloud/tfstate` implements `DomainTerraformStateCloudMaterialization`, joining active `terraform_state_resource` ARNs against committed AWS `:CloudResource` UIDs and materializing `(:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource)` edges without fabricating endpoints.

## Purpose and ownership boundary

This package owns readiness gating against `readiness.KeyspaceCloudResourceUID` (`canonical_nodes_committed`), candidate extraction from `aws_resource` and `ec2_instance_posture` envelopes, exact-only arbitration over active state matches, `:TerraformStateResource` node-existence verification (`StateNodeExistenceLookup` / `GraphStateNodeExistenceLookup`), and per-generation retract/write orchestration. Graph Cypher generation lives in `internal/storage/cypher/cloud/tfstate`; Postgres state lookup lives in `internal/storage/postgres`.

## Exported surface

- `MaterializationDomainDefinition` returns the additive domain contract for `DomainTerraformStateCloudMaterialization`.
- `Handler` reduces scope-generation intents into `APPLIED_AS` graph edge retracts and writes.
- `ActiveStateARNMatch`, `StateARNLookup`, `StateNodeExistenceLookup`, `TargetNodeExistenceLookup`, `GraphQueryRunner`, `GraphStateNodeExistenceLookup`, `AppliedAsEdgeWriter`, `CrossStackLookup`, and `CrossStackEdgeWriter` define the storage ports and graph existence lookups (Phase 1 exact `APPLIED_AS` and Phase 2 cross-stack / normalized tag correlation).
- `TerraformStateCloudNodesNotReadyFailureClass` names the non-counting retryable deferral class.

## Dependencies

Depends on `internal/facts`, `internal/facts/cloud`, `internal/facts/contract`, `internal/reducer/contract`, `internal/reducer/aws/endpoint/join`, `internal/reducer/aws/ec2/instance`, `internal/reducer/facts/decode`, `internal/reducer/facts/load`, `internal/reducer/intents/readiness`, `internal/reducer/facts/payload`, `internal/reducer/facts/schema`, `internal/telemetry`, and `internal/truth`.

## Telemetry

Emits `eshu_dp_tfstate_cloud_edges_total{outcome}` (`materialized`, `unmanaged`, `ambiguous`, `skipped`), `eshu_dp_tfstate_cross_stack_edges_total{edge_type, outcome}`, and `eshu_dp_tfstate_tag_correlations_total{outcome}` (`matched_unambiguous`, `ambiguous_refused`, `skipped`, `truncated`, where `truncated` records `MaxRows` bounding in `CrossStackStore`), and wraps runs in span `reducer.terraform_state_cloud_materialization`. `EvidenceSummary` and structured completion logs include Phase 1 (`APPLIED_AS`) and Phase 2 (`APPLIED_FROM_MODULE`, `READS_REMOTE_STATE`, `READS_CLOUD_RESOURCE`, `TAG_CORRELATED_WITH`) counts plus `source_not_materialized_count`.

## Gotchas and invariants

- **Exact-only & scoped 1:1 promotion**: zero `APPLIED_AS` edges are emitted when more than one active state scope or address claims the same ARN. Phase 2 ARN module touches enforce the same unique-ARN guard, managed physical-anchor module touches require 1:1 uniqueness on both state and cloud sides, and canonical tag correlation (`TAG_CORRELATED_WITH`) enforces per-cloud-intent-scope (`intent.ScopeID`) 1:1 bipartite uniqueness against active Terraform state scopes (state collisions within a cloud batch fail closed).
- **No fabricated endpoints**: Cypher uses `MATCH (source:TerraformStateResource {uid}) MATCH (target:CloudResource {uid}) MERGE (source)-[rel:APPLIED_AS]->(target)`.
- **Existence-checked writes and counts**: before retracting/writing or emitting metrics, `Handler` queries `StateNodeExistence` for every distinct `source_uid` and reclassifies absent cross-scope `:TerraformStateResource` nodes as `skipped` (`source_not_materialized`), excluding them from `WriteAppliedAsEdges`, `CanonicalWrites`, and `outcome="materialized"`.
- **Truncation-safe Phase 2 retraction**: when `CrossStackEvidence.Truncated` is true (any paginated lookup hit `MaxRows`), Phase 2 logs WARN and skips retracting previously materialized Phase 2 edges while still merging the bounded prefix.

## Verification

Run `go -C go test -count=1 ./internal/reducer/cloud/tfstate/...`.

# internal/reducer/workload/cloud/gcp

GCP label anchors for workload `USES` edges (#12263).

`ExtractRows` reads `gcp_cloud_resource` facts and returns rows for
`(WorkloadInstance)-[:USES]->(CloudResource)`. The reducer's
`WorkloadCloudRelationshipMaterializationHandler` merges them with its AWS
rows. The edge writer only MATCHes both endpoints.

## Rules

| Input | Result |
| --- | --- |
| `labels["eshu-workload"]` and `labels["eshu-environment"]` both valid | one row, `workload_id = workload:<value>` |
| either label missing | skipped: `missing_workload_anchor` or `missing_environment` |
| value outside `^[a-z0-9][a-z0-9_-]{0,62}$` (redaction markers included) | skipped: `anchor_redacted_or_invalid` |
| `labels` not an object, or a non-string value | fact quarantined as `input_invalid` |
| facts for one CloudResource uid name two workloads or environments | skipped: `ambiguous_anchor`, no row |
| blank `full_resource_name` or `asset_type` | skipped: `missing_cloud_resource_identity` |

Rows use `relationship_basis=gcp_resource_label_anchor`,
`resolution_mode=explicit_workload_anchor`, and
`service_anchor_source=label:eshu-workload`. They never carry
`workload_repository_id`. The AWS row shape is unchanged.

## Wiring

`projector/workload/cloud` enqueues the intent with entity key
`gcp_resource_materialization:<scope>`, so the handler waits for the GCP
CloudResource nodes before it writes.

No-Observability-Change: skip counts flow into the handler's existing
evidence summary and `eshu_dp_reducer_input_invalid_facts_total`.

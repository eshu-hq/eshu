# Cloud resource writers

Shared CloudResource graph writers: the node writer
(`node_writer.go`, including the `ifadeterminismteeth`
build-tag split), the AWS relationship edge writer
(`edge_writer.go`, delegating to `storage/cypher/generic.CloudEdgeWriter`),
and the CloudResource retract dispatch
the provider leaves anchor on. Cloud-wide cross-cutting dispatch, registry,
search-key, and retry-classification tests that span several cloud leaves
also live here, because the root package cannot import this leaf.

## Consumers

- `go/cmd/reducer` constructs `resource.CloudResourceNodeWriter` and
  `resource.CloudResourceEdgeWriter` directly.
- Provider leaves anchor their retract dispatch on the shared
  CloudResource edge contract.

## Node scope

`WriteCloudResourceNodes` stamps each row's `scope_id`, the source collector
scope of the row's fact, on the node. The row builders (AWS, GCP,
Azure, Cloudflare) set it before the owner gate, which writes only the
winning contributor's row, so the node carries the winner's scope. A row
with an empty or missing `scope_id` keeps the node's existing value. The
scoped topology grant (`query/kubernetes/graph_grant.go`) admits a
CloudResource by this property. Edge retracts still filter on the edge's own
`scope_id`, because the node's value names only one of the scopes that
observe it.

## Canonical relationship edges

`WriteCloudResourceEdges` maps AWS relationship edges with
`relationship_type = "ecs_task_runs_on_ec2_instance"` targeting
`aws_ec2_instance` onto the canonical `RUNS_ON` relationship type so host blast
radius and container-image traversals can follow ECS tasks running on EC2
instances. All other AWS relationship types remain open under the `AWS_` prefix
after fail-closed non-empty `[A-Za-z0-9_]` (no whitespace) charset validation
before interpolation (other providers remain `GCP_*`, `AZURE_*`,
`CLOUDFLARE_*`).

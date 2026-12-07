# Cloud AWS VPC Lateral Reachability Writer

Writes bounded `(:CloudResource)-[:CAN_REACH_LATERALLY]->(:CloudResource)` edges
from evaluated security-group and VPC/peering/TGW/endpoint topology without
fabricating missing `:CloudResource` nodes (`reachability_writer.go`).

## Consumers

- `go/cmd/reducer` constructs `VPCLateralReachabilityWriter`.
- `go/internal/reducer/secgroup` invokes Phase 2 lateral reachability writes and retracts.
- `go/internal/storage/cypher/edge/materialized` registers the `vpc_lateral_reachability` family.

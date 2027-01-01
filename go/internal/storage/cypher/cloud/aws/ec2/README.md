# Cloud AWS EC2 writers

AWS EC2 graph writers: instance nodes (`instance_node_writer.go`) and
internet exposure (`internet_exposure_node_writer.go`). EC2 uses-profile
edges, block-device KMS posture properties, and instance identity properties
write through `storage/cypher/generic` via declarative correlation rule packs.
The posture live test lives here because most of its cases are EC2 writers.

## Consumers

- `go/cmd/reducer` constructs the EC2 writers directly.

## Node scope

`WriteEC2InstanceNodes` stamps the row's source `scope_id` on the instance
CloudResource node with the same non-clobbering rule as the shared
CloudResource writer: a row with an empty or missing `scope_id`
keeps the node's existing value. The internet-exposure writer is a lock-only
overlay with no owner-ledger winner, so it writes its own `*_scope_id`
properties and never the node's `scope_id`.
`EC2InternetExposureNodeWriter` writes only its disjoint
`ec2_direct_exposure_tier` and `ec2_direct_open_internet_ports` component
properties and synthesizes canonical `exposure_tier` and deduplicated sorted
`open_internet_ports` from `(ec2_direct_*, indirect_*)` on both upsert and
retract so direct and indirect exposure remain race-safe and idempotent.

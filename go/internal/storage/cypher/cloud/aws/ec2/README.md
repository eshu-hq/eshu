# Cloud AWS EC2 writers

AWS EC2 graph writers: instance nodes (`instance_node_writer.go`),
instance identity (`instance_identity_node_writer.go`), internet
exposure (`internet_exposure_node_writer.go`), block-device KMS posture
(`block_device_kms_posture_node_writer.go`), and the uses-profile edge
(`uses_profile_edge_writer.go`). The posture live test lives here
because most of its cases are EC2 writers.

## Consumers

- `go/cmd/reducer` constructs the EC2 writers directly.
- The `edge/materialized` registry reads the uses-profile retract and
  identity constants directly.

## Node scope

`WriteEC2InstanceNodes` stamps the row's source `scope_id` on the instance
CloudResource node with the same non-clobbering rule as the shared
CloudResource writer (#12427): a row with an empty or missing `scope_id`
keeps the node's existing value. The identity, internet-exposure, and KMS
posture writers are lock-only overlays with no owner-ledger winner, so they
write their own `*_scope_id` properties and never the node's `scope_id`.
`EC2InternetExposureNodeWriter` writes only its disjoint
`ec2_direct_exposure_tier` and `ec2_direct_open_internet_ports` component
properties and synthesizes canonical `exposure_tier` and deduplicated sorted
`open_internet_ports` from `(ec2_direct_*, indirect_*)` on both upsert and
retract so direct and indirect exposure remain race-safe and idempotent.

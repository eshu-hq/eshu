# Cloud AWS security-group writers

AWS security-group graph writers: the reachability edge writer
(`security_reachability_edge_writer.go`) with its projected-source
ledger (`security_reachability_edge_writer_ledger.go`) for
UID-anchored retracts. CidrBlock/PrefixList endpoint nodes write through
`storage/cypher/generic` via the bundled security-group CIDR rule pack.

## Consumers

- `go/cmd/reducer` constructs the security-group writers directly.
- The `edge/materialized` registry reads the reachability retract and
  identity constants directly, never a copy of their text.

# go/internal/contract/aws/drift

Dependency-neutral contracts for AWS cloud runtime drift admission and
readiness failure classes shared between `go/internal/storage/postgres` and
`go/internal/reducer/awscloud`.

## Exports

- `AWSCloudRuntimeDriftTx` — narrow transaction interface for drift admission.
- `AWSCloudRuntimeDriftStatePendingFailureClass` — non-counting retry class for
  pending Terraform state snapshots.
- `AWSCloudRuntimeDriftWriteSupersededFailureClass` — non-counting retry class
  for superseded drift admission writes.
- `AWSCloudImageNodesNotReadyFailureClass` — non-counting retry class for
  uncommitted cloud-image endpoint nodes.

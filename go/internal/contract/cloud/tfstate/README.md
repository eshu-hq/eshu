# go/internal/contract/cloud/tfstate

Dependency-neutral contracts for Terraform state-to-cloud correlation shared
between `go/internal/storage/postgres` (`postgres` and `postgres/tfstate`) and
`go/internal/reducer/cloud/tfstate`.

## Exports

- `TerraformStateCloudNodesNotReadyFailureClass` — non-counting readiness retry
  class.
- `ActiveStateARNMatch` — active Terraform state ARN match row.
- `CrossStackQuery`, `DataCloudStateMatch`, `ManagedAnchorStateMatch`,
  `ExternalModuleCallMeta`, `RemoteStateReadEvidence`,
  `TagStateCandidateEvidence`, `CrossStackEvidence`, `CrossStackLookup` —
  Phase 2 cross-stack lookup types and interface.

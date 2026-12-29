# remote

Terraform `data "terraform_remote_state"` read extraction (`ExtractTerraformRemoteStateReads`) and canonical backend resolution (`ResolveTerraformRemoteStateEvidence`). `go/internal/relationships` aliases these symbols.

## Dependencies

Depends on the standard library, `go/internal/tfstate`, `go/internal/tfstate/resolver`, and `go/internal/contract/relationship`.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/tfstate/README.md`

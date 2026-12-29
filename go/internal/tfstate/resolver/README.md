# backend

Terraform backend locator and remote-state key ownership resolution (`CommitAnchor`, `TerraformBackendRow`, `TerraformBackendQuery`, `BatchTerraformBackendQuery`, `StateKeyBackendQuery`, `BackendLocatorKey`, `BackendStateKey`, `StateKeyOwner`, `StateKeyRequest`, `Resolver`, `MatchStateKeyOwners`). `go/internal/relationships/tfstatebackend` aliases these symbols.

## Dependencies

Depends only on the standard library and `go/internal/tfstate`.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/tfstate/README.md`

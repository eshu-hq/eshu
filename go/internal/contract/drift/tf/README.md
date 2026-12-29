# tf

Layer 0 Terraform config-vs-state drift contracts (`TerraformConfigStateDriftPackName`, `ResourceRow`, `AddressedRow`, `ResourceAddressKey`, `ParseModuleChainAndResource`, `StripTrailingIndexSuffix`). `go/internal/correlation/drift/tfconfigstate` and `go/internal/correlation/rules` alias them; storage imports them here.

## Dependencies

Layer 0 only: standard library only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

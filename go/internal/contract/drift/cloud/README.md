# cloud

Layer 0 cloud-runtime drift contracts (`FindingKind`, `ManagementStatus*`, `ModuleBacking`, `ResourceRow`, `AddressedRow`, `Classify`, `ClassifyValueComparison`, `ClassifyValueDrift`, `ClassifyContainerImageDrift`, `ValueAttributeAllowlistFor`, `ExtractDeclaredContainerImages`, `ExtractObservedContainerImages`). `go/internal/correlation/drift/cloudruntime` aliases them; storage imports them here.

## Dependencies

Layer 0 only: standard library only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

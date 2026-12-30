# crossplane

Container for Layer 0 Crossplane composition chain contracts (`chain/`) and composition target contracts (`targets/`).

## Dependencies

Layer 0 only: standard library and sibling `contract/` packages only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

## Subpackages

- `chain/`: Crossplane composition chain path helpers (package `crossplanepath`).
- `targets/`: Crossplane composition target keys and store port (package `targets`).

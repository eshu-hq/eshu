# cross

Parent namespace for Layer 0 cross-plane, cross-scope, and cross-repo contracts.

## Subpackages

- `go/internal/contract/cross/plane`: Cross-plane target constants and helpers.
- `go/internal/contract/cross/scope`: Cross-scope completion edges, producer readiness, readiness-wait ledger, and completion lease/result DTOs.
- `go/internal/contract/cross/repo`: Cross-repo resolution own-gate producer lookup, upsert/wake results, and generation replace contracts.

Container for Layer 0 cross-scope contracts (`plane/`).
## Dependencies

Layer 0 only: standard library only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

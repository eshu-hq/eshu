# retirement

Layer 0 retirement table census (`RetireTableEntry`,
`RetireTableDispositions`, `StandaloneExplicitDeleteTables`).

The reducer retirement package aliases these definitions; storage
adapters read the census here directly.

## Dependencies

Layer 0 only: standard library only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

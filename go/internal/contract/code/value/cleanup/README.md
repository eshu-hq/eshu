# code/value/cleanup

`CurrentGeneration` and the `CurrentGenerationReader` port for bounded stale value-flow cleanup. The reducer cleanup package aliases them; storage imports them here.
## Dependencies

Layer 0 only: standard library and `eshu-sdk` only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

# maint/request

`ScanRequest`, `ReindexRequest`, `RepositoryReindexRequest`, `RequestState` vocabulary, and the `StatusRequestStore` port. The runtime package aliases them and keeps the HTTP handler; storage imports them here.
## Dependencies

Layer 0 only: standard library only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

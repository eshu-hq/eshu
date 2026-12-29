# maint/backstop

Backstop partition/candidate/corpus/window DTOs, `Store`/`LeaseStore` ports, default bounds, and `ErrLeaseLost`. The reducer backstop package aliases them and keeps the runner; storage imports them here.
## Dependencies

Layer 0 only: standard library and sibling `contract/` packages only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

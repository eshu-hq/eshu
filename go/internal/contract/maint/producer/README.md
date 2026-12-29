# maint/producer

Producer-activation obligation DTOs, the `Store` port, settle outcomes, and lease/lock sentinels. The reducer producer package aliases them and keeps the runner; storage imports them here.
## Dependencies

Layer 0 only: standard library and sibling `contract/` packages only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

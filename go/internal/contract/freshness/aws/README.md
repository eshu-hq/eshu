# freshness/aws

AWS event-driven freshness trigger types (`Trigger`, `StoredTrigger`, `EventKind`, `TriggerStatus`) and the schedulable service-kind vocabulary. The coordinator package aliases these types; storage adapters import them here directly.
## Dependencies

Layer 0 only: standard library and sibling `contract/` packages only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

# phase

Layer 0 graph-projection phase contract (`Phase`, `Keyspace`, `PhaseKey`,
`PhaseState`, `PhasePublisher`, `PhaseRepair`, `ReadinessLookup`,
`ReadinessPrefetch`, `EndpointPresenceRow`, endpoint-presence ports).

The reducer gpphase package aliases these definitions and keeps the
`StateForIntentValue` adapter for durable intent values; storage adapters
import this package directly.

## Dependencies

Layer 0 only: standard library only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`

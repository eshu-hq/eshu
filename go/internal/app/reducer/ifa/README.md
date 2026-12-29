# internal/app/reducer/ifa

Build-tagged fault-injection and lease-expiry barrier wiring for the
`eshu-reducer` graph write chain.

## Responsibilities

- Composes the graph write chain (`lease_expiry_chain.go`): fault decorator ->
  backpressure permit gate -> lease-expiry barrier.
- Under `-tags ifafaultinjection`, wires `ESHU_IFA_FAULT_SCRIPT`
  (`fault_wiring.go`) and `ESHU_IFA_LEASE_EXPIRY_BARRIER`
  (`lease_expiry_barrier.go`).
- Under default builds (`!ifafaultinjection`), compiles to pure pass-through
  stubs (`fault_wiring_off.go`, `lease_expiry_barrier_off.go`) that never read
  fault environment variables or link fault-injection code.

## Dependencies

- Imports `internal/app/reducer/graph`, `internal/reducer`,
  `internal/storage/cypher`, `internal/telemetry`, and (under
  `ifafaultinjection`) `internal/storage/cypher/fault/script` and
  `internal/storage/cypher/fault/executor`.

## Telemetry and Operations

- Logs a warning when `ESHU_IFA_FAULT_SCRIPT` is active in a tagged build.
- Default production binaries exclude all fault-injection logic at compile
  time via `//go:build !ifafaultinjection`.

# storage/cypher/fault

Namespace for the test-only fault-injection executors behind the Cypher
`Executor` seam.

- `script/` — the versioned, fail-closed fault-script schema (`Script`,
  `FaultOp`, `Trigger`, `Target`, `Kind*`/`Lane*` constants, and
  `Parse`/`Load`/`Validate`) with zero internal imports.
- `executor/` — the `FaultingExecutor` decorator (live under the
  `ifafaultinjection` build tag) plus the no-op stub every other tag links.

This parent carries documentation only. The fault vocabulary (which faults
exist and what they mean) is owned by `go/internal/storage/cypher/fault/script`
(and re-exported by `go/internal/replay/faultreplay` for the hermetic runner);
the reducer wiring that installs the decorator is owned by
`go/internal/app/reducer/ifa` (`fault_wiring.go`, same build tag). Nothing in
the default production build links through this subtree beyond the stub's
`faultscript.Script` type in one signature.

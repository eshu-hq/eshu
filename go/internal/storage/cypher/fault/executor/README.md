# storage/cypher/fault/executor

Test-only fault-injection decorator for the Cypher `Executor` seam.

## What lives here

- `fault.go` (build tag `ifafaultinjection`) — `FaultingExecutor`, which
  wraps a parent-package `cypher.Executor` and applies three scripted faults
  from the `storage/cypher/fault/script` vocabulary: fail-graph-write-once-then-succeed
  (queue-retry and executor-retry lanes),
  restart-backend-between-phase-groups, and hold-statement-before-delegation
  (see `hold.go`). Unscripted capabilities delegate to
  the inner executor; an inner that lacks a grouped, phase-grouped, or
  probe surface fails closed instead of silently skipping.
- `hold.go` (same tag) — the hold-statement-before-delegation seam:
  one-shot engage on an operation substring, synchronous marker write naming
  the matched statement, then block on sentinel-removal/`ctx.Done()` without
  ever delegating while held. Split from `fault.go` to hold the repo's
  500-line file cap.
- `marker.go` (same tag) — the once-fired marker and restart trigger
  record: how an out-of-process gate learns the once-fault fired and on
  which statement. Same cap split as `hold.go`.
- `off.go` (build tag `!ifafaultinjection`) — `NewFaultingExecutor` as a
  no-op returning the inner executor unchanged, so default builds link no
  fault machinery (including no hold: a hold blocking outside the tag would
  hang production writes).

## Where this fits

```mermaid
flowchart LR
  W["cmd/reducer\nwrapIfaFaultExecutor\n(tag ifafaultinjection)"] --> F["fault/executor.FaultingExecutor"]
  F --> E["cypher.Executor\n(inner chain)"]
  V["fault/script.Script\n(vocabulary)"] --> F
```

The only production caller is `go/cmd/reducer/ifa_fault_wiring.go`, which
constructs the decorator from `ESHU_IFA_FAULT_SCRIPT` and arms its
executor-retry lane below the reducer's persistent `RetryingExecutor`.
The deferred Docker gate `scripts/verify-ifa-fault-injection.sh` is the
live proof; unit proof is the tagged tests in this directory.

## Invariants

- No Cypher text lives here: the decorator matches on statement ordinals
  and substrings (the hold's `operation_match` included) but never authors
  statements, so a move cannot change projected graph truth.
- The hold's marker (`<sentinel>.statement-held`) and the once marker
  (`<sentinel>.once-fired`) both derive from the wiring's sentinel path, so
  the gate derives each from the fault-script path the same way; the
  Go/shell write-failure prefix mirror is pinned by
  `scripts/tests/test-verify-ifa-fault-injection.sh`.
- `HoldFired()` turns true only after the hold marker write returns.
  A separate `holdEngaged` flag carries the one-winner CompareAndSwap, so an
  in-process observer that sees the hold as fired can read the marker, unless
  the write failed. A failed write still marks the hold fired and prints the
  `HoldMarkerWriteFailedPrefix` line to stderr; the shell gate then reports
  the missing marker, so check that line before reading it as "never
  engaged". `TestFaultingExecutorHoldFiredWaitsForMarkerWrite` pins the order
  with a FIFO marker path that blocks the write.
- No production, CI, or default-tag build links `FaultingExecutor` — only
  the `off.go` stub. The `test-verify-ifa-fault-injection.sh` gate asserts
  both files exist and carry their build tags.
- `cypher` (the parent package) never imports this package. The dependency
  runs one way — `fault/executor -> cypher` for the `Executor`,
  `Statement`, and capability interfaces — so the seam stays cycle-free.

## Proof

```sh
cd go
go test ./internal/storage/cypher/fault/executor/... -count=1
go test -tags ifafaultinjection ./internal/storage/cypher/fault/executor/... -count=1
```

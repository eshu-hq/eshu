# graphbackpressure

## Purpose

`graphbackpressure` wires the graph write-path backpressure control into the
reducer, projector, and bootstrap-index binaries. It is the root-cause fix for
recurring graph write/retract timeouts that fed the dead-letter backlog in
issue #3560.

When the graph backend is slow, every reducer/projector/bootstrap-index worker
can drive a concurrent write that exceeds its deadline. Those timeouts
dead-letter recoverable work. `Wrap` bounds the number of in-flight graph
writes so a slow backend holds its permits longer, which blocks additional
workers at the write boundary and slows intake (closed-loop backpressure)
instead of converting transient slowness into a dead-letter flood.

This is deliberately not a serialization fix. The ceiling
(`ESHU_GRAPH_WRITE_MAX_IN_FLIGHT`) is configurable and greater than one, sized to
backend headroom, so useful write concurrency is preserved and only the surplus
that would overload the backend is gated.

## Wiring

`Wrap` and `WrapExecutorWithGate` are called at the outermost position of a
`GroupExecutor`-capable write executor chain (above the retry/timeout layer)
so a single permit covers a whole write attempt, including all retries and the
deadline. The reducer wires the canonical gate onto the semantic-entity and
canonical executors in `cmd/reducer/main.go`; the projector wires it onto the
canonical executor in `cmd/projector/runtime_wiring.go`.

`WrapExecutorWithGate` preserves whichever grouped-write interface `inner`
implements: `cypher.GroupExecutor` (the reducer's, projector's, and Neo4j's
atomic-group path) or neither (`ExecuteOnlyExecutor`). It does not have a
`cypher.PhaseGroupExecutor` case: nothing in this package's callers wraps a
bare `PhaseGroupExecutor` outermost (see the bootstrap-index section below for
why).

### bootstrap-index wiring (issue #4515, Lane B)

bootstrap-index wires the gate around its canonical Neo4j `GroupExecutor`
(`openBootstrapCanonicalWriter` in `cmd/bootstrap-index/wiring.go`) so every
`projector.Service` worker goroutine draws from the same shared permit pool.

The gate itself (`newBootstrapCanonicalGate` in
`cmd/bootstrap-index/graph_write_backpressure_wiring.go`) is constructed
exactly ONCE per bootstrap-index run, in `openBootstrapCanonicalWriter`
(`cmd/bootstrap-index/wiring.go`). Because bootstrap-index builds one canonical
writer per run that is shared by every `projector.Service` worker goroutine, a
single gate bounds the whole run's in-flight canonical writes.

## Passthrough Semantics

The gate is a passthrough (inner executor returned unchanged, zero-overhead
no-op) only when the EFFECTIVE per-class ceiling resolves to non-positive.
`ClassMaxInFlight(getenv, classEnv)` reads the class-specific env
(`ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT` for the canonical class) first,
and when that is unset, blank, non-numeric, or non-positive, FALLS BACK to the
shared `ESHU_GRAPH_WRITE_MAX_IN_FLIGHT`. This means:

- Both unset (or both non-positive): gate is nil, passthrough. This is
  bootstrap-index's shipped default.
- Only `ESHU_GRAPH_WRITE_MAX_IN_FLIGHT` set to a positive value: the canonical
  class (and, for the reducer, the semantic class too, unless split via
  per-class env — see `AnyClassMaxInFlightSet`/`AggregateMaxInFlight`) is
  bounded to that shared ceiling. It is NOT a passthrough.
- `ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT` set to a positive value: it wins
  outright regardless of the shared knob.

An unset `ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT` alone does **not** disable
the gate when the shared knob is set — do not read "unset" on the per-class
knob as "disabled" without also checking the shared knob.

## Telemetry

`NewObserver` records two operator-facing metrics, labeled by operation:

- `eshu_dp_graph_write_backpressure_engaged_total` — writes that blocked for a
  permit. A non-zero rate is the 3 AM signal that backpressure is active.
- `eshu_dp_graph_write_backpressure_wait_seconds` — how long a blocked write
  waited. Rising p95 is the precursor to write timeouts.

## Evidence

Conflict domain: the graph write boundary shared by all reducer/projector/
bootstrap-index workers (canonical and semantic Neo4j writes). The bound is
applied at the outermost `GroupExecutor`-capable executor position for each
binary, so one permit covers a whole write attempt including retries and the
deadline.

bootstrap-index ships this gate disabled by default because the #4515 895-repo
full-corpus proof showed 0 graph-write-timeout pressure on bootstrap's
canonical write path; it exists as insurance when operators need to cap
concurrent graph writes.

## Why this package exists separately

The observer adapter must import both `internal/storage/cypher` and
`internal/telemetry`. It cannot live in `internal/runtime` because the cypher
package's internal tests import `internal/runtime`, which would create an import
cycle. Only the cmd layer consumes this package.

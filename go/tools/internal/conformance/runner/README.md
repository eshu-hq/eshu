# runner — conformance verification suites

`go/tools/internal/conformance/runner` implements the table-driven verification
suites invoked by `go/tools/cmd/eshu-conformance`.

## Suites

| File | Entrypoint | Scope |
|------|------------|-------|
| `report.go` | `SuiteReport`, `CheckResult` | Shared structured pass/fail reporting for plain-text and JSON CLI output. |
| `replay.go` | `RunReplay` | Dynamic `fixturepack.Kinds()` schema + valid/invalid fixture checks, typed `factschema` round-trip checks, catalog validation, starter offline replay, and the bundled `correlation-dsl` suite. |
| `correlation_dsl.go` | `RunCorrelationDSL`, `CorrelationDSLCells` | Docker-free six-cell `correlation-pack/v1` suite over the bundled corpus or `-pack` plus companion fixtures. `-pack` runs from the given paths without a repo checkout; `-fixtures` requires `-pack`; behavioral cells keep only cases that target the supplied pack and evaluate that `-pack` file, including name-matched fixture cases. |
| `determinism.go` | `RunDeterminism` | Multi-worker (`N` in `{1, 2, 4}`) isolated Postgres + Neo4j determinism matrix, optional overlapping-scope contention, dead-letter equality leg, and negative teeth check. |
| `fault_injection.go` | `RunFaultInjection`, `ParseShard`, `SelectFaultCells` | Eight consolidated fault-recovery cells partitioned across shards with fail-closed non-vacuity checks. |
| `load.go` | `RunLoad` | Performance-contract threshold lockstep checks, `smoke` fact-kind schema compilation, `small` committed work-count equality across `N=1` and `N=4`, and permit-pool saturation bounds. |

## Telemetry

This package is a conformance runner and emits no production metrics or spans.
Structured suite and check reports are returned to callers for human or JSON
rendering.

## Testing

```bash
cd go/tools && go test -race ./internal/conformance/runner/... -count=1
```

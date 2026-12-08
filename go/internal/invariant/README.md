# Invariant

## Purpose

`invariant` guards core data-platform transitions at the boundary that
performs them: monotonic queue `attempt_count` steps, non-empty
repository-scoped canonical IDs, and positive lease tokens. These used to be
checked only in isolated test suites, so a new caller or edge path that broke
one degraded silently.

## Ownership boundary

This package owns the `Always` / `Never` assertion verbs, the test-vs-prod
mode switch, and the violation reporter hook. It does not own any counter,
dashboard, or emission path: those live in `go/internal/telemetry`. It never
panics in production and never imports `go/internal/telemetry`, so any
package can assert without an import cycle.

## Exported surface

- `Always(cond, name, attrs...)` — requires `cond`; violation panics in tests
  and `-tags=invariants` builds, logs plus reports in production.
- `Never(cond, name, attrs...)` — forbids `cond`; same mode behavior.
- `ViolationReporter` — `func(name string, attrs ...any)` callback invoked on
  the production path.
- `SetViolationReporter(r)` — installs the reporter; `nil` clears it, leaving
  the structured log as the only signal.

See `doc.go` for the full godoc contract.

## Dependencies

None. Standard library only (`log/slog`, `sync/atomic`, `testing`, `fmt`).

## Telemetry

- Metrics: `eshu_dp_runtime_invariant_violations_total` (label `invariant`) —
  incremented by `telemetry.RecordInvariantViolation`, wired through
  `telemetry.InvariantReporter` via `SetViolationReporter` in each runtime
  main. Issue #12388 names the series
  `eshu_runtime_invariant_violations_total`; it is registered under the frozen
  `eshu_dp_` prefix the telemetry contract and coverage gate require.
- Spans: none.
- Logs: `invariant violation` (ERROR, `invariant`, plus call-site attrs).

## Gotchas / invariants

- Assertion names are a closed set defined at the call sites below; never put
  IDs, paths, or row data in the name — the name becomes a metric label.
- `attrs` ride on the log record only, never on the counter.
- Passing checks are a single branch: no allocation, no log, no reporter call.
- Production binaries must wire the reporter (one line per main, see
  `telemetry.InvariantReporter`); until then violations log without counting.

## Call sites

- `go/internal/semanticqueue/lifecycle.go` (`Retry`):
  `semanticqueue.attempt_count_monotonic`.
- `go/internal/repositoryidentity/identity.go` (`CanonicalRepositoryID`):
  `repositoryidentity.canonical_id_nonempty`.
- `go/internal/storage/postgres/activation/producer_obligation.go`
  (`ClaimProducerActivation`): `activation.lease_token_positive`.

## Related docs

- `docs/internal/observability/telemetry-coverage-runtime-surfaces.md`
- `docs/public/reference/telemetry/metrics.md`

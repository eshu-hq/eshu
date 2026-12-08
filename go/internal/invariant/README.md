# Invariant

## Purpose

`invariant` guards core data-platform transitions at the boundary that
performs them: monotonic queue `attempt_count` steps, valid canonical
repository remote keys behind repository-scoped canonical IDs, and positive
lease tokens. These used to be checked only in isolated test suites, so a new
caller or edge path that broke one degraded silently.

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
- `Name` — the closed assertion-name type. Production call sites pass one of
  the exported `Name*` constants in `names.go`, never a raw string.
  `AllNames()` enumerates the full set; `names_test.go` proves the constants,
  this README, and the telemetry metrics/coverage docs agree.
- `ViolationReporter` — `func(name string, attrs ...any)` callback invoked on
  the production path. The parameter stays `string` (not `Name`) so
  `go/internal/telemetry` can provide the reporter without importing this
  package.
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

- Assertion names are the closed `Name` constants in `names.go`, one per call
  site below; never put IDs, paths, or row data in the name — the name becomes
  a metric label. Adding a call site means adding a constant, registering it
  in `AllNames`, and documenting it here plus in the telemetry metrics and
  coverage docs (`names_test.go` enforces all of it).
- `attrs` ride on the log record only, never on the counter.
- Passing checks are a single branch: no allocation, no log, no reporter call.
- Production binaries must wire the reporter (one line per main, see
  `telemetry.InvariantReporter`); until then violations log without counting.

## Call sites

- `go/internal/storage/postgres/projector_queue_scan.go`
  (`ProjectorQueue.claimOnce`, reached from `cmd/projector`, `cmd/ingester`,
  and `cmd/bootstrap-index`): `postgres.projector_claim_attempt_positive` —
  the claimed-row `attempt_count` positivity check: it detects a zero
  post-claim count (the claim statement increments `attempt_count`, so a
  claimed row carries at least 1). A lost increment on a row that already
  had `attempt_count > 0` stays invisible here — this is not a
  monotonicity boundary.
- `go/internal/semanticqueue/lifecycle.go` (`Retry`):
  `semanticqueue.attempt_count_monotonic`. `Retry` currently has no
  production callers (tests only); the assertion stays as the package-local
  contract, and the live runtime boundary is the projector claim above.
- `go/internal/repositoryidentity/identity.go` (`CanonicalRepositoryID`):
  `repositoryidentity.canonical_remote_key_valid`.
- `go/internal/storage/postgres/activation/producer_obligation.go`
  (`ClaimProducerActivation`): `activation.lease_token_positive`.

## Related docs

- `docs/internal/observability/telemetry-coverage-runtime-surfaces.md`
- `docs/public/reference/telemetry/metrics.md`

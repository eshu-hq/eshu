# AGENTS.md — storage/postgres/boundederr guidance

## Read first

1. `go/internal/storage/postgres/boundederr/doc.go` -- the contract and why the
   bound sits at the driver seam.
2. `go/internal/storage/postgres/boundederr/README.md` -- surface and limits.
3. (#7253) -- the
   theory proof, the before/after, and the residual sites.

## Invariants

- The client-facing text of an `*Error` is one fixed string per `Kind`. Never
  put driver text, a SQLSTATE, a relation name, or a bound value in it.
- `Unwrap` must keep returning the driver's error. Callers classify with
  `errors.Is` and `errors.As`; a wrapper that drops the cause breaks retry,
  timeout, and connection-loss handling.
- Classify from the error's type and SQLSTATE, never from `err.Error()`. Once the
  text is bounded, a text match cannot see the driver message.
- `io.EOF`, `driver.ErrBadConn`, `driver.ErrSkip`, and `driver.ErrRemoveArgument`
  pass through unchanged, matched by equality. An `errors.Is` match would also
  let a wrapped driver error keep its connection target.
- Every optional driver interface pgx implements must stay forwarded;
  `var _ pgxConn = (*stdlib.Conn)(nil)` and the per-type assertions fail to
  compile if a method goes missing. A dropped interface silently changes
  `database/sql` behavior (context-aware statements, session reset, ping).
- `postgres.store.error` is an operator contract: keep its name and keys stable
  and document changes in `docs/public/reference/telemetry/logs.md`. A canceled
  request logs nothing. A timeout, a class 22 or 23 error outside `connect`,
  and a `prepare`, `query`, `exec`, or `rows` failure with no `PgError` and
  `KindFailed` that does not wrap `pgconn.ErrConnClosed` log at WARN. A class
  22 or 23 error on `connect` is ERROR unless the `Kind` is `timeout`: a failed
  connect means the pool could not open a connection, which an operator has to
  see. A connection lost mid-statement (`KindUnavailable`) and a
  `KindFailed` or `KindUnavailable` failure with no SQLSTATE that wraps
  `pgconn.ErrConnClosed` are ERROR too.
- `classify` is a client contract, not just a log input: `scopedtoken` reads
  the `Kind` to answer a retryable 503 instead of a 401. A log-level change goes
  in `levelFor`; do not reclassify an error to change its level.
- A bound argument must not reach the record. Only `detail` writes
  `postgres_store.error`. Never log `err.Error()` of a failure that can carry a
  statement; add a cause to the detail only when its text is fixed or comes from
  the network stack. Pick a `PgError` with `pgErrorOf`, never `errors.As`:
  pgconn joins every host's failure, and `errors.As` stops at the first. The
  class 22 check runs before the `connect` branch, and
  that branch keeps text only for a `*pgconn.ConnectError`: a connect hook can
  run a statement too.
- Do not use a wrapped pool for `CopyFrom`: the connection is not a
  `*stdlib.Conn`.

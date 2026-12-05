# boundederr

Wraps a pgx `driver.Connector` so the `*sql.DB` built from it returns driver
errors that carry only a fixed, bounded message (#7253).

## Why it exists

pgx formats a connection failure as ``failed to connect to `user=<user>
database=<db>`: <host:port>: <dial error>`` and a server error as
`<SEVERITY>: <message> (SQLSTATE <code>)`, where the message can name a relation,
column, or constraint and can echo a bound value. Query handlers write
`err.Error()` into 5xx bodies, so the driver text reached clients. A per-site fix
would touch about 300 handler sites; this package bounds the value once, at
`database/sql`'s driver boundary, below every store that takes a `*sql.DB`.

## Surface

| Symbol | Role |
| --- | --- |
| `NewConnector(inner, opts...)` | wraps a `driver.Connector`; `runtime/postgres` builds the API and MCP server writer pool with it |
| `Wrap(err)` | bounds one error exactly as the pool would, without logging (tests, hand-built errors) |
| `WithLogger(*slog.Logger)` | logger for the operator record (default `slog.Default()`) |
| `Error`, `Kind` | the bounded error; `Kind` is `unavailable`, `timeout`, `canceled`, or `failed` |

`Error.Error()` is one fixed string per `Kind`: `postgres store unavailable`,
`postgres store timed out`, `postgres store request canceled`,
`postgres store statement failed`. `Unwrap` returns the driver's error, so
`errors.Is` and `errors.As` (`pgconn.PgError`, `pgconn.ConnectError`,
`context.DeadlineExceeded`, `driver.ErrBadConn`) classify exactly as before.

## How it works

- `connector.go`: `Connector.Connect` bounds a dial error and wraps the pgx
  connection.
- `conn.go`, `rows.go`: forward every optional driver interface pgx implements
  (`ConnBeginTx`, `ConnPrepareContext`, `ExecerContext`, `QueryerContext`,
  `Pinger`, `NamedValueChecker`, `SessionResetter`, and the four rows
  column-type interfaces) and bound each returned error.
- `error.go`: `classify` picks the `Kind` from the error's type and SQLSTATE,
  never from its text. `passthrough` leaves `io.EOF`, `driver.ErrBadConn`,
  `driver.ErrSkip`, and `driver.ErrRemoveArgument` alone, matched by equality.
- `observe.go`: one `postgres.store.error` log record per failure, and its level
  (see `docs/public/reference/telemetry/logs.md`). A class 22 or 23 error on
  `connect` is ERROR, not WARN, unless the `Kind` is `timeout`: a failed connect
  means the pool could not open a connection, which an operator has to see. A
  class 22 there can be a bad connection string or startup setting. A
  `KindFailed` or `KindUnavailable` failure with no SQLSTATE that wraps
  `pgconn.ErrConnClosed` logs at ERROR. `classify` does not change that `Kind`:
  pgx's lock error for a call on a connection it already closed is safe to
  retry, so `KindUnavailable`; a bare `pgconn.ErrConnClosed`, and pgx v5.13.0's
  error for a connection that closed after the statement was sent, which is not
  safe to retry, are `KindFailed`, so their client text and the scoped-token 401
  are unchanged. A `database/sql` call on a connection the pgx stdlib driver
  already sees as closed usually gets `driver.ErrBadConn`, which passes through
  and logs nothing.
- `detail.go`: what the record may say about the cause.

## What the record may say

Driver text can hold a bound argument: pgx writes the value into an encode
failure (`unable to encode <value> into binary format for int4`), and the server
writes it into a data exception (`invalid input syntax for type integer:
"<value>"`). `postgres_store.error` is therefore:

| Failure | Record detail |
| --- | --- |
| any server error in the tree is SQLSTATE class 22, any operation | `data exception message withheld (SQLSTATE <code>)` |
| `connect` returning a `*pgconn.ConnectError` | the driver's text: connection target and dial, TLS, auth, or hook cause |
| other server error | `<severity>: <message> (SQLSTATE <code>)` of the `PgError` only |
| anything else | `driver error text withheld; types=<Go types>`, plus `; cause=` |

The rows are checked in that order. pgconn joins every host's failure into one
`ConnectError`, and `errors.As` finds only the first `PgError` in it, so
`pgErrorOf` walks the whole tree (`Unwrap() error` and `Unwrap() []error`): a
class 22 error from any host wins, and `postgres_store.sqlstate` names it.
`connect` is not argument-free: a connect
hook can run statements. pgconn wraps its own dial and startup errors, and the
pgconn `ValidateConnect` and `AfterConnect` hooks, in a `ConnectError`. Those
hooks get a `*pgconn.PgConn`, whose statement calls take already-encoded
arguments, so pgx's encoder never writes a value there, and a class 22 echo is
caught by the first row. A stdlib `OptionAfterConnect` hook gets a `*pgx.Conn`,
whose encoder does write the value, and the stdlib connector does not wrap its
failure in a `ConnectError`. The row depends on what the hook returns: a class
22 server error matches the first row, another server error matches the third
row (the record then has no connection target), and a failure with no server
error, such as an encode failure, falls to the last row. A pgconn hook that
formats a value into its own error text still puts it in a `ConnectError`; keep
values out of hook errors.

`cause=` names only what is fixed or comes from the network stack: the network
operation and peer address, the system call error, `i/o timeout`,
`context deadline exceeded`, `unexpected EOF`, `EOF`, `conn closed`, and
`driver: bad connection`.

A server message outside class 22 stays, because it names the relation, column,
or constraint an operator needs. PostgreSQL does not promise that such a message
never echoes a value: a `RAISE` in a function, or a name lookup from a bound
string, can.

## Limits

- Only pools built from `NewConnector` are bounded. The API and MCP server
  writer pool (`runtime/postgres`) and `cmd/core-api`
  (`runtime.OpenBoundedPostgres`, #12064) are bounded; the guarded reader pool
  already returns fixed texts (#7482). `runtime.OpenPostgres` /
  `runtime.OpenPostgresForWorkload` (ingester, reducer, projector, collectors,
  `admin-status`) stay unwrapped.
- The wrapped connection is not a `*stdlib.Conn`. Code that calls
  `sql.Conn.Raw` and asserts `*stdlib.Conn` (the bulk `CopyFrom` path in
  `postgres.SQLDB`) must use an unwrapped pool.

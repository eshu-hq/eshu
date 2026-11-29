# corebootstrap

`corebootstrap` applies core's Postgres schema bootstrap to a disposable
database. It exists so the DSN-gated consumer live tests in `go/coreserve`
run in CI against the schema of the parent commit that
`go/coreserve/go.mod` pins.

## Why it lives in the nested module

`go/coreserve` is its own module. Building this command from
`go/coreserve` with the Go workspace turned off resolves
`github.com/eshu-hq/eshu/go` at the pinned version, not at the checkout's
working tree. That is the core
eshu-api consumes, so the live tests prove the pin, not `main`.

## Contract

- Reads `ESHU_POSTGRES_DSN` (a registered core variable). A blank value
  fails before any dial.
- Requires the `-disposable` flag. Without it the command exits non-zero
  and never opens the database: the bootstrap writes the full core schema
  into whatever the DSN names.
- Opens the database through the pgx `database/sql` driver and calls
  `postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})`, the Postgres entry
  core's `bootstrap-data-plane` binary also uses. The whole run is bounded
  by a three-minute timeout and stops on SIGINT or SIGTERM.
- On success prints one line:
  `corebootstrap: applied core bootstrap parent=<version>`, where the
  version is the parent module linked into the binary.
- Exports nothing (`package main`), so the coreserve exported-surface pin
  does not change.

## Caller

`scripts/run-coreserve-live-consumer.sh` is the only intended caller. It
starts an owned, throwaway PostgreSQL 18 container, creates a fresh
database, runs:

```bash
cd go/coreserve && GOWORK=off GOFLAGS=-mod=readonly go run ./internal/corebootstrap -disposable
```

then checks `eshu_schema_migrations` has rows and runs the package's tests.

## Verification

```bash
cd go/coreserve && GOWORK=off GOFLAGS=-mod=readonly go test -race -count=1 ./internal/corebootstrap/
bash scripts/test-run-coreserve-live-consumer.sh
```

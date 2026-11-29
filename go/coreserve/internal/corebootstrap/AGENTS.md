# AGENTS.md: go/coreserve/internal/corebootstrap guidance for LLM assistants

## Read first

1. `README.md` in this directory: purpose, contract, and caller.
2. `main.go`: `run` (flag and DSN checks) and `applyCoreBootstrap`.
3. `scripts/run-coreserve-live-consumer.sh`: the only caller, and the
   fixture it points the DSN at.
4. `go/coreserve/README.md`: the live consumer gate this command serves.

## Invariants

- **Disposable opt-in is a flag** - `-disposable` is required, and `run`
  returns `errNotDisposable` before any dial without it. Do not replace it
  with an environment variable: ESHU_POSTGRES_DISPOSABLE is a test-only
  opt-in, not a registered core variable, and non-test Go must not read it.
- **Pinned parent only** - this command must build from the nested module
  with the Go workspace turned off, so `internal/storage/postgres` comes
  from the version `go/coreserve/go.mod` pins. Never add a `replace` directive to make it
  build.
- **No go.mod change** - the parent module is already a direct
  requirement; a workspace-free `go mod tidy -diff` must stay empty.
- **Core bootstrap entry** - call `postgres.ApplyBootstrap`, not a copy of
  its SQL. The point is to prove the schema the pin ships.
- **Exports nothing** - keep it `package main`.

## Common changes

- Bootstrap entry renamed at a new pin: follow the parent's rename in
  `applyCoreBootstrap` in the same PR that rolls the pin.
- New flag: add a `run` test first; unknown flags and positional
  arguments must keep failing.

## Verification

```bash
cd go/coreserve && GOWORK=off GOFLAGS=-mod=readonly go vet ./... && GOWORK=off GOFLAGS=-mod=readonly go test -race -count=1 ./...
bash scripts/test-run-coreserve-live-consumer.sh
```

# AGENTS.md — reducer/advisory/rollup guidance

## Read first

1. `README.md` and `doc.go` in this directory.
2. `maintainer.go` and `maintainer_test.go`.
3. `go/internal/storage/postgres/advisory/rollup/AGENTS.md`.
4. `go/cmd/reducer/main.go` and `go/cmd/reducer/config.go`.

## Invariants

- Always claim `Domain = "advisory_catalog_rollup"` (`partitionID = 0`,
  `partitionCount = 1`) with a unique `hostname:pid` `LeaseOwner`, and always
  release the lease via `defer` with a bounded background context.
- Never return loop errors from `Run(ctx)` to `reducer.Service.Run`; log and
  retry with bounded exponential backoff until `ctx.Done()`.
- Stand down cleanly whenever `state.ContractVersion > pgrollup.ContractVersion`
  so an older reducer binary never overwrites a newer schema contract.

## Verification

```bash
cd go && go test -count=1 ./internal/reducer/advisory/rollup/...
cd go && go vet ./internal/reducer/advisory/rollup/...
```

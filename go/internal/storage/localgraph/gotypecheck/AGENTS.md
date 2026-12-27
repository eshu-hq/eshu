# gotypecheck Agent Guidance

Scoped rules for `go/internal/storage/localgraph/gotypecheck/`.

## Hard boundaries

- **Pure Go only (`CGO_ENABLED=0`)**: Never introduce CGO dependencies,
  `runtime/cgo`, `internal/parser`, `tree-sitter`, or `internal/collector/{repo,git}`.
  Verify with `cd go && CGO_ENABLED=0 go test -count=1 -run TestLocalGraphPackagesRemainPureGo ./internal/storage/localgraph`.
- **No parent import**: Never import `go/internal/storage/localgraph` from this
  package (`localgraph` imports `gotypecheck`).
- **Soundness invariants**:
  - `IMPLEMENTS` edges and `var _ I = (*T)(nil)` assertions must never emit
    `CALLS` edges or suppress dead candidates on their own.
  - Package-level `var` initializers must anchor `REFERENCES`/`CALLS` to
    `file:<relPath>`.
  - AST/comment blocker scanning (`ScanFileAST`) must remain independent of
    `packages.Load` so blockers are reported even when type-checking fails.
  - Broken modules or packages must degrade gracefully to `ModuleErrors` and
    `BlockerTypecheckError` without returning a fatal error from `Analyze`.
- **File and function caps**: Keep every `.go` file under 500 lines and every
  production function under 150 lines per `go/.golangci.yml`. Every `.go` file
  must start with the MIT SPDX header.

## Verification

Run from the repository root after edits:

```bash
bash scripts/add-license-header.sh
(cd go && gofmt -w ./internal/storage/localgraph/gotypecheck)
(cd go && CGO_ENABLED=0 go vet ./internal/storage/localgraph/gotypecheck/...)
(cd go && CGO_ENABLED=0 go test -race -count=1 -v ./internal/storage/localgraph/gotypecheck/...)
(cd go && CGO_ENABLED=0 go test -count=1 -run TestLocalGraphPackagesRemainPureGo ./internal/storage/localgraph)
bash scripts/verify-package-docs.sh
```

# codemod

A reusable Go AST rewrite runner for repository-wide refactors. When a
package moves or an API is renamed, agents reach for regex; this tool
parses with `go/ast` + `go/parser` and writes back with `go/format` so
rewrites are structural and gofmt-stable.

Owner: Eshu platform (issue eshu-hq/eshu#12383). Standalone module
`github.com/eshu-hq/eshu/tools/codemod` (stdlib only, no dependencies).

## Contract

See [doc.go](doc.go) for the godoc contract. In short:

- `Runner` applies an ordered `[]Transform` to one file (`RewriteFile`).
- `Transform.Apply` reports whether it changed the tree; no match means
  no write. A second run over rewritten output is a no-op (idempotent —
  proven in `runner_test.go`).
- Failures (missing file, broken syntax, invalid transform config) are
  wrapped errors carrying the file path.

## Built-in transforms

| Transform    | Rewrites | Example |
| ------------ | -------- | ------- |
| `ImportPath` | An import path `Old` to `New`, preserving aliases | `example.test/old/store` → `example.test/new/store` |
| `RenameCall` | Selector calls `Pkg.Old(...)` to `Pkg.New(...)`, other qualifiers untouched | `store.Open(` → `store.OpenHandle(` |

Pair them for a package move plus API rename; pass several transforms to
one `Runner` to apply them in a single parse/format round-trip.

`RenameCall` matches by qualifier name only and does not resolve imports, so a local variable shadowing `Pkg` is rewritten too.

## Build and test

```bash
go vet ./...
go test ./... -count=1
```

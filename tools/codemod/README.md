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

`RenameCall` resolves its qualifier before rewriting: a file that imports no package under the local name `Pkg` (explicit alias, or the import path's final element with any `/vN` suffix stripped) is left untouched, and selectors are skipped wherever a local declaration — variable, parameter, receiver, short-variable, range, type-switch, or select binding — shadows `Pkg`, with Go's declaration scoping (an initializer still sees the package). Resolution is a syntactic `go/ast` scope walk, not type-based, so an unaliased import whose package name differs from its path's final element is skipped rather than misrewritten.

## Build and test

```bash
go vet ./...
go test ./... -count=1
```

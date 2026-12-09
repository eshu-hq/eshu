# go-mutate

A standalone Go AST mutation enumerator and single-site applier. The
mutation gate (`scripts/verify-go-mutation.sh`) lists syntactic mutation
sites on diff-changed lines, writes each mutant to a temp file, and runs
the owning package's tests with `go test -overlay` so the mutant is
what compiles while the tree itself is never written.

Owner: Eshu platform (issue eshu-hq/eshu#12386). Standalone module
`github.com/eshu-hq/eshu/tools/go-mutate` (stdlib only, no dependencies).

## Contract

See [mutate/doc.go](mutate/doc.go) for the godoc contract. In short:

- `mutate.Sites` parses one file and returns every mutation site whose
  line intersects the changed-line set, in source order. A nil set
  disables filtering.
- `mutate.Apply` rewrites exactly the addressed site (`line:col:OP`)
  and returns the gofmt-formatted file. Unknown IDs and broken source
  are errors, never silent no-ops.
- The CLI (`go-mutate -mode sites|apply`) is the seam the shell gate
  drives; the library is what the unit tests prove.

## Operators

| Class     | Rewrites | Example |
| --------- | -------- | ------- |
| `cond`    | Comparison to its negation | `==` → `!=`, `<` → `>=` |
| `logic`   | `&&` ↔ `\|\|` | `a && b` → `a \|\| b` |
| `bool`    | Literal flip | `true` → `false` |
| `arith`   | Arithmetic partner swap | `+` → `-`, `*` → `/` |
| `errwrap` | Drop the error chain | `"%w"` → `"%v"` in `fmt.Errorf` |

Only `go/parser` + `go/ast` are used: no type information is needed, so
the tool runs on any module without loading its dependencies.

## Build and test

```bash
go vet ./...
go test ./... -count=1
```

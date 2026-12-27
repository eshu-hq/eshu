# gotypecheck

## Purpose

Pure-Go (`CGO_ENABLED=0`) compiler-exact Go call, reference, interface-implements,
root-hint, and soundness-blocker analyzer for `localgraph`. Uses Go's own
type-checker and SSA call-graph libraries (`golang.org/x/tools/go/packages`,
`go/types`, `golang.org/x/tools/go/ssa`, `callgraph/rta`, `callgraph/cha`) so
local exact dead-code analysis requires no external SCIP binary for Go.

## Ownership boundary

Owns pure-Go module discovery, AST/comment soundness blocker detection
(`ScanFileAST`), `go/types` static `CALLS`/`REFERENCES`/`IMPLEMENTS` extraction,
Go entrypoint/test/framework/external-interface root hint detection, and hybrid
SSA + RTA/CHA dynamic call-graph extraction over a worktree on disk.

Does not own SQLite persistence, schema management, or dead-code certification
policy (those belong to `go/internal/storage/localgraph` and
`go/internal/storage/localgraph/exactdeadcode`). Must never import its parent
package `localgraph`.

## Exported surface

- `Analyze(ctx, Options) (Result, error)` — runs full worktree Go analysis and returns deterministically sorted edges, blockers, roots, coverage, module errors, and stats.
- `ScanFileAST(relPath, src) FileASTScan` — scans a single Go source buffer for generated headers, build constraints, and AST/directive blockers even when type-checking fails.
- `Options`, `NodeSpan`, `Result`, `Edge`, `Blocker`, `RootHint`, `ModuleError`, `Stats`, `FileASTScan` — domain input/output types.
- `Blocker*`, `EdgeKind*`, `ResolutionMethodCompilerGo` — closed blocker, edge, and resolution provenance constants.

See `doc.go` for the full godoc contract.

## Dependencies

- Go standard library (`go/ast`, `go/build/constraint`, `go/parser`, `go/token`, `go/types`).
- `golang.org/x/tools/go/packages`, `golang.org/x/tools/go/ssa`, `golang.org/x/tools/go/ssa/ssautil`, `golang.org/x/tools/go/callgraph`, `golang.org/x/tools/go/callgraph/rta`, `golang.org/x/tools/go/callgraph/cha`.

Must remain 100% pure Go under `CGO_ENABLED=0` with zero `CgoFiles` and no
imports of `runtime/cgo`, `internal/parser`, `tree-sitter`,
`internal/collector/repo`, `internal/collector/git`, or parent `localgraph`.

## Telemetry

None directly. `Analyze` returns structured `Stats` (module/package counts,
covered files, edge breakdowns, blocker/root counts, and `DurationMS`) for the
calling `localgraph.Store` layer to log and meter.

## Gotchas / invariants

- Always loads packages with `CGO_ENABLED=0` and `packages.NeedTypesSizes`
  (matching `packages.LoadAllSyntax | packages.NeedModule`) so `ssautil.AllPackages`
  builds cleanly without panics.
- Never fabricates orphan node UIDs when `Options.NodesByPath` is populated;
  falls back to deterministic `<path>:<kind>:[<recv>.]<name>` UIDs only when
  `Options.NodesByPath` is empty.
- Blank compile-time interface assertions (`var _ I = (*T)(nil)`) emit
  `IMPLEMENTS` only, never `CALLS`, and are excluded from RTA runtime-type
  seeding so they cannot suppress dead methods.
- Package-level `var` initializers anchor `REFERENCES` and `CALLS` to
  `file:<relPath>`.
- `encoding_reflection` fires only when a file both imports a reflection-based
  encoding package (`encoding/json`, `encoding/xml`, `encoding/gob`, YAML, TOML)
  and declares at least one struct with a struct field tag.
- Files in any package with `len(pkg.Errors) > 0` are excluded from
  `CoveredFiles` and receive `BlockerTypecheckError`.

## Related docs

- `docs/internal/design/localgraph-exact-go-and-dead-code.md`
- `docs/public/reference/dead-code-reachability-spec.md`

# exactdeadcode

## Purpose

Pure-Go, transport-free per-scope exact dead-code evaluator and truth-level
certifier for `localgraph`. Consumes normalized in-memory snapshots backed by
`file_exactness`, `exactness_blockers`, `symbol_roots`, `files`, `nodes`, and
`edges`, classifies unreachable functions/methods into `Dead`,
`TestOnlyConsumers`, and `Suppressed`, and certifies whether the queried scope
qualifies for `truth.level = "exact"` or must stay `"derived"`.

## Ownership boundary

Owns the pure domain types, Go root classifier (`main`, `init`,
`library_public_api`, `net/http`, `chi`, `gin`, `echo`, `fiber`, `cobra`,
`controller-runtime`, Go tests, and generated-file detection), the two-pass
reachability evaluator, and the single fail-closed exactness predicate
(`CertifyScope`).

Does not own SQLite schema or queries (owned by `localgraph`), `go/packages` or
SSA type-checking (owned by `gotypecheck`), or CLI/MCP transport formatting
(owned by `go/cmd/eshu` and `eshu-mcp`).

## Exported surface

- `Evaluate(snapshot Snapshot, opts Options) Report` — runs two-pass production
  and test reachability, applies deterministic ordering and bounds, and
  certifies scope truth last.
- `CertifyScope(snapshot Snapshot, opts Options, truncated bool) Certification`
  — single authoritative 6-clause fail-closed exactness predicate.
- `ClassifyGoRoots(snapshot Snapshot, opts Options) []SymbolRootRecord` — merges
  pre-extracted roots with derived Go entrypoints, public API, framework
  callbacks, generated markers, and test roots.
- `ClassifyGoFileRoots(relPath string, src []byte, nodes []NodeRecord) []SymbolRootRecord`
  — pure `go/ast` extractor for Go entrypoints, tests, generated files, and
  modeled framework registrations.
- `IsGeneratedGoSource`, `IsGoTestFile`, `AllBlockerKinds`,
  `IsKnownBlockerKind`, `ModeledGoFrameworks` — closed-vocabulary and file
  classification helpers.

See `doc.go` for the full godoc contract.

## Dependencies

- Go standard library only (`go/ast`, `go/parser`, `go/token`, `encoding/json`,
  `fmt`, `path`, `regexp`, `slices`, `sort`, `strings`, `unicode`).
- Zero dependencies on `localgraph`, `gotypecheck`, `runtime/cgo`,
  `internal/parser`, `tree-sitter`, or `internal/collector/{repo,git}`.

## Telemetry

None. Pure in-memory evaluator; callers (`localgraph.Store.EvaluateDeadCode`
and CLI/MCP entrypoints) emit structured logs and counters.

## Gotchas / invariants

- Must compile under `CGO_ENABLED=0` with zero `CgoFiles` (guarded by
  `TestLocalGraphPackagesRemainPureGo` in parent package `localgraph`).
- Reads normalized `FileCoverage` (`file_exactness`) records exclusively; never
  parses `meta` JSON blobs.
- `Truth` intentionally omits `Backend` per Arbiter Fork 3 C3.1; `Store: "sqlite"`
  lives on `Report`.
- `IMPLEMENTS` edges are ignored during reachability traversal so blank
  interface assertions never mask dead code.
- `file:<path>` `REFERENCES`/`CALLS` edges represent package-level `var`
  initializers and seed Pass 1 (non-test) or Pass 2 (`*_test.go`) reachability.
- `go_linkname` applies module-wide across the snapshot even when querying a
  narrow `ScopePrefix`.
- `CertifyScope` always runs after candidate-scan, `limit`, `offset`, and
  `max_bytes` bounding so any truncation downgrades `truth.level` to `derived`.

## Related docs

- `docs/internal/design/localgraph-exact-go-and-dead-code.md`
- `docs/public/reference/dead-code-reachability-spec.md`
- `docs/public/reference/truth-label-protocol.md`

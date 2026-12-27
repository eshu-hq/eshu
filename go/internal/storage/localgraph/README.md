# localgraph

## Purpose

Embedded SQLite code-graph store and incremental indexer for single-machine /
coding-agent zero-Docker workflows. Compiles cleanly under `CGO_ENABLED=0`
(pure-Go `go/ast` + structural lexical extractors) and upgrades non-Go
languages to direct `go-tree-sitter` AST extraction (`extractor = "tree_sitter"`)
under `CGO_ENABLED=1` without importing `go/internal/parser`.

## Ownership boundary

Owns the rebuildable SQLite schema (`PRAGMA user_version = 1`), worktree-keyed
DB layout under `${ESHU_HOME}/local/codegraph/`, pure-Go Go AST (`go_ast`),
build-tagged `//go:build cgo` direct `go-tree-sitter` AST extractors
(`tree_sitter` for TS/TSX, JS, Python, Rust, Java, Ruby, PHP, C, C++, C#,
Kotlin, Swift) with bounded per-language parser free-lists, pure-Go structural
lexical extractors (`lexical`), bounded recursive CTE traversal primitives, and
cross-file incremental upsert/retract logic.

## Dependencies

Standard library, `github.com/ncruces/go-sqlite3/driver`, and
`go/internal/eshulocal` under `CGO_ENABLED=0`. Under `//go:build cgo`, directly
binds `github.com/tree-sitter/go-tree-sitter` and the grammar packages already
pinned in `go/go.mod`. Must compile with `CGO_ENABLED=0` with zero CgoFiles and
never import `go/internal/parser` or `go/internal/collector/repo/git`.

## Telemetry

Exposes `StoreMetrics` counters (index runs, files indexed/skipped/deleted,
`SQLITE_BUSY` retries, last duration, `go_ast_files`, `tree_sitter_files`, and
`lexical_files`) and emits structured `slog` records.

## Gotchas / invariants

- Separate single-writer (`MaxOpenConns(1)`) and reader pools; all PRAGMAs live
  in the DSN URI (`journal_mode(WAL)`, `synchronous(NORMAL)`, `foreign_keys(ON)`,
  `busy_timeout(5000)`, `temp_store(MEMORY)`, `_txlock=immediate`).
- Refuses network filesystems for WAL.
- Keeps `SchemaVersion = 1` and fails closed/rebuilds on `PRAGMA user_version`
  mismatch.
- `IndexWorktree` passes `reparseOnExtractorChange = true` so switching between
  `lexical` and `tree_sitter` re-parses unchanged files and updates
  `files.extractor` and `nodes.extractor`; `CheckFreshness` passes
  `reparseOnExtractorChange = false` so a clean worktree indexed with
  `tree_sitter` still reports `"fresh"` under `CGO_ENABLED=0`.
- Never silently falls back to lexical extraction under a `"tree_sitter"` label.
- Uses bounded per-language buffered-channel free-lists for `*tree_sitter.Parser`
  (explicit `Close()` on overflow; never `sync.Pool`, never shared across
  goroutines, always `defer tree.Close()`).
- Emits only closed ADR #2222 `resolution_method` values; ambiguous calls emit
  no edge.

## Related docs

- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
- `docs/public/reference/local-data-root-spec.md`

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
lexical extractors (`lexical`), and cross-file incremental upsert/retract logic.
Read-only query handlers live in `eshu-mcp` (retired from core in `#13403`).

## Dependencies

Standard library, `github.com/ncruces/go-sqlite3/driver`, and
`go/internal/eshulocal` under `CGO_ENABLED=0`. Under `//go:build cgo`, directly
binds `github.com/tree-sitter/go-tree-sitter` and the grammar packages already
pinned in `go/go.mod`. Must compile with `CGO_ENABLED=0` with zero CgoFiles and
never import `go/internal/parser` or `go/internal/collector/repo/git`.

## Telemetry

Emits structured `slog` records after each `IndexWorktree` pass (files
indexed/skipped/deleted, per-extractor file counts, affected files, node/edge
totals, and duration in milliseconds) and tracks in-process atomic counters on
`Store` (index runs, file counts, `SQLITE_BUSY` retries, and extractor counts).

## Gotchas / invariants

- Separate single-writer (`MaxOpenConns(1)`) and reader pools; all PRAGMAs live
  in the DSN URI (`journal_mode(WAL)`, `synchronous(NORMAL)`, `foreign_keys(ON)`,
  `busy_timeout(5000)`, `temp_store(MEMORY)`, `_txlock=immediate`).
- Refuses network filesystems for WAL.
- Keeps `SchemaVersion = 1` and fails closed/rebuilds on `PRAGMA user_version`
  mismatch.
- `IndexWorktree` detects extractor changes (`lexical` <-> `tree_sitter`) and
  re-parses unchanged files so `files.extractor` and `nodes.extractor` stay
  accurate.
- Never silently falls back to lexical extraction under a `"tree_sitter"` label.
- Uses bounded per-language buffered-channel free-lists for `*tree_sitter.Parser`
  (explicit `Close()` on overflow; never `sync.Pool`, never shared across
  goroutines, always `defer tree.Close()`).
- Emits only closed ADR #2222 `resolution_method` values; ambiguous calls emit
  no edge.

## Related docs

- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
- `docs/public/reference/local-data-root-spec.md`

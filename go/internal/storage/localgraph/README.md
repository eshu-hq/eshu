# localgraph

## Purpose

Pure-Go (`CGO_ENABLED=0`) embedded SQLite code-graph store and incremental
indexer for single-machine / coding-agent zero-Docker workflows.

## Ownership boundary

Owns the rebuildable SQLite schema (`PRAGMA user_version = 1`), worktree-keyed
DB layout under `${ESHU_HOME}/local/codegraph/`, pure-Go Go AST and structural
extractors, bounded recursive CTE traversal primitives, and cross-file
incremental upsert/retract logic.

## Dependencies

Standard library, `github.com/ncruces/go-sqlite3/driver`, and
`go/internal/eshulocal`. Must compile with `CGO_ENABLED=0` and never import
`go/internal/parser` or `go/internal/collector/repo/git`.

## Telemetry

Exposes `StoreMetrics` counters (index runs, files indexed/skipped/deleted,
`SQLITE_BUSY` retries, last duration, extractor counts) and emits structured
`slog` records.

## Gotchas / invariants

- Separate single-writer (`MaxOpenConns(1)`) and reader pools; all PRAGMAs live
  in the DSN URI (`journal_mode(WAL)`, `synchronous(NORMAL)`, `foreign_keys(ON)`,
  `busy_timeout(5000)`, `temp_store(MEMORY)`, `_txlock=immediate`).
- Refuses network filesystems for WAL.
- Fails closed and rebuilds on `PRAGMA user_version` mismatch.
- Emits only closed ADR #2222 `resolution_method` values; ambiguous calls emit
  no edge.

## Related docs

- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
- `docs/public/reference/local-data-root-spec.md`

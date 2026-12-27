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
Kotlin, Swift) with bounded per-language parser free-lists and the C3.8
per-language differential parity allowlist (`ParityProvenTreeSitterLanguages`,
`IsTreeSitterParityProven`), pure-Go structural lexical extractors (`lexical`),
pure-Go SCIP exact call/reference edge ingestion (`Store.IngestSCIP` emitting
`resolution_method = "scip"`), and cross-file incremental upsert/retract logic.
Read-only query handlers live in `eshu-mcp` (retired from core in `#13403`).

## Dependencies

Standard library, `github.com/ncruces/go-sqlite3/driver`,
`google.golang.org/protobuf` (`encoding/protowire` SCIP wire decoder), and
`go/internal/eshulocal` under `CGO_ENABLED=0`. Under `//go:build cgo`, directly
binds `github.com/tree-sitter/go-tree-sitter` and the grammar packages already
pinned in `go/go.mod`. Must compile with `CGO_ENABLED=0` with zero CgoFiles and
never import `go/internal/parser` or `go/internal/collector/repo/git` in
production code (guarded by `TestLocalGraphProductionNeverImportsInternalParser`
and the `localgraph-no-parser` depguard rule in `go/.golangci.yml`).

## Telemetry

Emits structured `slog` records after each `IndexWorktree` pass
(`localgraph index complete`: files indexed/skipped/deleted, per-extractor file
counts, `parity_proven_candidate_files`, affected files, node/edge totals,
duration in milliseconds) and each `IngestSCIP` pass (`localgraph.scip.ingest`:
documents, covered files, edges written, unmatched symbols, tool name, index
SHA-256, duration) and tracks in-process atomic counters on `Store` (index runs,
file counts, `SQLITE_BUSY` retries, extractor counts, and SCIP import counters).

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
- `ParityProvenTreeSitterLanguages()` lists ONLY the languages proven at 100%
  exact differential parity against the canonical `eshu-parser` declaration
  oracle recorded in `testdata/parity/*.golden.json` (all 12 non-Go tree-sitter
  languages following `eshu-hq/eshu-parser#4`: `c`, `cpp`, `csharp`, `java`,
  `javascript`, `kotlin`, `php`, `python`, `ruby`, `rust`, `swift`, and
  `typescript` including `.tsx`). Raw `eshu-parser` payloads
  (`testdata/parity/oracle_raw/*.parser.json`) and SHA-256 digests
  (`testdata/parity/oracle_provenance.json`) are reproducibly generated and
  verified against live `eshu-parser` by
  `scripts/resnapshot-localgraph-parity-oracle.sh` (with script-to-provenance
  pin consistency checked in `scripts/test-resnapshot-localgraph-parity-oracle.sh`
  and fixture/raw/golden digests plus canonical projection checked in
  `TestParityOracleRawPayloadsMatchGoldensAndProvenance`). Any language outside
  the proven set stays out of the allowlist.
- `Store.IngestSCIP` enforces bounded reads (`MaxBytes`, default 128 MiB),
  rejects path-traversal `RelativePath` entries, decodes SCIP protobuf wire
  payloads via `google.golang.org/protobuf/encoding/protowire` and parses SCIP
  symbols (binding only `Term`/`Type`/`Method`/`Macro` descriptors that match an
  existing indexed node on both enclosing line span and symbol name) outside
  SQLite write transactions, never fabricates orphan nodes, verifies both source
  and target `files.content_hash` snapshots inside
  the commit transaction before atomically replacing heuristic
  `CALLS`/`REFERENCES` edges only on SCIP-covered files with non-empty
  replacement SCIP edges (preserving pre-existing heuristic edges on empty,
  unmatched, or definition-only SCIP documents), and records
  `scip_index_sha256:<wt>`, `scip_indexed_at:<wt>`, `scip_tool_name:<wt>`, and
  `scip_covered_files:<wt>` (only files with matched definitions or resolved
  edges) in `meta`. Subsequent incremental `IndexWorktree`
  edits and deletions retract stale/dangling SCIP edges (including callers with
  no matching lexical `raw_ref`) and prune `scip_covered_files:<wt>`.
- Uses bounded per-language buffered-channel free-lists for `*tree_sitter.Parser`
  (explicit `Close()` on overflow; never `sync.Pool`, never shared across
  goroutines, always `defer tree.Close()`).
- Emits only closed ADR #2222 `resolution_method` values (`same_file`,
  `import_binding`, `scope_unique_name`, `repo_unique_name` from heuristic
  `resolve.go`; `scip` exclusively from `Store.IngestSCIP`); ambiguous calls
  emit no edge.

## Related docs

- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
- `docs/public/reference/local-data-root-spec.md`

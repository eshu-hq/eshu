# localgraph

## Purpose

Embedded SQLite code-graph store and incremental indexer for single-machine /
coding-agent zero-Docker workflows. Compiles cleanly under `CGO_ENABLED=0`
(pure-Go `go/ast` + structural lexical extractors) and upgrades non-Go
languages to direct `go-tree-sitter` AST extraction (`extractor = "tree_sitter"`)
under `CGO_ENABLED=1` without importing `go/internal/parser`.

## Ownership boundary

Owns the rebuildable SQLite schema (`PRAGMA user_version = 2`), worktree-keyed
DB layout under `${ESHU_HOME}/local/codegraph/`, pure-Go Go AST (`go_ast`),
build-tagged `//go:build cgo` direct `go-tree-sitter` AST extractors
(`tree_sitter` for TS/TSX, JS, Python, Rust, Java, Ruby, PHP, C, C++, C#,
Kotlin, Swift) with bounded per-language parser free-lists and the C3.8
per-language differential parity allowlist (`ParityProvenTreeSitterLanguages`,
`IsTreeSitterParityProven`), pure-Go structural lexical extractors (`lexical`),
pure-Go SCIP exact call/reference edge ingestion (`Store.IngestSCIP` emitting
`resolution_method = "scip"`), compiler-exact Go analysis (`Store.AnalyzeGo`
emitting `resolution_method = "compiler_go"` and `IMPLEMENTS` edges, engine in
the `gotypecheck` subpackage), per-scope exact dead-code certification
(`Store.EvaluateDeadCode`, delegating to the shared
`github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode` certifier inside a
single read-only SQLite WAL transaction), the
normalized `file_exactness`, `exactness_blockers`, and `symbol_roots` tables,
and cross-file incremental upsert/retract logic.
Read-only query handlers live in `eshu-mcp` (retired from core in ).
External `eshu-mcp` readers must tolerate schema version 2.

## Dependencies

Standard library, `github.com/ncruces/go-sqlite3/driver`,
`google.golang.org/protobuf` (`encoding/protowire` SCIP wire decoder),
`golang.org/x/tools` (`go/packages`, `go/ssa`, `callgraph/rta` via the
`gotypecheck` subpackage), and
`go/internal/eshulocal` under `CGO_ENABLED=0`. Under `//go:build cgo`, directly
binds `github.com/tree-sitter/go-tree-sitter` and the grammar packages already
pinned in `go/go.mod`. Must compile with `CGO_ENABLED=0` with zero CgoFiles and
never import `go/internal/parser` or `go/internal/collector/repo/git` in
production code (guarded by `TestLocalGraphProductionNeverImportsInternalParser`
and the `localgraph-no-parser` depguard rule in `go/.golangci.yml`).

## Telemetry

Emits structured `slog` records after each `IndexWorktree` pass
(`localgraph index complete`: files indexed/skipped/unchanged/ignored/deleted,
`unsupported_files`, per-extractor file
counts, `parity_proven_candidate_files`, affected files, node/edge totals,
duration in milliseconds), each `IngestSCIP` pass (`localgraph.scip.ingest`:
documents, covered files, edges written, unmatched symbols, tool name, index
SHA-256, duration), each `AnalyzeGo` pass
(`localgraph.gotypecheck.complete`: covered and SCIP-preserved files, edges
written, blockers, roots, module errors, `timed_out_modules`,
`rta_skipped_unseeded`, duration), per-module timeout warnings
(`localgraph.gotypecheck.module_timeout`: module, phase, elapsed_ms), degraded
post-index type-checks (`localgraph.gotypecheck.degraded`), and each
`EvaluateDeadCode`
pass (`localgraph.deadcode.evaluate`: scope, truth level, certification, dead
and test-only counts, blockers, truncation, duration). Tracks in-process
atomic counters on `Store` (index runs, file counts, `SQLITE_BUSY` retries,
extractor counts, SCIP import counters, AnalyzeGo run/file/edge/failure
counters, and dead-code evaluation/exact/dead counters).

## Gotchas / invariants

- Separate single-writer (`MaxOpenConns(1)`) and reader pools; all PRAGMAs live
  in the DSN URI (`journal_mode(WAL)`, `synchronous(NORMAL)`, `foreign_keys(ON)`,
  `busy_timeout(5000)`, `temp_store(MEMORY)`, `_txlock=immediate`).
- Refuses network filesystems for WAL.
- Keeps `SchemaVersion = 2` and fails closed/rebuilds on `PRAGMA user_version`
  mismatch. `file_exactness`, `exactness_blockers`, and `symbol_roots` hang off
  `files` with `ON DELETE CASCADE`, so edits and deletions retract exactness
  state with no manual pruning.
- Write precedence is `scip > compiler_go > heuristic`: `commitGoTypeCheckTx`
  never clobbers `scip` edges or downgrades fresh `scip` coverage (it only
  merges dynamic blockers such as `reflect_usage` onto SCIP files), while
  `commitSCIPEdgesTx` supersedes heuristic and `compiler_go`
  `CALLS`/`REFERENCES`/`IMPLEMENTS` edges on replaced sources and upserts
  `file_exactness(coverage_method = 'scip')`. The legacy
  `scip_covered_files:<wt>` meta row is retained for readers;
  `exactdeadcode` reads `file_exactness` exclusively.
- `IndexWorktree` records size-cap and stat/hash skips (never `.gitignore`d or
  unchanged files) in `meta` under both `skipped_files:<wt>` (sorted path list)
  and `skipped_file_blockers:<wt>` (`[]SkippedFileBlocker`, empty state `[]`),
  and tracks discovered unsupported source/config files (counted after
  `.gitignore` and default pruned-directory checks and before `MaxFileBytes`)
  under `unsupported_files:<wt>` (`{"total":N,"by_extension":{...}}`, empty
  state `{"total":0,"by_extension":{}}`). All three `meta` rows are
  overwritten atomically inside the same SQLite write transaction on every
  `IndexWorktree` pass (0-change, single-tx, and multi-batch), keeping
  `stats.FilesSkipped == len(meta.skipped_files) == len(meta.skipped_file_blockers)`.
  `AnalyzeGo` records Go generated files (`generated_files:<wt>` plus
  `go.generated_file` roots); `skipped_files:<wt>` and `generated_files:<wt>`
  feed `EvaluateDeadCode` so partial indexes and generated code fail closed
  without duplicating `skipped_source_file` blockers.
  `IndexOptions.GoTypeCheck` defaults to `false`; when enabled, `AnalyzeGo`
  runs after the index commit and never fails indexing on Go module or
  type-check errors.
- Default directory pruning skips build-output directories such as top-level or
  app-level `build/`, `dist/`, `target/`, `node_modules/`, and `vendor/`, while
  preserving nested `build/` source modules under any `src/` ancestor (for
  example `src/build/` or `crates/core/src/build/`) in both workspace discovery
  and git working-tree cleanliness checks unless explicitly ignored by
  `.gitignore`.
- `IndexWorktree` detects extractor changes (`lexical` <-> `tree_sitter`) and
  re-parses unchanged files so `files.extractor` and `nodes.extractor` stay
  accurate.
- Never silently falls back to lexical extraction under a `"tree_sitter"` label.
- `ParityProvenTreeSitterLanguages()` lists ONLY the languages proven at 100%
  exact differential parity against the canonical `eshu-parser` declaration
  oracle recorded in `testdata/parity/*.golden.json` (all 12 non-Go tree-sitter
  languages following: `c`, `cpp`, `csharp`, `java`,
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
- Emits only closed ADR `resolution_method` values (`same_file`,
  `import_binding`, `scope_unique_name`, `repo_unique_name` from heuristic
  `resolve.go`; `scip` exclusively from `Store.IngestSCIP`; `compiler_go`
  exclusively from `Store.AnalyzeGo` as a localgraph-only extension);
  ambiguous calls emit no edge. `EdgeKindImplements` (`IMPLEMENTS`) is emitted
  exclusively by `Store.AnalyzeGo`; heuristic and SCIP paths never emit
  `compiler_go` or `IMPLEMENTS`.
- Subpackages & shared engines: `gotypecheck` owns module discovery, `go/types`
  edge and `IMPLEMENTS` extraction, combined SSA/RTA + workspace-only `go/types`
  interface dispatch, AST blocker scanning, and framework/error-type root hints;
  `github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode` owns Go root
  classification, two-pass reachability (`live`, `test_only_consumers`,
  `unused`), and the single fail-closed `CertifyScope` exactness predicate.
- `Store.EvaluateDeadCode` loads all snapshot tables (`symbol_roots`,
  `files`, `file_exactness`, `nodes`, `edges`, `exactness_blockers`, and `meta`)
  inside a single read-only SQLite WAL transaction so concurrent indexing or
  analysis commits cannot tear the snapshot.

## Related docs

- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
- `docs/internal/design/localgraph-exact-go-and-dead-code.md`
- `docs/public/reference/local-data-root-spec.md`

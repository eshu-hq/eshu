# Local Embedded SQLite Code-Graph Mode and Coding-Agent MCP UX

Status: **Approved (Arbiter-Eshu Binding Verdict, 2026-12-26)**
Scope: Single-machine / coding-agent zero-Docker local code-graph mode (`CGO_ENABLED=0` pure Go) and compact coding-agent MCP query surface.
Base commit: `origin/main @ 1c0a568212`

## 1. Problem and Motivation

Eshu's full hosted and Compose deployments (PostgreSQL + Neo4j + multi-service ingester/reducer/API/MCP stack) solve organization-wide, multi-repository, code-to-cloud SDLC intelligence. That architecture is too heavy for a single developer laptop or headless coding-agent machine that wants immediate, zero-Docker, low-memory structural code navigation on one repository or linked git worktree.

At the same time, coding agents pay per-token context costs on every MCP round-trip. Broad multi-call discovery workflows and duplicated `dual` wire payloads waste context budget before the agent even sees the call graph around its current `git diff`.

This design specifies:
1. A **zero-Docker, pure-Go (`CGO_ENABLED=0`) embedded SQLite code-graph store and O(changed files) incremental indexer** (`go/internal/storage/localgraph/`).
2. **Token-frugal coding-agent query handlers** (`go/internal/localgraphquery/`), centered on `detect_changes` (1-call git-diff blast radius) and `get_repo_map` (compact hub + module cluster summary under 6,000 bytes / ~1,500 estimated tokens), with strict truth-label honesty.
3. A **zero-Docker stdio MCP adapter** (originally the temporary core `localmcp` adapter, now retired into `eshu-mcp` `--transport stdio --local-sqlite`) defaulting to `core_router` + `shape=structured` + `compact=true` with a hard 64 KiB response byte budget, plus git `post-commit`/`post-checkout` auto-refresh hooks (`go/internal/localhooks/`).
4. **Core CLI wiring** (`eshu local index`, `eshu local mcp`, `eshu local hooks install`) under `go/cmd/eshu/`.

## 2. Arbiter-Eshu Binding Verdict Summary

All architectural forks were escalated to `arbiter-eshu` against `origin/main @ 1c0a568212`. Every constraint below is binding:

| Fork | Decision | Binding Constraints |
| --- | --- | --- |
| **Fork 1: Pure-Go SQLite Driver** | **MODIFY -> `github.com/ncruces/go-sqlite3` v0.35.6** | `wasm2go` pure-Go SQLite (no CGO, no wazero, zero existing `go.mod` lines altered; faster on 400k-edge insert and depth-6 recursive CTE than `modernc.org/sqlite`). `modernc.org/sqlite` remains the documented fallback only on a measured blocker. (C1.1–C1.6) |
| **Fork 2: Package Layout & CGO Boundary** | **MODIFY** | `go/internal/storage/localgraph/` (storage/indexer), `go/internal/localgraphquery/` (transport-free query library + JSON Schema goldens; no `http.Handler`), temporary `localmcp` adapter (stdio-only core exception to `#13258`, now retired into `eshu-mcp` with hooks/snippets extracted to `go/internal/localhooks/`), `eshu local` (`RETAIN` in `go/cmd/eshu/`). Reject a separate eshu-local binary; enforce `CGO_ENABLED=0` via `go list -deps` invariant test on all three packages. (C2.1–C2.7) |
| **Fork 3: Truth Labels** | **MODIFY** | Omit `truth.backend` (report `"store": "sqlite"` in tool metadata outside `truth`); `truth.profile = "local_lightweight"`; `truth.capability = "localgraph.<tool>"`; `truth.basis` = `semantic_facts` (Go AST), `content_index` (non-Go lexical), or `hybrid` (mixed), never `authoritative_graph`; strict `exact`/`derived`/`partial`/`fallback` ladder; closed ADR #2222 `resolution_method` values only; parity proof required before emitting `exact`. (C3.1–C3.8) |
| **Fork 4: MCP Tool Surface & Defaults** | **MODIFY** | Schema-compatible local subsets for hosted names (`find_symbol`, `find_dead_code`, `get_index_status`, `find_function_call_chain`); new local-only tools (`detect_changes`, `get_repo_map`, `get_callers`, `get_callees`, `find_tool`, `call_tool`); defaults `core_router` + `shape=structured` + `compact=true` + hard 64 KiB cap; `get_repo_map` <= 6,000 bytes (token count labeled as `bytes/4` estimate); stdout JSON-RPC only, stderr structured logs, OTel/slog metrics. (C4.1–C4.6) |
| **Fork 5: Deferred Follow-Ups** | **DEFER** | (1) IDE-specific native extensions (VS Code/JetBrains) beyond MCP stdio + git/Claude/Codex/Antigravity hooks; (2) Cross-repo `eshu-mcp` / `eshu-api` / `sdk/go/apicontract` promotion PRs; (3) Optional `//go:build cgo` tree-sitter extractor bridge; (4) Decoupling `localsupervisor/content_search_indexes.go` from `internal/collector`. |

## 3. Data-Root Layout and Worktree Isolation (C1.5)

Local SQLite databases live under the `eshulocal` home root (`${ESHU_HOME}/local/codegraph/`) and **never** inside the git working tree:

```text
${ESHU_HOME}/local/codegraph/<common_dir_id>/<worktree_id>/
  graph.sqlite
  graph.sqlite-wal
  graph.sqlite-shm
```

- **`common_dir_id`**: First 20 bytes (40 lowercase hex chars) of `SHA-256(normalized(git --git-common-dir))` (for non-git directories, falls back to `normalized(worktree_root)`).
- **`worktree_id`**: First 20 bytes (40 lowercase hex chars) of `SHA-256(normalized(git_common_dir) + "\x00" + normalized(worktree_root))`.
- **Path normalization**: Symlink-resolved absolute path, forward-slash normalized, lowercased on case-insensitive filesystems (matching `eshulocal.WorkspaceID`).
- **Network filesystem refusal**: Before opening WAL, `localgraph` checks the target directory filesystem type (`statfs` on Unix) and fails closed with a typed `ErrUnsupportedFilesystem` error on network filesystems (`nfs`, `smbfs`, `cifs`, `afpfs`, `sshfs`, `fuse.sshfs`, `9p`, `webdav`).
- **Rebuildable cache semantics**: The SQLite file is strictly a derived, rebuildable local cache. Any `PRAGMA user_version` mismatch fails closed on open and triggers a clean rebuild (C1.3).

## 4. Embedded SQLite Schema and Concurrency Contract (C1.1–C1.4)

### 4.1 Driver, DSN, and Pool Split

- Driver import: `_ "github.com/ncruces/go-sqlite3/driver"`, driver name `"sqlite3"`.
- Every required PRAGMA is passed in the DSN URI query string so every pooled connection inherits identical settings:
  - `_pragma=journal_mode(WAL)`
  - `_pragma=synchronous(NORMAL)`
  - `_pragma=foreign_keys(ON)`
  - `_pragma=busy_timeout(5000)`
  - `_pragma=temp_store(MEMORY)`
  - `_txlock=immediate`
- **Separate pools**:
  - `writer *sql.DB`: `SetMaxOpenConns(1)`, `SetMaxIdleConns(1)`. All mutating operations run inside `BEGIN IMMEDIATE` transactions.
  - `reader *sql.DB`: read-only connection pool (`mode=ro` after schema initialization, bounded concurrency `max(2, min(8, GOMAXPROCS))`).
- **Cross-process idempotency**: A git `post-commit` hook and an active `eshu local mcp` process may index concurrently. Every write is an idempotent upsert keyed by `(worktree_id, path, content_hash)` (or deterministic symbol/edge ID). `SQLITE_BUSY` / `SQLITE_LOCKED` after `busy_timeout(5000)` is returned as a typed wrapped error (`fmt.Errorf("%w: %w", ErrStoreBusy, err)`) and counted in operator metrics — never swallowed and never masked by a process-global mutex.

### 4.2 Schema (`PRAGMA user_version = 1`)

```sql
CREATE TABLE IF NOT EXISTS meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS worktrees (
    worktree_id   TEXT PRIMARY KEY,
    common_dir    TEXT NOT NULL,
    worktree_root TEXT NOT NULL,
    head_sha      TEXT NOT NULL DEFAULT '',
    indexed_at    TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS files (
    worktree_id  TEXT NOT NULL,
    path         TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    language     TEXT NOT NULL,
    extractor    TEXT NOT NULL, -- 'go_ast' or 'lexical'
    line_count   INTEGER NOT NULL DEFAULT 0,
    size_bytes   INTEGER NOT NULL DEFAULT 0,
    indexed_at   TEXT NOT NULL,
    PRIMARY KEY (worktree_id, path),
    FOREIGN KEY (worktree_id) REFERENCES worktrees(worktree_id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS nodes (
    worktree_id   TEXT NOT NULL,
    uid           TEXT NOT NULL,
    path          TEXT NOT NULL,
    name          TEXT NOT NULL,
    qualified     TEXT NOT NULL,
    kind          TEXT NOT NULL, -- 'function','method','type','interface','class','struct','module'
    language      TEXT NOT NULL,
    extractor     TEXT NOT NULL, -- 'go_ast' or 'lexical'
    exported      INTEGER NOT NULL DEFAULT 0,
    is_test       INTEGER NOT NULL DEFAULT 0,
    start_line    INTEGER NOT NULL,
    end_line      INTEGER NOT NULL,
    signature     TEXT NOT NULL DEFAULT '',
    receiver      TEXT NOT NULL DEFAULT '',
    module_path   TEXT NOT NULL DEFAULT '',
    content_hash  TEXT NOT NULL,
    PRIMARY KEY (worktree_id, uid),
    FOREIGN KEY (worktree_id, path) REFERENCES files(worktree_id, path) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS edges (
    worktree_id       TEXT NOT NULL,
    source_uid        TEXT NOT NULL,
    target_uid        TEXT NOT NULL,
    edge_kind         TEXT NOT NULL, -- 'CALLS','IMPORTS','INHERITS','REFERENCES'
    source_path       TEXT NOT NULL,
    line              INTEGER NOT NULL DEFAULT 0,
    resolution_method TEXT NOT NULL, -- ADR #2222 closed set only
    PRIMARY KEY (worktree_id, source_uid, target_uid, edge_kind, line),
    FOREIGN KEY (worktree_id, source_path) REFERENCES files(worktree_id, path) ON DELETE CASCADE
);

-- Unresolved call/reference targets kept per source file so cross-file edits
-- can re-resolve incoming edges without re-parsing unchanged files.
CREATE TABLE IF NOT EXISTS raw_refs (
    worktree_id  TEXT NOT NULL,
    source_uid   TEXT NOT NULL,
    source_path  TEXT NOT NULL,
    edge_kind    TEXT NOT NULL, -- 'CALLS','IMPORTS','INHERITS','REFERENCES'
    target_name  TEXT NOT NULL,
    qualifier    TEXT NOT NULL DEFAULT '',
    line         INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (worktree_id, source_uid, edge_kind, target_name, qualifier, line),
    FOREIGN KEY (worktree_id, source_path) REFERENCES files(worktree_id, path) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_files_hash ON files(worktree_id, content_hash);
CREATE INDEX IF NOT EXISTS idx_nodes_path_lines ON nodes(worktree_id, path, start_line, end_line);
CREATE INDEX IF NOT EXISTS idx_nodes_name ON nodes(worktree_id, name);
CREATE INDEX IF NOT EXISTS idx_nodes_kind_exported ON nodes(worktree_id, kind, exported, is_test);
CREATE INDEX IF NOT EXISTS idx_nodes_module ON nodes(worktree_id, module_path);
CREATE INDEX IF NOT EXISTS idx_edges_target ON edges(worktree_id, edge_kind, target_uid);
CREATE INDEX IF NOT EXISTS idx_edges_source ON edges(worktree_id, edge_kind, source_uid);
CREATE INDEX IF NOT EXISTS idx_raw_refs_target ON raw_refs(worktree_id, target_name);
```

### 4.3 O(changed files) Incremental Updater and Cross-File Caller Preservation

Target: `<500ms` on single-file edit, `<200 MiB` RSS on a 5k-file repository (to be measured on Eshu itself in Wave 2 before publishing in public docs per C1.6).

Incremental sync algorithm (`IndexWorktree(ctx, opts)`):
1. Walk workspace files respecting `.gitignore` / default pruned dirs (`.git`, `node_modules`, `vendor`, `dist`, `build`, `target`, `.next`, `.venv`, `__pycache__`) and max file size (`1 MiB`).
2. Compute `SHA-256` content hash per candidate file (stat mtime+size fast check optional, content hash authoritative). Compare against `files(worktree_id, path, content_hash)`.
3. Partition into `deletedPaths`, `changedPaths`, and `unchangedPaths`. If both `deletedPaths` and `changedPaths` are empty, update `head_sha` if changed and return in O(stat) time.
4. Parse ONLY `changedPaths` in bounded parallel pure-Go workers (`min(runtime.GOMAXPROCS(0), 8)`):
   - `.go` files: Go stdlib `go/parser` + `go/ast` (`extractor = "go_ast"`). Extracts functions, methods (with receiver), structs, interfaces, type aliases, imports, struct/interface embedding (`INHERITS`), call sites (`CALLS`), and type/value identifiers (`REFERENCES`).
   - Non-Go source files (`.ts`, `.tsx`, `.js`, `.jsx`, `.mjs`, `.cjs`, `.py`, `.rs`, `.java`, `.rb`, `.php`, `.c`, `.h`, `.cc`, `.cpp`, `.cs`, `.kt`, `.swift`): deterministic pure-Go structural/lexical extractors (`extractor = "lexical"`). Extracts function/class/method/interface declarations with brace/indent line spans, imports, `extends`/`implements` (`INHERITS`), and call sites (`CALLS`).
5. Inside one `BEGIN IMMEDIATE` transaction:
   - Delete `files` rows for `deletedPaths` (cascades their `nodes`, `edges`, `raw_refs`).
   - Collect the set of affected symbol names (`oldNames ∪ newNames`) from deleted + changed files.
   - For each changed file: replace its `files`, `nodes`, `raw_refs`, and outgoing `edges` rows.
   - **Cross-file caller preservation**: Identify all *unchanged* files whose `raw_refs.target_name` intersects `affectedNames` (using `idx_raw_refs_target`) PLUS the changed files themselves. Re-resolve `raw_refs -> edges` ONLY for that affected caller file set!
   - Result: Editing file `B` (e.g., adding/renaming/preserving function `Foo`) immediately updates or preserves cross-file `CALLS` edges from unchanged caller file `A -> B` in O(changed + affected callers) without re-parsing unchanged files, and yields **byte-for-byte identical graph truth** to a cold full index (verified by incremental-equivalence tests).

### 4.4 Resolution Methods (ADR #2222 Closed Set — C3.6)

Only closed ADR #2222 values are emitted:
- `same_file`: target symbol declared in the same file as the call site (exact match by name, or matching receiver method when unambiguous).
- `import_binding`: call uses a package/module qualifier matching an explicit import in the source file, and resolves unambiguously to one target in that imported package/module.
- `scope_unique_name`: unqualified call matches exactly one symbol in the same directory/package scope (Go AST only).
- `repo_unique_name`: unqualified call matches exactly one symbol across the indexed worktree.
- **Ambiguity rule**: If >1 candidate matches at a given tier and no narrower tier disambiguates, **emit no edge**. Never emit `scip`, `declared`, or `unspecified`.

### 4.5 Bounded Recursive CTE Queries (C1.4)

Every traversal enforces an explicit depth cap (`1 <= maxDepth <= 10`, default `3` for callers/callees, `5` for call chains), cycle prevention (`instr(path, '|' || next_uid || '|') = 0`), and a hard row `LIMIT`:

- **Upstream Callers (`GetCallers`)**:
  ```sql
  WITH RECURSIVE walk(uid, depth, visited, via_method, call_line) AS (
      SELECT e.source_uid, 1, '|' || e.target_uid || '|' || e.source_uid || '|',
             e.resolution_method, e.line
      FROM edges e
      WHERE e.worktree_id = ? AND e.edge_kind = 'CALLS' AND e.target_uid = ?
      UNION ALL
      SELECT e.source_uid, w.depth + 1, w.visited || e.source_uid || '|',
             e.resolution_method, e.line
      FROM edges e
      JOIN walk w ON e.target_uid = w.uid
      WHERE e.worktree_id = ? AND e.edge_kind = 'CALLS'
        AND w.depth < ?
        AND instr(w.visited, '|' || e.source_uid || '|') = 0
  )
  SELECT w.uid, MIN(w.depth) AS min_depth, w.via_method, w.call_line,
         n.name, n.qualified, n.kind, n.path, n.start_line, n.end_line, n.is_test, n.extractor
  FROM walk w
  JOIN nodes n ON n.worktree_id = ? AND n.uid = w.uid
  GROUP BY w.uid
  ORDER BY min_depth ASC, n.path ASC, n.start_line ASC
  LIMIT ? OFFSET ?;
  ```
- **Downstream Callees (`GetCallees`)**: Symmetric walk along `e.source_uid -> e.target_uid`.
- **Call Chains (`FindCallChains`)**: Bounded BFS/CTE from `start_uid` to `end_uid` up to `max_depth`, cycle-guarded via `visited`, ordered deterministically by `(depth ASC, visited ASC)`, `LIMIT ? OFFSET ?`.
- **Dead-Code Candidates (`FindDeadCode`)**: Functions/methods with zero incoming `CALLS`/`REFERENCES` edges, excluding `main`, `init`, `Test*`/`Benchmark*`/`Fuzz*`/`Example*`, and optional `exclude_decorated_with` patterns, ordered deterministically, bounded by `LIMIT ? OFFSET ?` (max offset `2499`).

## 5. Package Interfaces and Contracts (Wave 0 -> Wave 1 Boundary)

### 5.1 `go/internal/storage/localgraph/` (Lane 1A)

Key exported types and methods:
- `type WorktreeIdentity struct { CommonDir, WorktreeRoot, CommonDirID, WorktreeID, DBPath string }`
- `func ResolveWorktreeIdentity(worktreeRoot string) (WorktreeIdentity, error)`
- `type Store struct { ... }`
- `func Open(ctx context.Context, dbPath string, opts ...Option) (*Store, error)`
- `func (s *Store) Close() error`
- `func (s *Store) IndexWorktree(ctx context.Context, opts IndexOptions) (IndexStats, error)`
- `func (s *Store) CheckFreshness(ctx context.Context, worktreeRoot string) (FreshnessReport, error)`
- `func (s *Store) FindSymbols(ctx context.Context, req SymbolQuery) ([]SymbolRecord, int, error)`
- `func (s *Store) SymbolsByFileRanges(ctx context.Context, path string, ranges []LineRange) ([]SymbolRecord, error)`
- `func (s *Store) GetCallers(ctx context.Context, uid string, maxDepth, limit, offset int) ([]TraversalHit, int, error)`
- `func (s *Store) GetCallees(ctx context.Context, uid string, maxDepth, limit, offset int) ([]TraversalHit, int, error)`
- `func (s *Store) FindCallChains(ctx context.Context, startUID, endUID string, maxDepth, limit, offset int) ([]CallChain, int, error)`
- `func (s *Store) FindDeadCode(ctx context.Context, req DeadCodeQuery) ([]SymbolRecord, int, error)`
- `func (s *Store) TopHubs(ctx context.Context, limit int) ([]HubRecord, error)`
- `func (s *Store) ModuleClusters(ctx context.Context, limit int) ([]ModuleCluster, error)`
- `func (s *Store) Status(ctx context.Context) (IndexStatus, error)`
- Typed errors: `ErrStoreBusy`, `ErrUnsupportedFilesystem`, `ErrSchemaMismatch`, `ErrNotIndexed`.

### 5.2 `go/internal/localgraphquery/` (Lane 1B)

Transport-free query library (zero HTTP server/listener per C2.1). Wraps `*localgraph.Store` and produces canonical `apicontract.ResponseEnvelope` payloads with strict truth labels (C3.1–C3.8) and byte budgets:

- **`DetectChanges(ctx, DetectChangesRequest) (apicontract.ResponseEnvelope, error)`**:
  - Input: `base_ref` (default `"HEAD"` or staged/unstaged working diff), `staged` (bool), `include_untracked` (bool), `max_depth` (default `3`, max `6`), `max_callers_per_symbol` (default `15`), `limit` (default `50`), `offset` (default `0`), `fields` (`[]string`).
  - Steps:
    1. Run `git diff --unified=0` (and optional untracked scan) via bounded `exec.CommandContext` against `worktreeRoot`; parse unified diff hunks into `[]ChangedFile{Path, Ranges []LineRange, Status}`.
    2. Query `store.SymbolsByFileRanges` for each changed file -> changed enclosing symbols.
    3. For each changed symbol, query bounded upstream callers (`GetCallers`), split into production callers vs. affected test symbols (`is_test = true`).
    4. Compute deterministic risk level (`low` / `medium` / `high`) from fan-in caller count, exported API touch, and cross-module reach, plus compact `store: "sqlite"` metadata.
  - Truth labels: `changed_files` from git is exact; overall `truth.level` reflects the weakest language extractor involved (`derived` whenever call-graph blast radius is included, per C3.4).
- **`GetRepoMap(ctx, RepoMapRequest) (apicontract.ResponseEnvelope, error)`**:
  - Input: `max_hubs` (default `20`), `max_clusters` (default `15`), `max_bytes` (default `6000`, hard ceiling `6000`), `fields` (`[]string`).
  - Output: Top hub symbols ranked by incoming edge count (fan-in) + cohesive directory/module clusters (file count, symbol count, languages, top exported symbols, inter-cluster import edges) + `estimated_tokens` explicitly labeled `"token_estimate_method": "bytes_div_4"` (C4.5).
  - Hard byte budget: Deterministically trims lowest-ranked hubs/clusters until marshaled envelope is `<= 6,000` bytes and records `truth.omissions` when trimmed.
- **Additional local tools**:
  - `FindSymbol` (schema-compatible subset of hosted `find_symbol`)
  - `FindDeadCode` (schema-compatible subset of hosted `find_dead_code`; `truth.level <= derived` with explicit blind-spot `reason`)
  - `FindFunctionCallChain` (schema-compatible subset of hosted `find_function_call_chain`)
  - `GetIndexStatus` (schema-compatible subset of hosted `get_index_status`)
  - `GetCallers`, `GetCallees` (local-only compact traversal tools)
- **Hosted parity seam (C2.2)**: Exported JSON request/response structs plus committed JSON Schema golden files under `go/internal/localgraphquery/` (detect_changes and get_repo_map schema goldens created in Wave 1B) verified by unit tests.

### 5.3 Stdio MCP Adapter (Lane 1C — retired from core into `eshu-mcp`)

Originally implemented as the temporary core `localmcp` stdio-only adapter (C2.3–C2.4), now retired into `eshu-mcp` (`--transport stdio --local-sqlite`) with stdlib-only git hooks and snippets retained in `go/internal/localhooks/`:
- **Allowed imports (enforced by invariant test)**: Previously constrained `localmcp` to the Go standard library, `go/internal/storage/localgraph`, `go/internal/localgraphquery`, `go/internal/apicontract`, `go/internal/apicontract/resultshape`, `go/internal/buildinfo`, `go/internal/eshulocal`, and `go/internal/telemetry` (zero HTTP server/listener imports); now `TestInternalMCPRetired` forbids reintroducing `localmcp` into core and `go/internal/localhooks/` stays stdlib-only.
- **Protocol**: Newline-delimited JSON-RPC 2.0 over stdin/stdout (`initialize`, `notifications/initialized`, `ping`, `tools/list`, `tools/call`). Negotiates `2024-11-05` and `2025-06-18`. Stdout carries **only** JSON-RPC messages; structured logs go exclusively to stderr (C4.6).
- **Defaults (C4.3)**:
  - `tool_surface = core_router` (advertises `detect_changes`, `get_repo_map`, `find_symbol`, `get_callers`, `get_callees`, `find_function_call_chain`, `find_dead_code`, `find_tool`, `call_tool`; `get_index_status` discoverable via `find_tool` and runnable via `call_tool` or direct `tools/call`).
  - `shape = structured` (returns compact single-line text summary + `structuredContent`; omits duplicated `application/eshu.envelope+json` embedded resource block).
  - `compact = true` (terse single-line text summary, minimal JSON whitespace).
  - Hard 64 KiB (`65536` bytes) response byte budget: if a paged list exceeds 64 KiB, trims whole rows from the end, sets `truth.truncated = true`, `truth.level = "partial"`, adds `truth.omissions` with `detail = "response_byte_budget"`, and returns `next_offset` / `next_cursor`. If even a single item exceeds 64 KiB, returns a structured `mcp_response_over_budget` error with `fields` narrowing guidance (C4.4).
- **Schema compatibility test (C4.1)**: Unit test reads `go/internal/apicontract/toolcatalog/tools.generated.json` and verifies that `find_symbol`, `find_dead_code`, `find_function_call_chain`, and `get_index_status` declare compatible subsets of the hosted input schemas, and that unsupported hosted parameters return a typed `invalid_argument` error instead of being silently ignored.
- **Git hook installer**: Installs idempotent, non-destructive `post-commit` and `post-checkout` hook blocks (fenced by `# BEGIN ESHU LOCAL CODEGRAPH` / `# END ESHU LOCAL CODEGRAPH`) in the worktree's resolved git hooks directory (`git rev-parse --git-path hooks`) that invoke `eshu local index --quiet --worktree "$(git rev-parse --show-toplevel)"` in the background (or synchronously with `--sync`), preserving any pre-existing user hooks.

### 5.4 `go/cmd/eshu/` CLI Wiring (Lane 1C)

Adds top-level `eshu local` (`RETAIN` in `cli_extraction_inventory.md` and `retainedTopLevelCommands`):
- `eshu local index [--worktree <dir>] [--full] [--json] [--quiet]` — runs O(changed files) incremental (or `--full`) embedded SQLite indexing and prints stats.
- `eshu local mcp [--worktree <dir>] [--surface core_router|router|full] [--shape structured|dual] [--compact=true] [--auto-index=true]` — runs zero-Docker stdio MCP server backed by the worktree's embedded SQLite graph.
- `eshu local hooks install [--worktree <dir>] [--uninstall] [--dry-run]` — installs/removes `post-commit` and `post-checkout` incremental refresh hooks.
- `eshu local hooks snippet [--client claude|codex|antigravity]` — prints ready-to-paste zero-Docker MCP stdio client config snippets for Claude Code, Codex, and Antigravity.

## 6. Truth-Label Matrix (C3.1–C3.8)

| Tool / Answer Class | `truth.level` | `truth.basis` | `truth.profile` | `truth.backend` | Required `truth.reason` / Notes |
| --- | --- | --- | --- | --- | --- |
| `find_symbol` (Go AST only, parity-proven, fresh) | `exact` | `semantic_facts` | `local_lightweight` | *(omitted)* | Names `"pure-Go go/ast"` |
| `find_symbol` (non-Go or mixed or unproved) | `derived` | `content_index` / `hybrid` | `local_lightweight` | *(omitted)* | Names extractor(s) |
| `get_callers` / `get_callees` / `find_function_call_chain` | `derived` | `semantic_facts` / `content_index` / `hybrid` | `local_lightweight` | *(omitted)* | `"pure-Go go/ast, no type checking"` / `"lexical extractor"` |
| `detect_changes` | `derived` (file list `exact` inside data metadata) | weakest / `hybrid` | `local_lightweight` | *(omitted)* | Names git diff + call-graph extractor limitations |
| `get_repo_map` | `derived` | `semantic_facts` / `content_index` / `hybrid` | `local_lightweight` | *(omitted)* | Ranked/summarized hub & cluster projection |
| `find_dead_code` | `derived` (max) | `semantic_facts` / `content_index` / `hybrid` | `local_lightweight` | *(omitted)* | Must name blind spots: reflection, interface satisfaction, exported API, build tags, generated code |
| Any budget-cut page | `partial` | preserved | `local_lightweight` | *(omitted)* | `truth.truncated=true`, `truth.omissions` (`response_byte_budget`), resume cursor |
| Stale or missing index fallback | `fallback` (or capped `derived` on stale) | preserved | `local_lightweight` | *(omitted)* | `freshness.state="stale"` / `"unavailable"` with proven `cause` |

Tool-level `"store": "sqlite"` is reported in `data.store` (never in `truth.backend`).

## 7. Telemetry and Operator Signals (C4.6)

- Every index run records structured `slog` events (on stderr in MCP mode) and in-process atomic/OTel-ready metric snapshots:
  - `localgraph.index.duration_ms`
  - `localgraph.index.files_indexed`, `localgraph.index.files_skipped`, `localgraph.index.files_deleted`
  - `localgraph.store.busy_retries`
  - `localgraph.query.duration_ms` (labeled by `tool`)
  - `localgraph.mcp.budget_cuts` (labeled by `tool`, `shape`)
- `get_index_status` exposes live store counters (files, nodes, edges, schema version, last index duration, busy retry count, worktree ID, freshness state) so operators and agents can inspect health in one call.

## 8. Verification and Dogfood Plan

1. **Pure-Go boundary test (C2.7)**: `CGO_ENABLED=0 go list -deps` verifies `go/internal/storage/localgraph`, `go/internal/localgraphquery`, and `go/internal/localhooks` have zero `CgoFiles`, zero retired in-tree parser packages, and zero legacy git collector packages.
2. **Retirement / import boundary test (C2.3)**: `TestInternalMCPRetired` verifies the retired `localmcp` package no longer exists in core and is never imported.
3. **Go AST parity test (C3.8)**: Compares `localgraph` Go AST declarations against the canonical `eshu-parser` Go declaration table on representative Go fixtures before enabling `exact` for Go declarations.
4. **Incremental equivalence & concurrency tests**: Proves `cold index` == `incremental edit + rename + delete` (including cross-file caller preservation) and concurrent multi-process writer `SQLITE_BUSY` handling.
5. **Dogfood benchmark on Eshu itself (Wave 2A)**: Measures cold index time, 1-file incremental rebuild time, query p95 latency, steady-state RSS, and MCP response bytes / estimated tokens for `detect_changes`, `get_repo_map`, `get_callers`, and `find_dead_code`.

### 8.1 Verified Wave 2 Dogfood Results (`CGO_ENABLED=0`, Apple M4 Pro)

- **Tier 1 (`eshu/go/internal/storage` — 4,920 files, 33,645 nodes, 139,902 edges)**: cold index `6.81s`, 1-file incremental rebuild `360ms` (`<500ms` target), peak memory footprint `109.5 MiB` / max RSS `153.8 MiB` (`<200 MiB` target), `get_repo_map` `5,901` bytes (`~1,475` est. tokens via `bytes/4`, p95 `510ms`), `find_symbol` p95 `135ms`, `get_callers` p95 `157ms`, `find_dead_code` p95 `144ms`.
- **Tier 2 (full `eshu` repo — 18,586 files, 122,066 nodes, 502,882 edges)**: cold index `40.32s`, no-op incremental `441ms`, 1-file incremental rebuild `1,197ms`, peak memory footprint `146.7 MiB` / max RSS `217.1 MiB`, `get_repo_map` `5,688` bytes (`~1,422` est. tokens, vs `12,021` bytes `dual`), `find_symbol` p95 `251ms` (`1,088` vs `2,322` bytes), `get_callers` p95 `338ms` (`14,105` vs `29,464` bytes), `find_dead_code` p95 `183ms` (`13,923` vs `29,151` bytes), `detect_changes` (20-file `HEAD~1` diff) p95 `2,515ms` (`65,369` bytes, budget-trimmed cleanly under the 64 KiB cap).

## 9. Explicitly Deferred Follow-Ups and Tracking Issues (Arbiter Fork 5)

1. **DEFER — IDE-specific native extensions**: VS Code, JetBrains, and editor-specific plugins beyond standard MCP stdio + git/Claude/Codex/Antigravity hooks — evaluated in [Evaluate IDE-Specific Native Extensions Beyond MCP Stdio and Git Hooks](ide-native-extensions-evaluation.md) (core tracking issues: `eshu#13403`, `eshu#13404`, `eshu#13405`).
2. **DEFER — Cross-repo hosted API/MCP/SDK promotion**: Promoting request/response types into `sdk/go/apicontract` (`eshu-sdk#164`) and registering `detect_changes` / `get_repo_map` in `eshu-hq/eshu-mcp` (`eshu-mcp#159`) and `eshu-hq/eshu-api` (`eshu-api#914`).
3. **IMPLEMENTED (Arbiter Fork B — Section 10) — Optional `//go:build cgo` tree-sitter extractor**: Direct `go-tree-sitter` AST extraction in `localgraph` without importing the retired in-tree parser.
4. **IMPLEMENTED (Arbiter Fork D — Section 10) — `localsupervisor` decoupling**: Pure-stdlib `go/internal/fsrepodiscovery` extraction decoupling `localsupervisor` from `internal/collector`.

## 10. Fork 5 Implementation Follow-Ups (Arbiter Forks B & D)

### 10.1 Arbiter Fork B: Build-Tagged Direct `go-tree-sitter` Extractor (`//go:build cgo`)

- **Boundary preserved**: `go/internal/storage/localgraph/` compiles cleanly under `CGO_ENABLED=0` (pure-Go `go_ast` + `lexical`) and upgrades 12 non-Go languages plus TSX (TypeScript, TSX, JavaScript, Python, Rust, Java, Ruby, PHP, C, C++, C#, Kotlin, Swift) under `CGO_ENABLED=1` via direct `github.com/tree-sitter/go-tree-sitter` bindings already pinned in `go/go.mod`. `localgraph` never imports the retired in-tree parser and manages `*tree_sitter.Parser` instances in bounded per-language buffered-channel free-lists with explicit `Close()` on overflow.
- **Schema and incremental invalidation**: Keeps `SchemaVersion = 1` (`files.extractor` and `nodes.extractor` accept `tree_sitter` alongside `go_ast` and `lexical`). `IndexWorktree` passes `reparseOnExtractorChange = true` so switching between `lexical` and `tree_sitter` re-parses unchanged files and updates stored extractor provenance. `CheckFreshness` passes `reparseOnExtractorChange = false` so a clean worktree indexed with `tree_sitter` remains `"fresh"` when read by a `!cgo` (`CGO_ENABLED=0`) binary.
- **Truth-label honesty**: `tree_sitter` lifts `truth.basis` to `semantic_facts` (or `hybrid` when mixed with `lexical`), while keeping `find_symbol` and all call-graph / analysis tools capped at `truth.level = "derived"` (`exact` stays exclusive to parity-proven, fresh `go_ast`-only symbol lookups). `get_repo_map` always incorporates worktree-wide `status.Extractors` into its truth evidence so polyglot repositories never misreport `"pure-Go go/ast"` when top hubs happen to be Go symbols.

### 10.2 Arbiter Fork D: `fsrepodiscovery` Decoupling for `localsupervisor`

- Extracted the pure-stdlib filesystem repository root walker (`DiscoverRepositoryIDs`, `HasGitMarker`) into `go/internal/fsrepodiscovery/` with zero internal or third-party dependencies.
- Both `go/internal/cli/localsupervisor` and `go/internal/collector/githost` (`DiscoverFilesystemRepositoryIDs`) now share `fsrepodiscovery`, removing `localsupervisor`'s dependency on `internal/collector`.
- Pinned by `go/internal/cli/localsupervisor/pure_go_boundary_test.go` (`CGO_ENABLED=0 go list -deps` forbidding `internal/collector`, retired parser packages, `runtime/cgo`, and `tree-sitter`) and the `localsupervisor-no-collector` depguard rule in `go/.golangci.yml`.

### 10.3 Measured Wave 3A Dogfood Results (`CGO_ENABLED=0` vs `CGO_ENABLED=1`, Apple M4 Pro)

| Corpus | `CGO_ENABLED=0` (Lexical) | `CGO_ENABLED=1` (Tree-Sitter AST) | Delta / Notes |
| --- | --- | --- | --- |
| `apps/console` (`1,563` TS/TSX/JS files) | `8,008` nodes / `10,506` edges / `699ms` / `98.8 MiB` RSS | `8,441` nodes / `16,217` edges / `1,101ms` / `101.0 MiB` RSS | `+5.4%` nodes, `+54.4%` edges, `+2.2 MiB` RSS |
| `tests/fixtures/ecosystems` (`224` multi-language files) | `902` nodes / `253` edges / `145ms` / `25.3 MiB` peak footprint | `990` nodes / `281` edges / `157ms` / `24.9 MiB` peak footprint | `+9.8%` nodes, `+11.1%` edges, `-0.4 MiB` footprint |
| Tier 1 (`eshu/go/internal/storage`, `4,943` files) | Cold `7,283ms`, 1-file incremental `455ms` | Cold `7,350ms`, 1-file incremental `490ms` | `<500ms` incremental target met; `get_callers` p95 `95ms`, `find_dead_code` p95 `78ms` |

# Evaluate IDE-Specific Native Extensions Beyond MCP Stdio and Git Hooks (#13405)

> Extraction note: `apps/console/` paths cited below moved to `eshu-hq/eshu-console` with the frontend extraction; citations are kept as measured at the base commit.

Status: **Evaluated — Hold at Phase 0 (MCP stdio + git hooks); gated Phase 1/2 rollout defined (2026-12-27)**
Scope: DEFER-6 follow-up from [Local Embedded SQLite Code-Graph Mode and Coding-Agent MCP UX](local-sqlite-code-graph-and-agent-ux.md) (`#13400`, `#13405`). This document evaluates whether to build native VS Code and JetBrains extensions and sets architecture, ownership, security, and go/no-go gates. It does not approve creating satellite repositories or marketplace releases today.

**Decision: Keep Eshu on Phase 0 (zero-extension MCP stdio + git hooks) until measured adoption, onboarding friction, and maintenance-budget gates pass. When triggered, build thin IDE shells in separate satellite repositories (`eshu-hq/eshu-vscode`, then `eshu-hq/eshu-jetbrains`) that delegate exclusively to `eshu local mcp` over JSON-RPC stdio and `eshu local index --json`; reject an embedded LSP sidecar for v1 and reject native TypeScript/Kotlin SQLite readers.**

## 1. Current Baseline (Zero-Extension Coverage)

Eshu's local embedded SQLite code-graph stack already serves coding agents and editors without installing any IDE plugin:

- **Incremental local indexer (`eshu local index`)**: Implemented in `go/cmd/eshu/local.go`, `go/cmd/eshu/local_runtime.go`, and `go/internal/storage/localgraph/`. Stores a rebuildable WAL SQLite cache under `${ESHU_HOME}/local/codegraph/<common_dir_id>/<worktree_id>/graph.sqlite`, isolates sibling worktrees by `git --git-common-dir` plus worktree root, and fails closed on network filesystems (`ErrUnsupportedFilesystem`).
  Compiles as pure Go (`CGO_ENABLED=0`, `go_ast` + `lexical`) with an optional `CGO_ENABLED=1` `tree_sitter` upgrade across 12 non-Go languages plus TSX. Emits `IndexStats` JSON via `eshu local index --json`.
- **Stdio MCP bridge (`eshu local mcp`)**: Implemented in `go/cmd/eshu/local_runtime.go`, delegating to `eshu-mcp --local-sqlite --transport stdio` (`eshu-mcp/internal/localstdio` over `eshu-mcp/internal/localquery` and `eshu-mcp/internal/localsqlite`). Resolves `ESHU_MCP_BIN`, then `eshu-mcp` or `eshu-mcp-server` on `PATH`; forwards `--worktree`, `--surface`, `--shape`, `--compact`, and `--auto-index`; sets `ESHU_LOCAL_INDEXER_BIN` to the active `eshu` binary when unset.
  Defaults to `core_router`, `shape=structured`, `compact=true`, a hard 64 KiB response byte budget, and stderr-only structured logs.
- **Git auto-refresh hooks and client snippets (`eshu local hooks`)**: Implemented in `go/internal/eshulocal/hooks/hooks.go` and `go/internal/eshulocal/hooks/snippets.go` (stdlib-only, pure Go). `eshu local hooks install` manages fenced `post-commit` and `post-checkout` blocks running `eshu local index --quiet` in the background while preserving user hooks and refusing `core.hooksPath` or symlink escapes (`ErrExternalHooksDir`).
  `eshu local hooks snippet` prints ready-to-paste stdio configs for `claude`, `codex`, and `antigravity`.

Measured dogfood baselines from [local-sqlite-code-graph-and-agent-ux.md](local-sqlite-code-graph-and-agent-ux.md) (Apple M4 Pro) show Phase 0 already meets single-repo latency and context budgets: Tier 1 (`4,920` files) hits `360ms` 1-file incremental rebuilds (`153.8 MiB` max RSS) and `5,901`-byte `get_repo_map` payloads; `CGO_ENABLED=1` tree-sitter increases `apps/console` edge recall by `+54.4%` (`16,217` vs `10,506` edges) for `+2.2 MiB` RSS.

### Editor and Agent Coverage Without Extensions

All eight local domain tools (`detect_changes`, `get_repo_map`, `find_symbol`, `get_callers`, `get_callees`, `find_function_call_chain`, `find_dead_code`, `get_index_status`) plus the `find_tool`/`call_tool` router work across MCP-capable editors today (see `docs/public/run-locally/mcp-local.md` and `docs/public/mcp/index.md`):

| Client / Editor | Zero-Extension Integration Path | Snippet Generator Today | Refresh Trigger Today |
| --- | --- | --- | --- |
| Claude Code | Stdio MCP (`eshu local mcp --worktree <root>`) | `eshu local hooks snippet --client claude` | Git hooks + `--auto-index` on call |
| Codex | Stdio MCP TOML entry (`eshu local mcp --worktree <root>`) | `eshu local hooks snippet --client codex` | Git hooks + `--auto-index` on call |
| Antigravity | Stdio MCP JSON entry (`eshu local mcp --worktree <root>`) | `eshu local hooks snippet --client antigravity` | Git hooks + `--auto-index` on call |
| Cursor | Manual stdio entry in Cursor MCP JSON invoking `eshu local mcp` | Manual paste (reuses Claude/Antigravity JSON shape) | Git hooks + `--auto-index` on call |
| Windsurf | Manual stdio entry in Windsurf MCP JSON invoking `eshu local mcp` | Manual paste (reuses standard stdio JSON shape) | Git hooks + `--auto-index` on call |
| VS Code Copilot MCP | Manual stdio server entry in workspace or user MCP config | Manual paste (VS Code `servers` stdio schema) | Git hooks + `--auto-index` on call |

Note: Expanding `go/internal/eshulocal/hooks/snippets.go` to emit native Cursor, Windsurf, and VS Code stdio snippets is a low-cost Phase 0 CLI improvement and does not require building an IDE extension.

## 2. Concrete IDE-Only Workflows MCP Stdio and Git Hooks Cannot Serve

MCP stdio is request/response over an assistant conversation, and git hooks fire only after commits or branch checkouts. Five editor-native workflows fall outside that model:

1. **Unsaved-buffer live diagnostics and blast-radius gutter/CodeLens decorations**: `detect_changes` shells out to `git diff --unified=0` on saved files, and `localgraph` hashes files on disk. Neither sees dirty, unsaved editor buffers. An IDE extension can debounce document edits (`onDidChangeTextDocument` in VS Code; `DocumentListener` in JetBrains), map modified line spans to enclosing symbols, query `get_callers` for fan-in and affected tests, and paint inline CodeLens or gutter impact markers before the developer saves or runs `git diff`.
2. **Interactive call-graph and impact-radius tree views with click-to-jump navigation**: MCP returns bounded JSON envelopes into a chat transcript. Developers inspecting a refactor need a persistent, collapsible caller/callee/affected-tests tree where clicking any node opens the target file and line immediately. VS Code (`TreeDataProvider` and optional Webview graph panel) and JetBrains (`ToolWindowFactory` with `OpenFileDescriptor`) render live trees backed by `get_callers`, `get_callees`, `detect_changes`, and `get_repo_map`.
3. **Status-bar live index freshness, extractor mode visibility, and workspace-bound watcher lifecycle**: Today, freshness and active extractors (`go_ast`, `tree_sitter`, `lexical` — surfacing CGO tree-sitter vs pure-Go lexical builds) appear only when someone calls `get_index_status`.
   A status-bar widget can display `fresh` / `stale` / `unavailable` state and `busy_retries`, run a one-click `eshu local index --full --json` rebuild, and bind a debounced file watcher to workspace open/close so no orphaned background daemons survive editor exit.
4. **Zero-config MCP server auto-registration and binary provisioning**: Manual JSON/TOML edits and `PATH` setup are the primary onboarding failure point for non-CLI developers. VS Code's `vscode.lm.registerMcpServerDefinitionProvider` and JetBrains MCP extension points let an extension register a worktree-scoped `eshu local mcp --worktree <root>` definition automatically when a workspace opens, resolve `ESHU_MCP_BIN` or `PATH`, and guide verified installation when binaries are missing.
5. **Editor-native Code Actions at cursor or diff hunk**: Lightbulb and context-menu actions (`CodeActionProvider` in VS Code; `IntentionAction` in JetBrains) let developers run "Show callers", "Check blast radius of this hunk", or "Find affected tests for current symbol" directly from the editor gutter or symbol under cursor, piping structured results into IDE chat participants or the native test runner without hand-writing a prompt.

## 3. Architecture Options Evaluated

| Option | Design Summary | Strengths | Costs and Failure Modes | Verdict |
| --- | --- | --- | --- | --- |
| **Option A: Thin IDE Shell over `eshu local mcp`** | TypeScript (VS Code) or Kotlin (JetBrains) UI shell speaking JSON-RPC 2.0 stdio to `eshu local mcp` plus subprocess calls to `eshu local index --json`. | Single source of truth for SQLite schema, recursive CTEs, 64 KiB byte budgets, and truth labels; zero SQLite driver or parser code in extensions; fast upgrade path via CLI releases. | Subprocess startup and JSON-RPC framing overhead (mitigated by keeping one workspace-scoped stdio session open); unsaved-buffer diffs require wiring `wirecontract/codegraph`'s existing `changed_files` (`[{path, status, ranges}]`) input into local stdio `detect_changes`. | **Recommended (gated on Phase 1 criteria)** |
| **Option B: Embedded LSP Sidecar (`eshu local lsp`)** | New Language Server Protocol server inside Eshu exposing diagnostics, references, and custom code-graph methods. | Standard editor client libraries exist across VS Code, JetBrains, Neovim, and Helix. | Duplicates native language servers (`gopls`, `tsserver`, `pyright`, `rust-analyzer`, `jdtls`) and triggers competing diagnostics, duplicate hovers, and conflicting Go-to-Definition targets; LSP lacks primitives for blast-radius risk, repo maps, and truth-label envelopes, forcing custom `$/eshu/*` extensions anyway. | **Rejected for v1** |
| **Option C: Native IDE-Language Reimplementation** | TypeScript (VS Code) and Kotlin (JetBrains) extensions opening `graph.sqlite` directly with JS/WASM or JDBC SQLite drivers. | Avoids spawning `eshu-mcp` for read queries. | Duplicates `eshu-mcp/internal/localsqlite` and `eshu-mcp/internal/localquery` logic plus `wirecontract` / `wirecontract/codegraph` envelopes across two extra languages; breaks on every `PRAGMA user_version` bump; requires shipping native/WASM SQLite bindings per IDE host; high risk of WAL lock contention (`SQLITE_BUSY`) and truth-label or ADR #2222 resolution-method drift. | **Rejected** |

### Option A Process and Contract Boundary

```mermaid
flowchart LR
    IDE["IDE Thin Shell<br/>(VS Code TS / JetBrains Kotlin)"]
    MCP["eshu local mcp<br/>(delegates to eshu-mcp --local-sqlite --transport stdio)"]
    IDX["eshu local index --json<br/>(incremental or --full subprocess)"]
    DB[("${ESHU_HOME}/local/codegraph/<br/>&lt;common_dir_id&gt;/&lt;worktree_id&gt;/graph.sqlite")]

    IDE -- "JSON-RPC 2.0 stdio<br/>(structuredContent + truth labels)" --> MCP
    IDE -- "on-demand rebuild / status" --> IDX
    MCP -- "read-only WAL pool<br/>(eshu-mcp/internal/localsqlite)" --> DB
    IDX -- "BEGIN IMMEDIATE writer<br/>(go/internal/storage/localgraph)" --> DB
```

The IDE shell never touches `graph.sqlite` directly and never parses the terse single-line human text block in MCP responses; it consumes `structuredContent` validated against `eshu-sdk/wirecontract` (`ResponseEnvelope` / `TruthEnvelope` / `ErrorEnvelope`), `eshu-sdk/wirecontract/codegraph` (Draft 2020-12 JSON Schemas for `detect_changes` and `get_repo_map`), and `eshu-mcp`'s pinned local tool contract fixtures for the remaining six tools.

## 4. Maintenance Ownership and Repository Boundaries

### Keep `eshu-hq/eshu` Core Pure-Go and Extension-Free

`eshu-hq/eshu` remains a pure-Go core repository with zero Node.js/TypeScript VSIX build chains, Gradle/JVM toolchains, or IDE host SDK dependencies in core CI. Adding IDE builds to core would slow core verification, couple release cadence to VS Code and JetBrains Marketplace review cycles, and blur package boundaries already enforced by `go/internal/storage/localgraph/pure_go_boundary_test.go`.

### Satellite Repository Topology and Contract Pinning

When Phase 1 or Phase 2 gates pass, extensions live in dedicated satellite repositories:

| Repository | Language / Host | Pinned Upstream Contracts | Release Ownership |
| --- | --- | --- | --- |
| `eshu-hq/eshu-vscode` | TypeScript (VS Code + Open VSX) | Tagged `eshu-sdk/wirecontract` + `wirecontract/codegraph` schemas (`detect_changes`, `get_repo_map`), `eshu-mcp` local tool contract fixtures, and semver range for `eshu` / `eshu-mcp` | Dedicated IDE maintainer; independent VSIX semver tags |
| `eshu-hq/eshu-jetbrains` | Kotlin / JVM (IntelliJ Platform) | Tagged `eshu-sdk/wirecontract` + `wirecontract/codegraph` schemas (`detect_changes`, `get_repo_map`), `eshu-mcp` local tool contract fixtures, and semver range for `eshu` / `eshu-mcp` | Dedicated IDE maintainer; independent plugin semver tags |

### Strict Wire Contract Boundary

Every IDE thin shell MUST obey four invariants:

1. **Allowed surfaces only**: Call only the eight `eshu local mcp` domain tools (`detect_changes`, `get_repo_map`, `find_symbol`, `get_callers`, `get_callees`, `find_function_call_chain`, `find_dead_code`, `get_index_status`) over JSON-RPC stdio and `eshu local index --json` for explicit rebuilds.
2. **No direct database access**: Never open, copy, or lock `graph.sqlite`, `graph.sqlite-wal`, or `graph.sqlite-shm` from TypeScript or Kotlin.
3. **Truth-label preservation**: Display `truth.level`, `truth.basis`, `truth.freshness.state`, and `truth.omissions` honestly in UI badges and tooltips (for example, marking lexical non-Go callers and dead-code candidates as `derived` rather than exact compiler facts).
4. **Version compatibility fail-closed**: Declare a minimum compatible `eshu` and `eshu-mcp` semver range in extension metadata, verify satellite CI fixtures against `eshu-sdk/wirecontract` envelopes, `wirecontract/codegraph` (`detect_changes`, `get_repo_map`) schemas, and `eshu-mcp`'s pinned local tool contracts, and surface actionable upgrade prompts when an older `eshu-mcp` rejects `--local-sqlite` (matching `localMCPRejectedLocalSQLite` in `go/cmd/eshu/local_runtime.go`).

## 5. Packaging, Signing, Security, and Distribution Boundaries

### Marketplace Packaging and Signing

- **VS Code Marketplace and Open VSX (`eshu-hq/eshu-vscode`)**: Ship a single platform-independent TypeScript VSIX with zero bundled Go or CGO binaries. Publish to both Visual Studio Marketplace and Open VSX from GitHub Actions using OIDC-authenticated release workflows and signed VSIX provenance so VS Code, Cursor, Windsurf, VSCodium, and Antigravity users install from the same verified artifact.
- **JetBrains Marketplace (`eshu-hq/eshu-jetbrains`)**: Ship a Kotlin/JVM plugin built with the Gradle IntelliJ Platform Plugin and signed with a JetBrains Marketplace certificate via OIDC CI. Reuse the exact same CLI delegation boundary with zero bundled native binaries.

### Binary Discovery and Verified Provisioning

Extensions resolve `eshu` and `eshu-mcp` in deterministic order:

1. Explicit workspace/user extension setting (only when workspace is trusted) or `ESHU_MCP_BIN` / `ESHU_LOCAL_INDEXER_BIN`.
2. Standard `PATH` lookup (`eshu`, `eshu-mcp`, `eshu-mcp-server`).
3. If binaries are absent, show an installation action. Any future one-click managed downloader MUST fetch only semver-pinned GitHub Release archives for the host OS/architecture and verify **both** the published SHA-256 checksum manifest and Cosign / SLSA build provenance attestations before extracting or marking binaries executable. Unverified shell pipe installers (`curl | sh`) and unsigned bundled binaries are forbidden.

### Privacy and Workspace Trust Enforcement

| Control Area | Mandatory Requirement |
| --- | --- |
| Workspace trust | VS Code manifest declares untrusted workspaces disabled (`capabilities.untrustedWorkspaces.supported: false`); JetBrains plugin checks `TrustedProjects.isTrusted` before spawning any subprocess. Opening an untrusted repo executes zero binaries and installs zero hooks. |
| Network and telemetry | Normal IDE operation makes zero outbound network calls (local SQLite stdio only) and emits zero telemetry exfiltration. Operator diagnostics remain local structured stderr logs and local `get_index_status` metrics. |
| Git hook consent | Extensions never silently edit `.git/hooks` on workspace open. Installing `post-commit`/`post-checkout` hooks requires explicit user confirmation and delegates to `eshu local hooks install`, preserving `ErrExternalHooksDir` containment in `go/internal/eshulocal/hooks/hooks.go`. |
| Cache and filesystem safety | Index files remain outside the repository tree under `${ESHU_HOME}/local/codegraph/`; extensions surface `ErrUnsupportedFilesystem` and `ErrStoreBusy` clearly instead of retrying silently in tight loops. |

## 6. Go / No-Go Decision Criteria and Phased Rollout Plan

Do not create `eshu-hq/eshu-vscode` or `eshu-hq/eshu-jetbrains` until every gate below is backed by measured evidence.

### Quantitative Go / No-Go Gates

| Gate | Threshold to Advance | Measurement Source |
| --- | --- | --- |
| **Dogfood adoption** | `>= 25` weekly active developers using `eshu local mcp` across `>= 4` consecutive weeks (internal + community opt-in feedback or issue/discussion reports). | Maintainer dogfood log and community issue tracker |
| **MCP stdio friction signal** | Either `>= 30%` of local-mode onboarding reports stem from manual MCP config / binary discovery, or `>= 15` distinct developer requests cite IDE-only gaps (CodeLens, tree navigation, or status bar) that CLI snippets cannot resolve. | GitHub issue triage labels on `eshu-hq/eshu` and `eshu-hq/eshu-mcp` |
| **Upstream contract readiness** | `eshu-mcp` ships a GA tagged release carrying `--local-sqlite --transport stdio`; `wirecontract/codegraph` (`detect_changes`, `get_repo_map`) plus pinned local schemas for the remaining six tools are frozen with backward-compatibility CI; and `eshu` + `eshu-mcp` GitHub Releases publish SHA-256 checksums plus Cosign/SLSA attestations. | `eshu-sdk`, `eshu`, and `eshu-mcp` release pipelines |
| **Maintenance budget** | Named maintainer assigned for satellite CI, Marketplace signing renewals, and IDE host API breakages, budgeted at `<= 0.25 FTE` steady-state upkeep. | Maintainer staffing commitment before repo creation |

### Phased Rollout Plan

| Phase | Entry Trigger | Deliverables | Explicit Exclusions |
| --- | --- | --- | --- |
| **Phase 0: Zero-Extension Baseline (Current)** | Active today | `eshu local index`, `eshu local mcp`, `eshu local hooks install` / `snippet`; optional CLI snippet additions in `go/internal/eshulocal/hooks/snippets.go` for Cursor, Windsurf, and VS Code. | No IDE extension repos, no marketplace publishing, no LSP server. |
| **Phase 1: VS Code / Open VSX Thin Shell (`eshu-hq/eshu-vscode`)** | All four Go/No-Go gates pass | `vscode.lm.registerMcpServerDefinitionProvider` auto-registration, status-bar freshness and extractor badge, callers/impact `TreeDataProvider` with click-to-jump, Code Actions ("Show callers", "Check blast radius", "Find affected tests"), workspace-bound debounced save watcher. | No direct SQLite reads, no bundled binaries, no LSP diagnostics; unsaved-buffer diff overlays deferred to Phase 1b unless Phase 1 dogfood proves save-on-edit insufficient. |
| **Phase 2: JetBrains Thin Shell (`eshu-hq/eshu-jetbrains`)** | Phase 1 sustains `>= 100` weekly active installs with `< 5%` monthly crash/regression issue rate over 60 days, AND `>= 20%` of active local-mode users use JetBrains IDEs | JetBrains MCP extension point auto-registration, `ToolWindowFactory` callers/impact panel, status-bar freshness widget, `IntentionAction` code actions, workspace-bound watcher. | Same strict CLI/stdio delegation boundary; no JVM SQLite reader and no bundled binaries. |

## 7. Open Risks and Pre-Phase-1 Decisions

Before approving Phase 1 repo creation, settle three bounded engineering questions:

1. **Unsaved-buffer blast radius contract**: Decide whether Phase 1b wires `wirecontract/codegraph`'s existing `DetectChangesRequest.changed_files` (`[{path, status, ranges: [{start, end}]}]`) input into `eshu-mcp/internal/localstdio` and `eshu-mcp/internal/localquery` (and whether raw `diff_text` is also needed) so the IDE shell can pass unsaved buffer hunks over stdio without writing temporary files to disk.
2. **Publisher namespace reservation**: Reserve the `eshu-hq` publisher namespace on both Visual Studio Marketplace and Open VSX before announcing any Phase 1 preview to prevent typosquatting.
3. **Multi-root workspace session pooling**: Confirm whether one `eshu local mcp` stdio child process per workspace folder (matching per-worktree SQLite isolation in `go/internal/storage/localgraph/worktree.go`) stays within acceptable memory ceilings (`~15–30 MiB` RSS idle per open worktree) for monorepo and multi-root IDE windows.

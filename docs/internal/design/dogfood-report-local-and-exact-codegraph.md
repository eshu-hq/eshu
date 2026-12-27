# Dogfood Report: Local Embedded SQLite Code Graph & Compiler-Exact Go Analysis

Date: 2026-12-27
Scope: End-to-end dogfooding of Eshu's zero-Docker pure-Go (`CGO_ENABLED=0`) SQLite local code graph (`eshu local` + `eshu-mcp --local-sqlite --transport stdio`), compiler-exact Go `go/types` + SSA/RTA dead-code certification, and repeatable agent-machine onboarding across Eshu's own repositories (`eshu`, `eshu-api`, `eshu-mcp`, `eshu-collector-git`, `eshu-agent-kit`).
Platform: Apple Silicon macOS (`darwin/arm64`), Go `1.27.4`, `CGO_ENABLED=0`.

Related docs:
- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
- `docs/internal/design/localgraph-exact-go-and-dead-code.md`

---

## 1. Executive Summary

Live dogfooding of fresh `origin/main` binaries (`eshu`, `eshu-mcp`) across five Eshu repositories (`eshu`, `eshu-api`, `eshu-mcp`, `eshu-collector-git`, `eshu-agent-kit`) uncovered **four P0 bugs** — two breaking local MCP interoperability on Schema v2 databases, one producing 100% of Go dead-code false positives on custom error types, and one causing a 31.1 GiB RSS / timeout-bypass hang on the core `eshu/go` module. All four P0 bugs were escalated to `arbiter-eshu` (independent cross-provider review), fixed with failing regression tests first, and re-measured end-to-end:

1. **P0 (`eshu-mcp` Schema v2 incompatibility)**: Core `eshu` bumped SQLite `PRAGMA user_version` to `2` (`#13421`), while `eshu-mcp` hardcoded `SchemaVersion = 1` and rejected every freshly indexed database with `ErrSchemaMismatch`. Fixed in `eshu-mcp` with per-table v1/v2 validation and actual `user_version` reporting.
2. **P0 (`eshu-mcp` `compiler_go` wire rejection)**: `eshu local index --go-typecheck` writes `resolution_method = "compiler_go"`, which `eshu-mcp`'s `detect_changes` passed raw to `wirecontract/codegraph.ValidateDetectChangesData` (failing validation). Fixed by normalizing `compiler_go` across all local query tools (`same_file`/`import_binding`) while keeping `truth.level = "derived"` and naming `"compiler_go (go/types + SSA/RTA) edges"` in `truth.reason`, plus excluding v2 `symbol_roots` in `find_dead_code`.
3. **P0 (Go exactness false positive on `Unwrap()` / error methods)**: `gotypecheck/implements.go` missed Go's anonymous stdlib error interfaces (`Unwrap() error`, `Unwrap() []error`, `Is(error) bool`, `As(any) bool`, `Timeout() bool`), causing all Go false positives in `eshu-mcp` (5/5 `*.Unwrap`) and non-build-tag false positives in `eshu-collector-git` (2/2 `*.Unwrap`). Fixed via the general exported-error-method root rule (covering both concrete and generic error types), GOROOT-scanned synthesized non-error stdlib interfaces, and a `GOROOT/src` AST drift guard test.
4. **P0 (`gotypecheck` runaway hang & timeout bypass on large Go monorepos)**: On core `eshu` (`18` `go.mod` modules; `633` non-test Go packages expanding to `1,883` `packages.Load(Tests: true)` variants including `657` `main` / test-runner mains in `go/`), `callgraph.go` looped `rta.Analyze` once per `main` package, built whole-program `cha.CallGraph(prog)`, scanned non-workspace `node.Out` edges without early caller filtering or path memoization, and skipped `ctx.Err()` checks after `packages.Load` — climbing to 31.1 GiB RSS past 4m24s CPU without honoring `DefaultGoAnalyzeTimeout`. Fixed the timeout bypass and runaway hang by replacing `cha.CallGraph` with workspace-only `go/types` interface dispatch, combining RTA into one pass (supporting generic-instance callers/callees) with workspace-scoped SSA indexing, memoizing `toRelPath` + `resolveSSAFunction`, and enforcing per-phase `ctx.Err()` fail-closed timeouts (post-fix `eshu/go` fails closed cleanly at `130.4 s` / `18.3 GiB` RSS against the `120 s` budget; full-module `eshu/go` memory/completion remains bounded by fail-closed timeout).

---

## 2. Indexing Performance & Memory (Pure Go, `CGO_ENABLED=0`)

Measured with `/usr/bin/time -l` against isolated `ESHU_HOME` directories on clean checkouts (`1`-file incremental edits measured on detached worktrees touching one `.go` file):

| Repository | Files Scanned (Skipped) | Nodes | Edges | Cold Index | No-Op Incr. | 1-File Incr. | Cold Max RSS / Peak Footprint |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `eshu-collector-git` | 541 (0) | 3,308 | 11,782 | 427 ms | 69 ms | 161 ms | 91.4 MiB / 72.2 MiB |
| `eshu-mcp` | 546 (0) | 2,624 | 12,464 | 436 ms | 68 ms | 94 ms | 95.2 MiB / 76.0 MiB |
| `eshu-api` *(bare flag on checkout)* | 2,512 (0) | 16,180 | 71,227 | 2,688 ms | 84 ms | *(bare config)* | 115.4 MiB / 95.5 MiB |
| `eshu` (post-fix `f7c7c3aa0e`) | 15,739 (149) | 103,735 | 432,354 | 38.94 s | 666 ms | 1,321 ms | 162.7 MiB / 141.1 MiB |

Observations:
- Every repository stayed well under the `200 MiB` peak memory target for pure-Go AST/lexical indexing (`72–141 MiB` peak footprint even on the 15.7k-file `eshu` monorepo).
- `1`-file incremental rebuilds finished in `94–161 ms` on 500-file satellites and `1.32 s` on the full 15.7k-file monorepo.

---

## 3. Compiler-Exact Go (`--go-typecheck`) & Dead-Code Accuracy

### 3.1 Per-Phase Memory & Latency Measurement (Arbiter Fork C.1)

Measured before editing `gotypecheck` with an isolated Go probe (`CGO_ENABLED=0`, `Tests: true`) comparing `NeedDeps` on vs off:

| Module | Mode | `packages.Load` | `ssa.Create+Build` | `ssautil.AllFunctions` | Combined `rta.Analyze` (1 pass) | `cha.CallGraph` |
| --- | --- | --- | --- | --- | --- | --- |
| `eshu-mcp` (154 pkgs, 53 mains) | `NeedDeps=true` | 4,203 ms (564 MiB heap / 827 MiB sys) | 135 ms | 80 ms (15,834 fns) | 66 ms (6,780 reach) | 269 ms (174,621 edges) |
| `eshu-mcp` (154 pkgs, 53 mains) | `NeedDeps=false` | 2,994 ms (94 MiB heap / 151 MiB sys) | 218 ms | 46 ms (9,159 fns) | 55 ms (6,780 reach) | *(omitted)* |
| `eshu-collector-git` (156 pkgs, 39 mains) | `NeedDeps=true` | 1,911 ms (670 MiB heap / 966 MiB sys) | 95 ms | 91 ms (20,440 fns) | 68 ms (4,943 reach) | 101 ms (37,969 edges) |
| `eshu-collector-git` (156 pkgs, 39 mains) | `NeedDeps=false` | 3,346 ms (148 MiB heap / 253 MiB sys) | 70 ms | 39 ms (10,310 fns) | 34 ms (4,943 reach) | *(omitted)* |
| `eshu/go` (1,883 pkgs, 657 mains) | `NeedDeps=true` | 20,510 ms (5,950 MiB heap / 9,260 MiB sys) | 2,764 ms (10,380 MiB sys) | 1,449 ms (296,141 fns) | 17,938 ms (154,544 reach, 10,400 MiB sys) | *(omitted)* |
| `eshu/go` (1,883 pkgs, 657 mains) | `NeedDeps=false` | **timed out at 120 s** (`go list -export` build cost) | — | — | — | — |

Key causal findings proven by measurement + `SIGQUIT` stack capture:
- `Tests: true` generates a synthetic `package main` test runner per tested package (`657` mains in `eshu/go`). Looping `rta.Analyze` per `main` multiplied a ~18 s pass by `657`.
- `collectEdgesFromCallGraph` previously resolved `calleeFn` and called unmemoized `filepath.EvalSymlinks` on every non-workspace `node.Out` edge before discarding non-workspace callers, causing `25+ GiB` RSS and ignoring `ctx` inside huge `node.Out` slices.
- Dropping `NeedDeps` cut small-repo RAM by 4.5x–4.9x but timed out at 120 s on `eshu/go` due to `go list -export` compilation; `NeedDeps` was therefore retained.

### 3.2 Post-Fix Core `eshu` Timeout Pass Bar (Proof C-P3)

| Run | Outcome | Wall Time (`go_typecheck` ms) | Max RSS | `timed_out_modules` | `rta_skipped_unseeded` |
| --- | --- | --- | ---: | ---: | ---: |
| Before fix (`5ad63cdf59`) | Hung / killed manually | > 4m24s CPU (ignored 120 s timeout) | 31.1 GiB (climbing) | n/a | n/a |
| After fix (`f7c7c3aa0e`) | **Exit 0, fail-closed cleanly** | 130.4 s (`120 s` budget + `10.4 s` RTA grace) | 18.3 GiB | 16 (logged `phase=rta_edges` on `go`) | 0 |

### 3.3 Accuracy Comparison vs `golang.org/x/tools/cmd/deadcode -test ./...` (Proof B-P3 & C-P2)

| Scope / Repository | `truth.level` | `exactness_certified` | `eshu` Dead Go Symbols | `deadcode -test ./...` | False Positives (`Unwrap` Before -> After) | Notes |
| --- | --- | --- | ---: | ---: | --- | --- |
| `eshu/tools/golangci-lint-filelength` | `exact` | `true` | 0 | 0 | **0 -> 0** | Blocker-free module promoted cleanly |
| `eshu/tools/go-mutate` | `exact` | `true` | 0 | 0 | **0 -> 0** | Blocker-free module promoted cleanly |
| `eshu/tools/codemod` | `exact` | `true` | 0 | 0 | **0 -> 0** | Blocker-free module promoted cleanly |
| `eshu/tools/golangci-lint-eshu` | `derived` | `false` | 7 *(testdata fixtures)* | 0 | **0 -> 0** | Properly held `derived` (`go_embed`, `missing_compiler_coverage`) |
| `eshu-collector-git` (whole repo) | `derived` | `false` | 17 *(10 exact matches + 6 `*_windows.go` + 1 dead method)* | 10 | **2 -> 0** | `IsArtifactPath` CHA false negative eliminated; `DeltaResult.IsEmpty` genuinely uncalled; held `derived` (`reflect_usage`, `encoding_reflection`, `go_embed`, `uncompiled_build_tag`) |
| `eshu-mcp` (Go files) | `derived` | `false` | 1 (`ValidateDirectCall`) *(+1 new getter on branch)* | 1 (`ValidateDirectCall`) | **5 -> 0** | All 5 `*.Unwrap` false positives eliminated; held `derived` (`reflect_usage`, `encoding_reflection`, `go_embed`, `unsupported_exact_language`) |

Proof C-P2 before/after `compiler_go` `CALLS` edge diff on `eshu-collector-git` (`1,100` removed CHA calls):
- `2` covered by identical `(source, target)` `REFERENCES` edges.
- `870` targets still live via other `CALLS`/`REFERENCES` edges.
- `226` spurious CHA `func(*testing.T)` / `func()` signature-bleed edges into `Test*` functions.
- `2` spurious CHA `func(string) bool` signature-bleed edges into `IsArtifactPath` (genuinely dead per `deadcode`).
- **`0` unexplained removed interface-dispatch edges.**

---

## 4. Token-Savings & Local MCP UX Benchmarks (`eshu local mcp`)

### 4.1 Proof A-P2: All 10 Local MCP Tools Over Real Schema v2 `--go-typecheck` DB

Database inspected (`eshu-collector-git`, `PRAGMA user_version = 2`):
- `SELECT DISTINCT edge_kind, resolution_method FROM edges`: `(CALLS, compiler_go)`, `(CALLS, same_file)`, `(IMPLEMENTS, compiler_go)`, `(IMPORTS, import_binding)`, `(REFERENCES, compiler_go)`, `(REFERENCES, same_file)`.
- `SELECT DISTINCT extractor FROM nodes`: `go_ast`.

All 10 local tools (`get_index_status`, `get_repo_map`, `find_symbol`, `get_callers`, `get_callees`, `find_function_call_chain`, `find_dead_code`, `detect_changes`, `find_tool`, `call_tool`) returned `isError=false`, `schema_version=2`, and `0` raw `"compiler_go"` wire leaks. `find_dead_code` excluded `7` `symbol_roots` candidates while remaining `truth.level = "derived"`.

### 4.2 Five Multi-Hop Engineering Tasks on Core `eshu` (`15,739` Files)

Measured over a persistent `eshu local mcp` stdio session (`--surface core_router --shape structured --compact=true --auto-index=false`, 10 iterations per task on a fresh index; token estimate = `bytes/4`):

| Task | Local MCP Tool | MCP Wire Bytes (`bytes/4` est. tok) | MCP Turns | MCP p50 / p95 | Raw `rg` + File Reads (`bytes/4` est. tok) | Raw Turns | Token / Turn Delta |
| --- | --- | ---: | ---: | ---: | ---: | ---: | --- |
| 1. Git-diff blast radius (`aeb2a9ffbd~1`) | `detect_changes` (full) / `(fields)` | 54,406 B (~13,601 tok) / **39,093 B (~9,773 tok)** | 1 | 995 / 1,155 ms | 58,807 B (~14,701 tok) | 7 | **-7.5% to -33.5% tokens, 7x fewer turns** |
| 2. Unfamiliar subsystem overview | `get_repo_map` | **5,692 B (~1,423 tok)** *(<= 6,000 B cap)* | 1 | 1,968 / 2,903 ms | 929,573 B (~232,393 tok) | 8 | **-99.4% tokens, 8x fewer turns** |
| 3. Transitive callers (depth 3, `ResolveWorktreeIdentity`) | `get_callers` (`limit=25`) | **18,092 B (~4,523 tok)** | 1 | 683 / 784 ms | 39,065 B (~9,766 tok) | 6 | **-53.7% tokens, 6x fewer turns** |
| 4. Cross-package call chain (`defaultRunLocalIndex` -> `ResolveWorktreeIdentity`) | `find_function_call_chain` | **11,954 B (~2,988 tok)** | 1 | 800 / 1,310 ms | 35,364 B (~8,841 tok) | 4 | **-66.2% tokens, 4x fewer turns** |
| 5. Dead-code sweep | `find_dead_code` (`limit=25`) | **14,001 B (~3,500 tok)** | 1 | 711 / 789 ms | 19,139 B (~4,784 tok) | 5 | **-26.8% tokens, 5x fewer turns** |

Wire shape comparison (`structured` vs `dual` default comparison):
- `get_repo_map`: `5,692 B` (`structured`) vs `12,029 B` (`dual`) — **52.7% smaller**.
- `get_callers`: `18,092 B` (`structured`) vs `37,800 B` (`dual`) — **52.1% smaller**.
- `find_dead_code`: `14,001 B` (`structured`) vs `29,402 B` (`dual`) — **52.4% smaller**.
- `detect_changes` with `fields`: `39,093 B` (`structured`, `truth=derived`, fits cleanly) vs `mcp_response_over_budget` error in `dual` (exceeded 64 KiB cap due to embedded JSON duplication).

---

## 5. Hooks, Onboarding, and Worktree Hygiene

### 5.1 Local Hooks & Agent-Kit Onboarding

- Verified `eshu local hooks install --dry-run` plans idempotent `post-commit` and `post-checkout` fenced blocks pinned to `--go-typecheck=false`.
- Verified `eshu local hooks snippet --client claude|codex|antigravity` emits valid JSON/TOML stdio configs invoking `eshu local mcp --worktree <root>` (which defaults to `core_router`, `shape=structured`, `compact=true`, `auto-index=true`).
- Added one-command developer/agent-machine onboarding (local code-graph setup script and self-hosted test suite) and the 3-tier tool-routing rule (local `rg`/file reads vs local SQLite MCP vs hosted Eshu MCP) in `eshu-agent-kit`.

### 5.2 Stale Local Git Worktree Audit

| Worktree Branch | Working Tree Status | Merge State vs `origin/main` | Action Taken |
| --- | --- | --- | --- |
| `feat/prepush-go-test` | Clean (`0` dirty files) | Merged via PR `#13006` (`a00a041c405f`; `0` diff across all 9 touched files) | **Safely removed** via `git worktree remove` |
| `fix/scripts-file-cap-postgres-scheduled` | **Dirty** (`3` staged files under `scripts/`) | Uncommitted local changes | **Kept untouched** (reported only) |
| `ci/12129-agent-rule-checks` | **Dirty** (`11` modified/staged files across `docs/`, `scripts/`, `specs/`) | PR `#12150` merged, but working tree has uncommitted edits | **Kept untouched** (reported only) |

---

## 6. Binding Arbiter-Eshu Ruling & Deferred Follow-Ups

All four dogfood forks were reviewed by `arbiter-eshu`:
- **Fork A (Approved with amendments)**: Implemented in `eshu-mcp` (v1/v2 per-table schema checks, actual `user_version`, `compiler_go` normalization across all tools, `symbol_roots` exclusion in `find_dead_code`).
- **Fork B (Approved as modified)**: Implemented in core `eshu` (`go.error_type_exported_method` rule, GOROOT-scanned synthesized stdlib interfaces, `stdlib_ifaces_drift_test.go`, `RTASkippedUnseeded` stat).
- **Fork C (Shape 1, amended)**: Implemented in core `eshu` (removed `cha.CallGraph`, workspace-only `go/types` interface dispatch, single combined RTA pass, workspace-scoped SSA indexing, per-phase `ctx.Err()` fail-closed timeouts, `TimedOutModules` stat + structured warning log).
- **Fork D (Explicit DEFER with filed issues & triggers)**:
  1. `eshu-hq/eshu-mcp#165` — Port full Schema v2 `exactdeadcode` certification into `eshu-mcp` `find_dead_code` (trigger: after Fork A + Forks B & C merge).
  2. `eshu-hq/eshu#13429` — Narrow `partial_module_scope` sibling check via transitive reverse-import closure (binding constraint: direct `IMPORTS` edges are unsound; requires transitive reverse-import closure + dedicated arbiter ruling).
  3. `eshu-hq/eshu-sdk#174` — Evaluate promoting `compiler_go` to the `wirecontract/codegraph` closed `ResolutionMethod` enum (trigger: when downstream consumers need wire-level distinction from `same_file`/`import_binding`).

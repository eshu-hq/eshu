# Compiler-Exact Go Resolution and Per-Scope Exact Dead-Code Certification for Localgraph

Status: **Approved with Binding Modifications (Arbiter-Eshu Ruling, 2026-12-27)**
Scope: Pure-Go (`CGO_ENABLED=0`) compiler-exact Go call/implements/reference extraction (`go/internal/storage/localgraph/gotypecheck/`), per-scope exact dead-code certification (now shared in `github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode`), SQLite cache integration (`go/internal/storage/localgraph/`), and CLI wiring (`go/cmd/eshu/local*.go`).
Base commit: `origin/main @ 15a6db3eeb` (PR #13413 merged).
Related docs:
- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
- `docs/internal/design/2222-resolution-provenance-code-edges.md`
- `docs/public/reference/dead-code-reachability-spec.md`
- `docs/public/reference/dead-code-language-maturity.md`
- `docs/public/reference/truth-label-protocol.md`

---

## 1. Problem, Premise Check, and Constraints

### 1.1 Current State on `origin/main`

After PR #13413 (`15a6db3eeb`), `go/internal/storage/localgraph/` provides:
- Pure-Go (`CGO_ENABLED=0`) SQLite store (`github.com/ncruces/go-sqlite3/driver`, `SchemaVersion = 1`) with separate writer (`MaxOpenConns(1)`, `BEGIN IMMEDIATE`) and read-only reader pools.
- `IndexWorktree`: incremental `O(changed files)` indexing using `go/ast` (`extractor = "go_ast"`), build-tagged `//go:build cgo` `go-tree-sitter` (`extractor = "tree_sitter"`), or pure-Go lexical extraction (`extractor = "lexical"`), followed by heuristic cross-file edge resolution (`same_file`, `import_binding`, `scope_unique_name`, `repo_unique_name`).
- `IngestSCIP`: pure-Go SCIP protobuf wire ingestion emitting `resolution_method = "scip"` edges over existing nodes, with snapshot hash verification inside the commit transaction and incremental retraction on subsequent edits/deletions.

### 1.2 Gaps Blocking Compiler-Exact Go and Exact Dead-Code Truth

1. **AST/heuristic Go edges are incomplete and unsound for exact dead-code proofs**:
   - Heuristic `resolve.go` cannot resolve interface dispatch (`var s Service = &impl{}; s.Run()`), generic function/method instantiations, method values, function values passed to routers/callbacks (`http.HandleFunc`, `cobra.Command.RunE`), or multi-file receiver types inferred across packages.
   - Ambiguous method names emit zero edges (sound against false edges, unsound for dead code because a real caller disappears).
2. **No zero-external-tool exact coverage for Go**:
   - `IngestSCIP` requires an external `scip-go` binary. Go's own toolchain (`golang.org/x/tools/go/packages`, `go/types`, `golang.org/x/tools/go/ssa`, `callgraph/cha`, `callgraph/rta`) is already pinned in `go/go.mod` (`golang.org/x/tools v0.54.0`) and verified 100% pure Go under `CGO_ENABLED=0` (`0` CgoFiles, zero `runtime/cgo` deps).
3. **No blocker detection or per-scope exactness certifier**:
   - `localgraph` does not record per-file exactness blockers (`reflect`, `unsafe`, `plugin`, `//go:linkname`, `cgo`, unmodeled routers, uncompiled build tags, type-check errors) or Go framework/entrypoint/test roots.
   - Consequently, dead-code queries cannot prove when a queried scope satisfies the 5 exactness criteria in `dead-code-reachability-spec.md`.

### 1.3 Hard Repository Constraints

- **Directory cap (`dirgate`)**: `go/internal/storage/localgraph/` currently holds 35 of 40 allowed non-test `.go` files. New compiler analysis and exact dead-code logic MUST live in dedicated subpackages:
  - `go/internal/storage/localgraph/gotypecheck/`
  - `github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode` (extracted from core)
- **Pure-Go boundary**: Both `go/internal/storage/localgraph/pure_go_boundary_test.go` and `go/internal/content/policy/pure_go_core_boundary_test.go` run `CGO_ENABLED=0 go list -deps ./internal/storage/localgraph/...` and fail closed on any `CgoFiles > 0`, `runtime/cgo`, retired parser packages, `tree-sitter`, or retired repo/git collector dependencies.
- **CLI surface contract**: `go/cmd/eshu/docs_truth_surface_test.go` pins `specs/docs-truth-surface.v1.json` to `rootCmd`; any new `eshu local` flags or subcommands MUST regenerate that spec via `bash scripts/generate-docs-truth-surface.sh`.
- **Non-Go frontends**: Non-Go compiler frontends are explicitly out of scope (deferred to PR #13413's SCIP ingestion path).

---

## 2. Candidate Architecture Comparison

Before selecting the storage/data shape, we compare two distinct designs against three invariants: **single owner per state**, **one supported way per task**, and **minimum reader load**.

### Candidate Shape A (Chosen): Normalized Schema v2 Tables (`SchemaVersion = 2`) with `ON DELETE CASCADE`

Add three small, normalized tables to `localgraph/schema.go` and bump `SchemaVersion` from `1` to `2` (the local SQLite DB is explicitly a rebuildable cache per C1.3; `Open(..., WithAutoRebuild(true))` cleanly rebuilds any v1 cache on open):

```sql
CREATE TABLE IF NOT EXISTS file_exactness (
    worktree_id     TEXT NOT NULL,
    path            TEXT NOT NULL,
    coverage_method TEXT NOT NULL, -- 'compiler_go' | 'scip' | 'heuristic'
    content_hash    TEXT NOT NULL,
    analyzed_at     TEXT NOT NULL,
    PRIMARY KEY (worktree_id, path),
    FOREIGN KEY (worktree_id, path) REFERENCES files(worktree_id, path) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS exactness_blockers (
    worktree_id  TEXT NOT NULL,
    path         TEXT NOT NULL,
    blocker_kind TEXT NOT NULL,
    line         INTEGER NOT NULL DEFAULT 0,
    detail       TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (worktree_id, path, blocker_kind, line, detail),
    FOREIGN KEY (worktree_id, path) REFERENCES files(worktree_id, path) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS symbol_roots (
    worktree_id   TEXT NOT NULL,
    uid           TEXT NOT NULL,
    path          TEXT NOT NULL,
    root_category TEXT NOT NULL,
    root_kind     TEXT NOT NULL,
    framework     TEXT NOT NULL DEFAULT '',
    detail        TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (worktree_id, uid, root_category, root_kind),
    FOREIGN KEY (worktree_id, path) REFERENCES files(worktree_id, path) ON DELETE CASCADE
);
```

Indexes:
- `idx_file_exactness_method ON file_exactness(worktree_id, coverage_method, path)`
- `idx_exactness_blockers_path ON exactness_blockers(worktree_id, path, blocker_kind)`
- `idx_symbol_roots_uid ON symbol_roots(worktree_id, uid)`
- `idx_symbol_roots_path ON symbol_roots(worktree_id, path)`

### Candidate Shape B (Rejected): Keep `SchemaVersion = 1`, Pack Coverage/Blockers/Roots into `meta` JSON Blobs

Store `compiler_go_covered_files:<wt>`, `exactness_blockers:<wt>`, and `symbol_roots:<wt>` as serialized JSON blobs in `meta`.

### Invariant Comparison

| Invariant | Shape A (Schema v2 Tables) | Shape B (`meta` JSON Blobs) |
| --- | --- | --- |
| **Single owner per state** | `files` owns child lifecycle via `ON DELETE CASCADE`; deleting or re-indexing a file automatically retracts its `file_exactness`, `exactness_blockers`, and `symbol_roots` rows with zero manual pruning drift. | Manual read-modify-write JSON pruning required in every `IndexWorktree` single-tx and multi-batch path; easy to leave stale blockers/roots behind. |
| **One supported way per task** | Both `compiler_go` and `scip` write to the same `file_exactness` table (with precedence `scip` / `compiler_go` > `heuristic`), and `exactdeadcode` reads one uniform snapshot. | Splits coverage across `scip_covered_files:<wt>` and `compiler_go_covered_files:<wt>` JSON keys with custom merge logic. |
| **Scope query cost & reader load** | `WHERE worktree_id = ? AND path LIKE ?` uses indexed SQL directly in O(scope size); external readers (`eshu-mcp`, CLI) inspect normalized rows without custom JSON blob schemas. | Must deserialize whole-repo JSON blobs on every narrow directory/package query. |
| **Migration / Rollback cost** | Zero data loss: `localgraph` DB is a rebuildable cache (`WithAutoRebuild(true)` rebuilds v1 -> v2 transparently on first open; `store_test.go` already tests `SchemaVersion` fail-closed/auto-rebuild). | Avoids version bump at permanent complexity cost. |

**Winner**: **Shape A** (`SchemaVersion = 2`).
**Deletion / Retirement Contract**: Once `file_exactness` records `scip` coverage inside `commitSCIPEdgesTx`, we retain `scip_covered_files:<wt>` in `meta` ONLY for backward compatibility with existing PR #13413 tests/readers (`scip_ingest_test.go`) while `file_exactness` becomes the canonical query table for exactness certification; no dual-read path is introduced in `exactdeadcode` (it reads `file_exactness` exclusively).

---

## 3. Contract (a): Pure-Go Compiler-Exact Go Analyzer (`gotypecheck`)

Package: `go/internal/storage/localgraph/gotypecheck/`

### 3.1 Module Discovery and Graceful Fallback

1. **Module discovery**: Walk `worktreeRoot` (skipping `.git`, `vendor`, `node_modules`, `testdata`, ignored dirs) to find all `go.mod` directories. Each `go.mod` defines a Go module root (`modDir`).
   - Support nested modules (e.g., Eshu's own `go/go.mod` inside repo root `/.../eshu`).
   - If no `go.mod` exists anywhere in the worktree (or in a scope), `Analyze` returns zero compiler-covered files and records `missing_compiler_coverage` on Go files without failing `IndexWorktree`.
2. **Type-check loading**: For each discovered module root (or scoped package pattern), invoke `golang.org/x/tools/go/packages.Load` with:
   - `Mode`: `NeedName | NeedFiles | NeedCompiledGoFiles | NeedImports | NeedDeps | NeedTypes | NeedSyntax | NeedTypesInfo | NeedModule`
   - `Dir`: `modDir`
   - `Tests`: `true` (so `_test.go` callers are type-checked and attributed for `test_only_consumers`!)
   - `Env`: inherited environment with `CGO_ENABLED=0` by default (ensuring pure-Go deterministic analysis; any file importing `"C"` is detected as a `cgo_usage` blocker before/during load and never causes a hard failure).
   - `Patterns`: `[]string{"./..."}` (or scoped relative patterns when narrowed to specific sub-packages).
3. **Graceful degradation on broken/incomplete modules**:
   - If `packages.Load` returns an error (e.g., missing `go` binary, malformed `go.mod`, unresolved module downloads), `gotypecheck` returns a structured `Result` with `ModuleErrors` and `typecheck_error` blockers per affected file — **never** failing the surrounding AST/heuristic index pass.
   - Per package: if `len(pkg.Errors) > 0`, files in that package receive a `typecheck_error` blocker and are **excluded** from `compiler_go` coverage (their AST/heuristic edges remain intact; they can never be certified `exact`).
   - For files inside a `go.mod` directory that exist on disk as `*.go` (and are indexed in `localgraph`) but are NOT in any loaded package's `CompiledGoFiles` (e.g., excluded by `//go:build` constraints like `//go:build cgo` or `//go:build windows`), emit an `uncompiled_build_tag` blocker on those files and leave their AST/heuristic edges intact.

### 3.2 Edge Extraction & Interface-Dispatch Semantics

All analysis runs **strictly outside SQLite transactions**. Matched nodes are resolved by `(relPath, lineSpan, symbolName, receiver)` against the indexed `nodes` table (never fabricating orphan nodes, matching PR #13413's `IngestSCIP` invariant).

1. **Direct static `CALLS` (`resolution_method = "compiler_go"`)**:
   - Walk every compiled `*ast.File` using `pkg.TypesInfo`:
     - `*ast.CallExpr`: resolve callee via `TypesInfo.Uses[ident]`, `TypesInfo.Selections[sel]`, and `TypesInfo.Instances[ident]` (generics!).
     - Bind `*types.Func` directly to its declaration file/line (`fset.Position(fn.Pos())`) -> target node UID.
     - Covers direct package calls, cross-package calls, method calls on concrete types/embedded structs (promoted methods!), generic function/method instantiations, and recursive calls.
2. **Function values, closures, and type `REFERENCES` (`resolution_method = "compiler_go"`)**:
   - When a `*types.Func` is referenced as a value (not directly invoked as `CallExpr.Fun` — e.g., `http.HandleFunc("/x", handler)`, `r.GET("/x", h)`, `cobra.Command{RunE: run}`, `var f = helper`, struct field assignment, map literal, slice literal), emit a `REFERENCES` edge (and if enclosed in package-level `var` initializer, anchor source to the file module UID `file:<path>` or synthetic init scope; if inside a function/method, anchor to the enclosing function/method UID).
   - When a `*types.TypeName` (struct, interface, named type) is referenced in field types, signatures, composite literals, type assertions, or generic type arguments/constraints, emit a `REFERENCES` edge with `resolution_method = "compiler_go"`.
3. **Concrete-to-Interface `IMPLEMENTS` (`edge_kind = "IMPLEMENTS"`, `resolution_method = "compiler_go"`)**:
   - Collect all non-empty named interfaces (`iface.NumMethods() > 0`, skipping `any`/`interface{}` to avoid quadratic noise) and all named concrete types within the loaded module(s).
   - Using `types.Implements(T, I)` and `types.Implements(types.NewPointer(T), I)`:
     - Emit `IMPLEMENTS` edge from concrete type node -> interface node (`resolution_method = "compiler_go"`).
     - Also inspect imported external/stdlib interfaces (`error`, `fmt.Stringer`, `http.Handler`, `json.Marshaler`, `json.Unmarshaler`, `io.Reader`, `io.Writer`, `io.Closer`, `sql.Scanner`, `driver.Valuer`, `sort.Interface`, `flag.Value`, `controller-runtime` `Reconciler`, etc.): if a concrete type implements an external/stdlib non-empty interface, record the implementing methods as `framework_callback_roots` (`go.stdlib_or_external_interface_method`) in `symbol_roots` so stdlib/external dynamic dispatch never produces false dead-code positives!
4. **Interface-Dispatch `CALLS` (Hybrid RTA + CHA over `golang.org/x/tools/go/ssa`)**:
   - Build SSA program (`ssautil.AllPackages(pkgs, ssa.InstantiateGenerics)`) in memory (skipping packages with type errors).
   - **Closed binary (`package main`) packages**: run `rta.Analyze(roots, true)` seeded with `main` + `init` + discovered framework roots in the `main` package to resolve dynamic interface calls and indirect closure/function-value calls to concrete targets actually instantiated in reachable code.
   - **Library / non-`main` packages (and interface calls in packages without `main`)**: run `cha.CallGraph(prog)` to conservatively connect interface method call sites to all module-local concrete methods implementing that interface.
   - Why hybrid RTA + CHA?
     - Pure CHA on a `main` binary over-approximates when an unused type happens to share a method signature with a called interface (missing dead code, though sound).
     - Pure RTA on a library package with no `main` function has no binary root and would drop interface dispatch (unsound — false dead positives!).
     - Hybrid RTA (for `main` binaries when all concrete roots are known) + CHA (for library packages and any unrooted dynamic call site) achieves **zero false positives (soundness)** while retaining RTA precision in binaries.
   - Every SSA/RTA/CHA edge whose caller and callee map to indexed workspace nodes emits a `CALLS` edge with `resolution_method = "compiler_go"` at the call instruction's source line.
5. **Precedence & Incremental Invalidation in SQLite**:
   - Provenance precedence: `scip` > `compiler_go` > heuristic (`same_file`, `import_binding`, `scope_unique_name`, `repo_unique_name`).
   - `commitGoTypeCheckTx` verifies `files.content_hash` snapshots inside `BEGIN IMMEDIATE` (identical TOCTOU defense to `commitSCIPEdgesTx`).
   - On compiler-covered Go files (whose content hash still matches and that do NOT already hold fresher `scip` coverage), atomically replace heuristic `CALLS`/`REFERENCES` and prior `compiler_go` `CALLS`/`REFERENCES`/`IMPLEMENTS` edges, upsert `file_exactness` (`coverage_method = 'compiler_go'`), replace `exactness_blockers` for analyzed Go files, and replace `symbol_roots` for analyzed Go files.
   - On subsequent `IndexWorktree` file edits/deletions: `DELETE FROM files` cascades `file_exactness`, `exactness_blockers`, and `symbol_roots`, and re-resolves heuristic edges cleanly until the next `AnalyzeGo` pass runs.

---

## 4. Contract (b): Exact Blocker Signals per File / Package

Every blocker is a closed enum value in `gotypecheck` / `exactdeadcode`:

| `blocker_kind` | Detection Rule | Why Exactness Is Withheld |
| --- | --- | --- |
| `reflect_usage` | File imports `"reflect"` (direct AST/type import, even blank/aliased). | `reflect.Value.MethodByName`, `reflect.Value.Call`, and struct-tag reflection can invoke arbitrary exported/unexported targets at runtime. |
| `unsafe_usage` | File imports `"unsafe"`. | Arbitrary pointer casts/function pointer reinterpretation bypass static call graphs. |
| `plugin_usage` | File imports `"plugin"`. | `plugin.Open` / `Lookup` resolves exported symbols dynamically by string name at runtime. |
| `go_linkname` | File contains a `//go:linkname` directive comment. | Links symbols across packages outside Go's normal import/type graph (applies **module-wide**, defeating narrow-scope unexported exactness). |
| `go_embed` | File contains a `//go:embed` directive comment. | Embeds runtime assets whose dynamic dispatch/lookup is outside the Go call graph. |
| `template_dispatch` | File imports `"text/template"` or `"html/template"`. | Templates invoke arbitrary exported methods/fields dynamically by string name at runtime. |
| `encoding_reflection` | File imports `"encoding/json"`, `"encoding/xml"`, `"encoding/gob"`, `"gopkg.in/yaml.*"`, or TOML packages AND contains struct-tag reflection (tagged struct declarations). | Struct-tag reflection accesses fields/metadata without static call edges (tag-stripped files without struct tags remain unblocked for function/method analysis). |
| `cgo_usage` | File imports `"C"` or contains `//export ` directives. | C code can invoke Go callbacks invisibly to `go/types` and `CGO_ENABLED=0`. |
| `unmodeled_router` | File imports a recognized Go HTTP/RPC/CLI/DI/ORM/worker framework not in the modeled root set (e.g., `github.com/gorilla/mux`, `github.com/julienschmidt/httprouter`, `github.com/urfave/cli`, `google.golang.org/grpc`, `go.uber.org/fx`, `go.uber.org/dig`, `github.com/google/wire`, `github.com/hibiken/asynq`, `go.temporal.io/sdk`, `github.com/99designs/gqlgen`, `github.com/jmoiron/sqlx`, `gorm.io/gorm`, `entgo.io/ent`, `github.com/uptrace/bun`). | Framework registers handlers, DI bindings, or struct-scan callbacks through conventions not modeled by `exactdeadcode`. |
| `skipped_source_file` | A source file on disk in the queried scope was skipped during `IndexWorktree` (e.g., exceeded the 1 MiB `MaxFileBytes` cap or failed to read). | Skipped files could contain calls to symbols in scope, making the index partial. |
| `uncompiled_build_tag` | Indexed `.go` file in scope carries `//go:build` or `// +build` constraints and was excluded from the compiled `packages.Load` file set. | Calls inside uncompiled build-tagged files could reference symbols in scope. |
| `typecheck_error` | `packages.Load` reported errors for the file's package or module. | Type information and SSA call graph for the package are incomplete. |
| `missing_compiler_coverage` | File in queried scope has neither `compiler_go` nor `scip` in `file_exactness` (e.g., heuristic-only Go file or non-Go file without SCIP). | Heuristic resolution is not compiler-exact. |

**Blocker inspection runs even when type-checking fails**: AST-level blocker detection (`reflect`, `unsafe`, `plugin`, `//go:linkname`, `cgo`, `unmodeled_router`, `//go:build`) runs over every Go file in the worktree so callers ALWAYS receive accurate blocker diagnostics even on broken/partial modules.

---

## 5. Contract (c): Go Root Models & `test_only_consumers` (`exactdeadcode`)

Package: `github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode` (extracted from core `localgraph` so core and `eshu-mcp` share one certifier)

### 5.1 Root Categories (Aligned with `dead-code-reachability-spec.md`)

1. **`language_entrypoints`**:
   - `go.main_function`: `func main()` in `package main`.
   - `go.init_function`: `func init()` in any package.
2. **`library_public_api`**:
   - `go.exported_package_symbol`: Exported top-level functions, methods on exported types, and exported types in non-`main`, non-`cmd/`, non-`internal/` packages.
   - **Internal & `cmd`/`main` precision**: Symbols in `package main`, `cmd/...`, and `internal/...` (when the queried scope covers the enclosing Go module or internal parent tree) are NOT blindly exempted as `library_public_api` — because Go's compiler forbids external modules from importing `internal/` or `main`! (When a caller queries a narrow sub-directory inside `internal/` without its sibling callers in scope, incoming edges stored in SQLite from outside the queried directory STILL protect called symbols because reachability checks incoming edges across the indexed worktree!)
3. **`http_and_rpc_roots`** (Modeled Go Routers):
   - **`net/http`**: `http.Handle`, `http.HandleFunc`, `(*http.ServeMux).Handle`, `(*http.ServeMux).HandleFunc`, `&http.Server{Handler: ...}`, and `ServeHTTP(http.ResponseWriter, *http.Request)` implementations.
   - **`chi`** (`github.com/go-chi/chi`, `github.com/go-chi/chi/v5`): route registration calls (`Get`, `Post`, `Put`, `Patch`, `Delete`, `Head`, `Options`, `Connect`, `Trace`, `Handle`, `HandleFunc`, `Method`, `MethodFunc`, `Mount`, `Use`, `With`, `NotFound`, `MethodNotAllowed`).
   - **`gin`** (`github.com/gin-gonic/gin`): route registration calls (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`, `Any`, `Handle`, `Match`, `Use`, `NoRoute`, `NoMethod`) + handler function arguments.
   - **`echo`** (`github.com/labstack/echo`, `github.com/labstack/echo/v4`): route registration calls (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`, `CONNECT`, `TRACE`, `Any`, `Add`, `Match`, `Use`, `Pre`, `RouteNotFound`) + handler function arguments.
   - **`fiber`** (`github.com/gofiber/fiber`, `github.com/gofiber/fiber/v2`, `github.com/gofiber/fiber/v3`): route registration calls (`Get`, `Post`, `Put`, `Patch`, `Delete`, `Head`, `Options`, `Connect`, `Trace`, `All`, `Add`, `Use`, `Mount`) + handler function arguments.
   - **Crucial detail**: Registration calls resolve handler arguments via `go/types` (or AST identifier/selector fallback when type-info is unavailable) to bind the EXACT target function/method UID as a root — AND functions that have a modeled framework signature inside a single-framework file are also tracked, while recognizing dynamic/string-dispatched router patterns conservatively.
4. **`cli_command_roots`**:
   - **`cobra`** (`github.com/spf13/cobra`): function values bound to `cobra.Command` fields (`Run`, `RunE`, `PreRun`, `PreRunE`, `PostRun`, `PostRunE`, `PersistentPreRun`, `PersistentPreRunE`, `PersistentPostRun`, `PersistentPostRunE`, `Args`, `ValidArgsFunction`).
5. **`framework_callback_roots`**:
   - **`controller-runtime`** (`sigs.k8s.io/controller-runtime`): `Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)` and `SetupWithManager(...) error`.
   - **External/stdlib interface methods**: Concrete methods satisfying any non-empty imported stdlib/external interface (`error.Error`, `fmt.Stringer.String`, `json.Marshaler.MarshalJSON`, `json.Unmarshaler.UnmarshalJSON`, `http.Handler.ServeHTTP`, `io.Reader/Writer/Closer`, `sql.Scanner`, `driver.Valuer`, `flag.Value`, `sort.Interface`, etc.) discovered via `go/types`.
6. **`generated_and_tool_owned`**:
   - Files with a standard Go generated-file header (`^// Code generated .* DO NOT EDIT\.$`) are excluded from dead-code candidates by default (`generated_code_excluded: true`).
7. **`test_roots` and `test_only_consumers`**:
   - Functions in `*_test.go` matching Go's `testing` convention: `Test*`, `Benchmark*`, `Fuzz*`, `Example*`, `TestMain`.
   - Reachability runs in **two passes** over the worktree graph (`CALLS`, `REFERENCES`, `IMPLEMENTS`):
     - **Pass 1 (Production reachability)**: BFS/DFS from all non-test roots (`language_entrypoints`, `library_public_api`, `http_and_rpc_roots`, `cli_command_roots`, `framework_callback_roots`, plus any symbols with incoming edges from files *outside* the queried scope when the query is path-scoped!).
     - **Pass 2 (Test reachability)**: BFS/DFS from all `test_roots` (`*_test.go`).
   - Classification of each non-test, non-generated function/method in the queried scope:
     - Reachable in Pass 1 -> **live** (suppressed, not dead).
     - NOT reachable in Pass 1, Reachable in Pass 2 -> **live with `test_only_consumers: true`** (reported in a dedicated `test_only_consumers` list / flagged item so callers know removing it requires removing/updating its tests; NEVER misreported as `unused` dead code!).
     - NOT reachable in Pass 1 AND NOT reachable in Pass 2 -> **dead candidate** (`classification: "unused"` when `truth.level == "exact"`, or `"unused"` under `truth.level == "derived"` with explicit blockers explaining why it is derived!).

---

## 6. Contract (d): Strict Per-Scope Exactness Predicate & Truth-Label Promotion

### 6.1 Per-Scope Predicate (Normative)

Given a queried scope `S` (either the entire worktree or a path prefix / package directory `ScopePrefix`), let `F(S)` be all non-generated indexed source files in `S` (excluding `*_test.go` only if `IncludeTests == false` for candidates — WAIT: **must test files in `S` also be checked for blockers/coverage?** YES! A `_test.go` file with `reflect` or `typecheck_error` could hide a test caller; checking all indexed files in `S` for coverage and blockers is strictly safer and prevents false `unused` claims!).

Let:
- `Covered(f)` be true iff `file_exactness[f].coverage_method ∈ {"compiler_go", "scip"}` AND `file_exactness[f].content_hash == files[f].content_hash`.
- `Blockers(S)` be the union of all `exactness_blockers` rows for `f ∈ F(S)` PLUS any synthesized `missing_compiler_coverage` blocker for `f ∈ F(S)` where `!Covered(f)` PLUS any `scope_boundary_uncovered` blocker if an external caller file in the worktree that imports a package in `S` has a blocker/missing coverage?
  - Let's think carefully about **cross-package callers outside `S`**:
    - Suppose a user queries a single internal package directory (for example, package A). If a sibling package B in the same module imports package A and has `missing_compiler_coverage` or `reflect_usage`, could package B call an exported symbol in package A?
    - YES! For **unexported** symbols in package A, Go's compiler guarantees no outside package can reference them (except via `//go:linkname` or `reflect` inside package A). For **exported** symbols inside an internal package tree, any sibling package under the same parent tree could call them!
    - Therefore, our exactness predicate checks:
      1. `len(F(S)) > 0` (empty scope NEVER promotes to `exact`).
      2. Every file `f ∈ F(S)` has `Covered(f) == true` (`compiler_go` or `scip` with matching `content_hash`).
      3. `len(Blockers(S)) == 0` (zero observed blockers in `F(S)`).
      4. Every non-test file in `F(S)` belongs to a language with a certified exact dead-code root model (currently `"go"` only; any non-Go file in `S` emits `unsupported_exact_language` blocker even if SCIP-covered, until that language has an exact root model!).
      5. If `S` is a proper subset of a Go module containing exported non-`library_public_api` candidates (i.e., exported symbols inside `internal/` or `cmd/`), any sibling file in the same module that imports `S` (or any uncompiled/uncovered sibling file when `S` has exported `internal/` candidates) must also be covered and blocker-free — OR we record a `partial_module_scope` blocker whenever exported `internal/` symbols are evaluated without full-module coverage! (Unexported symbols in `S` need only `S` itself to be 100% covered and blocker-free!)
      6. Output is not truncated (`truncated == false`).

### 6.2 Truth-Label Output Contract

Aligned with `docs/public/reference/truth-label-protocol.md` and Fork 3 of `local-sqlite-code-graph-and-agent-ux.md`:

- **When exactness predicate is TRUE**:
  - `truth.level = "exact"`
  - `truth.basis = "semantic_facts"`
  - `truth.profile = "local_lightweight"`
  - `truth.capability = "localgraph.find_dead_code"`
  - `truth.backend` is **omitted** (outer metadata carries `"store": "sqlite"`).
  - `analysis.exactness_certified = true`
  - `analysis.observed_blockers = []`
- **When exactness predicate is FALSE**:
  - `truth.level = "derived"`
  - `truth.basis = "semantic_facts"` (pure Go) or `"hybrid"` (mixed) or `"content_index"` (lexical-only)
  - `truth.profile = "local_lightweight"`
  - `truth.capability = "localgraph.find_dead_code"`
  - `truth.reason = "scope has N exactness blocker(s): <sorted distinct kinds>"`
  - `analysis.exactness_certified = false`
  - `analysis.observed_blockers = [...]` (sorted deterministically by `path`, `line`, `blocker_kind`, `detail`).

**Fail-closed guarantee**: There is ONE single pure function `CertifyScope(...)` that computes `truth.level` from the predicate. No flag, override, or caller can force `truth.level = "exact"` when any blocker or uncovered file is present.

---

## 7. Package Boundaries & Integration Plan (Waves 1–2)

### Wave 1A: `go/internal/storage/localgraph/gotypecheck/`
- Files: `doc.go`, `README.md`, `AGENTS.md`, `types.go`, `blockers.go`, `analyze.go`, `callgraph.go`, `analyze_test.go` (plus fixture testdata).
- Pure Go (`CGO_ENABLED=0`), zero imports of `localgraph` (avoiding circular deps; `localgraph` imports `gotypecheck` and maps `gotypecheck.Result` onto SQLite rows!).
- Exports:
  - `Options{WorktreeRoot string, Patterns []string, IncludeTests bool}`
  - `Result{CoveredFiles []string, FileHashes map[string]string, Edges []Edge, Blockers []Blocker, Roots []RootHint, ModuleErrors []ModuleError, Stats Stats}`
  - `Analyze(ctx context.Context, opts Options) (Result, error)`
  - Blocker constants (`BlockerReflectUsage`, `BlockerUnsafeUsage`, `BlockerPluginUsage`, `BlockerGoLinkname`, `BlockerCgoUsage`, `BlockerUnmodeledRouter`, `BlockerUncompiledBuildTag`, `BlockerTypecheckError`, `BlockerMissingCompilerCoverage`).

### Wave 1B: `exactdeadcode` (extracted to `eshu-sdk/runtimecontract/exactdeadcode`)
- Modules: Go root classification, two-pass reachability evaluation, response bounding, and 6-clause `CertifyScope` exactness certification.
- Pure Go (`CGO_ENABLED=0`), transport-free, operates on pure domain structs (`Snapshot`, `ScopeOptions`) so it is 100% unit-testable without SQLite and directly consumable by `localgraph.Store.EvaluateDeadCode` and `eshu-mcp`.
- Exports:
  - `Evaluate(snapshot Snapshot, opts Options) Report`
  - `CertifyScope(snapshot Snapshot, opts Options) Certification`
  - `ClassifyGoRoots(files []FileASTInput, typeRoots []RootHint) []SymbolRoot`
  - Structured `Report` containing `Truth` (`Level`, `Basis`, `Profile`, `Capability`, `Reason`), `Dead []Candidate`, `TestOnlyConsumers []Candidate`, `Suppressed []SuppressedSymbol`, `Analysis` (root categories, frameworks recognized, exactness certified, coverage stats, observed blockers).

### Wave 2A: Wiring & CLI (`go/internal/storage/localgraph/` & `go/cmd/eshu/`)
- Keep `go/internal/storage/localgraph/` strictly under the 40-file dirgate cap (currently 35 non-test `.go` files; add at most 2 concise wiring files: `go_typecheck.go` and `dead_code.go` -> 37/40, leaving headroom).
- Add to `localgraph`:
  - `ResolutionCompilerGo = "compiler_go"`, `EdgeKindImplements = "IMPLEMENTS"`, `SchemaVersion = 2`.
  - `Store.AnalyzeGo(ctx, GoAnalyzeOptions) (GoAnalyzeStats, error)` + `IndexOptions.GoTypeCheck bool`.
  - `Store.EvaluateDeadCode(ctx, DeadCodeOptions) (exactdeadcode.Report, error)`.
  - Telemetry: structured `slog` logs (`localgraph.gotypecheck.complete`, `localgraph.deadcode.evaluate`) + atomic counters on `Store`.
- Add to `go/cmd/eshu/local.go` & `local_runtime.go`:
  - `eshu local index --go-typecheck` (default `true` on CLI? See Arbiter Fork 5 below; with `--go-typecheck=false` opt-out for ultra-fast hook mode).
  - `eshu local dead-code [--worktree ...] [--scope ...] [--json] [--limit ...]` emitting exact/derived dead-code report with canonical truth block and exit codes.
  - Regenerate `specs/docs-truth-surface.v1.json`.
- End-to-end fixtures + bounded dogfood accuracy audit against core Eshu Go packages recording precision, false positives, blockers observed, and wall-clock time.

### Wave 2B: Documentation Updates
- Update `docs/public/reference/dead-code-language-maturity.md`, `docs/public/reference/dead-code-reachability-spec.md`, `docs/public/reference/truth-label-protocol.md`, `go/internal/storage/localgraph/README.md`, `go/internal/storage/localgraph/doc.go`, `go/cmd/eshu/README.md`.

---

## 8. Observable Test Plan

1. **Positive exact promotion**: Clean Go module with `main`, direct calls, generic calls, interface dispatch (concrete implementation called through interface is live; unused concrete method/helper is dead), gin/echo/fiber/chi/net_http/cobra/controller-runtime roots -> 100% `compiler_go` coverage, 0 blockers -> `truth.level == "exact"`.
2. **SCIP + compiler_go interoperability**: Scope covered by SCIP (`resolution_method = "scip"`) or mixed Go (`compiler_go`) + SCIP (`scip`) with 0 blockers -> `scip` edges preserved over `compiler_go`; Go scope promotes to `exact`.
3. **Negative exactness blockers (every blocker individually tested)**:
   - `reflect` import -> stays `derived`, `observed_blockers` contains `reflect_usage`.
   - `unsafe` import -> stays `derived`, `observed_blockers` contains `unsafe_usage`.
   - `plugin` import -> stays `derived`, `observed_blockers` contains `plugin_usage`.
   - `//go:linkname` -> stays `derived`, `observed_blockers` contains `go_linkname`.
   - `import "C"` -> stays `derived`, `observed_blockers` contains `cgo_usage`.
   - Unmodeled router (`gorilla/mux`, `google.golang.org/grpc`) -> stays `derived`, `observed_blockers` contains `unmodeled_router`.
   - Uncompiled `//go:build` file -> stays `derived`, `observed_blockers` contains `uncompiled_build_tag`.
   - Broken Go syntax / type error -> gracefully degrades (no `IndexWorktree` failure, AST edges preserved, stays `derived` with `typecheck_error`).
   - Non-Go file in queried scope (even SCIP-covered) -> stays `derived` (`unsupported_exact_language` / `missing_compiler_coverage`).
4. **Ambiguous / `test_only_consumers` cases**:
   - Production helper called ONLY by a Go test function in a `*_test.go` file -> NOT reported as `unused`; reported in `test_only_consumers` with `test_only_consumers: true`.
   - Exported symbol in public package -> suppressed as `library_public_api`; unexported unused symbol -> reported dead; exported unused symbol in `internal/` (when full module is covered) -> reported dead.
5. **Boundaries & gates**:
   - `CGO_ENABLED=0 go test ./internal/storage/localgraph/... ./internal/content/policy/...` passes with 0 CgoFiles.
   - `dirgate` passes (`<= 40` non-test `.go` files in every directory).
   - Eshu dogfood accuracy audit on core Eshu Go packages records 0 false exact promotions and measured precision / wall-clock latency.

---

## 9. Binding Arbiter-Eshu Ruling Summary (2026-12-27)

All 5 architectural forks were adjudicated by `arbiter-eshu` (independent cross-provider review against `origin/main @ 15a6db3eeb`). Every constraint below is binding:

| Fork | Ruling | Binding Constraints |
| --- | --- | --- |
| **Fork 1 (`compiler_go` + `IMPLEMENTS`)** | **MODIFY** | Approved locally in `localgraph` only (never modify hosted `reducer`, `storage/cypher`, `query`, or ADR #2222 `codeprovenance`). Enforce `scip > compiler_go > heuristic` in SQL write paths (`commitGoTypeCheckTx` never clobbers `scip`; `commitSCIPEdgesTx` supersedes `compiler_go` + heuristic). Pin tests proving AST/heuristic paths never emit `compiler_go` or `IMPLEMENTS` and mixed SCIP + `compiler_go` preserves `scip`. |
| **Fork 2 (`SchemaVersion = 2` normalized tables)** | **MODIFY** | Shape A approved (`file_exactness`, `exactness_blockers`, `symbol_roots` with `ON DELETE CASCADE` from `files`, `SchemaVersion = 2`). Retain `scip_covered_files:<wt>` in `meta` for existing PR #13413 tests; `exactdeadcode` reads `file_exactness` exclusively. Update version pins in `doc.go` and `README.md`. Record `eshu-mcp` v2 read-compatibility coordination note (`NOT_CHECKED` out-of-repo). |
| **Fork 3 (Hybrid RTA + CHA + external `Implements`)** | **MODIFY** | Approved with widened soundness rules: (1) `encoding_reflection` blocker on `encoding/json`/`yaml`/`toml`/`xml`/`gob` with struct-tag reflection; (2) ORM/struct-scan (`sqlx`, `gorm`, `ent`, `bun`) in unmodeled framework table; (3) blank `var _ I = (*T)(nil)` emits `IMPLEMENTS` only and NEVER suppresses dead candidates without live call-site reachability; (4) `file:<path>` package-level `var` initializer `REFERENCES` treated as live roots; (5) `//go:linkname` applies module-wide; (6) `//go:embed` (`go_embed`) and `text/template`/`html/template` (`template_dispatch`) are blockers; (7) RTA seeded with `main` + `init` + framework roots + test roots, falling back to CHA for any unseeded root class. |
| **Fork 4 (Strict exactness predicate & `exact` promotion)** | **MODIFY** | Approved with all 6 loophole closures: (1) non-empty scope; (2) TOCTOU hash verification inside commit tx + query-time hash check; (3) skipped on-disk files (size cap / read error) synthesize `skipped_source_file` blocker; (4) non-Go files in scope emit `unsupported_exact_language`, generated & `_test.go` files count for blockers; (5) partial-module guard requires `exact`-grade sibling coverage + module-wide `go_linkname` check; (6) `truncated == false` covers candidate-scan cap, byte-budget cap, `limit`, and `offset > 0`. Update docs scoped strictly to `local_lightweight`. |
| **Fork 5 (Non-Go DEFER & CLI default)** | **APPROVE DEFER / MODIFY** | (a) Non-Go compiler frontends explicitly **DEFER**red to PR #13413's SCIP path. (b) `--go-typecheck` defaults to `false` (opt-in) until Wave 2 dogfood records wall-clock latency; git hooks pin `--go-typecheck=false`. Regenerate `specs/docs-truth-surface.v1.json`. |

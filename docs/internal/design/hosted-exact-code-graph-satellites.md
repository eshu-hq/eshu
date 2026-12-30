# Hosted Exact Code-Graph Resolution and Per-Scope Dead-Code Truth Across Satellites

Status: **Approved with Binding Amendments (Arbiter-Eshu Binding Verdict, 2026-12-27)**
Scope: Cross-repository contract and runtime design for compiler-exact code-graph resolution and per-scope `truth.level="exact"` dead-code certification across `eshu-hq/eshu` (core contracts/reducer/projector), `eshu-hq/eshu-collector-git` (Git parser/collector satellite), and `eshu-hq/eshu-api` (hosted query API satellite).
Arbiter review snapshot: `eshu @ 15a6db3eeb`, `eshu-collector-git @ 88e2613`, `eshu-api @ 8707325d`.

## 1. Problem and Motivation

After the `#13355` pure-Go core extraction, Git parsing and code-fact emission live in the out-of-tree `eshu-collector-git` satellite (`collector-sdk/v1alpha4` NDJSON stream), graph projection and reachability materialization live in core `eshu` (`CGO_ENABLED=0`), and dead-code query serving lives in `eshu-api` (`POST /api/v0/code/dead-code`, `/investigate`, `/cross-repo`).

Today, hosted dead-code responses remain permanently capped at `truth.level = "derived"` for three structural reasons:

1. **No prebuilt CI `.scip` artifact ingestion in `eshu-collector-git`**: The satellite's SCIP path only attempts to shell out to external `scip-*` CLI binaries (`scip-go`, `scip-typescript`, etc.), which do not ship inside the production Alpine container. Teams that already generate `.scip` indexes in CI have no way to feed those compiler-exact artifacts into hosted Eshu, and `mergeSCIPSupplement` copies only `function_calls_scip` while dropping non-call references and `SymbolInformation.Relationships` (`is_implementation`).
2. **No pure-Go `go/types` exact-resolution or blocker emission pass**: Go repositories rely on syntactic tree-sitter extraction without compiler type-checking, structural `types.Implements` resolution, Go web framework roots (`gin`, `echo`, `fiber`), Go test roots (`Test*`/`Benchmark*`/`Fuzz*`/`Example*`/`TestMain`), or explicit per-scope dynamic blockers (`reflect`, `unsafe`, non-default build tags and filename-suffix constraints, CGO, assembly/`//go:linkname`, unmodeled frameworks, incomplete external type resolution).
3. **Static `"derived"` ceiling in `eshu-api`**: `code_quality.dead_code` caps `truth.level` at `"derived"` in the `eshu-api` capability matrix and generated catalog, and hardcodes `TruthBasisHybrid` across all three dead-code handlers. Go framework root detection only covers `net/http`, `chi`, `cobra`, and `controller-runtime`, and Go cross-repo `test_only_consumers` cannot fire because Go test functions are not modeled as reachability roots.

This design locks the additive cross-repo contract and fail-closed exactness predicate so `eshu-collector-git`, core `eshu`, and `eshu-api` deliver compiler-exact code-graph edges and per-scope `truth.level = "exact"` certification (within the indexed corpus) without introducing new fact kinds, breaking `eshu-sdk` schemas, adding PostgreSQL DDL migrations, or modifying live PostgreSQL role grants.

## 2. Arbiter-Eshu Binding Verdict Summary

All contract classifications, forks, and predicate soundness constraints were reviewed by `arbiter-eshu` against `eshu @ 15a6db3eeb`, `eshu-collector-git @ 88e2613`, and `eshu-api @ 8707325d`. Every ruling below is binding:

| Fork / Topic | Ruling | Binding Constraints |
| --- | --- | --- |
| **Wire vs Behavioral Classification** | **CONDITIONAL APPROVAL** | Wire-layer changes are Minor/additive on open `ParsedFileData` and JSONB `entity_metadata`, but core behavioral changes (`extractSCIPCodeCallRows`, `reducer/inheritance`, `EntityMetadataReservedProperties`) MUST land before satellite emission so `REFERENCES` never collapse into `CALLS` and metadata keys never leak onto Neo4j nodes. |
| **Fork 1: `resolution_method` for `go/types` edges** | **Option B (interim); superseded by `eshu-sdk#167` (`runtimecontract/v0.2.0`)** | `.scip` artifact edges emit strictly `resolution_method = "scip"` (`0.99`). Initial Wave 1A/2 rollout used `resolution_method = "declared"` (`0.95`) as a conservative interim while `exact_resolution_source ∈ {scip, go_types, scip+go_types}` recorded the actual pass. Follow-up `eshu-hq/eshu-sdk#167` landed dedicated `codeprovenance.MethodCompilerTypeCheck` (`"compiler_type_check"`, derived confidence `0.98`, non-inferred, reason `"Resolved by compiler type-checker analysis"`) in `runtimecontract/v0.2.0`; core `extractSCIPCodeCallRows` and `reducer/inheritance` preserve any `codeprovenance.Classified` method (including `"compiler_type_check"` and historical `"declared"`). |
| **Fork 2: Scope-wide exactness read seam in `eshu-api`** | **Optional interface; admission v0→v1 DENIED** | `CodeDeadCodeReadAdmission` stays frozen at `v0` (14 methods; method names must not contain banned substring `Summary`). Add an optional interface `DeadCodeScopeExactnessStore` with `DeadCodeScopeExactness(ctx, repoID, language)` implemented by `*ContentReader`, type-asserted at the three handlers (absence fails closed to `exactness_unavailable` → `"derived"`). Query MUST read ONLY already-granted columns on `eshu_api_read` (`content_files`, `content_entities`, `ingestion_scopes`, `scope_generations`, `fact_work_items`, `shared_projection_intents`, `code_reachability_repository_watermarks`) with zero manifest edits or new live DB grants. |
| **Fork 3: Non-Go native compiler analyzers** | **DEFER (binding)** | Non-Go native compiler analyzers beyond prebuilt `.scip` ingestion are DEFERRED. Prebuilt `.scip` artifacts from any language's indexer are accepted as data and may improve `derived` answers, but `truth.level = "exact"` stays Go-only until a language lands its own root model, blocker taxonomy, and parity proof. |
| **Predicate Soundness Amendments (§5)** | **BINDING** | Tightened to 9 fail-closed conditions: producer non-delta full-generation binding, pending reducer work check even beside non-truncated watermarks, zero-entity `.go` files count as uncovered, denominator includes ALL in-scope `.go` files (including `*_test.go` and generated `.go`), full-candidate-set evaluation prior to pagination, indexed-corpus scope wording, `.scip` document/line-span validation, filename-suffix build tags + accepted limitations, and explicit SQL code-file definition. |

## 3. End-to-End Architecture and Ownership Boundaries

```mermaid
flowchart LR
  CI["CI / Repo Workspace\n(.scip + Go source)"] --> CG["eshu-collector-git\n1. Prebuilt .scip decoder\n2. Pure-Go go/types + blocker pass\n3. Go framework & test roots"]
  CG -->|"collector-sdk/v1alpha4 NDJSON\n(file.parsed_file_data + content_entity.entity_metadata)"| Core["eshu core (CGO_ENABLED=0)\n1. reducer/code/call (CALLS, REFERENCES)\n2. reducer/inheritance (IMPLEMENTS)\n3. Postgres content_entities + reachability"]
  Core -->|"Postgres content_entities +\ncode_reachability_rows + Neo4j"| API["eshu-api\n1. Go roots (gin, echo, fiber, tests)\n2. DeadCodeScopeExactness + consumer_coverage\n3. Fail-closed truth.level exact|derived"]
```

| Repository | Owned Surface | Invariants Preserved |
| --- | --- | --- |
| `eshu-hq/eshu` | Design doc, core `reducer/code/call` SCIP `relationship_type` & `resolution_method` support, `reducer/inheritance` `implemented_interfaces_resolution_method`, `EntityMetadataReservedProperties` 4-key reservation, `gitsatellite` config plumbing, `specs/capability-matrix.v1.yaml` + regenerated `catalog.generated.json`, public docs | `CGO_ENABLED=0` pure-Go core; zero edits to go/internal/storage/localgraph/; zero new fact kinds; zero Postgres DDL migrations |
| `eshu-hq/eshu-collector-git` | Prebuilt CI `.scip` discovery & pure-Go protobuf ingestion; pure-Go `go/types` call/reference/implements + blocker emission + Go framework/test roots; telemetry counters | Zero external `go` or `scip-*` binaries required in Alpine image; 500-line file cap; 40-file dir cap; GA `eshu-sdk` pins; bounded memory/size caps |
| `eshu-hq/eshu-api` | Go framework roots (`gin`, `echo`, `fiber`) and Go test roots (`test_only_consumers`); optional `DeadCodeScopeExactnessStore` + 9-condition fail-closed `truth.level = "exact"` certification across `/dead-code`, `/investigate`, `/cross-repo`; OpenAPI & snapshot re-pin; synced `catalog.generated.json` | Pure Go, zero core/parser imports; `CodeDeadCodeReadAdmission` frozen at `v0`; zero Postgres grant-manifest edits; 500-line file cap; monotonic coverage floors (`78.3%` total, `96.5%` immutable satellite floor, `76.4%` moved) |

## 4. Additive Cross-Repository Contract

### 4.1 Core `eshu` Prerequisites (Land First)

1. **`go/internal/reducer/code/call/rows.go` (`extractSCIPCodeCallRows`)**:
   - Read optional `edge["relationship_type"]`: honor `"REFERENCES"` (defaulting to `"CALLS"` when omitted or unrecognized).
   - Deduplicate using `codeCallRowKey(repositoryID, callerID, calleeID, relationshipType, refLine)` so a `REFERENCES` edge and a `CALLS` edge on the same line never collide and parity matches `extractGenericCodeCallRows`.
   - Read optional `edge["resolution_method"]`: if present and `codeprovenance.Classified(method)` is true, preserve it (including `"compiler_type_check"` for `go/types` edges and historical `"declared"`) and let explicit classified `resolution_method` win over `ResolveSymbolCallee`'s `MethodSCIP` forcing; invalid, `unspecified`, or absent values default to `codeprovenance.MethodSCIP`.
   - Always set `row["relationship_type"] = relationshipType` when `"REFERENCES"` (or consistently `"CALLS"` / `"REFERENCES"`).
2. **`go/internal/reducer/code/inheritance/implements.go` and `materialization.go`**:
   - Read optional `implemented_interfaces_resolution_method` from `content_entity` metadata. When present and `codeprovenance.Classified(method)` is true (e.g., `"scip"`), stamp that method on emitted `IMPLEMENTS` rows; invalid, `unspecified`, or absent values preserve existing `codeprovenance.MethodDeclared`.
3. **`go/internal/storage/cypher/canonical/node/metadata.go` (`EntityMetadataReservedProperties`)**:
   - Reserve all four new Postgres-only analysis metadata keys alongside existing `dead_code_root_kinds` and `exactness_blockers`:
     - `exact_resolution_covered`
     - `exact_resolution_source`
     - `scope_exactness_blockers`
     - `implemented_interfaces_resolution_method`
   - None of these keys may be written as Neo4j node properties.
4. **`go/internal/collector/gitsatellite/`**:
   - Add `SCIPArtifactPaths []string` (single form `[]string` in `Request.Config["scip_artifact_paths"]`; CSV parsing only at env layer `ESHU_SCIP_ARTIFACT_PATHS`) and `GoTypesEnabled *bool` (tri-state: nil/absent defaults to `true` in satellite, explicit `false` disables) in `CollectRequest` and `request.go`.
5. **Capability catalog (`specs/capability-matrix.v1.yaml` + `go run ./cmd/capability-inventory`)**:
   - Raise `code_quality.dead_code` `max_truth_level` from `derived` to `exact` for `local_authoritative`, `local_full_stack`, and `production`, and regenerate `go/internal/conformance/catalog/data/catalog.generated.json` via its owning generator.

### 4.2 `eshu-collector-git` Prebuilt CI `.scip` Artifact Ingestion

#### Discovery & Intake

Prebuilt `.scip` artifacts are discovered on every repository snapshot regardless of whether `scip_enabled` (external CLI `scip-*` execution) is enabled:

1. **Configured intake paths**: `Request.Config["scip_artifact_paths"]` (`[]string` only on the wire; env fallback `ESHU_SCIP_ARTIFACT_PATHS` splits comma-separated paths). Validated as regular files under the read cap.
2. **Repository-local well-known paths** (checked explicitly outside `.gitignore` and `defaultIgnoredDirs` so untracked CI-dropped `.scip` files are picked up):
   - `<repo>/index.scip`
   - `<repo>/*.scip`
   - `<repo>/.eshu/*.scip`
   - `<repo>/.scip/*.scip`
   - Symlinks MUST resolve inside the canonical `repoPath` root; escaped symlinks fail closed and increment `scip_artifacts_skipped_total{reason="symlink_escaped"}`.

#### Validation, Stale-Artifact Defense, and Memory Guardrails

- **Per-artifact byte cap**: `MaxSCIPArtifactBytes = 128 MiB` (`128 << 20`). Oversize artifacts skip gracefully (`reason="oversize"`).
- **Per-repository artifact cap**: `MaxSCIPArtifactsPerRepo = 16` (`reason="cap_exceeded"`).
- **Graceful decode failure**: Corrupt/truncated protobuf logs a warning, increments `scip_artifacts_skipped_total{reason="corrupt_protobuf"}`, and falls back to syntactic + `go/types` analysis.
- **Document & span validation**: Every `.scip` document `RelativePath` MUST exist in the current snapshot's discovered files AND every bound definition line MUST fit within that file's line bounds (`1 <= line <= fileLineCount`). An artifact with zero valid matching documents/definitions fails to `reason="no_matching_files"` and never stamps `exact_resolution_covered`. Accepted residual limitation: a stale `.scip` artifact from an earlier commit whose paths and line ranges still happen to fit unchanged file bounds cannot be distinguished by shape alone without an external commit-SHA sidecar.
- **Preparse & freshness binding**: Sorted SHA-256 digests of discovered `.scip` artifacts fold into `snapshotFreshnessHintForVersion` and preparse identity so artifact additions/updates invalidate stale preparse skips.

#### Protobuf Decoding & Fact Emission

Decoded in pure Go via `github.com/scip-code/scip/bindings/go/scip` and `google.golang.org/protobuf/proto`:

1. **Definition binding**: Pass 1 maps `Occurrence` definitions (`SymbolRole_Definition`) to parsed entities in the matching file by enclosing 1-based line span, annotating `scip_symbol`.
2. **Calls & References (`parsed_file_data["function_calls_scip"]`)**:
   - Pass 2 resolves non-definition occurrences against the definition index and enclosing caller entity.
   - Emits `caller_symbol`, `caller_file`, `caller_line`, `callee_symbol`, `callee_file`, `callee_line`, `callee_name`, `ref_line`, PLUS `relationship_type` (`"CALLS"` when target is a Function/Method; `"REFERENCES"` for non-call symbol/type/function-value references) and `resolution_method: "scip"`.
3. **Implements (`content_entity.entity_metadata["implemented_interfaces"]`)**:
   - Reads `Document.Symbols[*].Relationships` with `IsImplementation == true`, resolves target interface entity name, appends to `implemented_interfaces` on the implementing `Struct`/`Class`/`Enum`, and sets `implemented_interfaces_resolution_method: "scip"`.
   - Accepted limitation: core `reducer/code/inheritance/materialization.go` resolves same-name interfaces within a repo deterministically by smallest `entity_id`, which is sound for keeping candidates alive but does not disambiguate colliding interface names across packages.
4. **File coverage stamping**: Every entity in a validated `.scip`-covered file receives `exact_resolution_covered: true` and `exact_resolution_source: "scip"` (or `"scip+go_types"` when also covered by `go/types`).

#### Operator Telemetry (`eshu-collector-git/internal/telemetry`)

- `eshu_dp_collector_scip_artifacts_ingested_total` (counter; bounded `source` label: `repo_local`, `configured_path`)
- `eshu_dp_collector_scip_artifacts_skipped_total` (counter; bounded `reason` label: `oversize`, `corrupt_protobuf`, `symlink_escaped`, `read_error`, `cap_exceeded`, `empty_index`, `no_matching_files`)
- `eshu_dp_collector_scip_edges_emitted_total` (counter; bounded `edge_kind` label: `calls`, `references`, `implements`)
- Snapshot stage duration recorded under `SnapshotStagePrebuiltSCIP` (`"prebuilt_scip"`) and `SnapshotStageGoTypes` (`"go_types"`).

### 4.3 Pure-Go `go/types` Pass and Per-Scope Blocker Emission (`eshu-collector-git`)

Runs automatically on Go repositories (`go_types_enabled` tri-state `*bool`, absent ⇒ `true`, explicit `false` ⇒ disabled; env `ESHU_GO_TYPES_ENABLED`) using **stdlib `go/parser`, `go/token`, `go/ast`, `go/types`, `go/build/constraint`, and `golang.org/x/mod/modfile`** — zero external `go` binary required inside the Alpine image.

1. **Module & package loading**:
   - Reads `go.mod` / `go.work` to map directories to Go import paths.
   - Groups `.go` files per package directory from `fullParserFiles` (including `*_test.go` in both same-package and `pkg_test` external test packages) so delta syncs still type-check complete packages.
   - Evaluates BOTH `//go:build` / `// +build` directives AND implicit `GOOS`/`GOARCH` filename suffixes (such as `_windows` or `_arm64` suffixes). Any `.go` file excluded by non-default build constraints records `go_build_tag_excluded` for the scope.
   - Topologically sorts intra-repo packages (cycle-safe) and type-checks with an in-memory source `types.Importer`.
2. **Compiler-proven edges**:
   - Calls (`*ast.CallExpr`) and function/method/type value references resolved via `types.Info.Uses` / `types.Info.Selections` emit into `parsed_file_data["function_calls_scip"]` with `relationship_type` (`"CALLS"` or `"REFERENCES"`) and `resolution_method: "declared"` (never `"scip"`).
   - Structural interface implementations via `types.Implements(T, iface)` and `types.Implements(types.NewPointer(T), iface)` append satisfied interface names to `implemented_interfaces` (preserving `"declared"`, or `"scip"` if `.scip` already set it) and mark satisfied methods with existing `go.interface_method_implementation` in `dead_code_root_kinds`.
3. **Go framework & test roots (`dead_code_root_kinds`)**:
   - **Gin**: `func(*gin.Context)` handlers and functions registered via `GET`/`POST`/`PUT`/`DELETE`/`PATCH`/`HEAD`/`OPTIONS`/`Any`/`Handle`/`Use` -> `go.gin_handler`, `framework: "gin"`.
   - **Echo**: `func(echo.Context) error` handlers and route registrations -> `go.echo_handler`, `framework: "echo"`.
   - **Fiber**: `func(*fiber.Ctx) error` handlers and route registrations -> `go.fiber_handler`, `framework: "fiber"`.
   - **Go tests (`*_test.go`)**: `Test*(*testing.T)` -> `go.test_function`, `Benchmark*(*testing.B)` -> `go.benchmark_function`, `Fuzz*(*testing.F)` -> `go.fuzz_function`, `Example*()` -> `go.example_function`, `TestMain(*testing.M)` -> `go.test_main_function`.
4. **Closed Per-Scope Blocker Taxonomy**:

| Blocker Code | Trigger Condition | Cleared by Valid `.scip`? |
| --- | --- | --- |
| `go_reflection_unresolved` | Imports `"reflect"` with dynamic dispatch (`MethodByName`, `Call`, `CallSlice`, `FieldByName`, `MakeFunc`) or `"plugin"` (`plugin.Open`) | **No** |
| `go_unsafe_pointer` | Imports `"unsafe"` | **No** |
| `go_build_tag_excluded` | Any `.go` file excluded by non-default `//go:build` / `// +build` directive OR implicit `GOOS`/`GOARCH` filename suffix | **No** |
| `go_cgo_unresolved` | `import "C"` present | **No** |
| `go_assembly_unresolved` | `.s` assembly file in package or `//go:linkname` directive | **No** |
| `go_unmodeled_framework` | Imports a recognized Go framework without a modeled root detector (`google.golang.org/grpc`, `go.uber.org/fx`, `github.com/google/wire`, `github.com/gorilla/mux`, `github.com/urfave/cli`, `github.com/beego/beego`, `github.com/kataras/iris`) | **No** |
| `go_types_incomplete` | `go/types` encountered unresolved external/package type errors preventing complete compiler proof in the container | **Yes** — cleared for any file covered by a validated prebuilt `.scip` artifact |

- **Accepted residual dynamic-retention limitations (documented explicitly)**: Serialization-driven field/method retention (`encoding/json`, `text/template`/`html/template`), implicit side-effect imports (`import _ "..."`), and `//go:generate`-only tool references are not modeled as automatic blockers unless triggered by reflection; callers should treat `certified: true` as exact static call/reference/interface reachability within the indexed corpus.
- **Scope propagation**: Any non-cleared blocker observed in ANY file of a Go repository (including root files such as `main.go`) is stamped on the originating entities (`exactness_blockers`) AND propagated across all Go entities in the repository (`scope_exactness_blockers`) so excluded entrypoints cannot hide scope blockers.
- **Exact coverage flag**: A Go file receives `exact_resolution_covered: true` and `exact_resolution_source: "go_types"` iff its package completed `go/types` checking with zero `go_types_incomplete` errors (or `"scip"` / `"scip+go_types"` via validated `.scip`).

### 4.4 Per-Scope `truth.level = "exact"` Certification (`eshu-api`)

1. **Capability ceiling & OpenAPI**:
   - Raise `"code_quality.dead_code"` ceiling in `eshu-api` capability matrix (`eshu-api:internal/query/contract/capability_matrix.go`) to `&truthExact` and sync regenerated `catalog.generated.json` from core.
   - Document `analysis.dead_code_exactness_certification` and per-scope `exact` promotion in `eshu-api` dead-code OpenAPI path definitions and re-pin the `eshu-api` OpenAPI snapshot hash.
2. **Go framework & test roots**:
   - Extend `eshu-api` Go root detectors (`eshu-api:internal/query/codemodel/code_dead_code_go_roots.go`) for `gin`, `echo`, `fiber` (`go.gin_handler`/`*gin.context`, `go.echo_handler`/`echo.context`, `go.fiber_handler`/`*fiber.ctx`) and Go test roots (`go.test_function`, `go.benchmark_function`, `go.fuzz_function`, `go.example_function`, `go.test_main_function`).
   - Add `"gin"`, `"echo"`, `"fiber"` to `deadCodeModeledFrameworks["go"]`.
   - Include `IMPLEMENTS` in the `eshu-api` Neo4j fallback incoming-edge probes.
3. **Optional `DeadCodeScopeExactnessStore` interface (keeping `CodeDeadCodeReadAdmission` frozen at `v0`)**:
   - Method: `DeadCodeScopeExactness(ctx context.Context, repoID string, language string) (DeadCodeScopeExactness, error)` implemented by `*ContentReader`, type-asserted at the three dead-code handlers.
   - **Code-file SQL definition** (reads ONLY already-granted columns on `eshu_api_read` — zero new DB grants):
     - Queries `content_files` for `repo_id = $1` where `(artifact_type IS NULL OR artifact_type = '' OR lower(artifact_type) IN ('code', 'source'))` AND either `lower(coalesce(language, ''))` is a known code language OR the file extension is a known code source extension (`.go`, `.py`, `.ts`, `.tsx`, `.js`, `.jsx`, `.java`, `.rs`, `.rb`, `.php`, `.cs`, `.c`, `.cc`, `.cpp`, `.h`, `.hpp`, `.kt`, `.kts`, `.scala`, `.swift`, `.dart`, `.ex`, `.exs`, `.hs`, `.pl`, `.pm`, `.groovy`, `.sql`).
     - Denominator `total_code_files` includes **ALL** in-scope code files including `*_test.go` and generated `.go` files.
     - Joins/aggregates `content_entities` for `repo_id = $1` to count distinct `relative_path` files that have at least one entity with `(metadata->>'exact_resolution_covered')::boolean = true` (`exact_covered_files`). Zero-entity `.go` files (e.g., `doc.go`, const-only files) have no entity row and therefore count as **uncovered** (fail closed).
     - Collects distinct `languages` (treating NULL/empty on a code file as `"unknown"`), distinct `exact_sources` (`metadata->>'exact_resolution_source'`), distinct `scope_blockers` (union of `metadata->'exactness_blockers'` and `metadata->'scope_exactness_blockers'` across ALL entities in `repo_id`), and distinct `frameworks` (`metadata->>'framework'`) across ALL entities in `repo_id`.
     - Checks **producer generation binding** (Condition 9) and **pending reducer work beside good watermarks** (Condition 8) using the already-granted tables `ingestion_scopes`, `scope_generations`, `fact_work_items`, `shared_projection_intents`, and `code_reachability_repository_watermarks`.
4. **9-Condition Fail-Closed Per-Scope Exactness Predicate**:

A response promotes `truth.level` from `"derived"` (`TruthBasisHybrid`) to `"exact"` (`TruthBasisAuthoritativeGraph`, scoped strictly to **exact within the indexed corpus**) **if and only if ALL 9 conditions hold** (evaluated over the FULL candidate set BEFORE pagination slicing):

| # | Condition | Fail-Closed Blocker Code |
| --- | --- | --- |
| 1 | Explicit single-repository scope (`req.RepoID != ""`) | `unscoped_query` |
| 2 | Full candidate scan without truncation (`!candidateScanTruncated`) and zero `RootsSkippedMissingSource` | `candidate_scan_truncated` / `missing_source_fallback` |
| 3 | `DeadCodeScopeExactnessStore` available and `total_code_files > 0` | `exactness_unavailable` / `no_analyzed_code_files` |
| 4 | Every in-scope code file has `language == "go"` (NULL/empty/mixed languages fail closed) | `unexact_language:<lang>` |
| 5 | 100% file-level compiler/SCIP coverage across ALL in-scope `.go` files including tests and generated files (`exact_covered_files == total_code_files`; zero-entity files count uncovered) | `incomplete_exact_file_coverage` |
| 6 | Zero scope-wide exactness blockers, zero observed entity blockers, and zero `frameworks_without_root_model` across ALL entities in the scope | `scope_exactness_blocker:<name>` / `unmodeled_framework:<name>` |
| 7 | Zero weak or permission-hidden incoming edges across the **full** unpaginated candidate set, AND caller grant does not restrict visibility of consumer repositories | `weak_or_hidden_incoming_edge` / `scoped_grant_hides_consumers` |
| 8 | Complete cross-repo `consumer_coverage` (`available && !incomplete()`, zero coverage gaps, zero pending reducer work items even alongside non-truncated watermarks for producer and consumers, zero truncated consumer evidence, zero boundary-fallback-only consumers, no narrow `consumer_repo_ids` partial filter) | `consumer_coverage_incomplete` / `pending_reducer_work` / `partial_consumer_filter` |
| 9 | Producer repository's active generation is a **non-delta** full generation (`is_delta = false`) with both `code_call_materialization` and `inheritance_materialization` succeeded and zero pending `shared_projection_intents` | `producer_generation_incomplete_or_delta` |

5. **Additive response metadata (`analysis.dead_code_exactness_certification`)**:
   ```json
   {
     "certified": true,
     "scope_claim": "exact_within_indexed_corpus",
     "scope_repo_id": "repo-1",
     "exact_sources": ["go_types"],
     "covered_files": 12,
     "total_files": 12,
     "consumer_coverage_complete": true,
     "producer_generation_complete": true,
     "blockers": []
   }
   ```

## 5. Verification & Rollout Plan

1. **Core `eshu` (first)**: Red/green regression tests for SCIP `REFERENCES` + `codeCallRowKey` dedup + explicit `compiler_type_check`/`declared` surviving symbol fallback + invalid method defaulting; `reducer/inheritance` `implemented_interfaces_resolution_method` (`"scip"`, `"compiler_type_check"`, and `"declared"`); Neo4j leak test proving all 4 new reserved metadata keys stay off Neo4j nodes; `gitsatellite` tri-state `go_types_enabled` & `[]string` `scip_artifact_paths` decode tests; regenerated `catalog.generated.json`.
2. **Wave 1A (`eshu-collector-git`)**: Unit + fixture + fallback tests for prebuilt `.scip` (valid, corrupt, oversize > 128 MiB, symlink escape, stale line spans / `no_matching_files`, `CALLS`/`REFERENCES`/`IMPLEMENTS`, telemetry counters, preparse/freshness digest folding) and pure-Go `go/types` (clean Go repo, structural `types.Implements`, gin/echo/fiber roots, Go test roots, every blocker code including filename-suffix build tags, `go_types_incomplete` fallback, `.scip` clearing `go_types_incomplete` while preserving dynamic blockers).
3. **Wave 1B (`eshu-api`)**: Positive, negative, and ambiguous handler tests across `/dead-code`, `/investigate`, and `/cross-repo` covering every single blocker code in Conditions 1–9 (including unpaginated hidden/weak edges, zero-entity files, uncovered test/generated files, delta generations, pending reducer work beside good watermarks, scoped grant hiding consumers), Go framework roots (`gin`, `echo`, `fiber`), Go cross-repo `test_only_consumers`, grant-census test passing with zero manifest diff, `CodeDeadCodeReadAdmission` frozen `v0` tests untouched and green, and the OpenAPI snapshot re-pinned.
4. **Wave 2 (Cross-repo parity, docs, follow-up issue, review & merges)**: Cross-repo parity fixture feeding real `eshu-collector-git` output through core `eshu` reducer into `eshu-api`'s exactness certifier (testing clean Go exact, reflection/unmodeled-framework/zero-entity/test-only-consumer/generated-caller/delta-generation/ungranted-consumer derived); follow-up `eshu-hq/eshu-sdk#167` landed dedicated `codeprovenance.MethodCompilerTypeCheck` (`"compiler_type_check"`, `0.98`) in `runtimecontract/v0.2.0`; update public docs (`dead-code-language-maturity.md`, `dead-code-reachability-spec.md`, CI `.scip` upload guide); independent `review-eshu-deep` and per-repo verification floors; merge in dependency order (`eshu` core prerequisites -> `eshu-collector-git` & `eshu-api` -> `eshu` satellite digest pin bump).
5. **Phase 3 (Live rollout QA environment -> production environment)**: Digest-pinned rollout on the QA environment with strictly read-only health & Go dead-code smoke verification, explicit `arbiter-eshu` promotion sign-off, then exact same digest promotion to the production environment with strictly read-only verification.

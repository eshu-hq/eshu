# HTTP Code Routes

Use these routes for source-backed code search, symbol lookup, dependencies,
call graphs, runtime version declarations, relevance walks, and bounded
diagnostics. Detailed schemas live in `GET /api/v0/openapi.json`.

Repository-scoped requests accept `repo_id` as a repository ID, name, slug, or
indexed path, resolved to the canonical ID before querying. Interpret file
locations as `repo_id + relative_path`; absolute server paths are not portable.

## Route Index

| Route | Use it for |
| --- | --- |
| `POST /api/v0/code/search` | Text or entity-name search when the caller has terms but not a canonical symbol. |
| `POST /api/v0/code/symbols/search` | Definition-shaped symbol rows, exact or fuzzy, with paging metadata. |
| `POST /api/v0/code/structure/inventory` | Bounded structural inventory (functions, classes, top-level, dataclasses, documented, decorated, class with method, super calls, function counts by file). |
| `POST /api/v0/code/topics/investigate` | Broad behavior/topic exploration before exact symbol or relationship lookup. |
| `POST /api/v0/code/security/secrets/investigate` | Redacted hardcoded-secret findings, confidence, severity, suppression notes, source handles, and coverage. |
| `POST /api/v0/code/imports/investigate` | Importers, imports by file, package imports, module dependencies, bounded simple Python/Go/TS-JS/Java cycles, and cross-module calls. |
| `POST /api/v0/code/call-graph/metrics` | Hub functions and recursive functions for one repository (50,000 `CALLS` edge ceiling). |
| `POST /api/v0/code/flow/taint-path` | Bounded taint-path evidence from active value-flow facts (`derived_reducer_evidence`). |
| `POST /api/v0/code/flow/reaching-def` | Bounded reaching-definition rows from parser-emitted `dataflow_functions` (`exact_parser_fact`). |
| `POST /api/v0/code/flow/cfg-summary` | Bounded CFG summaries from parser-emitted `dataflow_functions` (`exact_parser_fact`). |
| `POST /api/v0/code/flow/pdg-summary` | Bounded partial PDG summaries (`partial_derived_summary`, not whole-program PDGs). |
| `POST /api/v0/code/relationships` | Direct or bounded transitive relationships for a canonical entity or resolved name. |
| `POST /api/v0/code/relationships/story` | Narrative relationship packet with ambiguity handling, centrality ranking, `min_confidence`, and `token_budget`. |
| `POST /api/v0/code/call-chain` | Bounded path between start and end symbols or entity IDs. |
| `POST /api/v0/code/call-chain/compare` | Up to K distinct simple paths (default `5`, max `20`), depth <=N (default `4`, max `6`) inside one repository (`repo_id` required, `cross_repo` refused), shortest first with weakest-edge confidence. |
| `POST /api/v0/code/dead-code` | Lower-level graph-backed dead-code candidate scan (`limit` default `100`, max `500`). |
| `POST /api/v0/code/dead-code/cross-repo` | Producer dead-code candidates against deterministic consumer evidence (`boundary_consumer_evidence`, `evidence_detail` `full`/`handles`, `consumer_coverage`, `test_only_consumers`; see [Dead-Code Reachability Spec](../dead-code-reachability-spec.md)). |
| `POST /api/v0/code/dead-code/investigate` | Dead-code investigation packet with cleanup-ready, ambiguous, and suppressed buckets. |
| `POST /api/v0/code/divergence/findings` | Parallel-implementation findings (5 families; `kind` filters one, blank reads all five), ranked `members x tokens` with per-rule suppression counts; `POST /api/v0/code/divergence/investigate` drills into one finding; `POST /api/v0/code/divergence/report` rolls all five families (`top_per_kind` default `3`, max `10`; see [Code Divergence Signals](../telemetry/graph-read-safety.md#code-divergence)). |
| `POST /api/v0/code/complexity` | Single-function relationship metrics or bounded complex-function list. |
| `POST /api/v0/code/quality/inspect` | `complexity`, `function_length`, `argument_count`, or `refactoring_candidates` inspections. |
| `POST /api/v0/code/language-query` | Language/entity-type queries not covered by focused routes. |
| `POST /api/v0/code/cypher` | Diagnostics-only bounded read-only Cypher (shared-key/all-scope only; 10s graph deadline). |
| `POST /api/v0/code/visualize` | Diagnostics-only bounded read-only Cypher projected into a visualization packet (shared-key/all-scope only). |
| `POST /api/v0/code/bundles` | Search pre-indexed package registry catalog by name, namespace, or PURL (see [Bundle Search](repositories-ingesters-bundles.md#bundle-search)). |
| `POST /api/v0/runtime-declarations/query` | Query declared runtime versions across repositories (`node`, `python`, `go`, etc.). |

## Search And Discovery

- **`POST /api/v0/code/search`:** requires `query`; optional `repo_id`,
  `language`, `limit` (default `50`, max `200`), `offset` (`0..199`), `exact`
  (case-sensitive), `search_type`, and `rank_cursor`. Unscoped substring
  searches require >=3 Unicode chars (`exact=true` allows shorter). Returns
  `results` (`matches` removed), `count`, `limit`, `truncated` (`limit+1`
  probe). `offset` pages inside the first 200 matches (`offset+limit <= 200`);
  graph rows sort by name then entity ID; hybrid rerank reorders inside a page
  only (setting `page_position`). For relevance order across pages, send
  `rank_cursor` (see [Relevance walk](#relevance-walk)). Content rows clip
  `source_cache` and `docstring` (see [Source cache read clip](#source-cache-read-clip)).
- **`POST /api/v0/code/symbols/search`:** accepts `symbol`/`query`, `match_mode`,
  repository/language/entity filters, `limit` (HTTP default `25`, MCP `20`),
  `offset`. Returns definition rows, `source_handle`, `classification=definition`,
  `match_kind`, `truncated`, `ambiguity`. Clips `source_cache` and `docstring`.
- **`POST /api/v0/code/topics/investigate`:** accepts `topic`/`query`, `intent`,
  repository/language filters, `limit`, `offset`; returns searched terms,
  matched files/symbols, evidence groups, source/story handles, coverage, and
  truncation state.

## Inventory, Dependencies, And Code Flow

- **`POST /api/v0/code/structure/inventory`:** requires >=1 filter (`repo_id`,
  `file_path`, `language`, `entity_kind`, or `symbol`). `inventory_kind`:
  `entity`, `top_level`, `dataclass`, `documented`, `documented_function`,
  `decorated`, `class_with_method`, `super_call`, `function_count_by_file`.
  Paged with `truncated`, `next_offset`; clips `source_cache`/`docstring`.
- **`POST /api/v0/code/imports/investigate`:** requires >=1 anchor (`repo_id`,
  `source_file`, `target_file`, `source_module`, `target_module`). `query_type`:
  `imports_by_file`, `importers`, `module_dependencies`, `package_imports`,
  `file_import_cycles`, `cross_module_calls` (`target_file` only for cycles and
  cross-module calls). Returns one canonical row key (`dependencies`, `modules`,
  `cycles`, or `cross_module_calls`). Module, cycle, and call scans enforce a
  25,000-row internal ceiling (`422` when exceeded). `file_import_cycles`
  supports Python files (default/unfiltered), Go packages (`go`), TS/JS npm
  packages (`typescript`/`tsx`/`javascript` per tag), and Java packages (`java`),
  with `max_cycle_length` `2..8` (default `5`), stopping at 1,000 cycles or
  250,000 SCC hops (`coverage.cycle_enumeration_stop_reason`: `none`,
  `cycle_cap`, `step_budget`). Type-only and deferred `IMPORTS` edges are
  excluded; cycles carry `cycle_label` (`runtime`, `ambiguous`, `flags_unknown`),
  per-hop `flag_state`, `coverage.cycle_edge_flags`, and
  `cycle_<lang>_edges_missing_package`. Scoped grants apply inside `WHERE`
  ahead of the 25,000-row ceiling (ungranted `repo_id` returns `400`; empty
  grant returns empty row key without graph read). Page on `has_more` and
  `next_offset`.
- **`POST /api/v0/code/call-graph/metrics`:** requires `repo_id`; supports
  `hub_functions` and `recursive_functions` over one `CALLS` stream
  (deduplicated edges; self-call counts once per hub direction and as one
  `self_call`; ties broken by canonical `Function.uid`). Exceeding 50,000
  physical `CALLS` edges returns `422` with no partial rows.
- **Code flow (`taint-path`, `reaching-def`, `cfg-summary`, `pdg-summary`):**
  require `repo_id`; optional `language`, `symbol`, `file_path`, `line`,
  `limit`. Read active parser/reducer facts only (no LLM/provider keys).
  `coverage` and `bounds` disclose unsupported languages, ambiguity, staleness,
  and truncation.

## Relationships, Paths, Dead Code, And Quality

- **`POST /api/v0/code/relationships`:** accepts `entity_id` (preferred) or
  `name`, plus optional `repo_id`, `direction`, `relationship_type`,
  `transitive` (with `CALLS`), `max_depth`, `limit` (default `50`, max `200`,
  per direction; negative returns `400`), `offset` (`0..10000`, `400` outside).
  Returns `truncated` (`outgoing_truncated || incoming_truncated`),
  `next_offset`, and `pagination`. Scoped tokens filter anchor and every
  neighbor/hop by grant (ungranted anchor = `404`, ungranted `repo_id` = `400`,
  empty grant = `404` without backend read).
- **`POST /api/v0/code/relationships/story`:** resolves one target exactly
  (returning bounded candidates when ambiguous), ranks neighbors by in-result
  `centrality` (`coverage.ranked_by=bounded_centrality`), and supports
  `relationship_types` (array, mutually exclusive with `include_transitive`,
  `class_hierarchy`, `overrides`), `token_budget` (>=0; reports
  `summary.token_budget` with `dropped`, `available_before_budget`, `guidance`),
  `min_confidence` (`0..1`, `400` outside; rows without numeric confidence fail
  a positive floor; camelCase `minConfidence` is not accepted), and
  `cross_repo=true` (requires repository selectors; filters both endpoints).
  Direct rows include `source_*`/`target_*` symbol metadata, `edge_origin=direct_code_edge`,
  and a `provenance` block (`confidence`, `confidence_state`, `method`,
  `source_family`, `reason`, `truth_state`, `derived`, `heuristic`, `unsupported`,
  plus bounded `why_trail` / `why_trail_truncated` on `TAINT_FLOWS_TO` edges).
  Code edges use `resolution_method` (`scip`, `declared`, `same_file`,
  `import_binding`, `type_inferred`, `scope_unique_name`,
  `cross_repo_export_package`, `repo_unique_name`); correlation edges use
  `confidence_basis` (`evidence_constant`, `evidence_aggregate`,
  `assertion_override`, `truth_state=heuristic`). Scoped tokens filter rows,
  class hierarchy, overrides, and ambiguity candidates (ungranted `repo_id` =
  `400`, empty grant = `status: "not_found"`).
- **`POST /api/v0/code/call-chain`:** bounded path between `start`/`end` or
  `start_entity_id`/`end_entity_id` (`repo_id`, `cross_repo=true`). Lightweight
  profiles return `501 unsupported_capability`. Scoped tokens require every hop
  inside the grant (unattributed hops dropped; ungranted repo selector = `400`;
  empty grant = `chains: []`).
- **Dead code (`/dead-code`, `/dead-code/investigate`, `/dead-code/cross-repo`):**
  `/dead-code` accepts optional `repo_id`, `language`, `candidate_kind`
  (`Function`, `Class`, `Struct`, `Interface`, `Trait`, `SqlFunction`; invalid
  returns `400`), `limit` (default `100`, max `500`). For scoped tokens,
  incoming edges from ungranted repositories set `permission_hidden_consumer`
  and classify the candidate `ambiguous` without revealing the hidden consumer.
  Truth remains `derived` (see [Dead-Code Reachability Spec](../dead-code-reachability-spec.md)).
- **`POST /api/v0/code/complexity`:** `entity_id` (anchored by `repo_id` when
  provided; mismatch returns `404 entity not found`, with `function_name`
  fallback only when unbound) or `function_name`, or omit both for a bounded
  list (filtered by `repo_id` when present; list mode clips docstrings).
- **`POST /api/v0/code/quality/inspect`:** supports `complexity`,
  `function_length`, `argument_count`, and `refactoring_candidates`.
- **`POST /api/v0/code/language-query`:** requires `language` and valid
  `entity_type` (`400` checked first); `limit` defaults to `50` (clamped to
  `200`). Non-canonical `repo_id` resolves via selector (`400` if unresolved or
  ungranted); canonical `repo_id` not in index returns empty `200`; scoped
  tokens without `repo_id` read granted repos only (empty grant = empty `200`).
  Feature maturity lives in [Language Feature Parity Ledger](../../languages/support-maturity.md#language-feature-parity-ledger).
- **Diagnostics (`/code/cypher`, `/code/visualize`) and bundles (`/code/bundles`):**
  Cypher and visualize are read-only, shared-key/all-scope only (`403` for
  scoped tokens/sessions), enforce 10s graph deadline (`503 backend_unavailable`
  / `504 backend_timeout`; malformed Cypher returns `400 invalid_argument` with
  literals redacted). `/code/bundles` requires non-empty `query` or `ecosystem`
  (`400` otherwise); scoped tokens see `visibility=public` packages only (see
  [Bundle Search](repositories-ingesters-bundles.md#bundle-search)).

## Relevance walk

`rank_cursor` on `POST /api/v0/code/search` (MCP `find_code`) and
`POST /api/v0/content/entities/search` (MCP `search_entity_content`) pages a
fixed 200-row window in relevance order instead of lexical `offset` order. Send
`"rank_cursor": "start"`, then pass `rank_walk.next_cursor` until absent
(`rank_walk.window_end=true`).

| Route and lane | Selection | Order |
| --- | --- | --- |
| `find_code` (`graph` lane) | Graph search returns rows | `graph_name` (name, then id) |
| `find_code` (`content` lane) | Graph search empty or no graph configured | `hybrid` when scored; `lexical` with `exact=true`, no ranker, or no scorable rows |
| `search_entity_content` (`content` lane) | Always `content`; requires single `repo_id`/`repo_ids` and active hybrid ranker | `hybrid`, or `lexical` when unscorable |

`hybrid` sorts by fused score (rounded to 8 significant digits) descending,
then `entity_id` ascending (unscored/NaN/Inf rows trail by `entity_id` without
`search_backend=hybrid`). Walk rows omit `page_position`. Response adds
`rank_walk` (`lane`, `order`, `ranked`, `position`, `next_cursor`, `page_cursor`,
`window_rows`, `window_size=200`, `window_end`, `lexical_truncated`,
`excluded_rows`). Past 200 rows, `search_entity_content` continues with
`offset=200` in lexical order (`find_code` caps at 200). On MCP byte-cap cuts
(65,536 bytes), `budget_page` is set and `rank_walk.next_cursor` resumes at the
first dropped row (never `next_offset`). Repeat pages reuse cached window scores
when basis/window/ranker match; cross-architecture replicas (arm64 vs amd64)
can return `409 order_changed` on `hybrid` walks due to up to 4 ulp score
differences. Telemetry: `query.hybrid_rerank`,
`eshu_dp_query_rank_cursor_total{tool,outcome,reason}` ([Relevance Walk Telemetry](../telemetry/query-and-mcp-signals.md#relevance-walk-and-rank-cursor)).

| `details.reason` | Status | `error.code` | When |
| --- | --- | --- | --- |
| `malformed` | `400` | `rank_cursor_invalid` | Cursor not issued by server, edited, truncated, or repeating a row |
| `tool_mismatch` | `400` | `rank_cursor_invalid` | Cursor came from the other route |
| `invalid_limit` | `400` | `rank_cursor_invalid` | Non-positive page limit |
| `ranker_disabled` | `400` | `rank_cursor_unsupported` | `search_entity_content` without `ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER` or eligible `ESHU_SEMANTIC_PROVIDER_PROFILES_JSON` profile |
| `scope_not_single_repo` | `400` | `rank_cursor_unsupported` | No single repository named |
| `offset_conflict` / `cursor_conflict` | `400` | `rank_cursor_unsupported` | `rank_cursor` combined with positive `offset` or unscoped `cursor` |
| `file_search` | `400` | `rank_cursor_unsupported` | `POST /api/v0/content/files/search` (no walk) |
| `basis_changed` | `409` | `rank_cursor_basis_mismatch` | Lane, window rows/content, scope, order, or ranker changed |
| `order_changed` | `409` | `rank_cursor_basis_mismatch` | Same basis, but served rows are no longer the top of this server's order |

On `409` or `rank_cursor_invalid`, `details.restart_with` is `"start"`.

## Source cache read clip

Read-time response shaping keeps oversized entities within the 64 KiB MCP
response budget without altering stored content:

- **Applies `source_cache` (4,096 bytes) and `docstring` (512 bytes) clips:**
  `POST /api/v0/code/symbols/search`, `POST /api/v0/code/structure/inventory`,
  `POST /api/v0/code/search` (content rows), `POST /api/v0/content/entities/search`.
- **Applies `docstring` (512 bytes) clip only:** `POST /api/v0/code/dead-code`,
  `/dead-code/investigate` (all buckets), `/dead-code/cross-repo` (all buckets),
  and `POST /api/v0/code/complexity` (list mode; single-entity lookup is unclipped).
- **Markers:** UTF-8-safe cut (never splits a code point). Clipped rows carry
  sparse `source_cache_clipped: true`, `source_cache_clip_bytes: 4096`,
  `source_cache_total_bytes` and/or `docstring_clipped: true`,
  `docstring_clip_bytes: 512`, `docstring_total_bytes`. Every response carries
  `source_cache_clip_bytes`/`source_cache_clipped_rows` and/or
  `docstring_clip_bytes`/`docstring_clipped_rows`. Docstring clipping runs
  before rebuilding `metadata.docstring`, `semantic_summary`, `semantic_profile`,
  per-language semantics blocks, and `story`. Hybrid reranking runs on the full
  stored body before clipping. Distinct from write-time
  `metadata.source_cache_truncated`.
- **Drill-down and defaults:** fetch full unclipped bodies via
  `POST /api/v0/content/entities/read` (`get_entity_content`) with `entity_id`,
  or `get_file_lines` using `source_handle`. MCP defaults: `find_symbol` 20,
  `inspect_code_inventory` 20, `search_entity_content` 10 (HTTP defaults: 25,
  25, 50); use `fields` when a clipped page still exceeds 64 KiB.

## Request timing

Every `/api/v0` handler response emits a `Server-Timing` trailer (milliseconds
with one decimal): `total;dur=..., pg;dur=..., graph;dur=...`. `total` is
handler wall time; `pg` and `graph` sum stage calls recorded by search seams
(`POST /api/v0/code/search`, `POST /api/v0/content/entities/search`,
`POST /api/v0/code/symbols/search`; parallel calls add, so `pg + graph` may
exceed `total`; uninstrumented routes report `0`; selector reads are excluded).
Bodyless statuses (`1xx`, `204`, `304`), empty writes, and `HEAD` never emit
`Trailer` (`204`/`304` omit timing; empty writes emit a regular header).
Pre-handler rejections (`401`/`403`/`429`), probes, and `/metrics` omit it.

## Runtime declaration routes

`POST /api/v0/runtime-declarations/query` (MCP `list_runtime_version_declarations`)
queries `RuntimeDeclaration` graph nodes written by
`runtime_declaration_projection` (requires authoritative graph; `501` on
`local_lightweight`). One declaration is one declared version in a file (pin
files `.nvmrc`, `.tool-versions`, `rust-toolchain`, `.php-version`,
`runtime.txt`, `.fvmrc`; `package.json`, `go.mod`, `composer.json`/`.lock`,
`pyproject.toml`, `Pipfile`, `setup.cfg`/`setup.py`, `Gemfile`/`.lock`,
`global.json`/`.csproj`, `pubspec.yaml`, `pom.xml`, Gradle, sbt, `Package.swift`,
`Dockerfile` `FROM`, GitHub Actions `with.*-version`). No effective-version
collapsing: every file/token returns its own row with `scope_dir`.

| Request field | Meaning |
| --- | --- |
| `runtime` | Exact runtime name (`node`, `python`, `go`, ...); required with `major_below` or `version_below`. |
| `major_below` | Declarations with resolved major `< N` (mutually exclusive with `version_below`). |
| `version_below` | Declarations below `X`, `X.Y`, or `X.Y.Z`. |
| `source_kind` | Exact declaring source (open set: `nvmrc`, `tool_versions`, `rust_toolchain`, `php_version`, `package_json_engines`, `package_json_volta`, `package_json_package_manager`, `go_mod_go`, `go_mod_toolchain`, `composer_json_require_php`, `composer_json_platform_php`, `composer_lock_platform_php`, `composer_lock_platform_overrides_php`, `pyproject_requires_python`, `poetry_python`, `pipfile_python_version`, `pipfile_python_full_version`, `setup_cfg_python_requires`, `setup_py_python_requires`, `gemfile_ruby`, `gemfile_lock_ruby_version`, `dotnet_global_json_sdk`, `dotnet_csproj_target_framework`, `dotnet_csproj_target_frameworks`, `dart_pubspec_environment_sdk`, `dart_fvmrc_flutter`, `pom_maven_compiler_release`, `pom_maven_compiler_source`, `pom_maven_compiler_target`, `pom_java_version`, `gradle_java_toolchain`, `gradle_java_source_compatibility`, `gradle_java_target_compatibility`, `gradle_kotlin_jvm_toolchain`, `sbt_scala_version`, `sbt_build_properties_version`, `swift_tools_version`, `runtime_txt`, `dockerfile_from`, `workflow_setup_version`). |
| `repo_ids` | At most 100 repository IDs. |
| `limit`, `cursor` | `limit` `1..200` (default `50`); opaque `next_cursor` ordered by `(repo_id, relative_path, line_number, runtime, order_index)`. |

Unknown fields, wrong types, invalid filters/cursors, or missing `runtime` with
a version bound return `400`. Rows return `repo_id`, `repo_name`,
`relative_path`, `scope_dir`, `line_number`, `order_index`, `runtime`,
`source_kind`, `tool_name`, `raw_spec`, `spec_kind`, `distribution`, version
parts (`version_major`/`minor`/`patch` for `exact`/`partial`; `range_lower`/
`range_upper`/majors/inclusive flags for `range`; neither for `alias`/`unresolved`).
Uncomparable specs (`range`, `alias`, `unresolved`, or shorter `partial`) are
excluded from comparisons and counted in `excluded_from_comparison` (`total`,
`by_spec_kind`) plus `partial_reasons` (`runtime_declaration_<kind>_specs_excluded`,
plus `runtime_declaration_repository_names_unavailable` if display names failed).
Scoped tokens bind grants before `LIMIT` and exclusion counts (empty grant =
empty `200` without graph read). Failures: `501` lightweight, `503`/`504` graph
verdicts, `500` fixed `runtime declaration graph read failed` or
`runtime declaration comparison exclusion read failed`. Repository context adds
a 50-runtime-capped `runtime_declarations` summary (`runtime_declarations_read_degraded`,
`runtime_declarations_truncated`). Telemetry: `query.runtime_declarations`,
`eshu_dp_runtime_declaration_query_duration_seconds`,
`eshu_dp_runtime_declaration_query_excluded_total` (p95 budget: 1,000 ms local,
1,500 ms production).

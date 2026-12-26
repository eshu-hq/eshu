# Incremental Indexing v2: `O(changed files)` Pipeline Design

This design specifies the contracts for `O(changed files)` incremental indexing across local filesystem mode, hosted Git webhook merges, canonical graph projection, and cross-repo dead-code reachability. It builds on the post-#13368 (`CGO_ENABLED=0` pure-Go core) repository layout at `origin/main`.

## Problem

Five `O(repository size)` costs remain on single-file edits and single-file PR merges:

| Stage | Current behavior | Cost on a 1-file edit |
| --- | --- | --- |
| Filesystem sync (`selection_filesystem.go`, `selection_native.go`) | Hashes the whole `FilesystemRoot` into `.eshu-fixture-manifest`, wipes managed copies via `cleanManagedWorkspace`, recopies every file, and passes `deltaByRepoPath = nil`. | Full copy + full parse of every repo under root. |
| Remote Git delta (`selection_cumulative_delta.go`) | Diffs `fullCommit..newRef` (#8780) so single-base overlay `F ⊕ Dk` suffices. | `O(cumulative churn since last full)` across chained PR merges. |
| Snapshot pre-scan (`snapshot_native.go`) | Runs `PreScanRepositoryPathsSkippingOversizeStats` and `PreScanGoPackageSemanticRoots` (including Pass 5 disk re-parses) across all `fullParserFiles` even when `FileTargets` names one file. | Full-repo disk read + tree-sitter pre-scan on every delta. |
| Delta projection (`storage/postgres/facts.go`, `projector/runtime/projection.go`, `canonical_node_writer_delta_retract.go`) | Unconditionally loads and overlays the base full generation in `FactStore.loadUnion`, then upserts and retracts all base files in `ContentWriter` and `CanonicalNodeWriter`. | Full Postgres read + full Neo4j & content write on every steady-state delta. |
| Dead-code reachability (`storage/postgres/code/reachability/loader_candidates_sql.go`) | `CompleteRunGateSQL` excludes `generation.is_delta = true`, leaving active delta generations without a `code_reachability_repository_watermarks` row. | Cross-repo dead-code degrades to `no_snapshot_yet` until the next full generation. |

## Invariants and Constraints

Every component below obeys these verified repository invariants:

- **Pure-Go core boundary (#13368):** The eight core non-parsing binaries (`reducer`, `projector`, `core-api`, `derived-planner`, `webhook-intake`, `bootstrap-data-plane`, `collector-component-extension`, `admin-status`) remain `CGO_ENABLED=0` with zero imports of `internal/parser`, `internal/collector/repo`, or `tree-sitter`.
- **Directory file caps and import direction:** `go/internal/collector/repo/git/` holds 86 non-test `.go` files (above the 40-file cap). New reusable collector helpers live in leaf subpackages (`go/internal/collector/repo/git/fsmanifest/`, stdlib-only, and `go/internal/collector/repo/git/prescancache/`) obeying one-way `git -> leaf -> model` imports, each with `doc.go`, `README.md`, and telemetry-coverage rows.
- **Zero DDL migrations and zero `eshu-sdk` contract edits:** Existing `scope_generations` columns (`is_delta`, `source_commit_sha`, `delta_baseline_commit_sha`, `delta_union_base_commit_sha`, `activated_at`, `status`, `ingested_at`, `payload` JSONB) carry all lineage needed. No new tables, columns, triggers, hot-table indexes, or `eshu-sdk` struct modifications are added.
- **Partition pruning (`fact_records`):** Every new fixed-`fact_kind` query on `fact_records` includes `domain_family = 'code'`.
- **Cross-repo `CompleteRunGateSQL` compatibility:** `CompleteRunGateSQL` remains byte-for-byte unchanged (`NOT generation.is_delta`) so `eshu-api`'s single-generation legacy incoming read (`deadCodeIncomingBoundQuery`) keeps its exact drift contract.

## 1. Filesystem Per-File Manifest Delta Detection

### Design comparison

| Option | Summary | Verdict |
| --- | --- | --- |
| Per-repo persistent manifest + in-place managed copy + clean-git fast path | Stores per-file `(size, mtime_unix_nano, sha256)` and `head_commit_sha` atomically per repository under `<ReposDir>/.eshu-fs-manifest.v2/<repo-key>.json`. Safe under multi-shard execution, stateless restarts, clean git checkouts, dirty worktrees, and non-git directories. | Chosen |
| OS file-watcher (`fsnotify`) or single shared manifest file | `fsnotify` drops events across restarts/overflows; a single shared manifest races across shards sharing `ReposDir`. | Rejected |

### Shared contract (`go/internal/collector/repo/git/fsmanifest/`)

```go
const SchemaVersion = 2

type RepoManifest struct {
	Version          int                  `json:"version"`
	FilesystemRoot   string               `json:"filesystem_root"`
	FilesystemDirect bool                 `json:"filesystem_direct"`
	RepoID           string               `json:"repo_id"`
	SourceRoot       string               `json:"source_root"`
	HeadCommitSHA    string               `json:"head_commit_sha,omitempty"`
	IgnoreDigest     string               `json:"ignore_digest"`
	Files            map[string]FileEntry `json:"files"`
}

type FileEntry struct {
	Size          int64  `json:"size"`
	MtimeUnixNano int64  `json:"mtime_unix_nano"`
	SHA256        string `json:"sha256"`
}
```

### Sync behavior (`selection_filesystem.go`, `selection_native.go`)

1. `FilesystemSyncSelection` adds `DeltaByRepoPath map[string]GitSyncDelta`, keyed identically to `SelectedRepoPaths` (after `EvalSymlinks`) and passed into `buildSelectedRepositories` instead of `nil`.
2. **Multi-shard safety & `#3700 P2` `CorpusChanged`:** Each repository owns its own atomic manifest file `<ReposDir>/.eshu-fs-manifest.v2/<repo-key>.json` (`CreateTemp` + `Sync` + `Rename`). Shard 0 (`RepoShardIndex == 0`) tracks the pre-shard discovered `repositoryIDs` digest in `<ReposDir>/.eshu-fs-discovered-repos.v2.json` and sets `CorpusChanged = true` whenever discovered repo membership changes, preserving basename collision reporting even when shard 0 owns none of the changed repos.
3. On startup or poll, load `<ReposDir>/.eshu-fs-manifest.v2/<repo-key>.json`. Missing, corrupt, wrong-version, or mismatched `FilesystemRoot`/`FilesystemDirect` manifests trigger a clean full sync for that repository.
4. In managed-copy mode (`!config.FilesystemDirect`), `ForceReindex` clears deltas and runs `cleanManagedWorkspace` / full copy. On normal incremental cycles, remove only stale directories in `ReposDir` that are no longer in `repositoryIDs` (preserving `.eshu-*`, `.eshuignore`, and unchanged repos).
5. **Clean git fast path:** When `sourcePath` has a `.git` marker and `gitCleanWorktreeCommitSHAFn` returns a clean `headSHA`:
   - If prior `HeadCommitSHA == headSHA`, `IgnoreDigest` matches, `!config.ForceReindex`, target dir exists (in managed copy mode), and (when `BaselineResolver` is wired) Postgres active commit matches `headSHA`, omit the repo from `SelectedRepoPaths` with zero walk and zero copy.
   - If `HeadCommitSHA` advanced and the prior commit is reachable (and Postgres active commit agrees with `prior.HeadCommitSHA` when `BaselineResolver` is wired; mismatch falls back to full sync), compute the git diff directly, update only changed/deleted files in the managed copy, hash copied bytes from `targetPath` in managed-copy mode, and verify post-copy that the source worktree stayed clean at `headSHA` before staging `RepoManifest` and attaching `SourceCommitSHAByRepoPath`; on mid-copy mutation, discard the staged manifest and fall back to stat-first diff / full sync.
6. **General stat-first manifest diff (dirty git or non-git):**
   - Walk `sourcePath` with the exact same inclusion policy as `copyRepositoryTree` (skip symlinks, `O_NOFOLLOW`, `preserveFilesystemHiddenPath`, `.gitignore`/`.eshuignore`, plus `collectorTrackedResolver` for force-tracked files). Any walk, stat (other than `os.ErrNotExist`), or hash read error triggers a full-sync fallback rather than fabricating deletions.
   - Compare `(size, mtime_unix_nano)` against the prior `RepoManifest`. Matching entries skip reading and hashing. Mismatched or new files compute SHA-256; matching SHA-256 records an mtime-only update without marking the file changed. Missing prior keys become `DeletedRelativePaths`.
   - Fall back to a full sync for that repository when `ForceReindex` is set, no prior manifest exists, `IgnoreDigest` changed, the managed target directory is missing, or `(changed + deleted) >= 0.5 * len(prior.Files)`.
   - If `len(changed) == 0 && len(deleted) == 0`, stage any refreshed mtimes and omit the repository from `SelectedRepoPaths`. Never pass an empty `GitSyncDelta` to `buildSelectedRepositories` because an empty delta triggers a full snapshot.
   - Copy only changed files into `targetPath` via FD-pinned `O_NOFOLLOW` helpers, delete removed files, and prune emptied parent directories up to `targetPath` while keeping unchanged files intact for `WorkflowImageFileMetas`, `CODEOWNERS`, `.gitmodules`, pre-scan, and discovery.
7. Stage updated `RepoManifest` entries in memory during the repository loop and persist them atomically (`CreateTemp` + `Sync` + `Rename`) only after all repositories in the batch succeed, removing legacy `.eshu-fixture-manifest` once migrated.

## 2. Webhook PR-Merge Efficiency

### 2A. Incremental remote Git deltas (`activeCommit..newRef`) and chain-aware Postgres reads

| Option | Summary | Verdict |
| --- | --- | --- |
| Diff `activeCommit..newRef` with bounded chain depth and chain-aware read overlay across all Postgres readers | Each PR merge parses and emits facts only for files changed in that PR. Retention protects `[F, D1, ..., Dk]`; rebuild and read-overlay consumers fold the bounded chain sequentially. | Chosen |
| Keep cumulative `fullCommit..newRef` | Each PR merge re-parses every file touched since the previous full snapshot (`O(N^2)` over `N` merges). | Rejected |

**Collector contract:**
- `selection_cumulative_delta.go` computes `ChangedFileTargets` and `DeletedRelativePaths` from `git diff --name-status -z --find-renames activeCommit newRef`. Every deletion or rename since `activeCommit` emits an accurate tombstone regardless of whether the file originated in `F` or an earlier delta.
- `DeltaBaselineCommitSHA` remains `activeCommit` (#7319 Ack fence) and `DeltaUnionBaseCommitSHA` remains `fullCommit` (root full generation).
- The delta `repository` fact payload AND `scope_generations.payload` JSONB both record `delta_incremental: true` (zero DDL; `ingestion_queries.go` copies the flag from the delta `repository` fact / generation metadata into `scope_generations.payload` so `scope_generations`-only readers never scan `fact_records`).
- Chain depth is queried via an optional narrow interface `DeltaChainDepthResolver { DeltaChainDepth(ctx context.Context, scopeID string) (int, error) }` in `collector/repo/git`, implemented by `postgres.IngestionStore` and type-asserted from `BaselineResolver` without changing `eshu-sdk` structs.
- Two bounds force a clean full snapshot to re-root the chain:
  1. **Cumulative growth valve (`delta_exceeds_base_half`):** Metadata-only `git diff --name-only fullCommit newRef` reaching `>= 0.5 * baseFiles`.
  2. **Chain depth bound (`delta_chain_depth_exceeded`):** Active chain depth `>= MaxDeltaChainDepth` (`32`).

**Cycle-safe chain resolution & unfenced incremental filesystem chains:**
- Walking `delta_baseline_commit_sha -> source_commit_sha` purely by commit equality cycles on `git revert` (`F(A) -> D1(B) -> D2(A) -> D3(C)`). The shared chain resolver uses a bounded recursive CTE that:
  1. Terminates at `is_delta = false AND source_commit_sha = union_base` (`F`),
  2. Steps strictly backward in activation chronology (`prev.activated_at < cur.activated_at OR (prev.activated_at = cur.activated_at AND prev.generation_id < cur.generation_id)`),
  3. Tracks `visited` generation IDs (`NOT (prev.generation_id = ANY(visited))`),
  4. Hard-caps recursion at `MaxDeltaChainDepth + 1` (`33`), failing closed with `DeltaBaseMissingError` on broken, cyclic, empty, or over-depth chains,
  5. Probes `generation_retention_events` for EVERY superseded link in `[F, D1, ..., D(k-1)]`.
- **Unfenced incremental filesystem deltas (`delta_incremental = true` with empty `delta_baseline_commit_sha`):** Resolves `[F, D1, ..., Dk]` by `(activated_at, generation_id)` back to the newest prior activated full `F` for `scope_id`, including mixed `F(fenced) -> D1(fenced) -> D2(dirty, unfenced)` developer transitions, verified unpruned. Legacy pre-v2 unfenced deltas (`delta_incremental != true`) preserve existing no-union behavior and are excluded from reachability delta scheduling.
- **Retention clock-skew fix (`candidate_query.go`, `targeted_candidate_lock.go`, `generation_retention_expired_blocked.go`):** Because `ingested_at` comes from collector pod clocks, all three retention queries protect `generation_id = base_generation_id OR (ingested_at, generation_id) > (base_ingested_at, base_generation_id) OR (activated_at IS NOT NULL AND activated_at >= base_activated_at)`, with `delta_base` matching `COALESCE(NULLIF(BTRIM(active.delta_union_base_commit_sha),''), NULLIF(BTRIM(active.delta_baseline_commit_sha),''))` when non-empty (falling back to newest activated full for unfenced deltas).

**All nine Postgres delta-chain readers updated in lockstep (backed by leaf package `go/internal/storage/postgres/deltachain/`):**
1. `delta_union.go` & `delta_union_base.go` (`listFactsUnion` folds `[F, D1, ..., Dk]` and synthesizes net `delta_deleted_relative_paths` onto the folded delta scope for rebuild/refinalize retract safety).
2. `delta_overlay.go` & `delta_overlay_query.go` (resolves all incremental delta-active scopes in at most 2 batched SQL statements via `deltachain.ResolveBatch`, loads delta inputs for all `[D1, ..., Dk]`, and folds in chain order).
3. `eshu_search_document.go` (folds per-link overrides, tombstones, and touched-path suppressions across `[F, D1, ..., Dk]`).
4. `changed_since.go` & `changed_since_sql.go` (folds `[F, D1, ..., Dk]` instead of 2-generation `F ⊕ Dk`).
5. `delta_union_completeness.go` (loads `[F, D1, ..., Dk]` and all `D1..Dk` delta path arrays).
6. `successor_guard.go` & `facts.go` (`countGuardFacts` / `successorPriorForGuard` compute effective live anchor files over `[F, D1, ..., D(k-1)]`, including unfenced incremental filesystem deltas).
7. `ingestion_queries.go` & `backfill/argocd_scope_index.go` (inherits monotonically from immediate prior active generation `D(k-1)` / chain and updates `ListArgoCDBearingPartitionsParityOracleQuery`).
8. `backfill/argocd_scope_index_populate.go` (`BackfillArgoCDManifestScopeIndexBatchQuery` inherits monotonically across `[F, D1, ..., D(k-1)]`).
9. `supply/chain/index/asset.go` & `supply_chain_impact_manifest_generation.go` (folds `[F, D1, ..., Dk]` via `facts.OverlayDeltaChain` for supply-chain asset manifest indexing).

### 2B. Incremental pre-scan cache (`go/internal/collector/repo/git/prescancache/`)

| Option | Summary | Verdict |
| --- | --- | --- |
| Persistent per-file cache of `ImportsMap` names, Go Pass 1 `PrescanFileEvidence`, and Go Pass 5 `ChainedDirectMethodCallRoots` + per-package `InterfaceReturnsDigest` | Full snapshots populate per-file entries (including derived names for `php`/`js`/`ts`/`tsx`). Delta snapshots re-scan only changed files (plus Pass 5 only for changed Go files or packages whose `InterfaceReturnsDigest` changed) and rebuild `ImportsMap` and `GoPackageSemanticRoots` in memory. | Chosen |
| Cache Pass 1 only or skip pre-scan on deltas | Caching Pass 1 alone misses Pass 5 disk re-parses (`go_package_interface_prescan.go:219-239`); skipping pre-scan drops cross-file imports and Go roots. | Rejected |

**Contract:**
- Stored atomically under `<ReposDir>/.eshu-prescan-cache/<repo-key>.json` keyed by schema version, parser/content version (`GenerationContentVersion()`), canonical repo root, and `go.mod` digest.
- On delta snapshots: evict `DeletedRelativePaths`; run import-map pre-scan and Go Pass 1 (`PreScanFileEvidence`) ONLY on changed/new files (plus same-package `.kt` siblings when any `.kt` changes). Recompute `packageInterfaceReturns[pkgDir]` and its `InterfaceReturnsDigest` in memory:
  - If `InterfaceReturnsDigest(pkgDir)` is unchanged, run Pass 5 (`ImportedDirectMethodCallRootsWithInterfaceReturns`) ONLY on changed/new Go files in `pkgDir` and reuse cached Pass 5 roots for unchanged files.
  - If `InterfaceReturnsDigest(pkgDir)` changed, re-run Pass 5 ONLY on files in `pkgDir` (`O(changed package)`).
- Aggregate in original sorted path order to produce byte-identical `ImportsMap` and `GoPackageSemanticRoots`. On any cache miss, version mismatch, or decode error, fall back to full pre-scan and rewrite the cache.

## 3. `O(changed)` Projector Delta Fast Path and Telemetry

### Fast-path eligibility contract

`FactStore.LoadProjectionFacts` takes the fast path when all five checks hold:

1. `work.Generation.Status == scope.GenerationStatusPending` (excludes `recover-generations` and `refinalize`, which re-project `active` generations onto an empty graph).
2. Live metadata query (`deltaUnionTargetQuery` joined to `ingestion_scopes`) confirms `scope.active_generation_id IS NOT NULL` AND the resolved chain's immediate predecessor matches the live active generation (`len(chain) >= 2 && chain[len(chain)-2].GenerationID == activeGenerationID`), preventing an unfenced delta from mixing onto an interleaved full generation.
3. For fenced deltas (`DeltaBaselineCommitSHA != ""`), metadata-only chain verification confirms `[F, D1, ..., D(k-1)]` exists and is unpruned (zero base `fact_records` rows loaded; missing or pruned link still fails closed with `DeltaBaseMissingError`).
4. The delta carries a valid `delta_generation: true` repository fact (missing flag still fails closed with `DeltaUnionScopeMismatch`).
5. `requiresDeltaUnionForCrossFileCanonical(deltaFacts)` is `false` — inspecting BOTH `delta_relative_paths` and `delta_deleted_relative_paths` plus delta entities:
   - Helm or Flux entities (`HelmTemplateValueUsage`, `HelmValueDefinition`, `HelmValues`, `HelmChart`, `Flux*`).
   - Any changed or deleted `.yaml`/`.yml` file (covering Helm `values*.yaml`/`Chart.yaml`/`templates/*.yaml`, Flux CR manifests modified in place or deleted, and `atlantis.yaml`) or Helm `/templates/*.tpl` template helper.

### Convergence parity guarantees

- **`ProjectionFacts.ProjectionGeneration` (`projector/fact_load.go`):** Explicitly accepts `DeltaUnionFastPath` with `DeltaUnionBaseGenerationID = ""`.
- **Large-generation semaphore (`FactStore.CountFacts`):** Keeps the `projector.FactCounter` interface unchanged; when metadata shows a pending delta with an active prior generation, counts only `generationID`'s facts so 1-file PRs never queue behind bulk semaphore holds.
- **Canonical Neo4j writes:** `CanonicalNodeWriter` receives only changed files, entities, and ancestor directories, so `buildDeltaRetractStatements` scopes `IMPORTS`, `Directory->File`, `Parameter`, and `generation_id <> $generation_id` entity retracts strictly to touched and deleted paths.
- **Empty-file `content_entities` reap:** `projector/runtime/projection.go` sets `record.PurgeEntities = true` on every non-deleted `content.Record` in `contentMaterialization.Records` that has zero emitted `contentMaterialization.Entities`. `ContentWriter.Write` (`content_writer.go:195-197, 240-244`) already batch-deletes `purgeEntityPaths`, converging identically when all functions are removed from a file without breaking non-projector callers.

### Telemetry contract

Registered in `go/internal/telemetry/instruments_delta_union.go` and documented across all three required surfaces (`docs/internal/observability/telemetry-coverage-projector-parser.md`, `docs/public/reference/telemetry/metrics.md`, and `go/internal/telemetry/README.md`):

- `eshu_dp_projector_delta_union_total`: adds closed `outcome` values `fast_path`, `union_cross_file_fallback`, and `union_rebuild`.
- `eshu_dp_projector_delta_union_facts`: reused (no duplicate histogram) with the new `outcome` values and existing `kind` labels (`base`, `delta`, `union`).
- `eshu_dp_projector_delta_projection_duration_seconds`: histogram reusing an existing duration bucket slice from `instruments.go`, labeled by closed `mode` (`fast_path`, `union_rebuild`, `union_cross_file_fallback`) and `stage` (`load_facts`, `build_projection`, `canonical_write`, `content_write`).
- Structured stage logs carry `delta_projection_mode` and `facts_loaded`.

## 4. Delta Reachability Coverage

### Candidate scheduling (`go/internal/storage/postgres/code/reachability/loader_candidates_sql.go`)

- Exported `CompleteRunGateSQL` remains byte-for-byte unchanged (`NOT generation.is_delta`) for `eshu-api` drift parity.
- New `ReachabilityRunGateSQL` retains the four reducer-work and zero-pending-intent predicates without `NOT generation.is_delta`, and excludes permanently unresolvable legacy unfenced non-incremental deltas.
- `listPendingCodeReachabilityInputsSQL` selects `generation.is_delta` in `ready` and the outer `SELECT`, preserving verbatim `WITH ready AS MATERIALIZED (`, the two-arm `CROSS JOIN LATERAL (` (`code_calls` and `inheritance_edges`), `$1`/`$2` bind parameters (no `$3`), and `ORDER BY completed_at ASC, repository_id ASC LIMIT $1`. When refused deltas leave a batch short, `LoadPendingCodeReachabilityInputs` paginates forward via `(completed_at, repository_id)` keyset continuation (`listPendingCodeReachabilityInputsAfterSQL`) up to a 100-page safety cap (`maxPendingCodeReachabilityPages = 100`, scanning past 5,000 consecutive refusals at `limit=50`) and emits a structured `WARN` (`event_name="code_reachability.pending_scan_cap_reached"`) if that safety cap is exhausted while more candidates remain.

### Effective active edge algorithm (`go/internal/storage/postgres/code/reachability/loader_delta.go`)

Inside one `READ ONLY REPEATABLE READ` transaction for each delta candidate:

1. Re-verify inside the snapshot transaction that `Dk` is still `status = 'active'` and `ingestion_scopes.active_generation_id = Dk`, then resolve the ordered chain `[F, D1, ..., Dk]` using the same cycle-safe, activation-ordered lineage rule (fenced commit-linked or unfenced incremental `(activated_at, generation_id)` back to newest prior activated full `F`).
2. Verify `F` has a complete `shared_projection_acceptance` run (`CompleteRunGateSQL` semantics) and probe `generation_retention_events` for every superseded link in `[F, D1, ..., D(k-1)]`. If any link is missing, pruned, or incomplete, fail closed without stamping a watermark, log WARN, and increment `eshu_dp_code_reachability_delta_loads_total{outcome="base_unavailable"}`.
3. Load each delta's `repository` fact from `fact_records` with `domain_family = 'code' AND fact_kind IN ('repository', 'repositoryFact')` to extract `repo_path`, `delta_relative_paths`, and `delta_deleted_relative_paths`.
4. Load completed `code_calls` (`caller_entity_id`, `callee_entity_id`, `caller_file`, `callee_file`, `callee_symbol`, `callee_entity_type`, `full_name`, `relationship_type`, `resolution_method`) and `inheritance_edges` (`child_entity_id`, `parent_entity_id`, `child_path`, `relationship_type`, `resolution_method`) intents for `F` and each `Di`.
5. **Path normalization:** Strip each delta's `repo_path` prefix so absolute `caller_file`/`callee_file` paths from native `code_calls`, relative `child_path` from `inheritance_edges`, and `delta_*_relative_paths` compare in one canonical repo-relative form.
6. **Chain fold:** Start from `F`'s edges. At each `Di`, retract prior edges whose normalized source file (`caller_file` or `child_path`) is in `Di`'s changed or deleted paths, then merge `Di`'s non-refresh edges.
7. **Endpoint liveness and callee-change reconciliation:**
   - Run one primary-key lookup `SELECT entity_id FROM content_entities WHERE entity_id = ANY($1::text[])` over all surviving `source_entity_id`s and `target_entity_id`s (dropping edges whose source was deleted and validating same-repo, cross-repo, and `inheritance_edges` targets without requiring `parent_path`).
   - For any surviving edge whose `target_entity_id` is absent from `content_entities`: drop cross-repo targets without same-repo rebinding; drop intra-repo edges whose normalized `callee_file` is in `allDeletedPaths`; otherwise check fresh entities from `content_entities WHERE repo_id = $1 AND relative_path = ANY(allModifiedPaths)` and rebind ONLY on an unambiguous match by `metadata->>'scip_symbol'` (when `callee_symbol` is present) or `(relative_path, entity_name, entity_type)` (when `callee_file` is in `allModifiedPaths` and unique in that file); otherwise drop the stale edge.
8. Deduplicate and sort edges deterministically by `(source_entity_id, target_entity_id, relationship_type)`. `CodeReachabilityProjectionRunner` (`go/internal/reducer/codeintel/`) projects the result and stamps `code_reachability_repository_watermarks` for `Dk.generation_id`, eliminating `no_snapshot_yet`.

## 5. Bounded Reconciliation Policy

| Condition | Bound | Action | Operator signal |
| --- | --- | --- | --- |
| Cumulative or filesystem touched ratio | `>= 0.5` of base files | Fall back to full snapshot | `eshu_dp_collector_delta_baseline_fallback_total{skip_reason="delta_exceeds_base_half"}` |
| Incremental delta chain depth | `>= 32` deltas since last full | Fall back to full snapshot | `eshu_dp_collector_delta_baseline_fallback_total{skip_reason="delta_chain_depth_exceeded"}` |
| Ignore control files changed (`.gitignore`, `.eshuignore`) | Any hash change | Full repo recopy + full snapshot | Structured log `fs_delta_fallback_reason="ignore_rules_changed"` |
| Missing/pruned base or broken/cyclic chain | Any link invalid | Fail closed (`DeltaBaseMissingError`) + reindex watermark | `eshu_dp_projector_delta_baseline_fence_total{outcome="refused_base_missing"}` |
| Scheduled reconciliation sweep (pre-existing) | `ESHU_REPO_RECONCILE_INTERVAL_HOURS` (default 24 h) | Forces full snapshot (`delta_active`) | `eshu_dp_collector_reconciliation_full_snapshots_total` |
| Interrupted write (#7389, pre-existing) | Unacked `projection_write_started_at` | Forces full snapshot (`graph_dirty`) | `eshu_dp_collector_reconciliation_full_snapshots_total{reason="graph_dirty"}` |

## 6. Retirement and Deletion Contract

- **Legacy single-hash manifest:** Replaced by per-repo manifests under `<ReposDir>/.eshu-fs-manifest.v2/` plus a shard-0 discovered-repos digest under `<ReposDir>`. First v2 sync removes the legacy `.eshu-fixture-manifest` file.
- **Whole-workspace wipe on single-file filesystem edits:** Removed from incremental cycles; `cleanManagedWorkspace` runs only on explicit `ForceReindex` or root/mode transitions.
- **Cumulative-only remote Git collector diff:** Replaced in place by incremental `activeCommit..newRef` diffing with no feature flag. Already-stored legacy cumulative delta generations remain readable via chain-length-1 compatibility (`delta_incremental != true`).
- **No permanent dual-mode env vars:** Fast path, incremental git deltas, pre-scan cache, and delta reachability are the sole default paths, with automatic fail-closed fallback when safety preconditions are not met.

## 7. Non-Goals and Deferred Follow-Ups

- Targeted Neo4j resolvers for Helm `HELM_VALUE_REFERENCE` or Flux `RECONCILES_FROM` (handled safely by automatic union fallback on any changed or deleted `.yaml`/`.yml` or Helm `.tpl` path).
- Atlantis `MANAGES` edge creation when a new Terraform directory is added without touching `atlantis.yaml` (heals on next full/reconcile sweep).
- Reverse caller lookup in `code_call_materialization` for unchanged callers (#10023 gap 2; reachability rebinds unambiguously in `loader_delta.go`, and full reconciliation heals Neo4j edges).
- Satellite repository changes in `eshu-api`, `eshu-mcp`, and `eshu-collector-git` (following the #13387 pure-Go `githost`/`gitsatellite` cutover, wiring `delta_incremental` over `gitsatellite.CollectRequest`, `prescancache` inside `eshu-collector-git`, and `fsmanifest` inside `githost/fscopy` lands once the external satellite binary accepts `delta_incremental`; core Postgres delta-chain readers, retention, `DeltaUnionFastPath`, and active delta reachability already serve generations emitted by both `collector/repo/git` and `githost`/`gitsatellite`).

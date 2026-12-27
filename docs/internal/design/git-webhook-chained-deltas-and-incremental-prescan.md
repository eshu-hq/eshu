# Git Webhook Chained Deltas and Incremental Pre-Scan Design

This document settles the design, safety invariants, and arbiter rulings for making hosted Git webhook PR-merge syncs strictly `O(changed files)` end to end on top of the post-`#13395` (Incremental Indexing v2) and post-`#13387` (`githost`/`gitsatellite` pure-Go core) architecture at `origin/main` (`dd7463d1f7`).

## Context and Observed Baseline (`origin/main` @ `dd7463d1f7`)

Goal 1 (`#13395`) landed the downstream `O(changed)` projector fast path (`DeltaUnionFastPath`), cycle-safe Postgres delta-chain resolution (`go/internal/storage/postgres/deltachain/`, `MaxDeltaChainDepth = 32`), active delta reachability, in-tree `activeCommit..newRef` diffing in `go/internal/collector/repo/git/selection_cumulative_delta.go`, and `prescancache` v1. Separately, `#13387` (Refs `#13355`) cut all 12 core binaries (`cmd/ingester`, `cmd/collector-git`, `cmd/bootstrap-index`, etc.) over to the pure-Go host (`go/internal/collector/githost`) driving the out-of-tree `eshu-collector-git-satellite` binary via `go/internal/collector/gitsatellite`.

End-to-end audit of `origin/main` identified four remaining `O(repository size)` / correctness gaps on the Git webhook PR-merge path:

1. **Webhook inline 24h full reconciles:** Both `go/internal/collector/repo/git/webhook_trigger_selector.go:215` and `go/internal/collector/githost/webhook_selector.go:215` still pass `Reconcile: reconcilePolicyFromConfig(config)`. Any PR-merge webhook arriving after `ESHU_REPO_RECONCILE_INTERVAL_HOURS` (24h default) or on a `graph_dirty` scope is hijacked inline into a blocking full-repository snapshot instead of staying fast-path delta.
2. **Production `githost`/`gitsatellite` still cumulative + `O(N)` file-count walk:** `go/internal/collector/githost/cumulative_delta.go:40-71` still diffs cumulative `fullCommit..newRef` with no chain-depth check, `gitsatellite/request.go` forwards neither `delta_incremental` nor `prescan_cache_dir`, and `githost/source_processing.go:135, 260` runs a full-repo `countRepositoryFiles` (`filepath.WalkDir`) twice per delta repository.
3. **Delete-only delta full-repo parse bug:** In `go/internal/collector/repo/git/snapshot_native.go:87-99`, `fileSet := fullFileSet; if len(repository.FileTargets) > 0 { ... }` leaves `fileSet == fullFileSet` whenever a PR only deletes files (`Delta == true`, `len(FileTargets) == 0`, `len(DeletedRelativePaths) > 0`), parsing every surviving file in the repository instead of `0`, and fails to evict deleted entries or advance `HeadCommitSHA` in `prescancache`.
4. **Full-repo discovery walk & `O(N)` stat loops on warm fenced deltas:** `snapshot_native.go:82` still walks the entire repository (`resolveNativeSnapshotFileSet`) on every delta; `prescancache` v1 keys only by `RepoRoot` + `(Size, MtimeUnixNano)` (no `ScopeID`, no per-file `SHA256`), accepts an empty `cache.HeadCommitSHA` on fenced deltas (`prescancache/cache.go:160`), and loops `os.Stat` over all `N` files twice per delta.

---

## 1. Chained `activeCommit..newRef` Deltas, Multi-Hop Tombstones, and Fence Safety

### Candidate Shape Comparison

| Candidate | Mechanism | Verdict |
| --- | --- | --- |
| Chained `activeCommit..newRef` with `#7319` baseline fence, cumulative `fullCommit..newRef` 50% valve, `MaxDeltaChainDepth = 32`, and fail-closed `githost`/`gitsatellite` stream verification | Every PR merge parses only files changed since `activeCommit`. Tombstones cover every delete/rename since `activeCommit`. Postgres folds `[F, D1, ..., Dk]` sequentially with net tombstone synthesis; `githost` diffs `activeCommit..newRef` unconditionally (reconciled with `#13402`), logs satellite `capabilities`/`incremental_delta_capable`, and enforces fail-closed `delta_incremental == true` (`ErrMissingDeltaIncremental`) on the streamed `repository` fact. | **Chosen** |
| Unconditional `githost` switch or permanent cumulative `githost` | Unconditional switch without satellite capability + stream verification risks silently dropping `D1..D(k-1)` if an older satellite omits `delta_incremental: true`. Leaving `githost` permanently cumulative leaves production binaries `O(N^2)` across chained PR merges. | Rejected |

### Multi-Hop Tombstone Preservation (`add -> modify -> rename -> delete`)

For a full generation `F` at commit `C0` followed by consecutive PR-merge webhooks `D1..Dk` at `C1..Ck`:

- **Diff per hop:** `git diff --name-status -z --find-renames activeCommit newRef` emits:
  - `A`/`M` -> `ChangedFileTargets`
  - `D` -> `DeletedRelativePaths`
  - `R<score> old new` -> `old` in `DeletedRelativePaths` AND `new` in `ChangedFileTargets`
  - `C<score> old new` -> `new` in `ChangedFileTargets`
- **Multi-hop lineage examples:**
  - **PR 1 (`add x.go`):** `Changed=[x.go], Deleted=[]`.
  - **PR 2 (`modify x.go`):** `Changed=[x.go], Deleted=[]`.
  - **PR 3 (`rename x.go -> y.go`):** `Changed=[y.go], Deleted=[x.go]`. Projector fast path retracts `x.go` and upserts `y.go`; `facts.OverlayDeltaChain([F, D1, D2, D3])` removes `x.go` and keeps `y.go`.
  - **PR 4 (`delete y.go` — delete-only PR):** `Changed=[], Deleted=[y.go]`. `SnapshotRepository` parses `0` files (`FileCount = 0`), emits `file` + `content` tombstones for `y.go`, evicts `y.go` from `prescancache`, advances `cache.HeadCommitSHA`, and preserves `WorkflowImageFileMetas` and `CODEOWNERS` fallback.
  - **Revert to `F` (`C0 -> C1 -> C2` where `tree(C2) == tree(C0)`):** `fullCommit..C2` has `0` diff, while `activeCommit..C2` accurately emits reverted files as changed and files added in `C1` as deleted without tripping the growth valve.

### Baseline-Fence and Fallback Valves

All existing `#7319` fence and `#8780` / `#13395` fallback invariants remain enforced without new env vars or DDL migrations:

| Condition | Action | Metric / Signal |
| --- | --- | --- |
| `activeCommit == remoteSHA` | No-op (`updated = false`, zero snapshot) | Structured `git_sync_completed` |
| Remote default branch changed | Full snapshot | `delta_baseline_fallback_total{skip_reason="default_branch_changed"}` |
| No active generation / no activated full | Full snapshot | `no_projected_baseline` / `no_projected_full` |
| `activeCommit` or `fullCommit` unreachable locally (`git cat-file -e`) | Full snapshot | `baseline_unreachable` |
| Baseline or chain-depth lookup error | Full snapshot | `baseline_lookup_error` |
| `DeltaChainDepth(scopeID) >= 32` | Full snapshot (re-roots chain) | `delta_chain_depth_exceeded` |
| Metadata-only `git diff --name-only -z fullCommit newRef` count `>= 0.5 * baseFiles` | Full snapshot (re-roots chain) | `delta_exceeds_base_half` + `delta_touched_ratio` |
| `gitsatellite` stream missing `delta_incremental: true` when `req.DeltaIncremental == true` | Abort stream fail-closed (typed error) | Satellite collection error; zero corrupt generation committed |

### Pure-Go `githost` / `gitsatellite` Contract (Reconciled with `#13402`)

PR `#13402` (`a1ba8f3423`) subsequently merged into `origin/main` and wired unconditional `activeCommit..newRef` diffing, 32-hop `DeltaChainDepthResolver`, `SelectedRepository.DeltaIncremental`, and `CollectRequest.ReposDir` forwarding (for satellite `.eshu-prescan-cache` reuse) directly into `githost`/`gitsatellite`, retiring the transitional cumulative `githost` fallback. This branch layers the remaining safety, observability, and `O(changed)` guarantees cleanly on top of `#13402`:

- `gitsatellite.VersionInfo` adds optional `Capabilities []string \`json:"capabilities,omitempty"\`` and `(v VersionInfo) HasCapability(cap string) bool` with closed constant `CapabilityIncrementalDelta = "incremental_delta"`, logged on readiness (`capabilities`, `incremental_delta_capable`).
- `gitsatellite.Client.StreamRepository` enforces fail-closed stream verification in `onFact`: if `req.DeltaIncremental == true` and a streamed `repository` fact has `delta_generation == true` without `delta_incremental == true`, the stream aborts with a typed error (`ErrMissingDeltaIncremental`).
- `githost.GitSource` verifies satellite readiness lazily only when a cycle actually has repositories to stream (preserving zero satellite spawns on idle polls), logs `delta_incremental` on delta sync events, and skips `countRepositoryFiles(repoPath)` on `repo.Delta == true`, using `len(repo.FileTargets)` for size-tier classification and scheduling order (`0` full-repo walks).

---

## 2. Webhook Reconcile Policy: Deferring Scheduled 24h Reconciles to Background Sweeps (Arbiter Fork 1)

### Why Webhooks Must Stay Off Scheduled Reconciles

In Eshu's priority selector (`PriorityRepositorySelector{Selectors: [WebhookTriggerRepositorySelector, NativeRepositorySelector]}`), the background `NativeRepositorySelector` already runs periodic 24h reconciliation (`interval_elapsed`, `never_reconciled`, `in_flight_expired`, `retry_after_unprojected`, `reconcile_request_stale`) and `#7389` interrupted-write recovery (`graph_dirty`) under a rotating per-cycle budget (`ReconcileMaxPerCycle`).

When `WebhookTriggerRepositorySelector` also passes `Reconcile: reconcilePolicyFromConfig(config)` (`Interval = 24h`), a single-file PR merge arriving right after the 24h mark is forced into a synchronous full-repo re-parse on the webhook fast lane, adding minutes of latency to PR-merge freshness and stalling subsequent queued webhook triggers in the same claim batch.

### Binding Policy

- Both `go/internal/collector/repo/git/webhook_trigger_selector.go` and `go/internal/collector/githost/webhook_selector.go` construct `gitDeltaBaseline` with:
  ```go
  Reconcile: reconcilePolicy{MaxPerCycle: config.ReconcileMaxPerCycle},
  ```
  (`Interval: 0`, so `Reconcile.enabled() == false`).
- **Scheduled 24h reconciles and `graph_dirty`:** Deferred strictly to the scheduled sweep (`NativeRepositorySelector`). `decideGraphDirty` depends on `p.Interval` for its `Interval/4` throttle, and `Interval == 0` is already defined by existing contract tests (`selection_reindex_watermark_test.go:318`) as ignoring `graph_dirty` and periodic intervals.
- **Explicit operator reindex watermarks (`POST /api/v0/admin/reindex`):** Both `ReindexWatermark` (fleet) and `RepositoryReindexWatermark` (per-repo) remain active on webhook-triggered scopes. `decideReindex` already falls back to `defaultReconcileIntervalHours` (24h in-flight / 6h retry-backoff) when `!bounds.enabled()`, and preserves the a9-128 pending-full hold (`expiredPendingHoldHead`).
- **Missing baseline / missing full safety:** Scopes with no projected baseline or no projected full still take a full snapshot inside `updateRepository` (`no_projected_baseline`, `no_projected_full`).

---

## 3. Cached Incremental Pre-Scan v2 (`prescancache`) and Warm Fenced Discovery Skip (Arbiter Forks 3 & 4)

### Schema v2 Data Shape (`go/internal/collector/repo/git/prescancache/`)

```go
const SchemaVersion = 2

type FileStat struct {
	Size          int64  `json:"size"`
	MtimeUnixNano int64  `json:"mtime_unix_nano"`
	SHA256        string `json:"sha256,omitempty"`
}

type RepoCache struct {
	Version                   int                                           `json:"version"`
	ScopeID                   string                                        `json:"scope_id"`
	RepoRoot                  string                                        `json:"repo_root"`
	GoModDigest               string                                        `json:"go_mod_digest"`
	ParserVersion             string                                        `json:"parser_version"`
	DiscoveryConfigDigest     string                                        `json:"discovery_config_digest"`
	HeadCommitSHA             string                                        `json:"head_commit_sha,omitempty"`
	HasSymlinks               bool                                          `json:"has_symlinks"`
	DiscoveredPreScanRelPaths []string                                      `json:"discovered_prescan_rel_paths,omitempty"`
	GoModRelPaths             []string                                      `json:"go_mod_rel_paths,omitempty"`
	ImportFileStats           map[string]FileStat                           `json:"import_file_stats,omitempty"`
	GoFileStats               map[string]FileStat                           `json:"go_file_stats,omitempty"`
	ImportNamesByRelPath      map[string][]string                           `json:"import_names_by_rel_path"`
	GoEvidenceByRelPath       map[string]*golangprescan.PrescanFileEvidence `json:"go_evidence_by_rel_path"`
	GoChainedByRelPath        map[string]shared.GoDirectMethodCallRoots     `json:"go_chained_by_rel_path"`
	GoPkgInterfaceDigests     map[string]string                             `json:"go_pkg_interface_digests"`
}
```

### Mandatory Invalidation and Soundness Guards (All 7 Required)

1. **Scope + config + strict baseline keying:** Cache files are keyed by `RepoKey(scopeID, repoRoot)` where `scopeID = buildScope(repoMetadata, repository.Ref).ScopeID`. `LoadForDelta` validates `Version == 2`, `ScopeID`, `RepoRoot`, `GoModDigest`, `ParserVersion` (`GenerationContentVersion()`), `DiscoveryConfigDigest` (covering effective `discovery.Options` after repo-local overrides AND `shared.SourceReadCap()`), and — when `expectedBaselineCommitSHA != ""` — **strictly non-empty** `cache.HeadCommitSHA == expectedBaselineCommitSHA`.
2. **Nested `go.mod` preservation without full walk:** `GoModRelPaths` persists all discovered `go.mod` paths from the last full discovery. Warm fenced deltas compute `ComputeGoModDigestForRelPaths(repoPath, cache.GoModRelPaths)` in `O(go.mod files)` instead of walking the repository.
3. **Complete control-file fallback set:** Any path in `deltaRelativePaths` (changed OR deleted) matching basename `.gitignore`, `.eshuignore`, or `go.mod` anywhere in the tree, or path `.eshu/*`, `codeowners.IsCandidatePath(rel)`, or `submodule.IsGitmodulesPath(rel)` forces fallback to full `resolveNativeSnapshotFileSet`.
4. **Target admission parity:** On the warm fenced discovery skip, every `FileTarget` is filtered through `discovery.NewPathRules(effectiveOpts).ExcludesFile(rel)` AND repo-local `.eshuignore` (via a shared `discovery` helper) plus generated-content and oversize caps. `DiscoveredPreScanRelPaths` is updated by first removing all `deltaRelativePaths`, then merging only admitted, non-generated, non-oversize `parserPreScanFiles(parserFiles)`, and removing any `impScan.Skips` grown-past-cap files.
5. **Symlink soundness guard:** `HasSymlinks` records whether full discovery admitted any in-repo symlink. If `cache.HasSymlinks == true` or any `FileTarget` is a symlink (`os.Lstat`), snapshot discovery falls back to `resolveNativeSnapshotFileSet`.
6. **`.github/workflows` `O(workflow files)` fast path:** On the warm fenced discovery skip, `WorkflowImageFileMetas` scans only `<repoPath>/.github/workflows` (`os.ReadDir`), applying `isGitHubActionsWorkflowPath`, `PathRules.ExcludesFile`, `symlinkAdmission`, `.eshuignore`/`.gitignore`, `size <= shared.SourceReadCap()`, deterministic sorting, and excluding `narrowedPaths`.
7. **Fenced vs. unfenced file-hash verification:**
   - **Warm fenced fast path (all guards satisfied):** Skip the `O(N)` `os.Stat` loops over unchanged files in `RunImportPreScan` and `RunGoSemanticPreScan`; stat/hash/scan only `changedRelPaths` (+ same-directory `.kt`/`.kts` siblings on Kotlin changes/deletions, + Go Pass 5 on changed Go files or all Go files in packages whose `InterfaceReturnsDigest` changed). If a file in `changedRelPaths` has an identical cached `SHA256`, skip redundant re-parsing while refreshing its `FileStat`.
   - **Unfenced delta or fallback path:** Run `resolveNativeSnapshotFileSet` and verify per-file `(Size, MtimeUnixNano)` against cached stats; on mismatch, compute capped `SHA256` — if the hash matches cached `SHA256`, heal `MtimeUnixNano` in cache without re-parsing; if it differs, re-scan and update the entry.

### Delete-Only Delta Contract (Arbiter Fork 3)

When `repository.Delta && len(repository.FileTargets) == 0`:
- `fileSet` is set to an empty `discovery.RepoFileSet{RepoRoot: fullFileSet.RepoRoot}` (`FileCount = 0`, `len(FileData) = 0`).
- `WorkflowImageFileMetas`, `CODEOWNERS` fallback candidates, `.gitmodules`, and `DeletedRelativePaths` tombstones are preserved.
- On warm cache (`cacheLoaded == true`): evict `deltaDeletedRelativePaths` from `DiscoveredPreScanRelPaths` and per-file maps; if any deleted path is `.kt`/`.kts`, run `RunImportPreScan` to refresh same-directory Kotlin siblings (`0` scans otherwise); rebuild `snapshot.ImportsMap` in memory; advance `cache.HeadCommitSHA = commitSHA` and atomically save.
- On cold cache (`cacheLoaded == false`): do not write an incomplete cache to disk.

---

## 4. Retirement and Deletion Contract

- **Transitional cumulative `fullCommit..newRef` branch in `githost/cumulative_delta.go`:** Retired upstream in `#13402` (`a1ba8f3423`); `githost` now unconditionally diffs `activeCommit..newRef` with `delta_incremental: true` and relies on `gitsatellite.ErrMissingDeltaIncremental` to fail closed if a satellite omits `delta_incremental: true` on a delta generation.
- **`prescancache` Schema v1:** Replaced in place by Schema v2 (`SchemaVersion = 2`). Legacy v1 files on disk miss cleanly on version check and are overwritten atomically on the next snapshot; zero migration script or dual-reader code is retained.
- **No permanent feature flags or dual-mode env vars:** Webhook `Interval: 0`, delete-only empty `fileSet`, and `prescancache` v2 warm fenced discovery skip are unconditional default behavior with automatic fail-closed fallback.

---

## 5. Verification Plan

1. **Unit & regression tests (TDD red-first):**
   - Webhook selector tests in both `collector/repo/git` and `collector/githost` proving 24h-elapsed and `graph_dirty` scopes stay delta on webhooks while `ReindexWatermark` and `RepositoryReindexWatermark` still force full snapshots.
   - `gitsatellite` & `githost` capability tests + fail-closed negative test (missing `delta_incremental: true` aborts stream) + `DeltaChainDepth >= 32` + zero `countRepositoryFiles` walk on delta.
   - Multi-PR chained-delta oracle (`add -> modify -> rename -> delete`, chained renames, delete-only PR, revert-to-full) asserting canonical materialization & fact-view equivalence against cold full index.
   - `prescancache` v2 & `snapshot_native` parity tests covering all 7 soundness guards, Kotlin sibling deletion, mtime-only SHA-256 healing, and `ScopeID` isolation.
2. **20-PR sequential webhook benchmark:**
   - Benchmark comparing cumulative `fullCommit..newRef` + full pre-scan/walk vs. chained `activeCommit..newRef` + incremental `prescancache` v2 across commits `1..20`, proving constant `O(changed)` parse time, pre-scan time, and fact volume with identical canonical/content truth to a cold full index.
3. **Promotion gates:**
   - `cd go && CGO_ENABLED=0 go test -count=1 ./internal/collector/gitsatellite/... ./internal/collector/githost/...`
   - `cd go && go test -race -count=1 ./internal/collector/gitsatellite/... ./internal/collector/githost/... ./internal/collector/repo/discovery/... ./internal/collector/repo/git/...`
   - Independent review (`review-eshu-deep`) + `make verify`.

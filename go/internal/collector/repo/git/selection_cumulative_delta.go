// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/fsmanifest"
	"github.com/eshu-hq/eshu/go/internal/repositoryidentity"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// deltaGrowthValveRatio is the cumulative-delta growth valve (#8780): a delta
// whose touched paths reach this fraction of the union base's files takes a
// full snapshot instead (delta_exceeds_base_half). It is the #7926 half rule.
// The prove-the-theory shim measured the p95 touched/base ratio at 0.126 on
// the four busiest repositories even with a 72 h old base
// (#8780), so the valve is a bound,
// not a tuning knob, and stays a constant.
const deltaGrowthValveRatio = 0.5

// deltaTouchedRatioOutcomeDelta labels a touched-ratio sample whose
// cumulative delta was used; a valve sample carries
// deltaFallbackDeltaExceedsBaseHalf. The two values are the closed outcome
// set of eshu_dp_collector_delta_touched_ratio.
const deltaTouchedRatioOutcomeDelta = "delta"

// cumulativeGitDelta diffs an incremental delta for the sync at newRef
// (activeCommit..newRef) so each PR merge only parses files touched since the
// active generation, while enforcing the 50% cumulative growth valve via a
// metadata-only diff of fullCommit..newRef against baseFiles.
func cumulativeGitDelta(
	ctx context.Context,
	config RepoSyncConfig,
	repoPath string,
	token string,
	activeCommit string,
	fullCommit string,
	newRef string,
) (GitSyncDelta, string, error) {
	delta, err := gitDiffDelta(ctx, config, repoPath, token, activeCommit, newRef)
	if err != nil {
		return GitSyncDelta{}, "", err
	}
	if delta.IsEmpty() {
		return delta, "", nil
	}
	cumulativeTouched := len(delta.ChangedFileTargets) + len(delta.DeletedRelativePaths)
	if activeCommit != fullCommit {
		cumulativeTouched, err = gitDiffNameOnlyCount(ctx, config, repoPath, token, fullCommit, newRef)
		if err != nil {
			return GitSyncDelta{}, "", err
		}
	}
	if cumulativeTouched == 0 {
		return delta, "", nil
	}
	baseFiles, err := gitTreeFileCount(ctx, config, repoPath, token, fullCommit)
	if err != nil {
		return GitSyncDelta{}, "", err
	}
	delta.BaseTouchedRatio = float64(cumulativeTouched) / float64(max(baseFiles, 1))
	if float64(cumulativeTouched) >= deltaGrowthValveRatio*float64(baseFiles) {
		return GitSyncDelta{BaseTouchedRatio: delta.BaseTouchedRatio}, deltaFallbackDeltaExceedsBaseHalf, nil
	}
	return delta, "", nil
}

// gitDiffNameOnlyCount counts paths changed between oldRef and newRef using a
// metadata-only git diff --name-only -z invocation for the 50% cumulative valve.
func gitDiffNameOnlyCount(ctx context.Context, config RepoSyncConfig, repoPath, token, oldRef, newRef string) (int, error) {
	output, err := gitRun(ctx, repoPath, config, token, "diff", "--name-only", "-z", oldRef, newRef)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, p := range strings.Split(output, "\x00") {
		if normalizeGitDeltaRelativePath(p) != "" {
			count++
		}
	}
	return count, nil
}

// gitTreeFileCount counts the tracked paths of commit's tree, the same raw,
// pre-discovery path set the cumulative diff reports, so the valve compares
// like with like (the #8780 shim counted files the same way).
func gitTreeFileCount(ctx context.Context, config RepoSyncConfig, repoPath, token, commit string) (int, error) {
	output, err := gitRun(ctx, repoPath, config, token, "ls-tree", "-r", "--name-only", "-z", commit)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, path := range strings.Split(output, "\x00") {
		if path != "" {
			count++
		}
	}
	return count, nil
}

// syncBaselineFromState builds the delta-sync baseline from a reconcile
// decision's FullReconcileState read in the same cycle (#8780), so the sweep
// path issues no second baseline statement. The state's active generation
// comes through the ingestion_scopes pointer (status 'active') rather than
// the activated_at predicate the standalone read and the #7319 fence share.
// Ack sets both in one transaction, and if they ever disagreed the fence
// would refuse the delta at preflight or Ack, so a stale fence commit cannot
// activate.
func syncBaselineFromState(state scope.FullReconcileState) scope.DeltaSyncBaseline {
	return scope.DeltaSyncBaseline{
		ActiveCommitSHA:              state.ActiveCommitSHA,
		ActiveIsDelta:                state.ActiveIsDelta,
		NewestActivatedFullCommitSHA: state.LastProjectedFullCommitSHA,
	}
}

// deltaSyncLog is the delta part of the git sync log events (#8780): the
// fence commit, the union-base commit, the cumulative set sizes, and whether
// the active generation the delta was diffed over is itself a delta. Commit
// SHAs ride only on logs, never on metric labels.
type deltaSyncLog struct {
	BaselineCommitSHA  string
	UnionBaseCommitSHA string
	ChangedCount       int
	DeletedCount       int
	ActiveIsDelta      bool
}

// withDelta returns e describing delta, diffed over an active generation
// that is a delta when activeIsDelta is true.
func (e gitSyncLogEvent) withDelta(delta GitSyncDelta, activeIsDelta bool) gitSyncLogEvent {
	e.Delta = deltaSyncLog{
		BaselineCommitSHA:  delta.BaselineCommitSHA,
		UnionBaseCommitSHA: delta.UnionBaseCommitSHA,
		ChangedCount:       len(delta.ChangedFileTargets),
		DeletedCount:       len(delta.DeletedRelativePaths),
		ActiveIsDelta:      activeIsDelta,
	}
	return e
}

func (d deltaSyncLog) attrs() []any {
	return []any{
		slog.String("delta_baseline_commit_sha", d.BaselineCommitSHA),
		slog.String("delta_union_base_commit_sha", d.UnionBaseCommitSHA),
		slog.Int("delta_changed_count", d.ChangedCount),
		slog.Int("delta_deleted_count", d.DeletedCount),
		slog.Bool("active_is_delta", d.ActiveIsDelta),
	}
}

// applySelectedDelta marks repository as a delta selection carrying delta's
// changed targets, deleted paths, fence commit, and union base.
func applySelectedDelta(repository *SelectedRepository, delta GitSyncDelta) {
	repository.Delta = true
	repository.DeltaIncremental = true
	repository.FileTargets = sortUniquePathStrings(append(repository.FileTargets, delta.ChangedFileTargets...))
	repository.DeletedRelativePaths = sortUniquePathStrings(delta.DeletedRelativePaths)
	repository.DeltaBaselineCommitSHA = delta.BaselineCommitSHA
	repository.DeltaUnionBaseCommitSHA = delta.UnionBaseCommitSHA
}

type cleanGitDeltaResult struct {
	handled         bool
	forceFull       bool
	fallbackReason  string
	selectedPath    string
	delta           GitSyncDelta
	copyCommit      string
	changed         bool
	pendingManifest *fsmanifest.RepoManifest
}

func filesystemBaselineMatchesHead(
	ctx context.Context,
	config RepoSyncConfig,
	selectedPath string,
	headSHA string,
	resolver DeltaBaselineResolver,
) bool {
	if resolver == nil {
		return true
	}
	scopeID := filesystemScopeID(config, selectedPath)
	if scopeID == "" {
		return false
	}
	base, err := resolver.DeltaSyncBaseline(ctx, scopeID)
	if err != nil {
		return false
	}
	return strings.TrimSpace(base.ActiveCommitSHA) == headSHA
}

func resolveCleanGitDeltaBaseline(
	ctx context.Context,
	config RepoSyncConfig,
	sourceRoot string,
	selectedPath string,
	headSHA string,
	prior fsmanifest.RepoManifest,
	opts filesystemSyncOptions,
) (diffBase, baselineCommit, unionBaseCommit string, fallback cleanGitDeltaResult) {
	diffBase = prior.HeadCommitSHA
	if opts.BaselineResolver == nil {
		return diffBase, "", "", cleanGitDeltaResult{}
	}
	scopeID := filesystemScopeID(config, selectedPath)
	if scopeID == "" {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_scope_unknown"}
	}
	base, err := opts.BaselineResolver.DeltaSyncBaseline(ctx, scopeID)
	if err != nil {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_lookup_failed"}
	}
	active := strings.TrimSpace(base.ActiveCommitSHA)
	full := strings.TrimSpace(base.NewestActivatedFullCommitSHA)
	if active != prior.HeadCommitSHA {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_head_mismatch"}
	}
	if full == "" || !isGitCommitReachable(ctx, config, sourceRoot, "", full) {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_full_missing"}
	}
	if depthResolver, ok := opts.BaselineResolver.(DeltaChainDepthResolver); ok && base.ActiveIsDelta {
		depth, depthErr := depthResolver.DeltaChainDepth(ctx, scopeID)
		if depthErr != nil || depth >= maxDeltaChainDepth {
			return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: deltaFallbackDeltaChainDepthExceeded}
		}
	}
	if _, reason, diffErr := cumulativeGitDelta(ctx, config, sourceRoot, "", active, full, headSHA); diffErr != nil {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_diff_failed"}
	} else if reason != "" {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: reason}
	}
	return active, active, full, cleanGitDeltaResult{}
}

func classifyCleanGitDeltaEntries(
	ctx context.Context,
	sourceRoot string,
	prior fsmanifest.RepoManifest,
	rawDelta GitSyncDelta,
) (changedRels, deletedRels []string, fallback cleanGitDeltaResult) {
	ignoreCaches := newCollectorIgnoreCaches()
	ignoreCaches.tracked = &collectorTrackedResolver{
		resolve:   func(gitRoot string) (map[string]struct{}, bool) { return gitTrackedFiles(ctx, gitRoot) },
		walkRoot:  sourceRoot,
		ctx:       ctx,
		rootByDir: make(map[string]string),
		setByRoot: make(map[string]map[string]struct{}),
	}
	deletedSet := make(map[string]struct{})
	for _, absTarget := range rawDelta.ChangedFileTargets {
		rel, relErr := filepath.Rel(sourceRoot, absTarget)
		if relErr != nil {
			continue
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		info, statErr := os.Lstat(absTarget)
		if statErr != nil {
			if !errors.Is(statErr, os.ErrNotExist) {
				return nil, nil, cleanGitDeltaResult{forceFull: true, fallbackReason: "lstat_error"}
			}
			if _, existed := prior.Files[rel]; existed {
				deletedSet[rel] = struct{}{}
			}
			continue
		}
		if !info.Mode().IsRegular() || hasUnpreservedHiddenAncestor(rel) ||
			shouldSkipFilesystemEntry(sourceRoot, absTarget, rel, filepath.Base(absTarget), false, ignoreCaches) {
			if _, existed := prior.Files[rel]; existed {
				deletedSet[rel] = struct{}{}
			}
			continue
		}
		changedRels = append(changedRels, rel)
	}
	for _, rel := range rawDelta.DeletedRelativePaths {
		if _, existed := prior.Files[rel]; existed {
			deletedSet[rel] = struct{}{}
		}
	}
	sort.Strings(changedRels)
	deletedRels = make([]string, 0, len(deletedSet))
	for rel := range deletedSet {
		deletedRels = append(deletedRels, rel)
	}
	sort.Strings(deletedRels)
	return changedRels, deletedRels, cleanGitDeltaResult{}
}

func tryCleanGitFilesystemDelta(
	ctx context.Context,
	config RepoSyncConfig,
	sourceRoot string,
	targetPath string,
	selectedPath string,
	headSHA string,
	prior fsmanifest.RepoManifest,
	opts filesystemSyncOptions,
) (cleanGitDeltaResult, error) {
	if !isGitCommitReachable(ctx, config, sourceRoot, "", prior.HeadCommitSHA) {
		return cleanGitDeltaResult{}, nil
	}
	diffBase, baselineCommit, unionBaseCommit, fallback := resolveCleanGitDeltaBaseline(
		ctx, config, sourceRoot, selectedPath, headSHA, prior, opts,
	)
	if fallback.forceFull {
		return fallback, nil
	}

	rawDelta, err := gitDiffDelta(ctx, config, sourceRoot, "", diffBase, headSHA)
	if err != nil {
		return cleanGitDeltaResult{}, nil
	}
	changedRels, deletedRels, classifyFallback := classifyCleanGitDeltaEntries(ctx, sourceRoot, prior, rawDelta)
	if classifyFallback.forceFull {
		return classifyFallback, nil
	}

	if baselineCommit == "" && len(prior.Files) > 0 &&
		float64(len(changedRels)+len(deletedRels)) >= fsmanifest.FallbackTouchRatio*float64(len(prior.Files)) {
		return cleanGitDeltaResult{forceFull: true, fallbackReason: "delta_exceeds_base_half"}, nil
	}

	nextManifest := prior
	nextManifest.Files = maps.Clone(prior.Files)
	nextManifest.HeadCommitSHA = headSHA
	if len(changedRels) == 0 && len(deletedRels) == 0 {
		if gitCleanWorktreeCommitSHAFn(ctx, sourceRoot) != headSHA {
			return cleanGitDeltaResult{}, nil
		}
		return cleanGitDeltaResult{handled: true, pendingManifest: &nextManifest}, nil
	}

	if !config.FilesystemDirect {
		if err := fsmanifest.MarkManagedCopyDirty(config.ReposDir, prior.RepoID); err != nil {
			return cleanGitDeltaResult{}, err
		}
		if err := copyIncrementalRepositoryFiles(sourceRoot, targetPath, changedRels); err != nil {
			return cleanGitDeltaResult{forceFull: true, fallbackReason: "incremental_copy_failed"}, nil
		}
		if err := removeDeletedManagedFiles(targetPath, deletedRels); err != nil {
			return cleanGitDeltaResult{}, err
		}
	}
	for _, rel := range deletedRels {
		delete(nextManifest.Files, rel)
	}
	hashRoot := targetPath
	if config.FilesystemDirect {
		hashRoot = sourceRoot
	}
	for _, rel := range changedRels {
		absPath := filepath.Join(hashRoot, filepath.FromSlash(rel))
		info, statErr := os.Lstat(absPath)
		digest, hashErr := fsmanifest.HashFileSHA256(absPath)
		if statErr != nil || hashErr != nil {
			return cleanGitDeltaResult{forceFull: true, fallbackReason: "post_copy_stat_hash_failed"}, nil
		}
		nextManifest.Files[rel] = fsmanifest.FileEntry{
			Size: info.Size(), MtimeUnixNano: info.ModTime().UnixNano(), SHA256: digest,
		}
	}

	if gitCleanWorktreeCommitSHAFn(ctx, sourceRoot) != headSHA {
		return cleanGitDeltaResult{forceFull: true, fallbackReason: "post_copy_worktree_mutated"}, nil
	}
	copyCommit := ""
	if !config.FilesystemDirect && baselineCommit != "" {
		copyCommit = headSHA
	}
	return cleanGitDeltaResult{
		handled:      true,
		selectedPath: selectedPath,
		delta: GitSyncDelta{
			ChangedFileTargets:   canonicalTargetsUnder(selectedPath, changedRels),
			DeletedRelativePaths: deletedRels,
			BaselineCommitSHA:    baselineCommit,
			UnionBaseCommitSHA:   unionBaseCommit,
		},
		copyCommit:      copyCommit,
		changed:         true,
		pendingManifest: &nextManifest,
	}, nil
}

func filesystemScopeID(config RepoSyncConfig, selectedPath string) string {
	canonical := canonicalLocalPath(selectedPath)
	remoteURL := ""
	if strings.TrimSpace(config.GithubOrg) != "" {
		remoteURL = repoRemoteURL(config, filepath.Base(canonical))
	}
	metadata, err := repositoryidentity.MetadataFor(filepath.Base(canonical), canonical, remoteURL)
	if err != nil {
		return ""
	}
	return buildScope(metadata, "").ScopeID
}

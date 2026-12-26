// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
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
	repository.FileTargets = sortUniquePathStrings(append(repository.FileTargets, delta.ChangedFileTargets...))
	repository.DeletedRelativePaths = sortUniquePathStrings(delta.DeletedRelativePaths)
	repository.DeltaBaselineCommitSHA = delta.BaselineCommitSHA
	repository.DeltaUnionBaseCommitSHA = delta.UnionBaseCommitSHA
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
) (handled bool, _ string, _ GitSyncDelta, _ string, _ bool, _ error) {
	if !isGitCommitReachable(ctx, config, sourceRoot, "", prior.HeadCommitSHA) {
		return false, "", GitSyncDelta{}, "", false, nil
	}
	diffBase := prior.HeadCommitSHA
	var baselineCommit, unionBaseCommit string
	if opts.BaselineResolver != nil {
		scopeID := filesystemScopeID(config, selectedPath)
		if scopeID != "" {
			if base, err := opts.BaselineResolver.DeltaSyncBaseline(ctx, scopeID); err == nil {
				active := strings.TrimSpace(base.ActiveCommitSHA)
				full := strings.TrimSpace(base.NewestActivatedFullCommitSHA)
				if active != "" && full != "" && active != headSHA &&
					isGitCommitReachable(ctx, config, sourceRoot, "", active) &&
					isGitCommitReachable(ctx, config, sourceRoot, "", full) {
					if depthResolver, ok := opts.BaselineResolver.(DeltaChainDepthResolver); ok && base.ActiveIsDelta {
						depth, depthErr := depthResolver.DeltaChainDepth(ctx, scopeID)
						if depthErr != nil || depth >= maxDeltaChainDepth {
							return false, "", GitSyncDelta{}, "", false, nil
						}
					}
					if _, reason, diffErr := cumulativeGitDelta(ctx, config, sourceRoot, "", active, full, headSHA); diffErr == nil && reason == "" {
						diffBase, baselineCommit, unionBaseCommit = active, active, full
					} else if reason != "" {
						return false, "", GitSyncDelta{}, "", false, nil
					}
				}
			}
		}
	}

	rawDelta, err := gitDiffDelta(ctx, config, sourceRoot, "", diffBase, headSHA)
	if err != nil {
		return false, "", GitSyncDelta{}, "", false, nil
	}
	ignoreCaches := newCollectorIgnoreCaches()
	ignoreCaches.tracked = &collectorTrackedResolver{
		resolve:   func(gitRoot string) (map[string]struct{}, bool) { return gitTrackedFiles(ctx, gitRoot) },
		walkRoot:  sourceRoot,
		ctx:       ctx,
		rootByDir: make(map[string]string),
		setByRoot: make(map[string]map[string]struct{}),
	}
	var changedRels []string
	deletedSet := make(map[string]struct{})
	for _, absTarget := range rawDelta.ChangedFileTargets {
		rel, relErr := filepath.Rel(sourceRoot, absTarget)
		if relErr != nil {
			continue
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		info, statErr := os.Lstat(absTarget)
		if statErr != nil || !info.Mode().IsRegular() || hasUnpreservedHiddenAncestor(rel) ||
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
	deletedRels := make([]string, 0, len(deletedSet))
	for rel := range deletedSet {
		deletedRels = append(deletedRels, rel)
	}
	sort.Strings(deletedRels)

	if baselineCommit == "" && len(prior.Files) > 0 &&
		float64(len(changedRels)+len(deletedRels)) >= fsmanifest.FallbackTouchRatio*float64(len(prior.Files)) {
		return false, "", GitSyncDelta{}, "", false, nil
	}

	nextManifest := prior
	nextManifest.Files = maps.Clone(prior.Files)
	nextManifest.HeadCommitSHA = headSHA
	if len(changedRels) == 0 && len(deletedRels) == 0 {
		if err := fsmanifest.SaveRepoManifest(config.ReposDir, nextManifest); err != nil {
			return true, "", GitSyncDelta{}, "", false, err
		}
		return true, "", GitSyncDelta{}, "", false, nil
	}

	if !config.FilesystemDirect {
		if err := copyIncrementalRepositoryFiles(sourceRoot, targetPath, changedRels); err != nil {
			return false, "", GitSyncDelta{}, "", false, nil
		}
		if err := removeDeletedManagedFiles(targetPath, deletedRels); err != nil {
			return true, "", GitSyncDelta{}, "", false, err
		}
	}
	for _, rel := range deletedRels {
		delete(nextManifest.Files, rel)
	}
	for _, rel := range changedRels {
		absPath := filepath.Join(sourceRoot, filepath.FromSlash(rel))
		info, statErr := os.Lstat(absPath)
		digest, hashErr := fsmanifest.HashFileSHA256(absPath)
		if statErr != nil || hashErr != nil {
			return false, "", GitSyncDelta{}, "", false, nil
		}
		nextManifest.Files[rel] = fsmanifest.FileEntry{
			Size: info.Size(), MtimeUnixNano: info.ModTime().UnixNano(), SHA256: digest,
		}
	}

	copyCommit := ""
	if gitCleanWorktreeCommitSHAFn(ctx, sourceRoot) == headSHA {
		if !config.FilesystemDirect {
			copyCommit = headSHA
		}
	} else {
		nextManifest.HeadCommitSHA = ""
		baselineCommit = ""
		unionBaseCommit = ""
	}
	if err := fsmanifest.SaveRepoManifest(config.ReposDir, nextManifest); err != nil {
		return true, "", GitSyncDelta{}, "", false, err
	}
	return true, selectedPath, GitSyncDelta{
		ChangedFileTargets:   canonicalTargetsUnder(selectedPath, changedRels),
		DeletedRelativePaths: deletedRels,
		BaselineCommitSHA:    baselineCommit,
		UnionBaseCommitSHA:   unionBaseCommit,
	}, copyCommit, true, nil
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

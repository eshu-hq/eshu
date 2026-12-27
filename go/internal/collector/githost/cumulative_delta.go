// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"log/slog"
	"strings"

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
	DeltaIncremental   bool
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
		DeltaIncremental:   !delta.IsEmpty(),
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
		slog.Bool("delta_incremental", d.DeltaIncremental),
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

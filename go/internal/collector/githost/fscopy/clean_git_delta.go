// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fscopy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"

	fsmanifest "github.com/eshu-hq/eshu/go/internal/collector/discovery/manifest"
)

const (
	maxDeltaChainDepth        = 32
	deltaFallbackChainDepth   = "delta_chain_depth_exceeded"
	deltaFallbackExceedsHalf  = "delta_exceeds_base_half"
	deltaGrowthValveThreshold = 0.5
)

type cleanGitDeltaResult struct {
	handled         bool
	forceFull       bool
	fallbackReason  string
	selectedPath    string
	delta           Delta
	copyCommit      string
	changed         bool
	pendingManifest *fsmanifest.RepoManifest
}

func baselineMatchesHead(
	ctx context.Context,
	selectedPath string,
	headSHA string,
	resolve func(context.Context, string) (BaselineState, bool, error),
) bool {
	if resolve == nil {
		return true
	}
	state, ok, err := resolve(ctx, selectedPath)
	if err != nil || !ok {
		return false
	}
	return strings.TrimSpace(state.ActiveCommitSHA) == headSHA
}

func resolveCleanGitBaseline(
	ctx context.Context,
	sourceRoot string,
	selectedPath string,
	headSHA string,
	prior fsmanifest.RepoManifest,
	opts SyncOptions,
) (diffBase, baselineCommit, unionBaseCommit string, fallback cleanGitDeltaResult) {
	diffBase = prior.HeadCommitSHA
	if opts.ResolveBaseline == nil {
		return diffBase, "", "", cleanGitDeltaResult{}
	}
	state, ok, err := opts.ResolveBaseline(ctx, selectedPath)
	if err != nil {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_lookup_failed"}
	}
	if !ok {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_scope_unknown"}
	}
	active := strings.TrimSpace(state.ActiveCommitSHA)
	full := strings.TrimSpace(state.NewestActivatedFullCommitSHA)
	if active != prior.HeadCommitSHA {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_head_mismatch"}
	}
	if full == "" || !isGitCommitReachable(ctx, sourceRoot, full) {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_full_missing"}
	}
	if state.ActiveIsDelta && state.HasChainDepth {
		if state.ChainDepthErr != nil || state.ChainDepth >= maxDeltaChainDepth {
			return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: deltaFallbackChainDepth}
		}
	}
	cumulativeTouched, err := gitDiffNameOnlyCount(ctx, sourceRoot, full, headSHA)
	if err != nil {
		return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_diff_failed"}
	}
	if cumulativeTouched > 0 {
		baseFiles, err := gitTreeFileCount(ctx, sourceRoot, full)
		if err != nil {
			return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: "baseline_diff_failed"}
		}
		if float64(cumulativeTouched) >= deltaGrowthValveThreshold*float64(baseFiles) {
			return "", "", "", cleanGitDeltaResult{forceFull: true, fallbackReason: deltaFallbackExceedsHalf}
		}
	}
	return active, active, full, cleanGitDeltaResult{}
}

func tryCleanGitDelta(
	ctx context.Context,
	config SyncConfig,
	sourceRoot string,
	targetPath string,
	selectedPath string,
	headSHA string,
	prior fsmanifest.RepoManifest,
	opts SyncOptions,
) (cleanGitDeltaResult, error) {
	if !isGitCommitReachable(ctx, sourceRoot, prior.HeadCommitSHA) {
		return cleanGitDeltaResult{}, nil
	}
	diffBase, baselineCommit, unionBaseCommit, fallback := resolveCleanGitBaseline(
		ctx, sourceRoot, selectedPath, headSHA, prior, opts,
	)
	if fallback.forceFull {
		return fallback, nil
	}

	rawChanged, rawDeleted, err := gitDiffRawDelta(ctx, sourceRoot, diffBase, headSHA)
	if err != nil {
		return cleanGitDeltaResult{}, nil
	}
	changedRels, deletedRels, classifyFallback := classifyCleanGitEntries(ctx, sourceRoot, prior, rawChanged, rawDeleted)
	if classifyFallback.forceFull {
		return classifyFallback, nil
	}

	if baselineCommit == "" && len(prior.Files) > 0 &&
		float64(len(changedRels)+len(deletedRels)) >= fsmanifest.FallbackTouchRatio*float64(len(prior.Files)) {
		return cleanGitDeltaResult{forceFull: true, fallbackReason: deltaFallbackExceedsHalf}, nil
	}

	nextManifest := prior
	nextManifest.Files = maps.Clone(prior.Files)
	nextManifest.HeadCommitSHA = headSHA
	if len(changedRels) == 0 && len(deletedRels) == 0 {
		if CleanWorktreeCommitSHA(ctx, sourceRoot) != headSHA {
			return cleanGitDeltaResult{}, nil
		}
		return cleanGitDeltaResult{handled: true, pendingManifest: &nextManifest}, nil
	}

	if !config.FilesystemDirect {
		if err := fsmanifest.MarkManagedCopyDirty(config.ReposDir, prior.RepoID); err != nil {
			return cleanGitDeltaResult{}, fmt.Errorf("mark managed copy dirty for %q: %w", prior.RepoID, err)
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

	if CleanWorktreeCommitSHA(ctx, sourceRoot) != headSHA {
		return cleanGitDeltaResult{forceFull: true, fallbackReason: "post_copy_worktree_mutated"}, nil
	}
	copyCommit := ""
	if !config.FilesystemDirect && baselineCommit != "" {
		copyCommit = headSHA
	}
	return cleanGitDeltaResult{
		handled:      true,
		selectedPath: selectedPath,
		delta: Delta{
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

func classifyCleanGitEntries(
	ctx context.Context,
	sourceRoot string,
	prior fsmanifest.RepoManifest,
	rawChanged []string,
	rawDeleted []string,
) (changedRels, deletedRels []string, fallback cleanGitDeltaResult) {
	ignoreCaches := newCollectorIgnoreCaches()
	ignoreCaches.tracked = &collectorTrackedResolver{
		resolve:   func(gitRoot string) (map[string]struct{}, bool) { return GitTrackedFiles(ctx, gitRoot) },
		walkRoot:  sourceRoot,
		ctx:       ctx,
		rootByDir: make(map[string]string),
		setByRoot: make(map[string]map[string]struct{}),
	}
	deletedSet := make(map[string]struct{})
	for _, rel := range rawChanged {
		absTarget := filepath.Join(sourceRoot, filepath.FromSlash(rel))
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
	for _, rel := range rawDeleted {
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

func hasGitSubmodules(ctx context.Context, sourceRoot string) bool {
	output, err := NewGitCommand(ctx, "-C", sourceRoot, "ls-files", "--stage", "-z").Output()
	if err != nil {
		return true
	}
	for _, entry := range bytes.Split(output, []byte{0}) {
		if bytes.HasPrefix(entry, []byte("160000 ")) {
			return true
		}
	}
	return false
}

func computeGitIgnoreDigest(ctx context.Context, sourceRoot string) (string, bool) {
	output, err := NewGitCommand(
		ctx, "-C", sourceRoot, "ls-files", "-z",
		"--cached", "--others", "--exclude-standard",
		"--", ".gitignore", ":(glob)**/.gitignore", ".eshuignore", ":(glob)**/.eshuignore",
	).Output()
	if err != nil {
		return "", false
	}
	ignoreFiles := make(map[string][]byte)
	for _, raw := range bytes.Split(output, []byte{0}) {
		rel := filepath.ToSlash(filepath.Clean(string(raw)))
		if rel == "" || rel == "." || strings.HasPrefix(rel, ".git/") || hasUnpreservedHiddenAncestor(rel) {
			continue
		}
		fullPath := filepath.Join(sourceRoot, filepath.FromSlash(rel))
		info, statErr := os.Lstat(fullPath)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		data, readErr := os.ReadFile(fullPath) // #nosec G304 -- internal ignore-control file under repo root
		if readErr != nil {
			return "", false
		}
		ignoreFiles[rel] = data
	}
	return fsmanifest.ComputeIgnoreDigest(ignoreFiles), true
}

func hasUnpreservedHiddenAncestor(rel string) bool {
	dir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel)))
	if dir == "." || dir == "" {
		return false
	}
	current := ""
	for _, part := range strings.Split(dir, "/") {
		if current == "" {
			current = part
		} else {
			current += "/" + part
		}
		if strings.HasPrefix(part, ".") && !PreserveHiddenPath(current) {
			return true
		}
	}
	return false
}

func isGitCommitReachable(ctx context.Context, sourceRoot, sha string) bool {
	if strings.TrimSpace(sha) == "" {
		return false
	}
	return NewGitCommand(ctx, "-C", sourceRoot, "cat-file", "-e", sha+"^{commit}").Run() == nil
}

func gitDiffNameOnlyCount(ctx context.Context, sourceRoot, oldRef, newRef string) (int, error) {
	output, err := NewGitCommand(ctx, "-C", sourceRoot, "diff", "--name-only", "-z", oldRef, newRef).Output()
	if err != nil {
		return 0, fmt.Errorf("git diff --name-only %s..%s: %w", oldRef, newRef, err)
	}
	count := 0
	for _, raw := range bytes.Split(output, []byte{0}) {
		if normalizeDeltaRelPath(string(raw)) != "" {
			count++
		}
	}
	return count, nil
}

func gitTreeFileCount(ctx context.Context, sourceRoot, commit string) (int, error) {
	output, err := NewGitCommand(ctx, "-C", sourceRoot, "ls-tree", "-r", "--name-only", "-z", commit).Output()
	if err != nil {
		return 0, fmt.Errorf("git ls-tree %s: %w", commit, err)
	}
	count := 0
	for _, raw := range bytes.Split(output, []byte{0}) {
		if len(raw) > 0 {
			count++
		}
	}
	return count, nil
}

func gitDiffRawDelta(ctx context.Context, sourceRoot, oldRef, newRef string) ([]string, []string, error) {
	output, err := NewGitCommand(ctx, "-C", sourceRoot, "diff", "--name-status", "-z", oldRef, newRef).Output()
	if err != nil {
		return nil, nil, fmt.Errorf("git diff --name-status %s..%s: %w", oldRef, newRef, err)
	}
	tokens := strings.Split(string(output), "\x00")
	var changed, deleted []string
	for i := 0; i < len(tokens); {
		status := tokens[i]
		i++
		if status == "" {
			continue
		}
		switch status[0] {
		case 'R', 'C':
			if i+1 >= len(tokens) {
				break
			}
			oldRel, newRel := normalizeDeltaRelPath(tokens[i]), normalizeDeltaRelPath(tokens[i+1])
			i += 2
			if status[0] == 'R' && oldRel != "" && oldRel != newRel {
				deleted = append(deleted, oldRel)
			}
			if newRel != "" {
				changed = append(changed, newRel)
			}
		case 'D':
			if i >= len(tokens) {
				break
			}
			if rel := normalizeDeltaRelPath(tokens[i]); rel != "" {
				deleted = append(deleted, rel)
			}
			i++
		default:
			if i >= len(tokens) {
				break
			}
			if rel := normalizeDeltaRelPath(tokens[i]); rel != "" {
				changed = append(changed, rel)
			}
			i++
		}
	}
	return sortUniqueStrings(changed), sortUniqueStrings(deleted), nil
}

func normalizeDeltaRelPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.ToSlash(filepath.Clean(trimmed))
	if cleaned == "." || strings.HasPrefix(cleaned, "../") || cleaned == ".." {
		return ""
	}
	return cleaned
}

func sortUniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	sort.Strings(values)
	out := values[:0]
	for _, v := range values {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return out
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fscopy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	fsmanifest "github.com/eshu-hq/eshu/go/internal/collector/discovery/manifest"
)

// Delta describes an incremental filesystem repository change set.
type Delta struct {
	ChangedFileTargets   []string
	DeletedRelativePaths []string
	BaselineCommitSHA    string
	UnionBaseCommitSHA   string
}

// IsEmpty reports whether d carries neither changed targets nor deleted paths.
func (d Delta) IsEmpty() bool {
	return len(d.ChangedFileTargets) == 0 && len(d.DeletedRelativePaths) == 0
}

// BaselineState reports durable scope baseline state for clean-git filesystem deltas.
type BaselineState struct {
	ActiveCommitSHA              string
	NewestActivatedFullCommitSHA string
	ActiveIsDelta                bool
	ChainDepth                   int
	ChainDepthErr                error
	HasChainDepth                bool
}

// SyncOptions configures optional incremental baseline resolution and logging.
type SyncOptions struct {
	AllDiscoveredRepoIDs []string
	ResolveBaseline      func(ctx context.Context, selectedPath string) (BaselineState, bool, error)
	Logger               *slog.Logger
}

// SyncRepositories materializes changed filesystem repositories
// using per-repo stat-first manifests, FD-pinned incremental copies, dirty
// crash markers, and clean-git fast-path deltas. Callers MUST persist
// PendingManifestByRepoPath via fsmanifest.SaveRepoManifest only after the
// corresponding generation commits durably.
func SyncRepositories(
	ctx context.Context,
	config SyncConfig,
	repositoryIDs []string,
	opts SyncOptions,
) (SyncSelection, error) {
	if strings.TrimSpace(config.FilesystemRoot) == "" {
		return SyncSelection{}, fmt.Errorf("filesystem source mode requires ESHU_FILESYSTEM_ROOT")
	}
	if err := os.MkdirAll(config.ReposDir, 0o750); err != nil { // #nosec G301 -- internal repos workspace directory
		return SyncSelection{}, fmt.Errorf("create repos dir %q: %w", config.ReposDir, err)
	}

	allDiscovered := opts.AllDiscoveredRepoIDs
	if len(allDiscovered) == 0 {
		allDiscovered = repositoryIDs
	}

	corpusChanged := config.ForceReindex
	if config.RepoShardIndex == 0 {
		discoveredChanged, err := fsmanifest.UpdateDiscoveredReposDigest(
			config.ReposDir, config.FilesystemRoot, allDiscovered, config.ForceReindex,
		)
		if err != nil {
			return SyncSelection{}, fmt.Errorf("update discovered repos digest: %w", err)
		}
		corpusChanged = corpusChanged || discoveredChanged
	}

	if !config.FilesystemDirect {
		if config.ForceReindex {
			if err := CleanManagedWorkspace(config.ReposDir); err != nil {
				return SyncSelection{}, err
			}
		} else {
			removedStale, err := fsmanifest.RemoveStaleRepoDirs(
				config.ReposDir, activeManagedCheckoutNames(config, allDiscovered),
			)
			if err != nil {
				return SyncSelection{}, fmt.Errorf("remove stale managed repo dirs: %w", err)
			}
			corpusChanged = corpusChanged || removedStale
		}
	}

	selectedPaths := make([]string, 0, len(repositoryIDs))
	deltaByRepoPath := make(map[string]Delta)
	copyBoundCommits := make(map[string]string, len(repositoryIDs))
	pendingManifestByRepoPath := make(map[string]fsmanifest.RepoManifest, len(repositoryIDs))
	unchangedManifests := make([]fsmanifest.RepoManifest, 0, len(repositoryIDs))

	for _, repoID := range repositoryIDs {
		if err := ctx.Err(); err != nil {
			return SyncSelection{}, fmt.Errorf("sync filesystem repositories canceled: %w", err)
		}
		res, err := syncOneRepository(ctx, config, repoID, opts)
		if err != nil {
			return SyncSelection{}, err
		}
		if !res.changed {
			if res.pendingManifest != nil {
				unchangedManifests = append(unchangedManifests, *res.pendingManifest)
			}
			continue
		}
		corpusChanged = true
		selectedPaths = append(selectedPaths, res.selectedPath)
		canonicalSelected := CanonicalLocalPath(res.selectedPath)
		if res.pendingManifest != nil {
			pendingManifestByRepoPath[canonicalSelected] = *res.pendingManifest
		}
		if !res.delta.IsEmpty() {
			deltaByRepoPath[canonicalSelected] = res.delta
		}
		if res.copyCommit != "" {
			copyBoundCommits[canonicalSelected] = res.copyCommit
		}
	}

	for _, manifest := range unchangedManifests {
		if err := fsmanifest.SaveRepoManifest(config.ReposDir, manifest); err != nil {
			return SyncSelection{}, fmt.Errorf("save unchanged repo manifest %q: %w", manifest.RepoID, err)
		}
	}

	_ = fsmanifest.RemoveLegacyFixtureManifest(config.ReposDir)
	return SyncSelection{
		SelectedRepoPaths:         selectedPaths,
		DeltaByRepoPath:           deltaByRepoPath,
		SourceCommitSHAByRepoPath: copyBoundCommits,
		PendingManifestByRepoPath: pendingManifestByRepoPath,
		CorpusChanged:             corpusChanged,
	}, nil
}

type repoSyncResult struct {
	selectedPath    string
	delta           Delta
	copyCommit      string
	changed         bool
	pendingManifest *fsmanifest.RepoManifest
}

func syncOneRepository(
	ctx context.Context,
	config SyncConfig,
	repoID string,
	opts SyncOptions,
) (repoSyncResult, error) {
	sourcePath, targetPath, err := RepoPaths(config, repoID)
	if err != nil {
		return repoSyncResult{}, err
	}
	sourceRoot := CanonicalLocalPath(sourcePath)
	selectedPath := targetPath
	if config.FilesystemDirect {
		selectedPath = sourcePath
	}

	prior, hasPrior, err := fsmanifest.LoadRepoManifest(config.ReposDir, repoID)
	if err != nil {
		return repoSyncResult{}, fmt.Errorf("load repo manifest %q: %w", repoID, err)
	}
	var priorPtr *fsmanifest.RepoManifest
	if hasPrior {
		priorPtr = &prior
	}

	targetExists := config.FilesystemDirect
	if !targetExists {
		if info, statErr := os.Stat(targetPath); statErr == nil && info.IsDir() {
			targetExists = true
		}
	}

	dirtyCopy := !config.FilesystemDirect && fsmanifest.IsManagedCopyDirty(config.ReposDir, repoID)
	forceFull := config.ForceReindex || !targetExists || dirtyCopy
	fallbackReason := ""
	switch {
	case config.ForceReindex:
		fallbackReason = "force_reindex"
	case !targetExists:
		fallbackReason = "target_dir_missing"
	case dirtyCopy:
		fallbackReason = "prior_uncommitted_copy"
	}

	canonicalFSRoot := CanonicalLocalPath(config.FilesystemRoot)
	if !forceFull && hasPrior && targetExists &&
		prior.HeadCommitSHA != "" &&
		prior.FilesystemRoot == canonicalFSRoot &&
		prior.FilesystemDirect == config.FilesystemDirect &&
		prior.SourceRoot == sourceRoot &&
		HasGitDirMarker(sourceRoot) {
		if headSHA := CleanWorktreeCommitSHA(ctx, sourceRoot); headSHA != "" && !hasGitSubmodules(ctx, sourceRoot) {
			if ignoreDigest, ok := computeGitIgnoreDigest(ctx, sourceRoot); ok && ignoreDigest == prior.IgnoreDigest {
				if headSHA == prior.HeadCommitSHA {
					if baselineMatchesHead(ctx, selectedPath, headSHA, opts.ResolveBaseline) {
						return repoSyncResult{}, nil
					}
					forceFull = true
					fallbackReason = "baseline_commit_mismatch"
				} else {
					gitRes, gitErr := tryCleanGitDelta(
						ctx, config, sourceRoot, targetPath, selectedPath, headSHA, prior, opts,
					)
					if gitErr != nil {
						return repoSyncResult{}, gitErr
					}
					if gitRes.handled {
						return repoSyncResult{
							selectedPath:    gitRes.selectedPath,
							delta:           gitRes.delta,
							copyCommit:      gitRes.copyCommit,
							changed:         gitRes.changed,
							pendingManifest: gitRes.pendingManifest,
						}, nil
					}
					if gitRes.forceFull {
						forceFull = true
						fallbackReason = gitRes.fallbackReason
					}
				}
			}
		}
	}

	observed, ignoreDigest, err := walkRepository(ctx, sourceRoot)
	if err != nil {
		return repoSyncResult{}, err
	}
	diff, err := fsmanifest.DiffObservedFiles(priorPtr, observed, fsmanifest.DiffOptions{
		FilesystemRoot:   canonicalFSRoot,
		FilesystemDirect: config.FilesystemDirect,
		RepoID:           repoID,
		SourceRoot:       sourceRoot,
		IgnoreDigest:     ignoreDigest,
		ForceFull:        forceFull,
		FallbackReason:   fallbackReason,
	})
	if err != nil {
		return repoSyncResult{}, fmt.Errorf("diff observed files for %q: %w", repoID, err)
	}

	if diff.FallbackToFull {
		return applyFullFallback(ctx, config, repoID, sourcePath, sourceRoot, targetPath, selectedPath, diff, opts)
	}

	if len(diff.ChangedRelPaths) == 0 && len(diff.DeletedRelPaths) == 0 {
		var pending *fsmanifest.RepoManifest
		if diff.MtimeRefreshed {
			manifest := diff.Manifest
			pending = &manifest
		}
		return repoSyncResult{pendingManifest: pending}, nil
	}

	if !config.FilesystemDirect {
		if err := fsmanifest.MarkManagedCopyDirty(config.ReposDir, repoID); err != nil {
			return repoSyncResult{}, fmt.Errorf("mark managed copy dirty for %q: %w", repoID, err)
		}
		if err := copyIncrementalRepositoryFiles(sourceRoot, targetPath, diff.ChangedRelPaths); err != nil {
			return repoSyncResult{}, fmt.Errorf("incremental copy filesystem repository %q: %w", repoID, err)
		}
		if err := removeDeletedManagedFiles(targetPath, diff.DeletedRelPaths); err != nil {
			return repoSyncResult{}, err
		}
	}
	manifest := diff.Manifest
	return repoSyncResult{
		selectedPath: selectedPath,
		delta: Delta{
			ChangedFileTargets:   canonicalTargetsUnder(selectedPath, diff.ChangedRelPaths),
			DeletedRelativePaths: diff.DeletedRelPaths,
		},
		changed:         true,
		pendingManifest: &manifest,
	}, nil
}

func applyFullFallback(
	ctx context.Context,
	config SyncConfig,
	repoID, sourcePath, sourceRoot, targetPath, selectedPath string,
	diff fsmanifest.DiffResult,
	opts SyncOptions,
) (repoSyncResult, error) {
	if opts.Logger != nil && diff.FallbackReason != "" {
		opts.Logger.InfoContext(ctx, "filesystem delta fallback to full sync",
			slog.String("repo_id", repoID),
			slog.String("fs_delta_fallback_reason", diff.FallbackReason),
		)
	}
	copyCommit := ""
	if !config.FilesystemDirect {
		if err := fsmanifest.MarkManagedCopyDirty(config.ReposDir, repoID); err != nil {
			return repoSyncResult{}, fmt.Errorf("mark managed copy dirty for %q: %w", repoID, err)
		}
		beforeCopyCommit := CleanWorktreeCommitSHA(ctx, sourcePath)
		expectation := loadManagedCopyCommitExpectation(ctx, sourcePath, beforeCopyCommit)
		copyMatchesCommit, copyErr := copyRepositoryTreeFn(ctx, sourcePath, targetPath, expectation)
		if copyErr != nil {
			return repoSyncResult{}, fmt.Errorf("copy filesystem repository %q: %w", repoID, copyErr)
		}
		if expectation != nil && copyMatchesCommit {
			copyCommit = beforeCopyCommit
			if !hasGitSubmodules(ctx, sourceRoot) {
				diff.Manifest.HeadCommitSHA = beforeCopyCommit
			}
		}
	} else if HasGitDirMarker(sourceRoot) && !hasGitSubmodules(ctx, sourceRoot) {
		diff.Manifest.HeadCommitSHA = CleanWorktreeCommitSHA(ctx, sourceRoot)
	}
	manifest := diff.Manifest
	return repoSyncResult{
		selectedPath:    selectedPath,
		copyCommit:      copyCommit,
		changed:         true,
		pendingManifest: &manifest,
	}, nil
}

func copyIncrementalRepositoryFiles(sourceRoot, targetRoot string, changedRelPaths []string) error {
	if len(changedRelPaths) == 0 {
		return nil
	}
	source, err := openManagedCopySourceRoot(sourceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	if err := os.MkdirAll(targetRoot, 0o750); err != nil { // #nosec G301 -- internal managed workspace directory
		return fmt.Errorf("create target repo %q: %w", targetRoot, err)
	}
	for _, rel := range changedRelPaths {
		rel = filepath.ToSlash(filepath.Clean(rel))
		if err := source.TrimToParent(rel); err != nil {
			return err
		}
		if err := pinAncestorDirectories(source, rel); err != nil {
			return err
		}
		sourcePath := filepath.Join(sourceRoot, filepath.FromSlash(rel))
		targetPath := filepath.Join(targetRoot, filepath.FromSlash(rel))
		if _, err := copyRepositoryFile(source, sourceRoot, sourcePath, targetPath, rel, nil); err != nil {
			return err
		}
	}
	return nil
}

func pinAncestorDirectories(source *managedCopySourceRoot, rel string) error {
	parent := filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel)))
	if parent == "." || parent == "" {
		return nil
	}
	current := ""
	for _, part := range strings.Split(parent, "/") {
		if current == "" {
			current = part
		} else {
			current += "/" + part
		}
		if err := source.PinDirectory(current); err != nil {
			return err
		}
	}
	return nil
}

func removeDeletedManagedFiles(targetRoot string, deletedRelPaths []string) error {
	for _, rel := range deletedRelPaths {
		targetFile := filepath.Join(targetRoot, filepath.FromSlash(rel))
		if err := os.Remove(targetFile); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove deleted managed file %q: %w", targetFile, err)
		}
		fsmanifest.PruneEmptyParentDirs(targetRoot, targetFile)
	}
	return nil
}

func walkRepository(ctx context.Context, sourceRoot string) (map[string]fsmanifest.ObservedFile, string, error) {
	observed := make(map[string]fsmanifest.ObservedFile)
	ignoreFiles := make(map[string][]byte)
	ignoreCaches := newCollectorIgnoreCaches()
	ignoreCaches.tracked = &collectorTrackedResolver{
		resolve:   func(gitRoot string) (map[string]struct{}, bool) { return GitTrackedFiles(ctx, gitRoot) },
		walkRoot:  sourceRoot,
		ctx:       ctx,
		rootByDir: make(map[string]string),
		setByRoot: make(map[string]map[string]struct{}),
	}
	err := filepath.WalkDir(sourceRoot, func(current string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == sourceRoot {
			return nil
		}
		rel, err := filepath.Rel(sourceRoot, current)
		if err != nil {
			return fmt.Errorf("relative path for %q: %w", current, err)
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		name := entry.Name()
		if isCollectorIgnoreControlFile(name) {
			if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
				data, readErr := os.ReadFile(current) // #nosec G304,G122 -- symlink entries filtered above
				if readErr != nil {
					if errors.Is(readErr, os.ErrNotExist) {
						return nil
					}
					return fmt.Errorf("read ignore file %q: %w", current, readErr)
				}
				ignoreFiles[rel] = data
			}
			return nil
		}
		if shouldSkipFilesystemEntry(sourceRoot, current, rel, name, entry.IsDir(), ignoreCaches) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || entry.IsDir() {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			if errors.Is(infoErr, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("stat %q: %w", current, infoErr)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		observed[rel] = fsmanifest.ObservedFile{
			AbsPath:       current,
			Size:          info.Size(),
			MtimeUnixNano: info.ModTime().UnixNano(),
		}
		return nil
	})
	if err != nil {
		return nil, "", fmt.Errorf("walk filesystem repo %q: %w", sourceRoot, err)
	}
	return observed, fsmanifest.ComputeIgnoreDigest(ignoreFiles), nil
}

func activeManagedCheckoutNames(config SyncConfig, repositoryIDs []string) []string {
	names := make([]string, 0, len(repositoryIDs))
	for _, repoID := range repositoryIDs {
		_, targetPath, err := RepoPaths(config, repoID)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(config.ReposDir, targetPath)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		names = append(names, filepath.ToSlash(filepath.Clean(rel)))
	}
	sort.Strings(names)
	return names
}

func canonicalTargetsUnder(selectedPath string, relPaths []string) []string {
	base := CanonicalLocalPath(selectedPath)
	targets := make([]string, 0, len(relPaths))
	for _, rel := range relPaths {
		targets = append(targets, filepath.Join(base, filepath.FromSlash(rel)))
	}
	sort.Strings(targets)
	return targets
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/fsmanifest"
)

// FilesystemSyncSelection captures the managed paths, per-repo deltas, and
// copy-bound commit identities selected during one filesystem sync cycle.
type FilesystemSyncSelection struct {
	SelectedRepoPaths         []string
	DeltaByRepoPath           map[string]GitSyncDelta
	SourceCommitSHAByRepoPath map[string]string
	PendingManifestByRepoPath map[string]fsmanifest.RepoManifest
	CorpusChanged             bool
}

type filesystemSyncOptions struct {
	AllDiscoveredRepoIDs []string
	BaselineResolver     DeltaBaselineResolver
	Logger               *slog.Logger
}

func syncFilesystemRepositories(
	ctx context.Context,
	config RepoSyncConfig,
	repositoryIDs []string,
) (FilesystemSyncSelection, error) {
	return syncFilesystemRepositoriesWithOptions(ctx, config, repositoryIDs, filesystemSyncOptions{
		AllDiscoveredRepoIDs: repositoryIDs,
	})
}

func syncFilesystemRepositoriesWithOptions(
	ctx context.Context,
	config RepoSyncConfig,
	repositoryIDs []string,
	opts filesystemSyncOptions,
) (FilesystemSyncSelection, error) {
	if strings.TrimSpace(config.FilesystemRoot) == "" {
		return FilesystemSyncSelection{}, fmt.Errorf("filesystem source mode requires ESHU_FILESYSTEM_ROOT")
	}
	if err := os.MkdirAll(config.ReposDir, 0o750); err != nil { // #nosec G301 -- internal repos workspace directory
		return FilesystemSyncSelection{}, fmt.Errorf("create repos dir %q: %w", config.ReposDir, err)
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
			return FilesystemSyncSelection{}, err
		}
		corpusChanged = corpusChanged || discoveredChanged
	}

	if !config.FilesystemDirect {
		if config.ForceReindex {
			if err := cleanManagedWorkspace(config.ReposDir); err != nil {
				return FilesystemSyncSelection{}, err
			}
		} else {
			removedStale, err := fsmanifest.RemoveStaleRepoDirs(
				config.ReposDir, activeManagedCheckoutNames(config, allDiscovered),
			)
			if err != nil {
				return FilesystemSyncSelection{}, err
			}
			corpusChanged = corpusChanged || removedStale
		}
	}

	selectedPaths := make([]string, 0, len(repositoryIDs))
	deltaByRepoPath := make(map[string]GitSyncDelta)
	copyBoundCommits := make(map[string]string, len(repositoryIDs))
	pendingManifestByRepoPath := make(map[string]fsmanifest.RepoManifest, len(repositoryIDs))
	unchangedManifests := make([]fsmanifest.RepoManifest, 0, len(repositoryIDs))

	for _, repoID := range repositoryIDs {
		if err := ctx.Err(); err != nil {
			return FilesystemSyncSelection{}, err
		}
		res, err := syncOneFilesystemRepository(ctx, config, repoID, opts)
		if err != nil {
			return FilesystemSyncSelection{}, err
		}
		if !res.changed {
			if res.pendingManifest != nil {
				unchangedManifests = append(unchangedManifests, *res.pendingManifest)
			}
			continue
		}
		corpusChanged = true
		selectedPaths = append(selectedPaths, res.selectedPath)
		canonicalSelected := canonicalLocalPath(res.selectedPath)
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
			return FilesystemSyncSelection{}, err
		}
	}

	_ = fsmanifest.RemoveLegacyFixtureManifest(config.ReposDir)
	return FilesystemSyncSelection{
		SelectedRepoPaths:         selectedPaths,
		DeltaByRepoPath:           deltaByRepoPath,
		SourceCommitSHAByRepoPath: copyBoundCommits,
		PendingManifestByRepoPath: pendingManifestByRepoPath,
		CorpusChanged:             corpusChanged,
	}, nil
}

type filesystemRepoSyncResult struct {
	selectedPath    string
	delta           GitSyncDelta
	copyCommit      string
	changed         bool
	pendingManifest *fsmanifest.RepoManifest
}

func syncOneFilesystemRepository(
	ctx context.Context,
	config RepoSyncConfig,
	repoID string,
	opts filesystemSyncOptions,
) (filesystemRepoSyncResult, error) {
	sourcePath, targetPath, err := filesystemRepoPaths(config, repoID)
	if err != nil {
		return filesystemRepoSyncResult{}, err
	}
	sourceRoot := canonicalLocalPath(sourcePath)
	selectedPath := targetPath
	if config.FilesystemDirect {
		selectedPath = sourcePath
	}

	prior, hasPrior, err := fsmanifest.LoadRepoManifest(config.ReposDir, repoID)
	if err != nil {
		return filesystemRepoSyncResult{}, err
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
	if config.ForceReindex {
		fallbackReason = "force_reindex"
	} else if !targetExists {
		fallbackReason = "target_dir_missing"
	} else if dirtyCopy {
		fallbackReason = "prior_uncommitted_copy"
	}

	canonicalFSRoot := canonicalLocalPath(config.FilesystemRoot)
	if !forceFull && hasPrior && targetExists &&
		prior.HeadCommitSHA != "" &&
		prior.FilesystemRoot == canonicalFSRoot &&
		prior.FilesystemDirect == config.FilesystemDirect &&
		prior.SourceRoot == sourceRoot &&
		hasGitMarker(sourceRoot) {
		if headSHA := gitCleanWorktreeCommitSHAFn(ctx, sourceRoot); headSHA != "" && !hasGitSubmodules(ctx, sourceRoot) {
			if ignoreDigest, ok := computeGitIgnoreDigest(ctx, sourceRoot); ok && ignoreDigest == prior.IgnoreDigest {
				if headSHA == prior.HeadCommitSHA {
					if filesystemBaselineMatchesHead(ctx, config, selectedPath, headSHA, opts.BaselineResolver) {
						return filesystemRepoSyncResult{}, nil
					}
					forceFull = true
					fallbackReason = "baseline_commit_mismatch"
				} else {
					gitRes, gitErr := tryCleanGitFilesystemDelta(
						ctx, config, sourceRoot, targetPath, selectedPath, headSHA, prior, opts,
					)
					if gitErr != nil {
						return filesystemRepoSyncResult{}, gitErr
					}
					if gitRes.handled {
						return filesystemRepoSyncResult{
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

	observed, ignoreDigest, err := walkFilesystemRepository(ctx, sourceRoot)
	if err != nil {
		return filesystemRepoSyncResult{}, err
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
		return filesystemRepoSyncResult{}, err
	}

	if diff.FallbackToFull {
		return applyFilesystemFullFallback(ctx, config, repoID, sourcePath, sourceRoot, targetPath, selectedPath, diff, opts)
	}

	if len(diff.ChangedRelPaths) == 0 && len(diff.DeletedRelPaths) == 0 {
		var pending *fsmanifest.RepoManifest
		if diff.MtimeRefreshed {
			manifest := diff.Manifest
			pending = &manifest
		}
		return filesystemRepoSyncResult{pendingManifest: pending}, nil
	}

	if !config.FilesystemDirect {
		if err := fsmanifest.MarkManagedCopyDirty(config.ReposDir, repoID); err != nil {
			return filesystemRepoSyncResult{}, err
		}
		if err := copyIncrementalRepositoryFiles(sourceRoot, targetPath, diff.ChangedRelPaths); err != nil {
			return filesystemRepoSyncResult{}, fmt.Errorf("incremental copy filesystem repository %q: %w", repoID, err)
		}
		if err := removeDeletedManagedFiles(targetPath, diff.DeletedRelPaths); err != nil {
			return filesystemRepoSyncResult{}, err
		}
	}
	manifest := diff.Manifest
	return filesystemRepoSyncResult{
		selectedPath: selectedPath,
		delta: GitSyncDelta{
			ChangedFileTargets:   canonicalTargetsUnder(selectedPath, diff.ChangedRelPaths),
			DeletedRelativePaths: diff.DeletedRelPaths,
		},
		changed:         true,
		pendingManifest: &manifest,
	}, nil
}

func applyFilesystemFullFallback(
	ctx context.Context,
	config RepoSyncConfig,
	repoID, sourcePath, sourceRoot, targetPath, selectedPath string,
	diff fsmanifest.DiffResult,
	opts filesystemSyncOptions,
) (filesystemRepoSyncResult, error) {
	if opts.Logger != nil && diff.FallbackReason != "" {
		opts.Logger.InfoContext(ctx, "filesystem delta fallback to full sync",
			slog.String("repo_id", repoID),
			slog.String("fs_delta_fallback_reason", diff.FallbackReason),
		)
	}
	copyCommit := ""
	if !config.FilesystemDirect {
		if err := fsmanifest.MarkManagedCopyDirty(config.ReposDir, repoID); err != nil {
			return filesystemRepoSyncResult{}, err
		}
		beforeCopyCommit := gitCleanWorktreeCommitSHAFn(ctx, sourcePath)
		expectation := loadManagedCopyCommitExpectation(ctx, sourcePath, beforeCopyCommit)
		copyMatchesCommit, copyErr := copyRepositoryTreeFn(ctx, sourcePath, targetPath, expectation)
		if copyErr != nil {
			return filesystemRepoSyncResult{}, fmt.Errorf("copy filesystem repository %q: %w", repoID, copyErr)
		}
		if expectation != nil && copyMatchesCommit {
			copyCommit = beforeCopyCommit
			if !hasGitSubmodules(ctx, sourceRoot) {
				diff.Manifest.HeadCommitSHA = beforeCopyCommit
			}
		}
	} else if hasGitMarker(sourceRoot) && !hasGitSubmodules(ctx, sourceRoot) {
		diff.Manifest.HeadCommitSHA = gitCleanWorktreeCommitSHAFn(ctx, sourceRoot)
	}
	manifest := diff.Manifest
	return filesystemRepoSyncResult{
		selectedPath:    selectedPath,
		copyCommit:      copyCommit,
		changed:         true,
		pendingManifest: &manifest,
	}, nil
}

func filesystemRepoPaths(
	config RepoSyncConfig,
	repoID string,
) (string, string, error) {
	if strings.TrimSpace(repoID) == "." {
		checkoutName := filepath.Base(filepath.Clean(config.FilesystemRoot))
		if strings.TrimSpace(checkoutName) == "" || checkoutName == "." || checkoutName == string(filepath.Separator) {
			return "", "", fmt.Errorf("invalid filesystem root %q", config.FilesystemRoot)
		}
		return config.FilesystemRoot, filepath.Join(config.ReposDir, checkoutName), nil
	}

	checkoutName, err := repoCheckoutName(repoID)
	if err != nil {
		return "", "", err
	}
	sourcePath := filepath.Join(config.FilesystemRoot, filepath.FromSlash(repoID))
	targetPath := filepath.Join(config.ReposDir, filepath.FromSlash(checkoutName))
	return sourcePath, targetPath, nil
}

func copyRepositoryTree(ctx context.Context, sourceRoot string, targetRoot string) error {
	_, err := copyRepositoryTreeFn(ctx, sourceRoot, targetRoot, nil)
	return err
}

func copyRepositoryTreeWithExpectation(
	ctx context.Context,
	sourceRoot string,
	targetRoot string,
	expectation *managedCopyCommitExpectation,
) (bool, error) {
	sourceRoot, err := filepath.Abs(sourceRoot)
	if err != nil {
		return false, fmt.Errorf("resolve source repo %q: %w", sourceRoot, err)
	}
	info, err := os.Stat(sourceRoot)
	if err != nil {
		return false, fmt.Errorf("stat source repo %q: %w", sourceRoot, err)
	}
	if !info.IsDir() {
		return false, fmt.Errorf("source repo %q is not a directory", sourceRoot)
	}
	source, err := openManagedCopySourceRoot(sourceRoot)
	if err != nil {
		return false, err
	}
	defer func() {
		_ = source.Close()
	}()

	if err := os.RemoveAll(targetRoot); err != nil {
		return false, fmt.Errorf("reset target repo %q: %w", targetRoot, err)
	}
	if err := os.MkdirAll(targetRoot, 0o750); err != nil { // #nosec G301 -- internal managed workspace directory
		return false, fmt.Errorf("create target repo %q: %w", targetRoot, err)
	}

	ignoreCaches := newCollectorIgnoreCaches()
	ignoreCaches.tracked = &collectorTrackedResolver{
		resolve: func(gitRoot string) (map[string]struct{}, bool) {
			return gitTrackedFiles(ctx, gitRoot)
		},
		walkRoot:  sourceRoot,
		ctx:       ctx,
		rootByDir: make(map[string]string),
		setByRoot: make(map[string]map[string]struct{}),
	}

	copyMatchesCommit := expectation != nil
	controlMatchesCommit, err := expectation.bindEshuignoreControl(
		source, sourceRoot, sourceRoot, ignoreCaches.eshuignore,
	)
	if err != nil {
		return false, err
	}
	copyMatchesCommit = copyMatchesCommit && controlMatchesCommit
	walkErr := filepath.WalkDir(sourceRoot, func(current string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			copyMatchesCommit = false
			expectation.invalidate()
			// Skip entries we cannot read (permission denied, etc.)
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if current == sourceRoot {
			return nil
		}
		rel, err := filepath.Rel(sourceRoot, current)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		name := entry.Name()
		if err := source.TrimToParent(rel); err != nil {
			return err
		}

		// .eshuignore remains a deliberate operator opt-out that can still
		// skip a file git tracks (issue #5591 leaves this filter's semantics
		// untouched); unlike a plain untracked-file skip, that decision must
		// stay individually visible to operators rather than disappearing
		// into an aggregate count.
		//
		// The eshuignore check runs FIRST (issue #5658 P1b): trackedFile
		// resolves (and may spawn) the nearest git root's `git ls-files`
		// subprocess, so it must never fire for a file .eshuignore was never
		// going to skip anyway — mirrors discovery's
		// recordTrackedEshuIgnoreSkips gating on a non-empty skip set before
		// touching the tracked set.
		if !entry.IsDir() &&
			isCollectorEshuignoredInRepo(sourceRoot, current, ignoreCaches.eshuignore) &&
			ignoreCaches.tracked.trackedFile(current) {
			logTrackedFileSkippedByEshuIgnore(ctx, nil, "filesystem_managed_copy", sourceRoot, rel)
		}

		if shouldSkipFilesystemEntry(sourceRoot, current, rel, name, entry.IsDir(), ignoreCaches) {
			expectation.dischargeSkippedPath(rel, entry.IsDir())
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		// Skip symlinks — they cannot be reliably copied into the
		// managed workspace (a symlink-to-directory looks like a file
		// to WalkDir but cannot be read with io.Copy).
		if entry.Type()&os.ModeSymlink != 0 {
			if !expectation.dischargeSymlink(rel) {
				copyMatchesCommit = false
			}
			return nil
		}

		targetPath := filepath.Join(targetRoot, filepath.FromSlash(rel))
		if entry.IsDir() {
			if err := source.PinDirectory(rel); err != nil {
				return err
			}
			controlMatchesCommit, err := expectation.bindEshuignoreControl(
				source, sourceRoot, current, ignoreCaches.eshuignore,
			)
			if err != nil {
				return err
			}
			if !controlMatchesCommit {
				copyMatchesCommit = false
			}
			return os.MkdirAll(targetPath, 0o750) // #nosec G301 -- internal managed workspace directory tree
		}
		fileMatchesCommit, err := copyRepositoryFile(source, sourceRoot, current, targetPath, rel, expectation)
		if err != nil {
			copyMatchesCommit = false
			expectation.invalidate()
			// Skip files we cannot read (permission denied, etc.)
			return nil
		}
		copyMatchesCommit = copyMatchesCommit && fileMatchesCommit
		return nil
	})
	return copyMatchesCommit && expectation.complete(), walkErr
}

// copyRepositoryTreeFn is the managed-copy seam used by race regressions that
// mutate the source at the precise copy boundary.
var copyRepositoryTreeFn = copyRepositoryTreeWithExpectation

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fscopy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	fsmanifest "github.com/eshu-hq/eshu/go/internal/collector/discovery/manifest"
)

// SyncConfig carries the filesystem-mode workspace paths and options for SyncRepositories.
type SyncConfig struct {
	ReposDir         string
	FilesystemRoot   string
	FilesystemDirect bool
	ForceReindex     bool
	RepoShardIndex   int
	CheckoutName     func(repoID string) (string, error)
}

// CanonicalLocalPath resolves localPath to an absolute, symlink-evaluated path.
func CanonicalLocalPath(localPath string) string {
	absolutePath, err := filepath.Abs(localPath)
	if err != nil {
		return localPath
	}
	if resolvedPath, resolveErr := filepath.EvalSymlinks(absolutePath); resolveErr == nil {
		return resolvedPath
	}
	return absolutePath
}

// SyncSelection captures the managed paths, incremental deltas, copy-bound
// commit identities, and pending manifests selected during one filesystem sync.
type SyncSelection struct {
	SelectedRepoPaths         []string
	DeltaByRepoPath           map[string]Delta
	SourceCommitSHAByRepoPath map[string]string
	PendingManifestByRepoPath map[string]fsmanifest.RepoManifest
	CorpusChanged             bool
}

// RepoPaths resolves the source and managed target paths for one filesystem repository ID.
func RepoPaths(
	config SyncConfig,
	repoID string,
) (string, string, error) {
	if strings.TrimSpace(repoID) == "." {
		checkoutName := filepath.Base(filepath.Clean(config.FilesystemRoot))
		if strings.TrimSpace(checkoutName) == "" || checkoutName == "." || checkoutName == string(filepath.Separator) {
			return "", "", fmt.Errorf("invalid filesystem root %q", config.FilesystemRoot)
		}
		return config.FilesystemRoot, filepath.Join(config.ReposDir, checkoutName), nil
	}

	if config.CheckoutName == nil {
		return "", "", fmt.Errorf("checkout name resolver is required")
	}
	checkoutName, err := config.CheckoutName(repoID)
	if err != nil {
		return "", "", err
	}
	sourcePath := filepath.Join(config.FilesystemRoot, filepath.FromSlash(repoID))
	targetPath := filepath.Join(config.ReposDir, filepath.FromSlash(checkoutName))
	return sourcePath, targetPath, nil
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
			return GitTrackedFiles(ctx, gitRoot)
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
			return fmt.Errorf("relative copy path %q: %w", current, err)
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
	if walkErr != nil {
		return false, fmt.Errorf("walk source repository %q: %w", sourceRoot, walkErr)
	}
	return copyMatchesCommit && expectation.complete(), nil
}

// copyRepositoryTreeFn is the managed-copy seam used by race regressions that
// mutate the source at the precise copy boundary.
var copyRepositoryTreeFn = copyRepositoryTreeWithExpectation

func shouldSkipFilesystemEntry(
	repoRoot string,
	fullPath string,
	rel string,
	name string,
	isDir bool,
	caches collectorIgnoreCaches,
) bool {
	if name == ".DS_Store" {
		return true
	}
	if strings.HasPrefix(name, ".") && !PreserveHiddenPath(rel) {
		return true
	}
	// .eshuignore is the operator's own opt-out and applies unconditionally,
	// tracked or not. Check it first and independently of the gitignore
	// check below.
	if isCollectorEshuignoredInRepo(repoRoot, fullPath, caches.eshuignore) {
		return true
	}
	// A file git tracks is never git-ignored (issue #5591): git itself only
	// applies .gitignore to untracked paths, so a force-committed
	// (`git add -f`) file that matches a gitignore rule stays tracked and
	// must stay discoverable in the managed-copy workspace too. The gitignore
	// check runs FIRST so trackedFile — which may spawn the nearest git
	// root's `git ls-files` subprocess — is only ever called on a match
	// (issue #5658 P1b).
	// Scoped to the NEAREST enclosing git root rather than the walked root:
	// an outer .gitignore does not reach inside a nested repository, which is
	// what git does and what discovery already did (issue #5667).
	ignoreRoot := caches.tracked.ignoreRootFor(fullPath, repoRoot)
	if isCollectorGitignoredInRepo(ignoreRoot, fullPath, caches.gitignore) &&
		!caches.tracked.trackedFile(fullPath) {
		return true
	}
	if isDir {
		probePath := filepath.Join(fullPath, "__eshu_dir_probe__")
		if isCollectorEshuignoredInRepo(repoRoot, probePath, caches.eshuignore) {
			return true
		}
		// A directory-level prune (filepath.SkipDir) would hide every
		// tracked file beneath it too, so a gitignore match on the
		// directory itself must not prune it when a tracked file lives
		// somewhere in that subtree (issue #5591) — including a NESTED
		// repository's own tracked file, which trackedUnderDir resolves
		// against that nested repo's own git root, not fullPath's outer
		// repo (issue #5658 P1a).
		if isCollectorGitignoredInRepo(caches.tracked.ignoreRootFor(probePath, repoRoot), probePath, caches.gitignore) &&
			!caches.tracked.trackedUnderDir(fullPath) {
			return true
		}
	}
	return rel == "."
}

func isCollectorIgnoreControlFile(name string) bool {
	return name == ".gitignore" || name == ".eshuignore"
}

type collectorIgnoreCaches struct {
	gitignore  map[string]*collectorGitignoreSpec
	eshuignore map[string]*collectorGitignoreSpec
	// tracked lazily and memoized resolves, per NEAREST enclosing git root
	// (issue #5658 P1a), which paths git tracks in the repo being walked
	// (issue #5591), so a gitignore match never excludes a file git still
	// tracks. Left nil when the walk root is not resolvable as a git
	// checkout (fingerprintTree does not set this field at all — see
	// copyRepositoryTree's doc comment for why only the managed-copy path
	// resolves it); a nil *collectorTrackedResolver is always safe to query
	// (see its own doc comment), matching the pre-#5591 behavior of not
	// knowing which files git tracks.
	tracked *collectorTrackedResolver
}

func newCollectorIgnoreCaches() collectorIgnoreCaches {
	return collectorIgnoreCaches{
		gitignore:  make(map[string]*collectorGitignoreSpec),
		eshuignore: make(map[string]*collectorGitignoreSpec),
	}
}

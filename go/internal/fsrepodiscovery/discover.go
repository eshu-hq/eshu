// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fsrepodiscovery

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DiscoverRepositoryIDs returns repository IDs discovered under a filesystem
// source root using the same rules as the filesystem collector.
func DiscoverRepositoryIDs(filesystemRoot string) ([]string, error) {
	root, err := filepath.Abs(strings.TrimSpace(filesystemRoot))
	if err != nil {
		return nil, fmt.Errorf("resolve filesystem root %q: %w", filesystemRoot, err)
	}
	if resolved, resolveErr := filepath.EvalSymlinks(root); resolveErr == nil {
		root = resolved
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("stat filesystem root %q: %w", filesystemRoot, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("filesystem root %q is not a directory", filesystemRoot)
	}

	repoRoots, err := discoverRepoRoots(root)
	if err != nil {
		return nil, err
	}
	if len(repoRoots) == 1 && repoRoots[0] == root {
		return []string{"."}, nil
	}
	repoIDs := make([]string, 0, len(repoRoots))
	for _, repoRoot := range repoRoots {
		if repoRoot == root {
			continue
		}
		rel, err := filepath.Rel(root, repoRoot)
		if err != nil {
			return nil, fmt.Errorf("relative filesystem repo path %q: %w", repoRoot, err)
		}
		repoIDs = append(repoIDs, filepath.ToSlash(filepath.Clean(rel)))
	}
	sort.Strings(repoIDs)
	return repoIDs, nil
}

// HasGitMarker reports whether dir contains a .git directory, regular file
// (such as a git worktree pointer), or symlink marker.
func HasGitMarker(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		return false
	}
	return info.IsDir() || info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0
}

func discoverRepoRoots(root string) ([]string, error) {
	repoRoots, _, err := discoverRepoRootsWithGitPriority(root)
	return repoRoots, err
}

func discoverRepoRootsWithGitPriority(root string) ([]string, bool, error) {
	if HasGitMarker(root) {
		return []string{root}, true, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, false, fmt.Errorf("read filesystem root %q: %w", root, err)
	}
	repoRoots := make([]string, 0)
	foundGitBackedChild := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		child := filepath.Join(root, entry.Name())
		discovered, childGitBacked, err := discoverRepoRootsWithGitPriority(child)
		if err != nil {
			return nil, false, err
		}
		foundGitBackedChild = foundGitBackedChild || childGitBacked
		repoRoots = append(repoRoots, discovered...)
	}
	if foundGitBackedChild {
		return repoRoots, true, nil
	}
	if repositoryRootLikeFromEntries(entries) {
		return []string{root}, false, nil
	}
	return repoRoots, false, nil
}

func repositoryRootLikeFromEntries(entries []os.DirEntry) bool {
	childDirectories := 0
	for _, entry := range entries {
		if entry.IsDir() {
			childDirectories++
			continue
		}
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		return true
	}
	return childDirectories == 0
}

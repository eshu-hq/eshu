// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/fsmanifest"
	"github.com/eshu-hq/eshu/go/internal/parser"
)

func cleanManagedWorkspace(reposDir string) error {
	entries, err := os.ReadDir(reposDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read managed workspace %q: %w", reposDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".eshu-") || name == ".eshuignore" {
			continue
		}
		target := filepath.Join(reposDir, name)
		if entry.IsDir() {
			if err := os.RemoveAll(target); err != nil {
				return fmt.Errorf("remove managed directory %q: %w", target, err)
			}
			continue
		}
		if err := os.Remove(target); err != nil {
			return fmt.Errorf("remove managed file %q: %w", target, err)
		}
	}
	return nil
}

// filesystemCopyRegistry is the parser registry the managed-workspace copy
// consults for its kept dotfiles. The registry is immutable and fixed for
// the life of the process, so one shared value covers every walk.
var filesystemCopyRegistry = parser.DefaultRegistry()

// registryKeepsHiddenPath reports whether the parser registry admits the
// dot-prefixed entry at rel under the store content-store policy, so the
// managed-workspace copy keeps it (#8904). Probing Registry.LookupByPath
// keeps one source of truth: a dotfile name added to the registry is kept
// with no second edit, whether it binds by exact name (.editorconfig), by
// extension (.gitlab-ci.yml via .yml), or by a path rule, and a definition
// that binds metadata or redact (.npmrc, .yarnrc.yml, *.tfvars) is pruned
// because a governed definition wins every dispatch. .gitignore is excluded
// even though the registry admits it as plain text: the copy applies the
// source repository's ignore rules itself, and copying the file would let
// discovery filter a second time, dropping files the copy kept because git
// tracks them (#5591). Matching is case-insensitive, like the registry, and
// only the basename matters for the dot rule, so the copy preserves an
// admitted name wherever it appears under non-hidden or allowlisted
// directories. A name under any other, unallowlisted dot-directory, such as
// tools/.config/.eslintrc, is not copied: the walk prunes that dot-directory
// whole, so clone mode admits it and filesystem mode does not
// (TestFilesystemCopyPrunesAdmittedDotfilesUnderUnknownDotDirectories).
func registryKeepsHiddenPath(registry parser.Registry, rel string) bool {
	normalized := path.Clean(filepath.ToSlash(rel))
	if normalized == "." {
		return false
	}

	lowered := strings.ToLower(normalized)
	base := path.Base(lowered)
	if !strings.HasPrefix(base, ".") {
		return false
	}
	if base == ".gitignore" {
		return false
	}
	definition, ok := registry.LookupByPath(lowered)
	if !ok {
		return false
	}
	return definition.ContentStore.Policy == parser.ContentStoreStore
}

// preserveFilesystemHiddenPath reports whether the managed-workspace copy keeps
// the dot-prefixed entry at rel. Dotfiles the parser registry admits under
// the store policy are kept via registryKeepsHiddenPath, so .EditorConfig and
// .MVN reach discovery in filesystem mode exactly as they do in clone mode.
// The rest is structural, not registry-derived: the .github and .mvn
// directories are kept whole (.mvn/extensions.xml binds by path rule, and
// discovery applies the registry rules to what is inside each directory, as
// it does in clone mode), and .gitmodules is kept because the submodule
// facts read it from the copy even though no parser definition binds it. The
// walk calls this only for entries whose parent directories were kept, so
// none of this reaches inside an unknown dot-directory.
// TestPreserveFilesystemHiddenPathCoversRegistryDotfiles fails when the
// derived set drifts from what the copy keeps.
func preserveFilesystemHiddenPath(rel string) bool {
	normalized := path.Clean(filepath.ToSlash(rel))
	if normalized == "." {
		return false
	}

	lowered := strings.ToLower(normalized)
	base := path.Base(lowered)
	// .htaccess must reach the PHP parser even though its content-store body is withheld.
	if base == ".htaccess" {
		return true
	}
	// .fvmrc must reach the JSON parser even though its content-store body is withheld.
	if base == ".fvmrc" {
		return true
	}
	if base == ".mvn" || base == ".gitmodules" {
		return true
	}

	if lowered == ".github" ||
		lowered == ".github/workflows" ||
		strings.HasPrefix(lowered, ".github/workflows/") {
		return true
	}
	return registryKeepsHiddenPath(filesystemCopyRegistry, lowered)
}

func copyIncrementalRepositoryFiles(
	sourceRoot string,
	targetRoot string,
	changedRelPaths []string,
) error {
	if len(changedRelPaths) == 0 {
		return nil
	}
	source, err := openManagedCopySourceRoot(sourceRoot)
	if err != nil {
		return err
	}
	defer func() {
		_ = source.Close()
	}()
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
	parts := strings.Split(parent, "/")
	current := ""
	for _, part := range parts {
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

func hasGitSubmodules(ctx context.Context, sourceRoot string) bool {
	output, err := newGitCommand(ctx, "-C", sourceRoot, "ls-files", "--stage", "-z").Output()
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
	output, err := newGitCommand(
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
	parts := strings.Split(dir, "/")
	current := ""
	for _, part := range parts {
		if current == "" {
			current = part
		} else {
			current += "/" + part
		}
		if strings.HasPrefix(part, ".") && !preserveFilesystemHiddenPath(current) {
			return true
		}
	}
	return false
}

func walkFilesystemRepository(
	ctx context.Context,
	sourceRoot string,
) (map[string]fsmanifest.ObservedFile, string, error) {
	observed := make(map[string]fsmanifest.ObservedFile)
	ignoreFiles := make(map[string][]byte)
	ignoreCaches := newCollectorIgnoreCaches()
	ignoreCaches.tracked = &collectorTrackedResolver{
		resolve:   func(gitRoot string) (map[string]struct{}, bool) { return gitTrackedFiles(ctx, gitRoot) },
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
			return err
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		name := entry.Name()
		if isCollectorIgnoreControlFile(name) {
			if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
				data, readErr := os.ReadFile(current) // #nosec G304,G122 -- symlink entries are filtered above before reading ignore-control file
				if readErr != nil {
					if errors.Is(readErr, os.ErrNotExist) {
						return nil
					}
					return readErr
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
			return infoErr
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

func activeManagedCheckoutNames(config RepoSyncConfig, repositoryIDs []string) []string {
	names := make([]string, 0, len(repositoryIDs))
	for _, repoID := range repositoryIDs {
		_, targetPath, err := filesystemRepoPaths(config, repoID)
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
	base := canonicalLocalPath(selectedPath)
	targets := make([]string, 0, len(relPaths))
	for _, rel := range relPaths {
		targets = append(targets, filepath.Join(base, filepath.FromSlash(rel)))
	}
	sort.Strings(targets)
	return targets
}

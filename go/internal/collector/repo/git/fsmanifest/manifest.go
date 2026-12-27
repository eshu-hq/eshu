// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fsmanifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// SchemaVersion is the on-disk schema version for per-repo filesystem manifests.
	SchemaVersion = 2
	// ManifestDirName is the directory under ReposDir storing per-repo manifests.
	ManifestDirName = ".eshu-fs-manifest.v2"
	// DiscoveredReposFileName is the shard-0 pre-shard repository membership digest file.
	DiscoveredReposFileName = ".eshu-fs-discovered-repos.v2.json"
	// LegacyFixtureManifestName is the retired single-hash fixture manifest file.
	LegacyFixtureManifestName = ".eshu-fixture-manifest"
	// FallbackTouchRatio forces a clean full sync when changed+deleted reaches
	// at least half of the prior manifest's file count.
	FallbackTouchRatio = 0.5
)

// RepoManifest records the persisted per-file state for one filesystem repository.
type RepoManifest struct {
	Version          int                  `json:"version"`
	FilesystemRoot   string               `json:"filesystem_root"`
	FilesystemDirect bool                 `json:"filesystem_direct"`
	RepoID           string               `json:"repo_id"`
	SourceRoot       string               `json:"source_root"`
	HeadCommitSHA    string               `json:"head_commit_sha,omitempty"`
	IgnoreDigest     string               `json:"ignore_digest"`
	Files            map[string]FileEntry `json:"files"`
}

// FileEntry captures the stat-first metadata and content digest of one file.
type FileEntry struct {
	Size          int64  `json:"size"`
	MtimeUnixNano int64  `json:"mtime_unix_nano"`
	SHA256        string `json:"sha256"`
}

type discoveredReposRecord struct {
	Version        int    `json:"version"`
	FilesystemRoot string `json:"filesystem_root"`
	Digest         string `json:"digest"`
}

// RepoKey returns the collision-free filename key for repoID.
func RepoKey(repoID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(repoID)))
	return hex.EncodeToString(sum[:])
}

// ManifestPath returns the per-repo manifest file path under reposDir.
func ManifestPath(reposDir, repoID string) string {
	return filepath.Join(reposDir, ManifestDirName, RepoKey(repoID)+".json")
}

// LoadRepoManifest reads the per-repo manifest. Missing, corrupt, or
// wrong-version manifests return (zero, false, nil) so callers fall back to a
// clean full sync.
func LoadRepoManifest(reposDir, repoID string) (RepoManifest, bool, error) {
	raw, err := os.ReadFile(ManifestPath(reposDir, repoID)) // #nosec G304 -- internal manifest path derived from ReposDir and SHA-256 key
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return RepoManifest{}, false, nil
		}
		return RepoManifest{}, false, fmt.Errorf("read filesystem manifest for %q: %w", repoID, err)
	}
	var manifest RepoManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return RepoManifest{}, false, nil
	}
	if manifest.Version != SchemaVersion {
		return RepoManifest{}, false, nil
	}
	if manifest.Files == nil {
		manifest.Files = make(map[string]FileEntry)
	}
	return manifest, true, nil
}

// SaveRepoManifest atomically writes manifest to <reposDir>/.eshu-fs-manifest.v2/<repo-key>.json
// and clears any uncommitted managed-copy dirty marker for the repository.
func SaveRepoManifest(reposDir string, manifest RepoManifest) error {
	manifest.Version = SchemaVersion
	if manifest.Files == nil {
		manifest.Files = make(map[string]FileEntry)
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("marshal filesystem manifest for %q: %w", manifest.RepoID, err)
	}
	if err := writeFileAtomic(ManifestPath(reposDir, manifest.RepoID), data); err != nil {
		return err
	}
	return ClearManagedCopyDirty(reposDir, manifest.RepoID)
}

func managedCopyDirtyPath(reposDir, repoID string) string {
	return filepath.Join(reposDir, ManifestDirName, RepoKey(repoID)+".dirty")
}

// MarkManagedCopyDirty records that targetPath was mutated for repoID before
// its generation committed durably. If the process crashes or commit fails, the
// next sync sees the marker and forces a clean full copy to prevent managed
// copy divergence on revert.
func MarkManagedCopyDirty(reposDir, repoID string) error {
	target := managedCopyDirtyPath(reposDir, repoID)
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil { // #nosec G301 -- internal manifest dir
		return fmt.Errorf("create manifest dir for dirty marker %q: %w", repoID, err)
	}
	if err := os.WriteFile(target, nil, 0o600); err != nil { // #nosec G306 -- internal dirty marker
		return fmt.Errorf("write managed-copy dirty marker for %q: %w", repoID, err)
	}
	return nil
}

// IsManagedCopyDirty reports whether an uncommitted managed-copy mutation
// marker exists for repoID.
func IsManagedCopyDirty(reposDir, repoID string) bool {
	_, err := os.Stat(managedCopyDirtyPath(reposDir, repoID))
	return err == nil
}

// ClearManagedCopyDirty removes the uncommitted managed-copy dirty marker for
// repoID if present.
func ClearManagedCopyDirty(reposDir, repoID string) error {
	err := os.Remove(managedCopyDirtyPath(reposDir, repoID))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove managed-copy dirty marker for %q: %w", repoID, err)
	}
	return nil
}

// RemoveLegacyFixtureManifest deletes the retired .eshu-fixture-manifest file if present.
func RemoveLegacyFixtureManifest(reposDir string) error {
	err := os.Remove(filepath.Join(reposDir, LegacyFixtureManifestName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove legacy fixture manifest: %w", err)
	}
	return nil
}

// UpdateDiscoveredReposDigest compares the pre-shard discovered repositoryIDs
// against <reposDir>/.eshu-fs-discovered-repos.v2.json, persists the updated
// digest atomically when changed, and reports whether membership changed.
func UpdateDiscoveredReposDigest(
	reposDir string,
	filesystemRoot string,
	repositoryIDs []string,
	forceReindex bool,
) (bool, error) {
	canonicalRoot := cleanPath(filesystemRoot)
	digest := digestRepositoryIDs(repositoryIDs)
	recordPath := filepath.Join(reposDir, DiscoveredReposFileName)

	changed := forceReindex
	if !changed {
		raw, err := os.ReadFile(recordPath) // #nosec G304 -- internal discovered-repos digest path derived from ReposDir
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return false, fmt.Errorf("read discovered repos digest: %w", err)
			}
			changed = true
		} else {
			var prev discoveredReposRecord
			if jsonErr := json.Unmarshal(raw, &prev); jsonErr != nil ||
				prev.Version != SchemaVersion ||
				prev.FilesystemRoot != canonicalRoot ||
				prev.Digest != digest {
				changed = true
			}
		}
	}

	if !changed {
		return false, nil
	}
	data, err := json.Marshal(discoveredReposRecord{
		Version:        SchemaVersion,
		FilesystemRoot: canonicalRoot,
		Digest:         digest,
	})
	if err != nil {
		return false, fmt.Errorf("marshal discovered repos digest: %w", err)
	}
	if err := writeFileAtomic(recordPath, data); err != nil {
		return false, err
	}
	return true, nil
}

// RemoveStaleRepoDirs removes directories and files inside reposDir that no
// longer belong to any active checkout name, preserving .eshu-* entries,
// .eshuignore, and all active repository directories. Returns true if any stale
// entry was removed.
func RemoveStaleRepoDirs(reposDir string, activeCheckoutNames []string) (bool, error) {
	if _, err := os.Stat(reposDir); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	activeSet := make(map[string]struct{}, len(activeCheckoutNames))
	ancestorSet := make(map[string]struct{}, len(activeCheckoutNames))
	for _, raw := range activeCheckoutNames {
		cleaned := filepath.ToSlash(filepath.Clean(raw))
		if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") {
			continue
		}
		activeSet[cleaned] = struct{}{}
		for dir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(cleaned))); dir != "." && dir != "/"; dir = filepath.ToSlash(filepath.Dir(filepath.FromSlash(dir))) {
			ancestorSet[dir] = struct{}{}
		}
	}
	return removeStaleUnder(reposDir, "", activeSet, ancestorSet)
}

func removeStaleUnder(
	reposDir string,
	relDir string,
	activeSet map[string]struct{},
	ancestorSet map[string]struct{},
) (bool, error) {
	dirPath := reposDir
	if relDir != "" {
		dirPath = filepath.Join(reposDir, filepath.FromSlash(relDir))
	}
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("read managed workspace %q: %w", dirPath, err)
	}
	removedAny := false
	for _, entry := range entries {
		name := entry.Name()
		if relDir == "" && (strings.HasPrefix(name, ".eshu-") || name == ".eshuignore") {
			continue
		}
		entryRel := name
		if relDir != "" {
			entryRel = relDir + "/" + name
		}
		if _, isActive := activeSet[entryRel]; isActive {
			continue
		}
		if _, isAncestor := ancestorSet[entryRel]; isAncestor && entry.IsDir() {
			subRemoved, err := removeStaleUnder(reposDir, entryRel, activeSet, ancestorSet)
			if err != nil {
				return removedAny, err
			}
			removedAny = removedAny || subRemoved
			continue
		}
		target := filepath.Join(dirPath, name)
		if err := os.RemoveAll(target); err != nil {
			return removedAny, fmt.Errorf("remove stale managed path %q: %w", target, err)
		}
		removedAny = true
	}
	return removedAny, nil
}

// PruneEmptyParentDirs removes empty directories walking upward from
// removedFilePath's parent until stopRoot (never removing stopRoot itself).
func PruneEmptyParentDirs(stopRoot, removedFilePath string) {
	stopClean := filepath.Clean(stopRoot)
	current := filepath.Clean(filepath.Dir(removedFilePath))
	for current != stopClean && strings.HasPrefix(current, stopClean+string(filepath.Separator)) {
		if err := os.Remove(current); err != nil {
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
}

func digestRepositoryIDs(repositoryIDs []string) string {
	unique := make([]string, 0, len(repositoryIDs))
	seen := make(map[string]struct{}, len(repositoryIDs))
	for _, id := range repositoryIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		unique = append(unique, trimmed)
	}
	sort.Strings(unique)

	h := sha256.New()
	for _, id := range unique {
		_, _ = h.Write([]byte(id))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func cleanPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return filepath.Clean(trimmed)
	}
	if resolved, resolveErr := filepath.EvalSymlinks(abs); resolveErr == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func writeFileAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o750); err != nil { // #nosec G301 -- internal manifest directory
		return fmt.Errorf("create manifest directory %q: %w", dir, err)
	}
	tmpFile, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp manifest file in %q: %w", dir, err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp manifest file %q: %w", tmpPath, err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("sync temp manifest file %q: %w", tmpPath, err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp manifest file %q: %w", tmpPath, err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return fmt.Errorf("chmod temp manifest file %q: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("rename temp manifest file to %q: %w", targetPath, err)
	}
	cleanup = false
	return nil
}

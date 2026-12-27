// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package prescancache

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	golangprescan "github.com/eshu-hq/eshu/go/internal/parser/golang/prescan"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

// LoadForDelta loads a RepoCache and rejects commit-mismatched or empty
// HeadCommitSHA caches when expectedBaselineCommitSHA is non-empty (fenced
// deltas).
func LoadForDelta(
	cacheDir, scopeID, repoRoot, goModDigest, parserVersion, discoveryConfigDigest, expectedBaselineCommitSHA string,
) (*RepoCache, bool) {
	cache, ok := Load(cacheDir, scopeID, repoRoot, goModDigest, parserVersion, discoveryConfigDigest)
	if !ok {
		return nil, false
	}
	expected := strings.TrimSpace(expectedBaselineCommitSHA)
	if expected != "" && strings.TrimSpace(cache.HeadCommitSHA) != expected {
		return nil, false
	}
	return cache, true
}

// LoadForFencedFastPath loads and validates a warm RepoCache for the fenced
// discovery-skip fast path before walking the repository. It requires a
// non-empty expectedBaselineCommitSHA matching cache.HeadCommitSHA,
// HasSymlinks == false, matching SchemaVersion/ScopeID/RepoRoot/ParserVersion/
// DiscoveryConfigDigest, and a matching go.mod digest computed over
// cache.GoModRelPaths.
func LoadForFencedFastPath(
	cacheDir, scopeID, repoRoot, parserVersion, discoveryConfigDigest, expectedBaselineCommitSHA string,
) (*RepoCache, bool) {
	expected := strings.TrimSpace(expectedBaselineCommitSHA)
	if expected == "" {
		return nil, false
	}
	cache, ok := loadRaw(cacheDir, scopeID, repoRoot)
	if !ok {
		return nil, false
	}
	if cache.Version != SchemaVersion ||
		cache.ScopeID != strings.TrimSpace(scopeID) ||
		cache.RepoRoot != cleanRepoRoot(repoRoot) ||
		cache.ParserVersion != parserVersion ||
		cache.DiscoveryConfigDigest != discoveryConfigDigest ||
		strings.TrimSpace(cache.HeadCommitSHA) != expected ||
		cache.HasSymlinks {
		return nil, false
	}
	goModDigest, err := ComputeGoModDigestForRelPaths(repoRoot, cache.GoModRelPaths)
	if err != nil || goModDigest != cache.GoModDigest {
		return nil, false
	}
	ensureCacheMaps(cache)
	return cache, true
}

// Load reads and validates a RepoCache from cacheDir. Missing, corrupt,
// wrong-version, wrong-scope, wrong-root, mismatched go.mod, mismatched
// parserVersion, or mismatched discoveryConfigDigest caches return (nil, false).
func Load(cacheDir, scopeID, repoRoot, goModDigest, parserVersion, discoveryConfigDigest string) (*RepoCache, bool) {
	cache, ok := loadRaw(cacheDir, scopeID, repoRoot)
	if !ok {
		return nil, false
	}
	if cache.Version != SchemaVersion ||
		cache.ScopeID != strings.TrimSpace(scopeID) ||
		cache.RepoRoot != cleanRepoRoot(repoRoot) ||
		cache.GoModDigest != goModDigest ||
		cache.ParserVersion != parserVersion ||
		cache.DiscoveryConfigDigest != discoveryConfigDigest {
		return nil, false
	}
	ensureCacheMaps(cache)
	return cache, true
}

func loadRaw(cacheDir, scopeID, repoRoot string) (*RepoCache, bool) {
	if strings.TrimSpace(cacheDir) == "" {
		return nil, false
	}
	raw, err := os.ReadFile(CachePath(cacheDir, scopeID, repoRoot)) // #nosec G304 -- internal cache path derived from CacheDir and SHA-256 key
	if err != nil {
		return nil, false
	}
	var cache RepoCache
	if err := json.Unmarshal(raw, &cache); err != nil {
		return nil, false
	}
	return &cache, true
}

func ensureCacheMaps(cache *RepoCache) {
	if cache.ImportFileStats == nil {
		cache.ImportFileStats = make(map[string]FileStat)
	}
	if cache.GoFileStats == nil {
		cache.GoFileStats = make(map[string]FileStat)
	}
	if cache.ImportNamesByRelPath == nil {
		cache.ImportNamesByRelPath = make(map[string][]string)
	}
	if cache.GoEvidenceByRelPath == nil {
		cache.GoEvidenceByRelPath = make(map[string]*golangprescan.PrescanFileEvidence)
	}
	if cache.GoChainedByRelPath == nil {
		cache.GoChainedByRelPath = make(map[string]shared.GoDirectMethodCallRoots)
	}
	if cache.GoPkgInterfaceDigests == nil {
		cache.GoPkgInterfaceDigests = make(map[string]string)
	}
}

// Save atomically persists cache to <cacheDir>/<repo-key>.json.
func Save(cacheDir string, cache *RepoCache) error {
	if strings.TrimSpace(cacheDir) == "" || cache == nil {
		return nil
	}
	cache.Version = SchemaVersion
	data, err := json.Marshal(cache)
	if err != nil {
		return fmt.Errorf("marshal prescan cache: %w", err)
	}
	return writeFileAtomic(CachePath(cacheDir, cache.ScopeID, cache.RepoRoot), data)
}

func writeFileAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o750); err != nil { // #nosec G301 -- internal prescan cache directory
		return fmt.Errorf("create prescan cache dir %q: %w", dir, err)
	}
	tmpFile, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp prescan cache file: %w", err)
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
		return fmt.Errorf("write temp prescan cache %q: %w", tmpPath, err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("sync temp prescan cache %q: %w", tmpPath, err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp prescan cache %q: %w", tmpPath, err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return fmt.Errorf("chmod temp prescan cache %q: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("rename prescan cache %q -> %q: %w", tmpPath, targetPath, err)
	}
	cleanup = false
	return nil
}

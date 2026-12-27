// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package prescancache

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

	golangprescan "github.com/eshu-hq/eshu/go/internal/parser/golang/prescan"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

const (
	// SchemaVersion is the on-disk schema version for per-repo pre-scan caches.
	SchemaVersion = 1
	// CacheDirName is the directory under ReposDir storing per-repo pre-scan caches.
	CacheDirName = ".eshu-prescan-cache"
)

// FileStat records the size and mtime of a cached pre-scan input file so
// disk drift (e.g. a failed delta followed by a revert) invalidates stale
// cached entries automatically.
type FileStat struct {
	Size          int64 `json:"size"`
	MtimeUnixNano int64 `json:"mtime_unix_nano"`
}

// RepoCache stores per-file pre-scan outputs for one repository.
// ImportFileStats and GoFileStats are tracked separately so updating one
// pre-scan pass's stats never masks disk drift from the other pass.
type RepoCache struct {
	Version               int                                           `json:"version"`
	RepoRoot              string                                        `json:"repo_root"`
	GoModDigest           string                                        `json:"go_mod_digest"`
	ParserVersion         string                                        `json:"parser_version"`
	HeadCommitSHA         string                                        `json:"head_commit_sha,omitempty"`
	ImportFileStats       map[string]FileStat                           `json:"import_file_stats,omitempty"`
	GoFileStats           map[string]FileStat                           `json:"go_file_stats,omitempty"`
	ImportNamesByRelPath  map[string][]string                           `json:"import_names_by_rel_path"`
	GoEvidenceByRelPath   map[string]*golangprescan.PrescanFileEvidence `json:"go_evidence_by_rel_path"`
	GoChainedByRelPath    map[string]shared.GoDirectMethodCallRoots     `json:"go_chained_by_rel_path"`
	GoPkgInterfaceDigests map[string]string                             `json:"go_pkg_interface_digests"`
}

// RepoKey returns a deterministic filename-safe key for repoRoot.
func RepoKey(repoRoot string) string {
	sum := sha256.Sum256([]byte(cleanRepoRoot(repoRoot)))
	return hex.EncodeToString(sum[:])
}

// CachePath returns the atomic cache file path for repoRoot inside cacheDir.
func CachePath(cacheDir, repoRoot string) string {
	return filepath.Join(cacheDir, RepoKey(repoRoot)+".json")
}

// ComputeGoModDigest hashes all go.mod files discovered under repoRoot (plus
// <repoRoot>/go.mod if present) so any module-path change invalidates cached
// Go semantic roots cleanly.
func ComputeGoModDigest(repoRoot string, discoveredAbsPaths []string) (string, error) {
	resolvedRoot := cleanRepoRoot(repoRoot)
	goModSet := make(map[string]string)
	addCandidate := func(absPath string) {
		if filepath.Base(absPath) != "go.mod" {
			return
		}
		rel, err := relSlashPath(resolvedRoot, absPath)
		if err != nil {
			return
		}
		goModSet[rel] = absPath
	}
	for _, p := range discoveredAbsPaths {
		addCandidate(p)
	}
	rootGoMod := filepath.Join(resolvedRoot, "go.mod")
	if info, err := os.Stat(rootGoMod); err == nil && info.Mode().IsRegular() {
		addCandidate(rootGoMod)
	}
	rels := make([]string, 0, len(goModSet))
	for rel := range goModSet {
		rels = append(rels, rel)
	}
	sort.Strings(rels)

	h := sha256.New()
	for _, rel := range rels {
		data, err := os.ReadFile(goModSet[rel]) // #nosec G304 -- go.mod file under indexed repository root
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", fmt.Errorf("read go.mod %q: %w", goModSet[rel], err)
		}
		_, _ = h.Write([]byte(rel))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// InterfaceReturnsDigest returns a deterministic digest for one package's
// LocalInterfaceImportedMethodReturns map. Empty maps digest to "".
func InterfaceReturnsDigest(returns map[string]string) string {
	if len(returns) == 0 {
		return ""
	}
	keys := make([]string, 0, len(returns))
	for k := range returns {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	h := sha256.New()
	for _, k := range keys {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(returns[k]))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// NewEmpty constructs an initialized empty RepoCache for repoRoot, goModDigest,
// and parserVersion.
func NewEmpty(repoRoot, goModDigest, parserVersion string) *RepoCache {
	return &RepoCache{
		Version:               SchemaVersion,
		RepoRoot:              cleanRepoRoot(repoRoot),
		GoModDigest:           goModDigest,
		ParserVersion:         parserVersion,
		ImportFileStats:       make(map[string]FileStat),
		GoFileStats:           make(map[string]FileStat),
		ImportNamesByRelPath:  make(map[string][]string),
		GoEvidenceByRelPath:   make(map[string]*golangprescan.PrescanFileEvidence),
		GoChainedByRelPath:    make(map[string]shared.GoDirectMethodCallRoots),
		GoPkgInterfaceDigests: make(map[string]string),
	}
}

// LoadForDelta loads a RepoCache and additionally rejects commit-mismatched
// caches when expectedBaselineCommitSHA is non-empty (e.g. a failed prior delta
// wrote a cache for a commit that never activated in Postgres).
func LoadForDelta(cacheDir, repoRoot, goModDigest, parserVersion, expectedBaselineCommitSHA string) (*RepoCache, bool) {
	cache, ok := Load(cacheDir, repoRoot, goModDigest, parserVersion)
	if !ok {
		return nil, false
	}
	expected := strings.TrimSpace(expectedBaselineCommitSHA)
	if expected != "" && strings.TrimSpace(cache.HeadCommitSHA) != "" && strings.TrimSpace(cache.HeadCommitSHA) != expected {
		return nil, false
	}
	return cache, true
}

// Load reads and validates a RepoCache from cacheDir. Missing, corrupt,
// wrong-version, wrong-root, mismatched go.mod, or mismatched parserVersion
// caches return (nil, false).
func Load(cacheDir, repoRoot, goModDigest, parserVersion string) (*RepoCache, bool) {
	if strings.TrimSpace(cacheDir) == "" {
		return nil, false
	}
	raw, err := os.ReadFile(CachePath(cacheDir, repoRoot)) // #nosec G304 -- internal cache path derived from CacheDir and SHA-256 key
	if err != nil {
		return nil, false
	}
	var cache RepoCache
	if err := json.Unmarshal(raw, &cache); err != nil {
		return nil, false
	}
	if cache.Version != SchemaVersion ||
		cache.RepoRoot != cleanRepoRoot(repoRoot) ||
		cache.GoModDigest != goModDigest ||
		cache.ParserVersion != parserVersion {
		return nil, false
	}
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
	return &cache, true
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
	return writeFileAtomic(CachePath(cacheDir, cache.RepoRoot), data)
}

// EvictDeleted removes deleted and no-longer-present paths from cache.
func (c *RepoCache) EvictDeleted(deletedRelPaths []string, currentAbsPaths []string) {
	if c == nil {
		return
	}
	for _, rel := range deletedRelPaths {
		norm := filepath.ToSlash(filepath.Clean(rel))
		delete(c.ImportFileStats, norm)
		delete(c.GoFileStats, norm)
		delete(c.ImportNamesByRelPath, norm)
		delete(c.GoEvidenceByRelPath, norm)
		delete(c.GoChainedByRelPath, norm)
	}
	if len(currentAbsPaths) == 0 {
		return
	}
	present := make(map[string]struct{}, len(currentAbsPaths))
	for _, absPath := range currentAbsPaths {
		if rel, err := relSlashPath(c.RepoRoot, absPath); err == nil {
			present[rel] = struct{}{}
		}
	}
	for rel := range c.ImportFileStats {
		if _, ok := present[rel]; !ok {
			delete(c.ImportFileStats, rel)
		}
	}
	for rel := range c.GoFileStats {
		if _, ok := present[rel]; !ok {
			delete(c.GoFileStats, rel)
		}
	}
	for rel := range c.ImportNamesByRelPath {
		if _, ok := present[rel]; !ok {
			delete(c.ImportNamesByRelPath, rel)
		}
	}
	for rel := range c.GoEvidenceByRelPath {
		if _, ok := present[rel]; !ok {
			delete(c.GoEvidenceByRelPath, rel)
		}
	}
	for rel := range c.GoChainedByRelPath {
		if _, ok := present[rel]; !ok {
			delete(c.GoChainedByRelPath, rel)
		}
	}
}

func cleanRepoRoot(repoRoot string) string {
	abs, err := filepath.Abs(strings.TrimSpace(repoRoot))
	if err != nil {
		return filepath.Clean(repoRoot)
	}
	if resolved, resolveErr := filepath.EvalSymlinks(abs); resolveErr == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func relSlashPath(repoRoot, absPath string) (string, error) {
	resolved, err := filepath.Abs(absPath)
	if err != nil {
		return "", fmt.Errorf("resolve abs path %q: %w", absPath, err)
	}
	rel, err := filepath.Rel(repoRoot, resolved)
	if err != nil {
		return "", fmt.Errorf("relative path %q under %q: %w", resolved, repoRoot, err)
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/") {
		return "", fmt.Errorf("path %q outside repo root %q", absPath, repoRoot)
	}
	return rel, nil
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

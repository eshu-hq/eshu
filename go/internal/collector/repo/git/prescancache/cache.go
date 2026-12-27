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
	"slices"
	"sort"
	"strings"

	golangprescan "github.com/eshu-hq/eshu/go/internal/parser/golang/prescan"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

const (
	// SchemaVersion is the on-disk schema version for per-repo pre-scan caches.
	SchemaVersion = 2
	// CacheDirName is the directory under ReposDir storing per-repo pre-scan caches.
	CacheDirName = ".eshu-prescan-cache"
)

// FileStat records the size, mtime, and capped content SHA-256 of a cached
// pre-scan input file so disk drift (e.g. a failed delta followed by a revert)
// invalidates stale cached entries while mtime-only touches heal without
// re-parsing.
type FileStat struct {
	Size          int64  `json:"size"`
	MtimeUnixNano int64  `json:"mtime_unix_nano"`
	SHA256        string `json:"sha256,omitempty"`
}

// RepoCache stores per-file pre-scan outputs and discovery metadata for one
// scoped repository. ImportFileStats and GoFileStats are tracked separately so
// updating one pre-scan pass's stats never masks disk drift from the other pass.
type RepoCache struct {
	Version                   int                                           `json:"version"`
	ScopeID                   string                                        `json:"scope_id"`
	RepoRoot                  string                                        `json:"repo_root"`
	GoModDigest               string                                        `json:"go_mod_digest"`
	ParserVersion             string                                        `json:"parser_version"`
	DiscoveryConfigDigest     string                                        `json:"discovery_config_digest"`
	HeadCommitSHA             string                                        `json:"head_commit_sha,omitempty"`
	HasSymlinks               bool                                          `json:"has_symlinks"`
	DiscoveredPreScanRelPaths []string                                      `json:"discovered_prescan_rel_paths,omitempty"`
	GoModRelPaths             []string                                      `json:"go_mod_rel_paths,omitempty"`
	ImportFileStats           map[string]FileStat                           `json:"import_file_stats,omitempty"`
	GoFileStats               map[string]FileStat                           `json:"go_file_stats,omitempty"`
	ImportNamesByRelPath      map[string][]string                           `json:"import_names_by_rel_path"`
	GoEvidenceByRelPath       map[string]*golangprescan.PrescanFileEvidence `json:"go_evidence_by_rel_path"`
	GoChainedByRelPath        map[string]shared.GoDirectMethodCallRoots     `json:"go_chained_by_rel_path"`
	GoPkgInterfaceDigests     map[string]string                             `json:"go_pkg_interface_digests"`
}

// RepoKey returns a deterministic filename-safe key for (scopeID, repoRoot).
func RepoKey(scopeID, repoRoot string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(strings.TrimSpace(scopeID)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(cleanRepoRoot(repoRoot)))
	return hex.EncodeToString(h.Sum(nil))
}

// CachePath returns the atomic cache file path for (scopeID, repoRoot) inside
// cacheDir.
func CachePath(cacheDir, scopeID, repoRoot string) string {
	return filepath.Join(cacheDir, RepoKey(scopeID, repoRoot)+".json")
}

// ExtractGoModRelPaths returns sorted, unique repository-relative slash paths
// for every go.mod file present in discoveredAbsPaths plus <repoRoot>/go.mod if
// it exists as a regular file.
func ExtractGoModRelPaths(repoRoot string, discoveredAbsPaths []string) []string {
	resolvedRoot := cleanRepoRoot(repoRoot)
	relSet := make(map[string]struct{})
	addCandidate := func(absPath string) {
		if filepath.Base(absPath) != "go.mod" {
			return
		}
		rel, err := relSlashPath(resolvedRoot, absPath)
		if err != nil {
			return
		}
		relSet[rel] = struct{}{}
	}
	for _, p := range discoveredAbsPaths {
		addCandidate(p)
	}
	rootGoMod := filepath.Join(resolvedRoot, "go.mod")
	if info, err := os.Stat(rootGoMod); err == nil && info.Mode().IsRegular() {
		addCandidate(rootGoMod)
	}
	rels := make([]string, 0, len(relSet))
	for rel := range relSet {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	return rels
}

// ComputeGoModDigestForRelPaths hashes the specified repository-relative go.mod
// paths (plus <repoRoot>/go.mod if present) in the exact same deterministic
// SHA-256 format as ComputeGoModDigest, without requiring a full discovered
// path slice.
func ComputeGoModDigestForRelPaths(repoRoot string, goModRelPaths []string) (string, error) {
	resolvedRoot := cleanRepoRoot(repoRoot)
	relSet := make(map[string]struct{}, len(goModRelPaths)+1)
	for _, rawRel := range goModRelPaths {
		norm := normalizeRelPath(rawRel)
		if norm == "" || filepath.Base(norm) != "go.mod" {
			continue
		}
		relSet[norm] = struct{}{}
	}
	rootGoMod := filepath.Join(resolvedRoot, "go.mod")
	if info, err := os.Stat(rootGoMod); err == nil && info.Mode().IsRegular() {
		relSet["go.mod"] = struct{}{}
	}
	rels := make([]string, 0, len(relSet))
	for rel := range relSet {
		rels = append(rels, rel)
	}
	sort.Strings(rels)

	h := sha256.New()
	for _, rel := range rels {
		absPath := filepath.Join(resolvedRoot, filepath.FromSlash(rel))
		data, err := shared.ReadFileCapped(absPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", fmt.Errorf("read go.mod %q: %w", absPath, err)
		}
		_, _ = h.Write([]byte(rel))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ComputeGoModDigest hashes all go.mod files discovered under repoRoot (plus
// <repoRoot>/go.mod if present) so any module-path change invalidates cached
// Go semantic roots cleanly.
func ComputeGoModDigest(repoRoot string, discoveredAbsPaths []string) (string, error) {
	return ComputeGoModDigestForRelPaths(repoRoot, ExtractGoModRelPaths(repoRoot, discoveredAbsPaths))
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

// NewEmpty constructs an initialized empty RepoCache for scopeID, repoRoot,
// goModDigest, parserVersion, and discoveryConfigDigest.
func NewEmpty(scopeID, repoRoot, goModDigest, parserVersion, discoveryConfigDigest string) *RepoCache {
	return &RepoCache{
		Version:               SchemaVersion,
		ScopeID:               strings.TrimSpace(scopeID),
		RepoRoot:              cleanRepoRoot(repoRoot),
		GoModDigest:           goModDigest,
		ParserVersion:         parserVersion,
		DiscoveryConfigDigest: discoveryConfigDigest,
		ImportFileStats:       make(map[string]FileStat),
		GoFileStats:           make(map[string]FileStat),
		ImportNamesByRelPath:  make(map[string][]string),
		GoEvidenceByRelPath:   make(map[string]*golangprescan.PrescanFileEvidence),
		GoChainedByRelPath:    make(map[string]shared.GoDirectMethodCallRoots),
		GoPkgInterfaceDigests: make(map[string]string),
	}
}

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

// SetDiscoveredPreScanAbsPaths replaces DiscoveredPreScanRelPaths with sorted,
// unique repo-relative paths derived from absPaths.
func (c *RepoCache) SetDiscoveredPreScanAbsPaths(absPaths []string) {
	if c == nil {
		return
	}
	set := make(map[string]struct{}, len(absPaths))
	for _, absPath := range absPaths {
		if rel, err := relSlashPath(c.RepoRoot, absPath); err == nil {
			set[rel] = struct{}{}
		}
	}
	rels := make([]string, 0, len(set))
	for rel := range set {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	c.DiscoveredPreScanRelPaths = rels
}

// UpdateDiscoveredPreScanRelPaths updates DiscoveredPreScanRelPaths for a delta
// by removing every path in allRemovedRels, merging every admitted parser
// pre-scan path in admittedParserAbsPaths, removing every path in
// skippedAbsPaths, and keeping sorted unique order.
func (c *RepoCache) UpdateDiscoveredPreScanRelPaths(
	allRemovedRels []string,
	admittedParserAbsPaths []string,
	skippedAbsPaths []string,
) {
	if c == nil {
		return
	}
	set := make(map[string]struct{}, len(c.DiscoveredPreScanRelPaths)+len(admittedParserAbsPaths))
	for _, rel := range c.DiscoveredPreScanRelPaths {
		if norm := normalizeRelPath(rel); norm != "" {
			set[norm] = struct{}{}
		}
	}
	for _, rel := range allRemovedRels {
		if norm := normalizeRelPath(rel); norm != "" {
			delete(set, norm)
		}
	}
	for _, absPath := range admittedParserAbsPaths {
		if rel, err := relSlashPath(c.RepoRoot, absPath); err == nil {
			set[rel] = struct{}{}
		}
	}
	for _, absPath := range skippedAbsPaths {
		if rel, err := relSlashPath(c.RepoRoot, absPath); err == nil {
			delete(set, rel)
		}
	}
	rels := make([]string, 0, len(set))
	for rel := range set {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	c.DiscoveredPreScanRelPaths = rels
}

// DiscoveredPreScanAbsPaths materializes sorted absolute paths under c.RepoRoot
// for every entry in DiscoveredPreScanRelPaths.
func (c *RepoCache) DiscoveredPreScanAbsPaths() []string {
	if c == nil || len(c.DiscoveredPreScanRelPaths) == 0 {
		return nil
	}
	paths := make([]string, 0, len(c.DiscoveredPreScanRelPaths))
	for _, rel := range c.DiscoveredPreScanRelPaths {
		if norm := normalizeRelPath(rel); norm != "" {
			paths = append(paths, filepath.Join(c.RepoRoot, filepath.FromSlash(norm)))
		}
	}
	slices.Sort(paths)
	return paths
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

func normalizeRelPath(rawRel string) string {
	norm := filepath.ToSlash(filepath.Clean(strings.TrimSpace(rawRel)))
	if norm == "" || norm == "." || norm == ".." || strings.HasPrefix(norm, "../") || strings.HasPrefix(norm, "/") {
		return ""
	}
	return norm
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

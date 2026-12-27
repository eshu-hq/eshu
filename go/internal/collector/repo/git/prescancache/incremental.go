// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package prescancache

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser"
	golangparser "github.com/eshu-hq/eshu/go/internal/parser/golang"
	golangprescan "github.com/eshu-hq/eshu/go/internal/parser/golang/prescan"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

// ImportScanResult returns the rebuilt ImportsMap along with the per-file stats
// and oversize skips produced by files scanned in this cycle.
type ImportScanResult struct {
	ImportsMap   map[string][]string
	Stats        []parser.PreScanFileStat
	Skips        []parser.PreScanSkip
	ScannedCount int
	CacheHit     bool
}

// GoSemanticScanResult returns the rebuilt GoPackageSemanticRoots and counts of
// files scanned in Pass 1 and Pass 5 for observability and testing.
type GoSemanticScanResult struct {
	Roots             parser.GoPackageSemanticRoots
	Pass1ScannedCount int
	Pass5ScannedCount int
	CacheHit          bool
}

// RunImportPreScan updates ImportNamesByRelPath for a delta (scanning only
// changed/missing files plus same-package .kt siblings on .kt changes) or a
// full scan (scanning legacyFullAbsPaths), and rebuilds the sorted ImportsMap.
//
// When fencedFastPath is true on a warm delta, unchanged files skip os.Stat
// checks completely; only changedRelPaths are hashed/re-scanned (skipping
// redundant re-parsing when SHA256 matches the cached digest). When
// fencedFastPath is false, unchanged files check (Size, MtimeUnixNano) and heal
// mtime-only drift via capped SHA-256 without re-parsing.
func RunImportPreScan(
	engine *parser.Engine,
	cache *RepoCache,
	isDelta bool,
	cacheLoaded bool,
	fencedFastPath bool,
	allPreScanAbsPaths []string,
	legacyFullAbsPaths []string,
	changedRelPaths []string,
	deletedRelPaths []string,
	workers int,
) (ImportScanResult, error) {
	resolvedRoot := cache.RepoRoot
	var scanPaths []string
	cacheHit := false

	if isDelta && cacheLoaded {
		cache.EvictDeleted(deletedRelPaths, allPreScanAbsPaths)
		rawChangedSet := toRelSet(changedRelPaths)
		effectiveChangedSet := make(map[string]struct{}, len(rawChangedSet))

		for _, absPath := range allPreScanAbsPaths {
			rel, err := relSlashPath(resolvedRoot, absPath)
			if err != nil {
				continue
			}
			if _, cached := cache.ImportNamesByRelPath[rel]; !cached {
				effectiveChangedSet[rel] = struct{}{}
				continue
			}
			if _, inChanged := rawChangedSet[rel]; inChanged {
				if !cachedFileHashMatchesAndRefresh(cache.ImportFileStats, rel, absPath) {
					effectiveChangedSet[rel] = struct{}{}
				}
				continue
			}
			if !fencedFastPath && !cachedFileStatMatchesOrHeals(cache.ImportFileStats, rel, absPath) {
				effectiveChangedSet[rel] = struct{}{}
			}
		}
		ktChangedDirs := kotlinChangedDirsFromSet(effectiveChangedSet, deletedRelPaths)

		for _, absPath := range allPreScanAbsPaths {
			rel, err := relSlashPath(resolvedRoot, absPath)
			if err != nil {
				continue
			}
			_, needsScan := effectiveChangedSet[rel]
			if !needsScan && isKotlinPath(rel) {
				_, needsScan = ktChangedDirs[filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel)))]
			}
			if needsScan {
				scanPaths = append(scanPaths, absPath)
			}
		}
		cacheHit = true
	} else {
		cache.ImportNamesByRelPath = make(map[string][]string, len(allPreScanAbsPaths))
		cache.ImportFileStats = make(map[string]FileStat, len(allPreScanAbsPaths))
		scanPaths = legacyFullAbsPaths
	}

	var (
		results []parser.PreScanFileResult
		skips   []parser.PreScanSkip
		err     error
	)
	if len(scanPaths) > 0 {
		results, skips, err = engine.PreScanRepositoryFileResultsSkippingOversize(resolvedRoot, scanPaths, workers)
		if err != nil {
			return ImportScanResult{}, fmt.Errorf("prescan import names for %q: %w", resolvedRoot, err)
		}
	}
	stats := make([]parser.PreScanFileStat, 0, len(results))
	for _, r := range results {
		if rel, relErr := relSlashPath(resolvedRoot, r.Path); relErr == nil {
			names := make([]string, len(r.Names))
			copy(names, r.Names)
			cache.ImportNamesByRelPath[rel] = names
			cache.ImportFileStats = recordCachedFileStat(cache.ImportFileStats, rel, r.Path)
		}
		if stat, ok := r.Stat(); ok {
			stats = append(stats, stat)
		}
	}
	for _, skip := range skips {
		if rel, relErr := relSlashPath(resolvedRoot, skip.Path); relErr == nil {
			delete(cache.ImportNamesByRelPath, rel)
			delete(cache.ImportFileStats, rel)
		}
	}

	var importsMap map[string][]string
	if cacheHit {
		importsMap = BuildImportsMap(resolvedRoot, allPreScanAbsPaths, cache.ImportNamesByRelPath)
	} else {
		importsMap = BuildImportsMap(resolvedRoot, legacyFullAbsPaths, cache.ImportNamesByRelPath)
	}
	return ImportScanResult{
		ImportsMap:   importsMap,
		Stats:        stats,
		Skips:        skips,
		ScannedCount: len(scanPaths),
		CacheHit:     cacheHit,
	}, nil
}

// RecordDerivedImports stores parse-derived ImportsMap names for derive-eligible
// files (php/js/ts/tsx) into cache after full parsing completes.
func RecordDerivedImports(cache *RepoCache, deriveEligibleAbsPaths []string, parsedFiles []map[string]any) {
	if cache == nil {
		return
	}
	for _, absPath := range deriveEligibleAbsPaths {
		if rel, err := relSlashPath(cache.RepoRoot, absPath); err == nil {
			if _, exists := cache.ImportNamesByRelPath[rel]; !exists {
				cache.ImportNamesByRelPath[rel] = []string{}
			}
			cache.ImportFileStats = recordCachedFileStat(cache.ImportFileStats, rel, absPath)
		}
	}
	for _, parsed := range parsedFiles {
		lang, _ := parsed["lang"].(string)
		if !parser.IsDerivedPreScanLanguage(lang) {
			continue
		}
		absPath, _ := parsed["path"].(string)
		if absPath == "" {
			continue
		}
		rel, err := relSlashPath(cache.RepoRoot, absPath)
		if err != nil {
			continue
		}
		names := parser.DerivePreScanNames(parsed)
		if names == nil {
			names = []string{}
		}
		cache.ImportNamesByRelPath[rel] = names
	}
}

// BuildImportsMap reconstructs the sorted ImportsMap in memory from per-file
// cached names in caller-supplied file order.
func BuildImportsMap(repoRoot string, orderedAbsPaths []string, namesByRel map[string][]string) map[string][]string {
	resolvedRoot := cleanRepoRoot(repoRoot)
	importsMap := make(map[string][]string)
	for _, rawPath := range orderedAbsPaths {
		absPath, err := filepath.Abs(rawPath)
		if err != nil {
			absPath = rawPath
		}
		rel, err := relSlashPath(resolvedRoot, absPath)
		if err != nil {
			continue
		}
		names, ok := namesByRel[rel]
		if !ok || len(names) == 0 {
			continue
		}
		for _, name := range names {
			importsMap[name] = append(importsMap[name], absPath)
		}
	}
	for _, paths := range importsMap {
		slices.Sort(paths)
	}
	return importsMap
}

// RunGoSemanticPreScan updates Go Pass 1 and Pass 5 caches incrementally on
// deltas (running Pass 5 only on changed Go files in packages with unchanged
// InterfaceReturnsDigest, or all files in packages whose digest changed) and
// aggregates GoPackageSemanticRoots in memory.
//
// When fencedFastPath is true on a warm delta, unchanged Go files skip os.Stat
// checks completely; only changedRelPaths are hashed/re-scanned. When
// fencedFastPath is false, unchanged Go files check (Size, MtimeUnixNano) and
// heal mtime-only drift via capped SHA-256 without re-parsing.
func RunGoSemanticPreScan(
	engine *parser.Engine,
	cache *RepoCache,
	isDelta bool,
	cacheLoaded bool,
	fencedFastPath bool,
	allPreScanAbsPaths []string,
	changedRelPaths []string,
	deletedRelPaths []string,
	workers int,
) (GoSemanticScanResult, error) {
	resolvedRoot := cache.RepoRoot
	goAbsPaths, err := engine.ResolveGoPrescanPaths(resolvedRoot, allPreScanAbsPaths)
	if err != nil {
		return GoSemanticScanResult{}, fmt.Errorf("resolve go prescan paths for %q: %w", resolvedRoot, err)
	}
	if len(goAbsPaths) == 0 {
		cache.GoFileStats = make(map[string]FileStat)
		cache.GoEvidenceByRelPath = make(map[string]*golangprescan.PrescanFileEvidence)
		cache.GoChainedByRelPath = make(map[string]shared.GoDirectMethodCallRoots)
		cache.GoPkgInterfaceDigests = make(map[string]string)
		return GoSemanticScanResult{
			Roots:    make(parser.GoPackageSemanticRoots),
			CacheHit: isDelta && cacheLoaded,
		}, nil
	}

	rawChangedSet := toRelSet(changedRelPaths)
	effectiveChangedSet := make(map[string]struct{}, len(rawChangedSet))
	var pass1Targets []string
	cacheHit := false

	if isDelta && cacheLoaded {
		cache.EvictDeleted(deletedRelPaths, allPreScanAbsPaths)
		for _, absPath := range goAbsPaths {
			rel, relErr := relSlashPath(resolvedRoot, absPath)
			if relErr != nil {
				continue
			}
			_, cached := cache.GoEvidenceByRelPath[rel]
			if !cached {
				effectiveChangedSet[rel] = struct{}{}
				pass1Targets = append(pass1Targets, absPath)
				continue
			}
			if _, inChanged := rawChangedSet[rel]; inChanged {
				if !cachedFileHashMatchesAndRefresh(cache.GoFileStats, rel, absPath) {
					effectiveChangedSet[rel] = struct{}{}
					pass1Targets = append(pass1Targets, absPath)
				}
				continue
			}
			if !fencedFastPath && !cachedFileStatMatchesOrHeals(cache.GoFileStats, rel, absPath) {
				effectiveChangedSet[rel] = struct{}{}
				pass1Targets = append(pass1Targets, absPath)
			}
		}
		cacheHit = true
	} else {
		cache.GoEvidenceByRelPath = make(map[string]*golangprescan.PrescanFileEvidence, len(goAbsPaths))
		cache.GoFileStats = make(map[string]FileStat, len(goAbsPaths))
		cache.GoChainedByRelPath = make(map[string]shared.GoDirectMethodCallRoots)
		cache.GoPkgInterfaceDigests = make(map[string]string)
		pass1Targets = goAbsPaths
	}

	if len(pass1Targets) > 0 {
		scannedEvidence, err := engine.PreScanGoFileEvidence(resolvedRoot, pass1Targets, workers)
		if err != nil {
			return GoSemanticScanResult{}, fmt.Errorf("prescan go file evidence for %q: %w", resolvedRoot, err)
		}
		for absPath, evidence := range scannedEvidence {
			if rel, relErr := relSlashPath(resolvedRoot, absPath); relErr == nil {
				cache.GoEvidenceByRelPath[rel] = evidence
				cache.GoFileStats = recordCachedFileStat(cache.GoFileStats, rel, absPath)
			}
		}
	}

	evidenceByAbs := make(map[string]*golangprescan.PrescanFileEvidence, len(goAbsPaths))
	for _, absPath := range goAbsPaths {
		if rel, relErr := relSlashPath(resolvedRoot, absPath); relErr == nil {
			evidenceByAbs[absPath] = cache.GoEvidenceByRelPath[rel]
		}
	}

	packageInterfaceReturns := parser.AggregateGoPackageInterfaceReturns(goAbsPaths, evidenceByAbs)
	nextPkgDigests := make(map[string]string)
	for _, absPath := range goAbsPaths {
		pkgDir := filepath.Dir(absPath)
		pkgRel := pkgRelDir(resolvedRoot, pkgDir)
		if _, done := nextPkgDigests[pkgRel]; !done {
			nextPkgDigests[pkgRel] = InterfaceReturnsDigest(packageInterfaceReturns[pkgDir])
		}
	}

	var pass5Targets []string
	for _, absPath := range goAbsPaths {
		rel, relErr := relSlashPath(resolvedRoot, absPath)
		if relErr != nil {
			continue
		}
		pkgDir := filepath.Dir(absPath)
		pkgRel := pkgRelDir(resolvedRoot, pkgDir)
		if len(packageInterfaceReturns[pkgDir]) == 0 {
			delete(cache.GoChainedByRelPath, rel)
			continue
		}
		digestChanged := !cacheHit || nextPkgDigests[pkgRel] != cache.GoPkgInterfaceDigests[pkgRel]
		_, hasCachedChained := cache.GoChainedByRelPath[rel]
		_, fileChanged := effectiveChangedSet[rel]
		if digestChanged || !hasCachedChained || fileChanged {
			pass5Targets = append(pass5Targets, absPath)
		}
	}

	if len(pass5Targets) > 0 {
		scannedChained, err := engine.PreScanGoChainedMethodCallRoots(resolvedRoot, pass5Targets, packageInterfaceReturns, workers)
		if err != nil {
			return GoSemanticScanResult{}, fmt.Errorf("prescan go chained method call roots for %q: %w", resolvedRoot, err)
		}
		for _, absPath := range pass5Targets {
			if rel, relErr := relSlashPath(resolvedRoot, absPath); relErr == nil {
				roots := scannedChained[absPath]
				if roots == nil {
					roots = golangparser.GoDirectMethodCallRoots{}
				}
				cache.GoChainedByRelPath[rel] = shared.GoDirectMethodCallRoots(roots)
			}
		}
	}
	cache.GoPkgInterfaceDigests = nextPkgDigests

	chainedByAbs := make(map[string]golangparser.GoDirectMethodCallRoots, len(goAbsPaths))
	for _, absPath := range goAbsPaths {
		if rel, relErr := relSlashPath(resolvedRoot, absPath); relErr == nil {
			if roots, ok := cache.GoChainedByRelPath[rel]; ok && len(roots) > 0 {
				chainedByAbs[absPath] = golangparser.GoDirectMethodCallRoots(roots)
			}
		}
	}

	roots, err := parser.AggregateGoPackageSemanticRoots(resolvedRoot, goAbsPaths, evidenceByAbs, chainedByAbs)
	if err != nil {
		return GoSemanticScanResult{}, fmt.Errorf("aggregate go package semantic roots for %q: %w", resolvedRoot, err)
	}
	return GoSemanticScanResult{
		Roots:             roots,
		Pass1ScannedCount: len(pass1Targets),
		Pass5ScannedCount: len(pass5Targets),
		CacheHit:          cacheHit,
	}, nil
}

func pkgRelDir(repoRoot, pkgDir string) string {
	rel, err := filepath.Rel(repoRoot, pkgDir)
	if err != nil {
		return filepath.ToSlash(filepath.Clean(pkgDir))
	}
	return filepath.ToSlash(filepath.Clean(rel))
}

func toRelSet(relPaths []string) map[string]struct{} {
	set := make(map[string]struct{}, len(relPaths))
	for _, p := range relPaths {
		norm := filepath.ToSlash(filepath.Clean(p))
		if norm != "" && norm != "." {
			set[norm] = struct{}{}
		}
	}
	return set
}

func isKotlinPath(rel string) bool {
	ext := strings.ToLower(filepath.Ext(rel))
	return ext == ".kt" || ext == ".kts"
}

func kotlinChangedDirsFromSet(changedSet map[string]struct{}, deletedRelPaths []string) map[string]struct{} {
	dirs := make(map[string]struct{})
	for norm := range changedSet {
		if isKotlinPath(norm) {
			dirs[filepath.ToSlash(filepath.Dir(filepath.FromSlash(norm)))] = struct{}{}
		}
	}
	for _, p := range deletedRelPaths {
		norm := filepath.ToSlash(filepath.Clean(p))
		if isKotlinPath(norm) {
			dirs[filepath.ToSlash(filepath.Dir(filepath.FromSlash(norm)))] = struct{}{}
		}
	}
	return dirs
}

func hashFileCapped(absPath string) (string, bool) {
	data, err := shared.ReadFileCapped(absPath)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), true
}

// cachedFileHashMatchesAndRefresh reports whether absPath's current capped
// SHA-256 matches the cached digest, refreshing Size and MtimeUnixNano in
// place when it does.
func cachedFileHashMatchesAndRefresh(stats map[string]FileStat, rel, absPath string) bool {
	if stats == nil {
		return false
	}
	want, ok := stats[rel]
	if !ok || want.SHA256 == "" {
		return false
	}
	info, err := os.Stat(absPath)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	digest, ok := hashFileCapped(absPath)
	if !ok || digest != want.SHA256 {
		return false
	}
	stats[rel] = FileStat{
		Size:          info.Size(),
		MtimeUnixNano: info.ModTime().UnixNano(),
		SHA256:        digest,
	}
	return true
}

// cachedFileStatMatchesOrHeals reports whether absPath matches the cached
// (Size, MtimeUnixNano), or, when stat metadata drifted, whether its capped
// SHA-256 still matches the cached digest (healing Size and MtimeUnixNano in
// place without re-parsing).
func cachedFileStatMatchesOrHeals(stats map[string]FileStat, rel, absPath string) bool {
	if stats == nil {
		return false
	}
	want, ok := stats[rel]
	if !ok {
		return false
	}
	info, err := os.Stat(absPath)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if info.Size() == want.Size && info.ModTime().UnixNano() == want.MtimeUnixNano {
		return true
	}
	if want.SHA256 == "" {
		return false
	}
	digest, ok := hashFileCapped(absPath)
	if !ok || digest != want.SHA256 {
		return false
	}
	stats[rel] = FileStat{
		Size:          info.Size(),
		MtimeUnixNano: info.ModTime().UnixNano(),
		SHA256:        digest,
	}
	return true
}

func recordCachedFileStat(stats map[string]FileStat, rel, absPath string) map[string]FileStat {
	if stats == nil {
		stats = make(map[string]FileStat)
	}
	info, err := os.Stat(absPath)
	if err != nil || !info.Mode().IsRegular() {
		delete(stats, rel)
		return stats
	}
	digest, ok := hashFileCapped(absPath)
	if !ok {
		delete(stats, rel)
		return stats
	}
	stats[rel] = FileStat{
		Size:          info.Size(),
		MtimeUnixNano: info.ModTime().UnixNano(),
		SHA256:        digest,
	}
	return stats
}

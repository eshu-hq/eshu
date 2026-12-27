// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package prescancache

import (
	"fmt"
	"path/filepath"

	"github.com/eshu-hq/eshu/go/internal/parser"
	golangparser "github.com/eshu-hq/eshu/go/internal/parser/golang"
	golangprescan "github.com/eshu-hq/eshu/go/internal/parser/golang/prescan"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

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

	pass1Targets, effectiveChangedSet, cacheHit := selectGoPass1Targets(
		cache, isDelta, cacheLoaded, fencedFastPath,
		allPreScanAbsPaths, goAbsPaths, changedRelPaths, deletedRelPaths,
	)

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
	pass5Targets, nextPkgDigests := selectGoPass5Targets(
		cache, resolvedRoot, goAbsPaths, packageInterfaceReturns, effectiveChangedSet, cacheHit,
	)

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

func selectGoPass1Targets(
	cache *RepoCache,
	isDelta bool,
	cacheLoaded bool,
	fencedFastPath bool,
	allPreScanAbsPaths []string,
	goAbsPaths []string,
	changedRelPaths []string,
	deletedRelPaths []string,
) (pass1Targets []string, effectiveChangedSet map[string]struct{}, cacheHit bool) {
	resolvedRoot := cache.RepoRoot
	rawChangedSet := toRelSet(changedRelPaths)
	effectiveChangedSet = make(map[string]struct{}, len(rawChangedSet))
	if !isDelta || !cacheLoaded {
		cache.GoEvidenceByRelPath = make(map[string]*golangprescan.PrescanFileEvidence, len(goAbsPaths))
		cache.GoFileStats = make(map[string]FileStat, len(goAbsPaths))
		cache.GoChainedByRelPath = make(map[string]shared.GoDirectMethodCallRoots)
		cache.GoPkgInterfaceDigests = make(map[string]string)
		return goAbsPaths, effectiveChangedSet, false
	}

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
	return pass1Targets, effectiveChangedSet, true
}

func selectGoPass5Targets(
	cache *RepoCache,
	resolvedRoot string,
	goAbsPaths []string,
	packageInterfaceReturns map[string]map[string]string,
	effectiveChangedSet map[string]struct{},
	cacheHit bool,
) (pass5Targets []string, nextPkgDigests map[string]string) {
	nextPkgDigests = make(map[string]string)
	for _, absPath := range goAbsPaths {
		pkgDir := filepath.Dir(absPath)
		pkgRel := pkgRelDir(resolvedRoot, pkgDir)
		if _, done := nextPkgDigests[pkgRel]; !done {
			nextPkgDigests[pkgRel] = InterfaceReturnsDigest(packageInterfaceReturns[pkgDir])
		}
	}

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
	return pass5Targets, nextPkgDigests
}

func pkgRelDir(repoRoot, pkgDir string) string {
	rel, err := filepath.Rel(repoRoot, pkgDir)
	if err != nil {
		return filepath.ToSlash(filepath.Clean(pkgDir))
	}
	return filepath.ToSlash(filepath.Clean(rel))
}

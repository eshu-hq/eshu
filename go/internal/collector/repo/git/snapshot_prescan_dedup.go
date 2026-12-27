// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/prescancache"
	"github.com/eshu-hq/eshu/go/internal/parser"
)

// partitionPreScanFilesForDerive splits files into legacyFiles (still routed
// through Engine.PreScanRepositoryPathsWithWorkers) and deriveEligibleFiles
// (php, javascript, typescript, tsx — parser.IsDerivedPreScanLanguage), so
// the collector can skip a dedicated pre-scan tree-sitter pass for the
// languages proven (#4764) to reproduce their ImportsMap contribution from
// the parse-stage payload alone.
//
// deriveFromParseEnabled MUST be false whenever this generation's parse stage
// does not cover the same file set pre-scan does — i.e. any delta sync or
// selection with FileTargets set, where fullParserFiles (what pre-scan needs)
// is broader than parserFileSet.Files (what parse actually visits this cycle),
// or where a cached pre-scan already supplies derived-language symbols. Passing
// true in those cases would silently drop or duplicate ImportsMap entries for
// unchanged derive-eligible files. See snapshot_native.go's SnapshotRepository
// for the caller that decides this.
func partitionPreScanFilesForDerive(
	files []discovery.FileWithSize,
	registry parser.Registry,
	deriveFromParseEnabled bool,
) (legacyFiles []discovery.FileWithSize, deriveEligibleFiles []discovery.FileWithSize) {
	if !deriveFromParseEnabled {
		return files, nil
	}
	legacyFiles = make([]discovery.FileWithSize, 0, len(files))
	deriveEligibleFiles = make([]discovery.FileWithSize, 0, len(files))
	for _, file := range files {
		definition, ok := registry.LookupByPath(file.Path)
		if !ok || !parser.IsDerivedPreScanLanguage(definition.Language) {
			legacyFiles = append(legacyFiles, file)
			continue
		}
		deriveEligibleFiles = append(deriveEligibleFiles, file)
	}
	return legacyFiles, deriveEligibleFiles
}

// mergeParsedFilesIntoDerivedImportsMap folds every derive-eligible parsed
// payload's declaration names into importsMap, reproducing the ImportsMap
// contribution Engine.PreScanRepositoryPathsWithWorkers would have returned
// for those same files, without a second tree-sitter parse pass. Payloads for
// languages outside parser.IsDerivedPreScanLanguage are skipped: their
// ImportsMap contribution already came from the legacy pre-scan pass.
func mergeParsedFilesIntoDerivedImportsMap(importsMap map[string][]string, parsedFiles []map[string]any) {
	for _, parsed := range parsedFiles {
		language, _ := parsed["lang"].(string)
		if !parser.IsDerivedPreScanLanguage(language) {
			continue
		}
		absPath, _ := parsed["path"].(string)
		if absPath == "" {
			continue
		}
		for _, name := range parser.DerivePreScanNames(parsed) {
			importsMap[name] = append(importsMap[name], absPath)
		}
	}
}

// finalizeDerivedPreScanImportsMap sorts each name's path list, matching the
// deterministic ordering Engine.PreScanRepositoryPathsWithWorkers guarantees,
// so callers cannot observe an ordering difference between the legacy and
// derive-from-parse code paths.
func finalizeDerivedPreScanImportsMap(importsMap map[string][]string) {
	for _, paths := range importsMap {
		slices.Sort(paths)
	}
}

type snapshotPrescanSession struct {
	cacheDir    string
	cache       *prescancache.RepoCache
	cacheLoaded bool
	isDelta     bool
	changedRels []string
	deletedRels []string
}

func startSnapshotPrescanSession(
	ctx context.Context,
	logger *slog.Logger,
	cacheDir string,
	repoPath string,
	fullDiscoveredPaths []string,
	isDelta bool,
	expectedBaselineCommitSHA string,
	changedRels []string,
	deletedRels []string,
) snapshotPrescanSession {
	cacheDir = strings.TrimSpace(cacheDir)
	if cacheDir == "" {
		return snapshotPrescanSession{isDelta: isDelta}
	}
	goModDigest, err := prescancache.ComputeGoModDigest(repoPath, fullDiscoveredPaths)
	if err != nil {
		if logger != nil {
			logger.WarnContext(ctx, "compute prescan cache go.mod digest failed",
				slog.String("repo_path", repoPath),
				slog.String("error", err.Error()),
			)
		}
		return snapshotPrescanSession{isDelta: isDelta}
	}
	parserVersion := GenerationContentVersion()
	if isDelta {
		if loaded, ok := prescancache.LoadForDelta(cacheDir, repoPath, goModDigest, parserVersion, expectedBaselineCommitSHA); ok {
			return snapshotPrescanSession{
				cacheDir:    cacheDir,
				cache:       loaded,
				cacheLoaded: true,
				isDelta:     true,
				changedRels: changedRels,
				deletedRels: deletedRels,
			}
		}
	}
	return snapshotPrescanSession{
		cacheDir:    cacheDir,
		cache:       prescancache.NewEmpty(repoPath, goModDigest, parserVersion),
		cacheLoaded: false,
		isDelta:     isDelta,
		changedRels: changedRels,
		deletedRels: deletedRels,
	}
}

func (p *snapshotPrescanSession) runImportPreScan(
	engine *parser.Engine,
	repoPath string,
	allPreScanFiles []discovery.FileWithSize,
	legacyPreScanFiles []discovery.FileWithSize,
	workers int,
) (prescancache.ImportScanResult, error) {
	if p.cache == nil {
		importsMap, stats, skips, err := engine.PreScanRepositoryPathsSkippingOversizeStats(
			repoPath, discovery.FilePaths(legacyPreScanFiles), workers,
		)
		if err != nil {
			return prescancache.ImportScanResult{}, err
		}
		return prescancache.ImportScanResult{
			ImportsMap:   importsMap,
			Stats:        stats,
			Skips:        skips,
			ScannedCount: len(legacyPreScanFiles),
		}, nil
	}
	return prescancache.RunImportPreScan(
		engine,
		p.cache,
		p.isDelta,
		p.cacheLoaded,
		discovery.FilePaths(allPreScanFiles),
		discovery.FilePaths(legacyPreScanFiles),
		p.changedRels,
		p.deletedRels,
		workers,
	)
}

func (p *snapshotPrescanSession) runGoSemanticPreScan(
	engine *parser.Engine,
	repoPath string,
	allPreScanPaths []string,
	workers int,
) (prescancache.GoSemanticScanResult, error) {
	if p.cache == nil {
		roots, err := engine.PreScanGoPackageSemanticRoots(repoPath, allPreScanPaths)
		if err != nil {
			return prescancache.GoSemanticScanResult{}, err
		}
		return prescancache.GoSemanticScanResult{
			Roots:             roots,
			Pass1ScannedCount: len(allPreScanPaths),
		}, nil
	}
	return prescancache.RunGoSemanticPreScan(
		engine,
		p.cache,
		p.isDelta,
		p.cacheLoaded,
		allPreScanPaths,
		p.changedRels,
		p.deletedRels,
		workers,
	)
}

func (p *snapshotPrescanSession) save(
	ctx context.Context,
	logger *slog.Logger,
	headCommitSHA string,
	deriveEligibleFiles []discovery.FileWithSize,
	parsedFiles []map[string]any,
) {
	if p.cache == nil || p.cacheDir == "" {
		return
	}
	p.cache.HeadCommitSHA = strings.TrimSpace(headCommitSHA)
	if len(deriveEligibleFiles) > 0 {
		prescancache.RecordDerivedImports(p.cache, discovery.FilePaths(deriveEligibleFiles), parsedFiles)
	}
	if err := prescancache.Save(p.cacheDir, p.cache); err != nil && logger != nil {
		logger.WarnContext(ctx, "save prescan cache failed", slog.String("error", err.Error()))
	}
}

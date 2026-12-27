// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	repocodeowners "github.com/eshu-hq/eshu/go/internal/collector/repo/codeowners"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/prescancache"
	reposubmodule "github.com/eshu-hq/eshu/go/internal/collector/repo/submodule"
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

// discoveryConfigDigest hashes every effective discovery.Options field (after
// repo-local .eshu/*.json overlays) plus sourceReadCap so any discovery rule
// or read-cap change invalidates cached pre-scan state cleanly.
func discoveryConfigDigest(opts discovery.Options, sourceReadCap int64) string {
	h := sha256.New()
	writeList := func(tag string, values []string) {
		_, _ = h.Write([]byte(tag))
		_, _ = h.Write([]byte{0})
		for _, v := range values {
			_, _ = h.Write([]byte(v))
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte{1})
	}
	writeList("ignored_dirs", opts.IgnoredDirs)
	writeList("ignored_exts", opts.IgnoredExtensions)
	_, _ = fmt.Fprintf(h, "ignore_hidden=%t\x01", opts.IgnoreHidden)
	writeList("preserved_hidden", opts.PreservedHiddenPrefixes)
	_, _ = fmt.Fprintf(h, "honor_gitignore=%t\x01honor_eshuignore=%t\x01", opts.HonorGitignore, opts.HonorEshuIgnore)
	_, _ = h.Write([]byte("ignored_globs\x00"))
	for _, r := range opts.IgnoredPathGlobs {
		_, _ = h.Write([]byte(r.Pattern))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(r.Reason))
		_, _ = h.Write([]byte{0})
	}
	_, _ = h.Write([]byte{1})
	writeList("preserved_globs", opts.PreservedPathGlobs)
	_, _ = fmt.Fprintf(h, "source_read_cap=%d\x01", sourceReadCap)
	return hex.EncodeToString(h.Sum(nil))
}

// isDeltaControlFilePath reports whether a changed or deleted repository
// relative path affects whole-repo discovery, module resolution, CODEOWNERS,
// or submodule metadata, forcing fallback to full discovery.
func isDeltaControlFilePath(rel string) bool {
	norm := filepath.ToSlash(filepath.Clean(strings.TrimSpace(rel)))
	if norm == "" || norm == "." {
		return false
	}
	base := path.Base(norm)
	if base == ".gitignore" || base == ".eshuignore" || base == "go.mod" {
		return true
	}
	if norm == ".eshu" || strings.HasPrefix(norm, ".eshu/") {
		return true
	}
	if _, ok := repocodeowners.IsCandidatePath(norm); ok {
		return true
	}
	if reposubmodule.IsGitmodulesPath(norm) {
		return true
	}
	return false
}

// isSymlinkOrUnstatTarget reports whether target (or any path component beneath
// repoPath) is a symlink or cannot be stat'd, requiring full discovery fallback.
func isSymlinkOrUnstatTarget(repoPath, target string) bool {
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return true
	}
	linkPath := absTarget
	if rel, relErr := filepath.Rel(repoPath, absTarget); relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(filepath.ToSlash(rel), "../") {
		if resolvedDir, evalErr := filepath.EvalSymlinks(filepath.Dir(absTarget)); evalErr == nil {
			linkPath = filepath.Join(resolvedDir, filepath.Base(absTarget))
		}
	}
	rel, err := filepath.Rel(repoPath, linkPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(filepath.ToSlash(rel), "../") {
		return true
	}
	current := repoPath
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/") {
		current = filepath.Join(current, part)
		info, statErr := os.Lstat(current)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// tryWarmFencedDeltaDiscovery checks all seven arbiter soundness guards before
// allowing a fenced delta to skip resolveNativeSnapshotFileSet.
func tryWarmFencedDeltaDiscovery(
	repoPath string,
	scopeID string,
	repository SelectedRepository,
	deltaRelativePaths []string,
	configDigest string,
) (*prescancache.RepoCache, bool) {
	if !repository.Delta ||
		strings.TrimSpace(repository.DeltaBaselineCommitSHA) == "" ||
		strings.TrimSpace(repository.PrescanCacheDir) == "" {
		return nil, false
	}
	if info, err := os.Stat(repoPath); err != nil || !info.IsDir() {
		return nil, false
	}
	for _, rel := range deltaRelativePaths {
		if isDeltaControlFilePath(rel) {
			return nil, false
		}
	}
	for _, target := range repository.FileTargets {
		if isSymlinkOrUnstatTarget(repoPath, target) {
			return nil, false
		}
	}
	cache, ok := prescancache.LoadForFencedFastPath(
		repository.PrescanCacheDir,
		scopeID,
		repoPath,
		GenerationContentVersion(),
		configDigest,
		repository.DeltaBaselineCommitSHA,
	)
	if !ok {
		return nil, false
	}
	return cache, true
}

func hasKotlinPath(relPaths []string) bool {
	for _, p := range relPaths {
		ext := strings.ToLower(filepath.Ext(strings.TrimSpace(p)))
		if ext == ".kt" || ext == ".kts" {
			return true
		}
	}
	return false
}

type snapshotPrescanSession struct {
	cacheDir       string
	cache          *prescancache.RepoCache
	cacheLoaded    bool
	fencedFastPath bool
	isDelta        bool
	changedRels    []string
	deletedRels    []string
}

func newWarmSnapshotPrescanSession(
	cacheDir string,
	cache *prescancache.RepoCache,
	changedRels []string,
	deletedRels []string,
) snapshotPrescanSession {
	return snapshotPrescanSession{
		cacheDir:       strings.TrimSpace(cacheDir),
		cache:          cache,
		cacheLoaded:    true,
		fencedFastPath: true,
		isDelta:        true,
		changedRels:    changedRels,
		deletedRels:    deletedRels,
	}
}

func startSnapshotPrescanSession(
	ctx context.Context,
	logger *slog.Logger,
	cacheDir string,
	scopeID string,
	repoPath string,
	fullDiscoveredPaths []string,
	discoveryConfigDigest string,
	hasSymlinks bool,
	isDelta bool,
	expectedBaselineCommitSHA string,
	changedRels []string,
	deletedRels []string,
) snapshotPrescanSession {
	cacheDir = strings.TrimSpace(cacheDir)
	if cacheDir == "" {
		return snapshotPrescanSession{isDelta: isDelta}
	}
	goModRelPaths := prescancache.ExtractGoModRelPaths(repoPath, fullDiscoveredPaths)
	goModDigest, err := prescancache.ComputeGoModDigestForRelPaths(repoPath, goModRelPaths)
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
		if loaded, ok := prescancache.LoadForDelta(
			cacheDir, scopeID, repoPath, goModDigest, parserVersion, discoveryConfigDigest, expectedBaselineCommitSHA,
		); ok {
			loaded.HasSymlinks = hasSymlinks
			loaded.GoModRelPaths = goModRelPaths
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
	empty := prescancache.NewEmpty(scopeID, repoPath, goModDigest, parserVersion, discoveryConfigDigest)
	empty.HasSymlinks = hasSymlinks
	empty.GoModRelPaths = goModRelPaths
	return snapshotPrescanSession{
		cacheDir:    cacheDir,
		cache:       empty,
		cacheLoaded: false,
		isDelta:     isDelta,
		changedRels: changedRels,
		deletedRels: deletedRels,
	}
}

func (p *snapshotPrescanSession) setDiscoveredPreScanPaths(absPaths []string) {
	if p.cache == nil {
		return
	}
	p.cache.SetDiscoveredPreScanAbsPaths(absPaths)
}

func (p *snapshotPrescanSession) removeSkippedPreScanPaths(skips []parser.PreScanSkip) {
	if p.cache == nil || len(skips) == 0 {
		return
	}
	skipAbs := make([]string, len(skips))
	for i, skip := range skips {
		skipAbs[i] = skip.Path
	}
	p.cache.UpdateDiscoveredPreScanRelPaths(nil, nil, skipAbs)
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
		p.fencedFastPath,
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
		p.fencedFastPath,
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

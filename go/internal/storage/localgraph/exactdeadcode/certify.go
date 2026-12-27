// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

import (
	"fmt"
	"sort"
	"strings"
)

// CertifyScope is the single authoritative fail-closed predicate that decides
// whether a queried scope qualifies for TruthExact or must remain TruthDerived.
//
// It enforces all six exactness clauses from Arbiter Fork 4:
//  1. Non-empty scope (len(F(S)) > 0).
//  2. Fresh exact coverage: every file in scope has normalized file_exactness
//     coverage_method in {"compiler_go", "scip"} with matching non-empty
//     content_hash.
//  3. Zero blockers across all files in scope (including generated and test
//     files) plus skipped_source_file for any SkippedFiles in scope.
//  4. Every non-test file in scope has a certified exact language ("go" only).
//  5. Module-wide go_linkname check across the snapshot, plus partial_module_scope
//     verification of same-package Go siblings and (when non-library exported
//     Go candidates exist in scope) same-module Go siblings.
//  6. Untruncated output (truncated == false and opts.Offset <= 0).
func CertifyScope(snapshot Snapshot, opts Options, truncated bool) Certification {
	scopePrefix := normalizeRelPath(opts.ScopePrefix)
	fileByPath, inScopeFiles := indexScopeFiles(snapshot.Files, scopePrefix)
	covByPath := indexFileCoverage(snapshot.Coverage, fileByPath)

	var (
		summary  ScopeCoverageSummary
		blockers []BlockerRecord
	)

	// Clause 2 & Clause 4: evaluate coverage freshness and exact language in scope.
	for _, f := range inScopeFiles {
		summary.TotalFiles++
		isTest := isTestFileRecord(f)
		if isTest {
			summary.TestFiles++
		}
		if f.IsGenerated {
			summary.GeneratedFiles++
		}

		if covBlocker, ok := classifyFileCoverage(f, covByPath, &summary); ok {
			blockers = append(blockers, covBlocker)
		}

		if !isTest && !isGoLanguage(f.Language) {
			detail := "language=" + f.Language
			if strings.TrimSpace(f.Language) == "" {
				detail = "language=unknown"
			}
			blockers = append(blockers, BlockerRecord{
				Path:   f.Path,
				Kind:   BlockerUnsupportedExactLanguage,
				Detail: detail,
			})
		}
	}

	// Clause 3: collect all in-scope blockers and skipped source files in scope.
	for _, b := range snapshot.Blockers {
		normPath := normalizeRelPath(b.Path)
		if pathInScope(normPath, scopePrefix) {
			b.Path = normPath
			blockers = append(blockers, b)
		}
	}
	for _, skipped := range snapshot.SkippedFiles {
		normPath := normalizeRelPath(skipped)
		if normPath == "" {
			continue
		}
		if pathInScope(normPath, scopePrefix) {
			summary.SkippedFiles++
			blockers = append(blockers, BlockerRecord{
				Path:   normPath,
				Kind:   BlockerSkippedSourceFile,
				Detail: "source file skipped during indexing",
			})
		}
	}

	// Clause 5a: module-wide go_linkname blocks exactness even in a narrow scope.
	for _, b := range snapshot.Blockers {
		if b.Kind != BlockerGoLinkname {
			continue
		}
		normPath := normalizeRelPath(b.Path)
		if !pathInScope(normPath, scopePrefix) {
			detail := b.Detail
			if detail == "" {
				detail = "module-wide go:linkname directive outside queried scope"
			}
			blockers = append(blockers, BlockerRecord{
				Path:   normPath,
				Kind:   BlockerGoLinkname,
				Line:   b.Line,
				Detail: detail,
			})
		}
	}

	// Clause 5b: partial-module sibling exactness check for narrowed scopes.
	if scopePrefix != "" && len(inScopeFiles) > 0 {
		blockers = append(blockers, checkPartialModuleSiblings(snapshot, opts, scopePrefix, fileByPath, inScopeFiles, covByPath)...)
	}

	observed := dedupAndSortBlockers(blockers)
	isTruncated := truncated || opts.Offset > 0
	exact := len(inScopeFiles) > 0 && len(observed) == 0 && !isTruncated

	truth := buildCertificationTruth(exact, inScopeFiles, covByPath, observed, isTruncated)
	return Certification{
		Exact:            exact,
		Truth:            truth,
		ObservedBlockers: observed,
		Coverage:         summary,
	}
}

func indexScopeFiles(files []FileRecord, scopePrefix string) (map[string]FileRecord, []FileRecord) {
	fileByPath := make(map[string]FileRecord, len(files))
	inScope := make([]FileRecord, 0, len(files))
	for _, f := range files {
		f.Path = normalizeRelPath(f.Path)
		if f.Path == "" {
			continue
		}
		fileByPath[f.Path] = f
		if pathInScope(f.Path, scopePrefix) {
			inScope = append(inScope, f)
		}
	}
	sort.Slice(inScope, func(i, j int) bool {
		return inScope[i].Path < inScope[j].Path
	})
	return fileByPath, inScope
}

func indexFileCoverage(coverage []FileCoverage, fileByPath map[string]FileRecord) map[string]FileCoverage {
	covByPath := make(map[string]FileCoverage, len(coverage))
	for _, c := range coverage {
		c.Path = normalizeRelPath(c.Path)
		if c.Path == "" {
			continue
		}
		existing, ok := covByPath[c.Path]
		if !ok || coverageOutranks(c, existing, fileByPath[c.Path]) {
			covByPath[c.Path] = c
		}
	}
	return covByPath
}

func coverageOutranks(candidate, current FileCoverage, file FileRecord) bool {
	candFresh := file.ContentHash != "" && candidate.ContentHash == file.ContentHash
	currFresh := file.ContentHash != "" && current.ContentHash == file.ContentHash
	if candFresh != currFresh {
		return candFresh
	}
	return coverageRank(candidate.CoverageMethod) > coverageRank(current.CoverageMethod)
}

func coverageRank(method string) int {
	switch method {
	case CoverageSCIP:
		return 3
	case CoverageCompilerGo:
		return 2
	case CoverageHeuristic:
		return 1
	default:
		return 0
	}
}

func isFreshExactCoverage(f FileRecord, covByPath map[string]FileCoverage) bool {
	cov, ok := covByPath[f.Path]
	if !ok {
		return false
	}
	if cov.CoverageMethod != CoverageCompilerGo && cov.CoverageMethod != CoverageSCIP {
		return false
	}
	return f.ContentHash != "" && cov.ContentHash == f.ContentHash
}

func classifyFileCoverage(
	f FileRecord,
	covByPath map[string]FileCoverage,
	summary *ScopeCoverageSummary,
) (BlockerRecord, bool) {
	cov, ok := covByPath[f.Path]
	if !ok {
		summary.UncoveredFiles++
		return BlockerRecord{
			Path:   f.Path,
			Kind:   BlockerMissingCompilerCoverage,
			Detail: "missing file_exactness coverage record",
		}, true
	}
	if cov.CoverageMethod != CoverageCompilerGo && cov.CoverageMethod != CoverageSCIP {
		if cov.CoverageMethod == CoverageHeuristic {
			summary.HeuristicFiles++
		}
		summary.UncoveredFiles++
		detail := "coverage_method=" + cov.CoverageMethod
		if cov.CoverageMethod == "" {
			detail = "coverage_method=empty"
		}
		return BlockerRecord{
			Path:   f.Path,
			Kind:   BlockerMissingCompilerCoverage,
			Detail: detail,
		}, true
	}
	if f.ContentHash == "" || cov.ContentHash != f.ContentHash {
		summary.StaleCoverageFiles++
		summary.UncoveredFiles++
		return BlockerRecord{
			Path:   f.Path,
			Kind:   BlockerMissingCompilerCoverage,
			Detail: "stale coverage content_hash",
		}, true
	}
	if cov.CoverageMethod == CoverageCompilerGo {
		summary.CompilerGoFiles++
	} else {
		summary.SCIPFiles++
	}
	return BlockerRecord{}, false
}

func checkPartialModuleSiblings(
	snapshot Snapshot,
	opts Options,
	scopePrefix string,
	fileByPath map[string]FileRecord,
	inScopeFiles []FileRecord,
	covByPath map[string]FileCoverage,
) []BlockerRecord {
	inScopeGoDirs := make(map[string]bool)
	for _, f := range inScopeFiles {
		if isGoLanguage(f.Language) || strings.HasSuffix(f.Path, ".go") {
			inScopeGoDirs[pathDir(f.Path)] = true
		}
	}

	mainDirs := discoverMainDirs(snapshot, fileByPath)
	moduleRootsToGuard := make(map[string]bool)
	for _, n := range snapshot.Nodes {
		n.Path = normalizeRelPath(n.Path)
		if !pathInScope(n.Path, scopePrefix) || !isGoNode(n, fileByPath) {
			continue
		}
		f := fileByPath[n.Path]
		if n.IsTest || isTestFileRecord(f) || f.IsGenerated {
			continue
		}
		if isNonLibraryExportedGoCandidate(n, opts, mainDirs) {
			moduleRootsToGuard[moduleRootPrefixForPath(n.Path)] = true
		}
	}

	blockersByPath := make(map[string][]BlockerRecord)
	for _, b := range snapshot.Blockers {
		p := normalizeRelPath(b.Path)
		blockersByPath[p] = append(blockersByPath[p], b)
	}

	needsGuard := func(siblingPath string) bool {
		if pathInScope(siblingPath, scopePrefix) {
			return false
		}
		if inScopeGoDirs[pathDir(siblingPath)] {
			return true
		}
		for modRoot := range moduleRootsToGuard {
			if pathInScope(siblingPath, modRoot) {
				return true
			}
		}
		return false
	}

	var out []BlockerRecord
	for _, f := range snapshot.Files {
		f.Path = normalizeRelPath(f.Path)
		if !isGoLanguage(f.Language) && !strings.HasSuffix(f.Path, ".go") {
			continue
		}
		if !needsGuard(f.Path) {
			continue
		}
		if !isFreshExactCoverage(f, covByPath) {
			out = append(out, BlockerRecord{
				Path:   f.Path,
				Kind:   BlockerPartialModuleScope,
				Detail: "sibling Go file lacks fresh exact coverage",
			})
		}
		if sb := blockersByPath[f.Path]; len(sb) > 0 {
			kinds := distinctBlockerKinds(sb)
			out = append(out, BlockerRecord{
				Path:   f.Path,
				Kind:   BlockerPartialModuleScope,
				Detail: "sibling Go file has blocker(s): " + strings.Join(kinds, ", "),
			})
		}
	}
	for _, skipped := range snapshot.SkippedFiles {
		p := normalizeRelPath(skipped)
		if !strings.HasSuffix(p, ".go") || !needsGuard(p) {
			continue
		}
		out = append(out, BlockerRecord{
			Path:   p,
			Kind:   BlockerPartialModuleScope,
			Detail: "sibling Go file was skipped during indexing",
		})
	}
	return out
}

func buildCertificationTruth(
	exact bool,
	inScopeFiles []FileRecord,
	covByPath map[string]FileCoverage,
	observed []BlockerRecord,
	isTruncated bool,
) Truth {
	if exact {
		return Truth{
			Level:      TruthExact,
			Basis:      TruthBasisSemanticFacts,
			Profile:    TruthProfileLocalLightweight,
			Capability: TruthCapabilityFindDeadCode,
		}
	}

	basis := computeTruthBasis(inScopeFiles, covByPath)
	reason := buildDerivedReason(len(inScopeFiles), observed, isTruncated)
	return Truth{
		Level:      TruthDerived,
		Basis:      basis,
		Profile:    TruthProfileLocalLightweight,
		Capability: TruthCapabilityFindDeadCode,
		Reason:     reason,
	}
}

func computeTruthBasis(inScopeFiles []FileRecord, covByPath map[string]FileCoverage) string {
	if len(inScopeFiles) == 0 {
		return TruthBasisSemanticFacts
	}
	hasSemantic := false
	hasLexical := false
	for _, f := range inScopeFiles {
		switch {
		case isFreshExactCoverage(f, covByPath) || f.Extractor == "go_ast" || f.Extractor == "tree_sitter" || f.Extractor == "scip":
			hasSemantic = true
		case f.Extractor == "lexical":
			hasLexical = true
		default:
			hasSemantic = true
		}
	}
	switch {
	case hasSemantic && hasLexical:
		return TruthBasisHybrid
	case hasLexical:
		return TruthBasisContentIndex
	default:
		return TruthBasisSemanticFacts
	}
}

func buildDerivedReason(inScopeCount int, observed []BlockerRecord, isTruncated bool) string {
	var parts []string
	if inScopeCount == 0 {
		parts = append(parts, "scope contains no indexed files")
	}
	if len(observed) > 0 {
		kinds := distinctBlockerKinds(observed)
		parts = append(parts, fmt.Sprintf("scope has %d exactness blocker(s): %s", len(observed), strings.Join(kinds, ", ")))
	}
	if isTruncated {
		parts = append(parts, "output is truncated")
	}
	if len(parts) == 0 {
		return "scope did not satisfy exactness predicate"
	}
	return strings.Join(parts, "; ")
}

func distinctBlockerKinds(blockers []BlockerRecord) []string {
	seen := make(map[string]struct{}, len(blockers))
	kinds := make([]string, 0, len(blockers))
	for _, b := range blockers {
		if b.Kind == "" {
			continue
		}
		if _, dup := seen[b.Kind]; dup {
			continue
		}
		seen[b.Kind] = struct{}{}
		kinds = append(kinds, b.Kind)
	}
	sort.Strings(kinds)
	return kinds
}

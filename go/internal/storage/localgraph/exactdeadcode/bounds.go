// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

import (
	"encoding/json"
	"sort"
)

const defaultSuppressedLimit = 50

func pickPrimaryRoot(roots []SymbolRootRecord) SymbolRootRecord {
	best := roots[0]
	bestRank := rootCategoryPriority(best.Category)
	for _, r := range roots[1:] {
		rank := rootCategoryPriority(r.Category)
		if rank < bestRank {
			best = r
			bestRank = rank
		}
	}
	return best
}

func rootCategoryPriority(cat string) int {
	switch cat {
	case RootCategoryLanguageEntrypoints:
		return 1
	case RootCategoryHTTPAndRPCRoots:
		return 2
	case RootCategoryCLICommandRoots:
		return 3
	case RootCategoryFrameworkCallbackRoots:
		return 4
	case RootCategoryLibraryPublicAPI:
		return 5
	case RootCategoryGeneratedAndToolOwned:
		return 6
	case RootCategoryTestRoots:
		return 7
	default:
		return 8
	}
}

func applyBounds(
	dead []Candidate,
	testOnly []Candidate,
	suppressed []SuppressedSymbol,
	opts Options,
) ([]Candidate, []Candidate, []SuppressedSymbol, bool, bool) {
	truncated := false
	suppressedTruncated := false

	if opts.Offset > 0 {
		truncated = true
		if opts.Offset >= len(dead) {
			dead = []Candidate{}
		} else {
			dead = dead[opts.Offset:]
		}
	}
	if opts.Limit > 0 {
		if len(dead) > opts.Limit {
			dead = dead[:opts.Limit]
			truncated = true
		}
		if len(testOnly) > opts.Limit {
			testOnly = testOnly[:opts.Limit]
			truncated = true
		}
	}

	suppressedLimit := defaultSuppressedLimit
	if opts.Limit > 0 && opts.Limit < suppressedLimit {
		suppressedLimit = opts.Limit
	}
	if len(suppressed) > suppressedLimit {
		suppressed = suppressed[:suppressedLimit]
		suppressedTruncated = true
	}

	return dead, testOnly, suppressed, truncated, suppressedTruncated
}

func summarizeRootsAndFrameworks(
	roots []SymbolRootRecord,
	suppressed []SuppressedSymbol,
	scopePrefix string,
	opts Options,
	fileByPath map[string]FileRecord,
	hasTestOnly bool,
) ([]string, []string) {
	catSet := make(map[string]struct{})
	fwSet := make(map[string]struct{})

	for _, r := range roots {
		if !pathInScope(r.Path, scopePrefix) {
			continue
		}
		if r.Category != "" {
			catSet[r.Category] = struct{}{}
		}
		if r.Framework != "" {
			fwSet[r.Framework] = struct{}{}
		}
	}
	for _, s := range suppressed {
		if s.RootCategory != "" {
			catSet[s.RootCategory] = struct{}{}
		}
		if s.Framework != "" {
			fwSet[s.Framework] = struct{}{}
		}
	}
	if hasTestOnly {
		catSet[RootCategoryTestRoots] = struct{}{}
	}
	for _, f := range fileByPath {
		if !pathInScope(f.Path, scopePrefix) {
			continue
		}
		if f.IsGenerated && !opts.IncludeGenerated {
			catSet[RootCategoryGeneratedAndToolOwned] = struct{}{}
		}
		if isTestFileRecord(f) && !opts.IncludeTests {
			catSet[RootCategoryTestRoots] = struct{}{}
		}
	}

	cats := make([]string, 0, len(catSet))
	for c := range catSet {
		cats = append(cats, c)
	}
	sort.Strings(cats)

	fws := make([]string, 0, len(fwSet))
	for fw := range fwSet {
		fws = append(fws, fw)
	}
	sort.Strings(fws)
	return cats, fws
}

func enforceMaxBytesBudget(report Report, snapshot Snapshot, opts Options) Report {
	encoded, err := json.Marshal(report)
	if err != nil || len(encoded) <= opts.MaxBytes {
		return report
	}

	report.Truncated = true
	cert := CertifyScope(snapshot, opts, true)
	report.Truth = cert.Truth
	report.Analysis.ExactnessCertified = cert.Exact
	report.Analysis.ObservedBlockers = cert.ObservedBlockers
	report.Analysis.Coverage = cert.Coverage

	for {
		encoded, err = json.Marshal(report)
		if err != nil || len(encoded) <= opts.MaxBytes {
			return report
		}
		switch {
		case len(report.Suppressed) > 0:
			report.Suppressed = report.Suppressed[:len(report.Suppressed)-1]
			report.SuppressedTruncated = true
		case len(report.TestOnlyConsumers) > 0:
			report.TestOnlyConsumers = report.TestOnlyConsumers[:len(report.TestOnlyConsumers)-1]
		case len(report.Dead) > 0:
			report.Dead = report.Dead[:len(report.Dead)-1]
		default:
			return report
		}
	}
}

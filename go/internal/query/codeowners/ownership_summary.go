// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"slices"
	"sort"
	"strings"
)

// PathOverrideRow describes one non-catch-all CODEOWNERS rule and its sorted,
// deduplicated owner references.
type PathOverrideRow struct {
	Pattern    string   `json:"pattern"`
	SourcePath string   `json:"source_path,omitempty"`
	OrderIndex int      `json:"order_index"`
	Owners     []string `json:"owners"`
}

// RuleSummary summarizes a repository's CODEOWNERS rules into its catch-all
// default co-owners, fallback co-owners when no catch-all rule exists,
// non-catch-all path override rules, and overall CODEOWNERS presence.
//
// Exported for reuse by downstream ownership summary / repository context
// surfaces so catch-all precedence lives in one place.
type RuleSummary struct {
	// DefaultCodeowners holds the sorted, deduplicated co-owners declared on
	// the highest-order_index catch-all rule ("*" or "/*"). It is empty when
	// the repository declares no catch-all rule.
	DefaultCodeowners []string `json:"default_codeowners"`
	// FallbackOwners holds the sorted, deduplicated co-owners from the
	// highest-order_index non-catch-all rule when no catch-all rule exists,
	// or nil when a catch-all rule exists or no valid rules exist.
	FallbackOwners []string `json:"fallback_owners,omitempty"`
	// PathOverrideOwners lists the non-catch-all path override rules in
	// deterministic (order_index, pattern, source_path) order with sorted,
	// deduplicated owner references per rule.
	PathOverrideOwners []PathOverrideRow `json:"path_override_owners"`
	// HasCodeowners is true when at least one valid CODEOWNERS rule row is
	// present.
	HasCodeowners bool `json:"has_codeowners"`
}

// EffectiveDefaultOwners returns DefaultCodeowners when a catch-all rule
// exists, falling back to FallbackOwners when only path-specific rules exist,
// or an empty non-nil slice when no CODEOWNERS rules exist.
func (s RuleSummary) EffectiveDefaultOwners() []string {
	if len(s.DefaultCodeowners) > 0 {
		return append([]string(nil), s.DefaultCodeowners...)
	}
	if len(s.FallbackOwners) > 0 {
		return append([]string(nil), s.FallbackOwners...)
	}
	return []string{}
}

// isCatchAllPattern reports whether a CODEOWNERS pattern is a repository-wide
// catch-all rule ("*" or "/*").
func isCatchAllPattern(pattern string) bool {
	trimmed := strings.TrimSpace(pattern)
	return trimmed == "*" || trimmed == "/*"
}

// SummarizeRules reduces raw CODEOWNERS OwnershipRow slices into a
// deterministic RuleSummary.
//
// Precedence (matching LastMatchOwnerCypher identically):
//   - Rows with empty/whitespace pattern, source_path, or owner_ref are ignored.
//   - Catch-all rules ("*" or "/*") take precedence over narrower path
//     overrides regardless of whether path overrides appear later in the file.
//   - When multiple catch-all lines exist, the catch-all rule with the highest
//     order_index (tie-breaking on pattern ASC, so "*" precedes "/*") wins,
//     returning all sorted, deduplicated co-owners declared on that
//     (order_index, pattern) in DefaultCodeowners.
//   - When no catch-all rule exists, DefaultCodeowners is empty and
//     FallbackOwners holds the sorted, deduplicated co-owners of the
//     highest-order_index non-catch-all rule (tie-breaking on pattern ASC,
//     merging co-owners across source_paths sharing that (order_index, pattern)).
func SummarizeRules(rows []OwnershipRow) RuleSummary {
	summary := RuleSummary{
		DefaultCodeowners:  []string{},
		PathOverrideOwners: []PathOverrideRow{},
	}
	if len(rows) == 0 {
		return summary
	}

	type overrideKey struct {
		orderIndex int
		pattern    string
		sourcePath string
	}

	hasCatchAll := false
	maxCatchAllOrder := 0
	bestCatchAllPattern := ""
	catchAllOwners := make([]string, 0)

	overrideGroups := make(map[overrideKey][]string)

	for _, row := range rows {
		pattern := strings.TrimSpace(row.Pattern)
		sourcePath := strings.TrimSpace(row.SourcePath)
		ownerRef := strings.TrimSpace(row.OwnerRef)
		if pattern == "" || sourcePath == "" || ownerRef == "" {
			continue
		}
		summary.HasCodeowners = true
		if isCatchAllPattern(pattern) {
			if !hasCatchAll ||
				row.OrderIndex > maxCatchAllOrder ||
				(row.OrderIndex == maxCatchAllOrder && pattern < bestCatchAllPattern) {
				hasCatchAll = true
				maxCatchAllOrder = row.OrderIndex
				bestCatchAllPattern = pattern
				catchAllOwners = catchAllOwners[:0]
			}
			if row.OrderIndex == maxCatchAllOrder && pattern == bestCatchAllPattern {
				catchAllOwners = append(catchAllOwners, ownerRef)
			}
			continue
		}
		key := overrideKey{
			orderIndex: row.OrderIndex,
			pattern:    pattern,
			sourcePath: sourcePath,
		}
		overrideGroups[key] = append(overrideGroups[key], ownerRef)
	}

	if hasCatchAll {
		summary.DefaultCodeowners = normalizeOwnerRefs(catchAllOwners)
	}

	if len(overrideGroups) > 0 {
		keys := make([]overrideKey, 0, len(overrideGroups))
		for key := range overrideGroups {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].orderIndex != keys[j].orderIndex {
				return keys[i].orderIndex < keys[j].orderIndex
			}
			if keys[i].pattern != keys[j].pattern {
				return keys[i].pattern < keys[j].pattern
			}
			return keys[i].sourcePath < keys[j].sourcePath
		})
		summary.PathOverrideOwners = make([]PathOverrideRow, 0, len(keys))
		for _, key := range keys {
			summary.PathOverrideOwners = append(summary.PathOverrideOwners, PathOverrideRow{
				Pattern:    key.pattern,
				SourcePath: key.sourcePath,
				OrderIndex: key.orderIndex,
				Owners:     normalizeOwnerRefs(overrideGroups[key]),
			})
		}

		if !hasCatchAll {
			// Match LastMatchOwnerCypher's fallback tie-breaker identically:
			// highest order_index, then lexicographically smallest pattern,
			// merging co-owners across source_paths sharing (order_index, pattern).
			bestOrder := summary.PathOverrideOwners[0].OrderIndex
			bestPattern := summary.PathOverrideOwners[0].Pattern
			for _, candidate := range summary.PathOverrideOwners[1:] {
				if candidate.OrderIndex > bestOrder ||
					(candidate.OrderIndex == bestOrder && candidate.Pattern < bestPattern) {
					bestOrder = candidate.OrderIndex
					bestPattern = candidate.Pattern
				}
			}
			fallbackOwners := make([]string, 0)
			for _, candidate := range summary.PathOverrideOwners {
				if candidate.OrderIndex == bestOrder && candidate.Pattern == bestPattern {
					fallbackOwners = append(fallbackOwners, candidate.Owners...)
				}
			}
			summary.FallbackOwners = normalizeOwnerRefs(fallbackOwners)
		}
	}

	return summary
}

// normalizeOwnerRefs trims, drops empty entries, deduplicates, and sorts owner
// references into a deterministic slice.
func normalizeOwnerRefs(refs []string) []string {
	if len(refs) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(refs))
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	slices.Sort(out)
	return out
}

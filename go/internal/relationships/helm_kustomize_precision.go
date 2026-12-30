// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"path"
	"strings"
)

// This file holds the issue #12708 precision rules for the Helm and Kustomize
// DEPLOYS_FROM legs only. Shared scoped-path matching helpers (scopedMatchAccepted,
// scopedPathSegments, aliasOwnerCount, equalTokens) live in catalog_matcher.go.

// deploysFromBannedDirSegments are directory names under which a Helm chart,
// values file, or kustomization is a test, fixture, example, or template
// artifact rather than a deployment declaration. `charts/` is not banned.
var deploysFromBannedDirSegments = map[string]struct{}{
	"tests":        {},
	"test":         {},
	"testdata":     {},
	"fixtures":     {},
	"__fixtures__": {},
	"examples":     {},
	"example":      {},
	"templates":    {},
}

// hasHelmKustomizeBannedSegment reports whether any directory segment of
// filePath (the file name excluded) is banned for Helm/Kustomize discovery.
func hasHelmKustomizeBannedSegment(filePath string) bool {
	cleaned := strings.ReplaceAll(strings.TrimSpace(filePath), "\\", "/")
	segments := strings.Split(cleaned, "/")
	if len(segments) <= 1 {
		return false
	}
	for _, segment := range segments[:len(segments)-1] {
		if _, ok := deploysFromBannedDirSegments[strings.ToLower(segment)]; ok {
			return true
		}
	}
	return false
}

// matchCatalogScoped is matchCatalog with a per-match precision filter for
// Helm and Kustomize candidates. The dedupe and detail shape stay identical
// to matchCatalog so evidence rows do not change shape for kept matches.
func matchCatalogScoped(
	sourceRepoID, candidate, filePath string,
	evidenceKind EvidenceKind,
	relType RelationshipType,
	confidence float64,
	rationale, extractor string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	extraDetails map[string]any,
) []EvidenceFact {
	if matcher == nil || strings.TrimSpace(candidate) == "" {
		return nil
	}
	var evidence []EvidenceFact
	for _, match := range matcher.match(candidate, sourceRepoID) {
		if !scopedMatchAccepted(candidate, match, matcher) {
			continue
		}
		entry := match.entry
		key := evidenceKey{
			EvidenceKind: evidenceKind,
			SourceRepoID: sourceRepoID,
			TargetRepoID: entry.RepoID,
			Path:         filePath,
			MatchedValue: candidate,
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		details := map[string]any{
			"path":          filePath,
			"matched_alias": match.alias,
			"matched_value": candidate,
			"extractor":     extractor,
		}
		for key, value := range extraDetails {
			details[key] = value
		}
		evidence = append(evidence, EvidenceFact{
			EvidenceKind:     evidenceKind,
			RelationshipType: relType,
			SourceRepoID:     sourceRepoID,
			TargetRepoID:     entry.RepoID,
			Confidence:       confidence,
			Rationale:        rationale,
			Details:          details,
		})
	}
	return evidence
}

// isURLShapedRef reports whether a Chart.yaml home or sources value has URL
// shape. Bare words such as `report` or `install` are rejected.
func isURLShapedRef(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	if strings.Contains(value, "://") || strings.HasPrefix(value, "git@") ||
		strings.HasPrefix(value, "git::") {
		return true
	}
	if idx := strings.Index(value, "/"); idx > 0 {
		return strings.Contains(value[:idx], ".")
	}
	return false
}

// isScopedHelmValuesImageRef reports whether a normalized Helm values
// image.repository candidate is path- or registry-scoped. Bare chart-library
// default placeholders such as `marketing-campaigns` are rejected; only
// values containing `/` (for example `org/payments-service` or
// `ghcr.io/org/marketing-campaigns`) reach scoped catalog matching.
func isScopedHelmValuesImageRef(normalized string) bool {
	return strings.Contains(strings.TrimSpace(normalized), "/")
}

// isSameRepoKustomizeRef reports whether a Kustomize resource entry is an
// explicit same-repo reference: `./...` (after cleaning, unless it escapes
// with `..`) or an absolute `/...` path. Parent refs (`../...`) and remote
// refs are kept.
func isSameRepoKustomizeRef(ref string) bool {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "/") {
		return true
	}
	if trimmed == "." {
		return true
	}
	if strings.HasPrefix(trimmed, "./") {
		cleaned := path.Clean(trimmed)
		return cleaned != ".." && !strings.HasPrefix(cleaned, "../")
	}
	return false
}

// withoutSameRepoKustomizeRefs drops explicit same-repo Kustomize refs from a
// resource list before scoped catalog matching.
func withoutSameRepoKustomizeRefs(refs []string) []string {
	kept := make([]string, 0, len(refs))
	for _, ref := range refs {
		if !isSameRepoKustomizeRef(ref) {
			kept = append(kept, ref)
		}
	}
	return kept
}

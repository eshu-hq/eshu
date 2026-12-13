// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"path"
	"strings"
)

// This file holds the issue #12708 precision rules for the Helm and Kustomize
// DEPLOYS_FROM legs only. The global fuzzy catalog matcher (catalog_matcher.go)
// is deliberately untouched: other extractors keep their existing contract.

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

// genericScopedAliasTokens are single tokens too generic to name a deployment
// source on the Helm/Kustomize legs, even as a full path segment. A repository
// literally named with one of these words must be reached through a more
// specific alias (for example its full slug) on these legs. Tokens shorter
// than 4 chars are rejected structurally by the length floor, never listed
// here.
var genericScopedAliasTokens = map[string]struct{}{
	"base": {}, "chart": {}, "common": {},
	"config": {}, "default": {}, "deploy": {}, "example": {},
	"install": {}, "latest": {}, "main": {}, "provisioning": {},
	"report": {}, "service": {}, "services": {},
	"template": {}, "test": {}, "values": {},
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

// scopedMatchAccepted classifies a candidate by shape. A value with a path or
// URL separator must match a full segment. A bare value must name exactly one
// catalog alias, owned by exactly one repository, and pass the length rule.
func scopedMatchAccepted(candidate string, match catalogMatch, matcher *catalogMatcher) bool {
	trimmed := strings.TrimSpace(candidate)
	if strings.Contains(trimmed, "/") {
		return scopedPathMatchAccepted(trimmed, match)
	}
	return scopedBareMatchAccepted(trimmed, match, matcher)
}

// scopedBareMatchAccepted requires exact token equality, a unique catalog
// owner, minimum length 4 for a single token, and no generic token. A tag or
// digest suffix is stripped first, so `payments-service:v1` is the same bare
// name as `payments-service`.
func scopedBareMatchAccepted(candidate string, match catalogMatch, matcher *catalogMatcher) bool {
	candidateTokens := catalogMatchTokens(normalizeHelmRefValue(candidate))
	aliasTokens := catalogMatchTokens(match.alias)
	if !equalTokens(candidateTokens, aliasTokens) {
		return false
	}
	if len(candidateTokens) == 1 {
		token := candidateTokens[0]
		if len(token) < 4 {
			return false
		}
		if _, generic := genericScopedAliasTokens[token]; generic {
			return false
		}
	}
	return aliasOwnerCount(matcher, aliasTokens) == 1
}

// scopedPathMatchAccepted requires the alias token sequence to appear as a
// contiguous run of whole path segments. A single-token alias also passes
// the length and generic checks, so a trailing generic directory such as
// `base` in `../payments-service/base` cannot name another repository.
func scopedPathMatchAccepted(candidate string, match catalogMatch) bool {
	aliasTokens := catalogMatchTokens(match.alias)
	if len(aliasTokens) == 0 {
		return false
	}
	if len(aliasTokens) == 1 {
		token := aliasTokens[0]
		if len(token) < 4 {
			return false
		}
		if _, generic := genericScopedAliasTokens[token]; generic {
			return false
		}
	}
	segments := scopedPathSegments(candidate)
	return containsTokenRun(segments, aliasTokens)
}

// aliasOwnerCount counts distinct catalog repositories owning one exact
// token sequence, using the matcher's existing alias indexes.
func aliasOwnerCount(matcher *catalogMatcher, aliasTokens []string) int {
	if matcher == nil || len(aliasTokens) == 0 {
		return 0
	}
	owners := make(map[int]struct{})
	if len(aliasTokens) == 1 {
		for _, alias := range matcher.singleToken[aliasTokens[0]] {
			owners[alias.entryIndex] = struct{}{}
		}
		return len(owners)
	}
	for _, alias := range matcher.multiByFirst[aliasTokens[0]] {
		if equalTokens(alias.tokens, aliasTokens) {
			owners[alias.entryIndex] = struct{}{}
		}
	}
	return len(owners)
}

// scopedPathSegments extracts normalized whole segments from a URL, image, or
// file-system reference. Scheme, query, fragment, digest, and the tag on the
// last segment are removed. The host stays a segment only so a full-slug
// alias such as `github.com/acme/repo` can still match as one run; a bare
// host token is not a short alias because segments are never split on dots.
func scopedPathSegments(candidate string) []string {
	value := strings.TrimSpace(candidate)
	value = strings.TrimPrefix(value, "git::")
	if idx := strings.Index(value, "://"); idx >= 0 {
		value = value[idx+3:]
	}
	if idx := strings.IndexAny(value, "?#"); idx >= 0 {
		value = value[:idx]
	}
	value = strings.ReplaceAll(value, "\\", "/")
	raw := strings.Split(value, "/")
	segments := make([]string, 0, len(raw))
	for index, segment := range raw {
		segment = strings.TrimSpace(segment)
		if index == 0 {
			segment = stripScopedHostPrefix(segment, &segments)
		}
		if segment == "" || segment == "." {
			continue
		}
		if at := strings.Index(segment, "@"); at >= 0 && index > 0 {
			segment = segment[:at]
		}
		if index == len(raw)-1 {
			if colon := strings.Index(segment, ":"); colon >= 0 {
				segment = segment[:colon]
			}
		}
		segment = normalizeCatalogMatchToken(strings.ToLower(segment))
		if segment != "" && segment != "." {
			segments = append(segments, segment)
		}
	}
	return segments
}

// stripScopedHostPrefix handles scp-style `git@host:org` first segments by
// emitting the host as its own segment and returning the path remainder. A
// host with a port keeps only the host part.
func stripScopedHostPrefix(segment string, segments *[]string) string {
	if at := strings.Index(segment, "@"); at >= 0 {
		segment = segment[at+1:]
	}
	if colon := strings.Index(segment, ":"); colon >= 0 {
		host := normalizeCatalogMatchToken(strings.ToLower(segment[:colon]))
		if host != "" {
			*segments = append(*segments, host)
		}
		return segment[colon+1:]
	}
	return segment
}

// containsTokenRun reports whether needle is a contiguous run in haystack.
func containsTokenRun(haystack, needle []string) bool {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return false
	}
	for start := 0; start+len(needle) <= len(haystack); start++ {
		if equalTokens(haystack[start:start+len(needle)], needle) {
			return true
		}
	}
	return false
}

// equalTokens compares two token sequences for equality.
func equalTokens(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for idx := range a {
		if a[idx] != b[idx] {
			return false
		}
	}
	return true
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

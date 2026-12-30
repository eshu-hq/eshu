// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"sort"
	"strings"
	"sync"
	"unicode"

	relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"
)

// RepositoryCatalogEntry aliases the Layer 0 catalog entry builder.
var RepositoryCatalogEntry = relcontract.RepositoryCatalogEntry

// RepositoryCatalogPayloadKeys aliases the Layer 0 catalog payload keys list.
var RepositoryCatalogPayloadKeys = relcontract.RepositoryCatalogPayloadKeys

// MaxCatalogReferenceTokenBytes aliases the Layer 0 token byte limit.
const MaxCatalogReferenceTokenBytes = relcontract.MaxCatalogReferenceTokenBytes

// UnconditionalPayloadMarkers aliases the Layer 0 unconditional payload markers.
var UnconditionalPayloadMarkers = relcontract.UnconditionalPayloadMarkers

// CatalogRepoIDValues aliases the Layer 0 catalog repo-ID value extractor.
var CatalogRepoIDValues = relcontract.CatalogRepoIDValues

// CatalogReferenceKey aliases the Layer 0 catalog reference key normalizer.
var CatalogReferenceKey = relcontract.CatalogReferenceKey

// CatalogReferenceTokenStream aliases the Layer 0 reference token stream builder.
var CatalogReferenceTokenStream = relcontract.CatalogReferenceTokenStream

// CatalogReferenceTokensFromJSON aliases the Layer 0 JSON token extractor.
var CatalogReferenceTokensFromJSON = relcontract.CatalogReferenceTokensFromJSON

// CatalogPayloadAnchors aliases the Layer 0 payload anchor extractor.
var CatalogPayloadAnchors = relcontract.CatalogPayloadAnchors

// CatalogNonRepoIDPayloadAnchors aliases the Layer 0 non-repo-ID anchor extractor.
var CatalogNonRepoIDPayloadAnchors = relcontract.CatalogNonRepoIDPayloadAnchors

type catalogMatcher struct {
	entries      []CatalogEntry
	singleToken  map[string][]catalogAlias
	multiByFirst map[string][]catalogAlias

	// packageIndex is the exact slug/name index Crossplane package
	// resolution uses (crossplane_package_evidence.go). It is built on first
	// use so discovery passes with no Crossplane package manifests pay
	// nothing for it.
	packageIndexOnce sync.Once
	packageIndex     *crossplanePackageIdentityIndex
}

type catalogAlias struct {
	entryIndex int
	aliasIndex int
	alias      string
	normalized string
	tokens     []string
}

type catalogMatch struct {
	entry CatalogEntry
	alias string
}

func newCatalogMatcher(catalog []CatalogEntry) *catalogMatcher {
	matcher := &catalogMatcher{
		entries:      catalog,
		singleToken:  make(map[string][]catalogAlias),
		multiByFirst: make(map[string][]catalogAlias),
	}
	for entryIndex, entry := range catalog {
		for aliasIndex, alias := range entry.Aliases {
			normalized := strings.ToLower(strings.TrimSpace(alias))
			tokens := catalogMatchTokens(normalized)
			if len(tokens) == 0 {
				continue
			}
			item := catalogAlias{
				entryIndex: entryIndex,
				aliasIndex: aliasIndex,
				alias:      alias,
				normalized: normalized,
				tokens:     tokens,
			}
			if len(tokens) == 1 {
				matcher.singleToken[tokens[0]] = append(matcher.singleToken[tokens[0]], item)
				continue
			}
			matcher.multiByFirst[tokens[0]] = append(matcher.multiByFirst[tokens[0]], item)
		}
	}
	return matcher
}

func (matcher *catalogMatcher) match(candidate, sourceRepoID string) []catalogMatch {
	if matcher == nil || len(matcher.entries) == 0 {
		return nil
	}
	tokens := catalogMatchTokens(candidate)
	if len(tokens) == 0 {
		return nil
	}

	best := make(map[int]catalogAlias)
	matchedIndexes := make([]int, 0, 4)
	consider := func(alias catalogAlias) {
		entry := matcher.entries[alias.entryIndex]
		if entry.RepoID == sourceRepoID {
			return
		}
		current, ok := best[alias.entryIndex]
		if !ok {
			best[alias.entryIndex] = alias
			matchedIndexes = append(matchedIndexes, alias.entryIndex)
			return
		}
		if catalogAliasIsBetter(alias, current) {
			best[alias.entryIndex] = alias
		}
	}

	for index, token := range tokens {
		for _, alias := range matcher.singleToken[token] {
			consider(alias)
		}
		for _, alias := range matcher.multiByFirst[token] {
			if catalogAliasTokensMatch(tokens, index, alias.tokens) {
				consider(alias)
			}
		}
	}
	if provider, ok := privateTerraformRegistryProvider(candidate); ok {
		for _, alias := range matcher.singleToken["terraform-modules-"+provider] {
			consider(alias)
		}
		for _, alias := range matcher.singleToken["terraform-module-"+provider] {
			consider(alias)
		}
	}

	sort.Ints(matchedIndexes)
	matches := make([]catalogMatch, 0, len(matchedIndexes))
	for _, entryIndex := range matchedIndexes {
		matches = append(matches, catalogMatch{
			entry: matcher.entries[entryIndex],
			alias: best[entryIndex].alias,
		})
	}
	return matches
}

func catalogAliasIsBetter(candidate, current catalogAlias) bool {
	if len(candidate.tokens) != len(current.tokens) {
		return len(candidate.tokens) > len(current.tokens)
	}
	if len(candidate.normalized) != len(current.normalized) {
		return len(candidate.normalized) > len(current.normalized)
	}
	return candidate.aliasIndex < current.aliasIndex
}

func catalogAliasTokensMatch(candidate []string, offset int, alias []string) bool {
	if offset+len(alias) > len(candidate) {
		return false
	}
	for index, token := range alias {
		if candidate[offset+index] != token {
			return false
		}
	}
	return true
}

func catalogMatchTokens(value string) []string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	tokens := make([]string, 0, 4)
	var builder strings.Builder
	flush := func() {
		if builder.Len() == 0 {
			return
		}
		token := normalizeCatalogMatchToken(builder.String())
		builder.Reset()
		if token != "" {
			tokens = append(tokens, token)
		}
	}
	for _, char := range normalized {
		if isCatalogTokenChar(char) {
			builder.WriteRune(char)
			continue
		}
		flush()
	}
	flush()
	return tokens
}

func normalizeCatalogMatchToken(token string) string {
	token = strings.TrimSpace(token)
	token = strings.TrimSuffix(token, ".git")
	token = trimCatalogMatchFileExtension(token)
	return strings.TrimSpace(token)
}

func trimCatalogMatchFileExtension(token string) string {
	for _, extension := range []string{".yaml", ".yml", ".json", ".tf", ".tfvars", ".hcl"} {
		if strings.HasSuffix(token, extension) {
			return strings.TrimSuffix(token, extension)
		}
	}
	return token
}

func isCatalogTokenChar(char rune) bool {
	return unicode.IsLetter(char) ||
		unicode.IsDigit(char) ||
		char == '.' ||
		char == '_' ||
		char == '-'
}

// matchCatalog matches a candidate string against catalog entries and returns
// evidence facts for each match.
func matchCatalog(
	sourceRepoID, candidate, filePath string,
	evidenceKind EvidenceKind,
	relType RelationshipType,
	confidence float64,
	rationale, extractor string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	extraDetails map[string]any,
) []EvidenceFact {
	var evidence []EvidenceFact

	for _, match := range matcher.match(candidate, sourceRepoID) {
		entry := match.entry
		key := evidenceKey{
			EvidenceKind:   evidenceKind,
			SourceRepoID:   sourceRepoID,
			TargetRepoID:   entry.RepoID,
			SourceEntityID: "",
			TargetEntityID: "",
			Path:           filePath,
			MatchedValue:   candidate,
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

// remoteURLMatches returns every catalog entry whose RemoteURL is BYTE-EQUAL
// to normalizedURL. Unlike match, this is a strict identity comparison, not a
// fuzzy token match: it is the resolution primitive
// discoverStructuredFluxEvidence uses so a Flux GitRepository's spec.url only
// ever links to a repository it names exactly, never one it merely resembles
// (issue #5483 C2). An empty normalizedURL or an entry with no RemoteURL
// never matches.
func (matcher *catalogMatcher) remoteURLMatches(normalizedURL string) []CatalogEntry {
	if matcher == nil || normalizedURL == "" {
		return nil
	}
	var matches []CatalogEntry
	for _, entry := range matcher.entries {
		if entry.RemoteURL == "" {
			continue
		}
		if entry.RemoteURL == normalizedURL {
			matches = append(matches, entry)
		}
	}
	return matches
}

// matchesEntry checks if a candidate string matches any alias of a catalog entry.
// Returns the matched alias or empty string.
func matchesEntry(candidate string, entry CatalogEntry) string {
	matcher := newCatalogMatcher([]CatalogEntry{entry})
	matches := matcher.match(candidate, "")
	if len(matches) == 0 {
		return ""
	}
	return matches[0].alias
}

// genericScopedAliasTokens are single tokens too generic to name a deployment
// or module source on scoped matching legs, even as a full path segment. A
// repository literally named with one of these words must be reached through a
// more specific alias (for example its full slug) on these legs. Tokens shorter
// than 4 chars are rejected structurally by the length floor, never listed
// here.
var genericScopedAliasTokens = map[string]struct{}{
	"base": {}, "chart": {}, "common": {},
	"config": {}, "default": {}, "deploy": {}, "example": {},
	"install": {}, "latest": {}, "main": {}, "provisioning": {},
	"report": {}, "service": {}, "services": {},
	"template": {}, "test": {}, "values": {},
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

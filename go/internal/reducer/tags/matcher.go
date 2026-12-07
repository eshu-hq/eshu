// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tags

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/eshu-hq/eshu/go/internal/redact"
)

const (
	// ProvenanceTierTagCandidate identifies candidate edges emitted by
	// normalized tag correlation (never exact ARN APPLIED_AS truth).
	ProvenanceTierTagCandidate = "tag_candidate"

	// ResolutionModeTagExact denotes a unique single identifying canonical tag match.
	ResolutionModeTagExact = "normalized_tag_exact"
	// ResolutionModeTagMultiKey denotes a unique multi-key canonical tag match.
	ResolutionModeTagMultiKey = "normalized_tag_multi_key"

	// MatchCardinalityUnique records that only 1:1 unique tag matches are materialized.
	MatchCardinalityUnique = "unique"

	// ConfidenceTagExact is the bounded candidate confidence (< 0.80) assigned to
	// a unique single identifying canonical key match.
	ConfidenceTagExact = 0.65
	// ConfidenceTagMultiKey is the bounded candidate confidence (< 0.80) assigned
	// to a unique multi-key canonical match.
	ConfidenceTagMultiKey = 0.75
)

var canonicalStackTagKeys = map[string]struct{}{
	"terraform_stack":     {},
	"terraform_workspace": {},
	"workspace":           {},
	"service":             {},
	"environment":         {},
}

var identifyingCanonicalTagKeys = map[string]struct{}{
	"terraform_stack":     {},
	"terraform_workspace": {},
	"workspace":           {},
	"service":             {},
}

// StateTagCandidate supplies raw Terraform state tags/metadata for one
// committed state resource candidate.
type StateTagCandidate struct {
	StateResourceUID string
	StateScopeID     string
	Address          string
	ResourceType     string
	RawTags          map[string]any
}

// CloudTagCandidate supplies raw AWS tags for one committed CloudResource node.
type CloudTagCandidate struct {
	CloudResourceUID string
	ResourceType     string
	Tags             map[string]string
}

// TagCorrelationMatch describes one unambiguous 1:1 normalized tag correlation
// candidate edge (`TAG_CORRELATED_WITH`).
type TagCorrelationMatch struct {
	StateResourceUID       string
	CloudResourceUID       string
	MatchedTagKeys         []string
	NormalizedTagSignature string
	MatchCardinality       string
	Confidence             float64
	ResolutionMode         string
}

// TagMatchResult summarizes deterministic tag-join matches and ambiguity counts
// across a state and cloud candidate batch.
type TagMatchResult struct {
	Matches            []TagCorrelationMatch
	MatchedUnambiguous int64
	AmbiguousRefused   int64
}

// NormalizeTagKey canonicalizes tag keys case-insensitively and delimiter-safely
// (for example `TerraformStack`, `terraform-stack`, and `terraform_stack` all
// normalize to `terraform_stack`).
func NormalizeTagKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	var b strings.Builder
	b.Grow(len(trimmed) + 4)
	lastUnderscore := true
	writeSep := func() {
		if !lastUnderscore {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	for i, r := range runes {
		if r == '-' || r == '_' || r == '.' || r == '/' || unicode.IsSpace(r) {
			writeSep()
			continue
		}
		if unicode.IsUpper(r) && i > 0 {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				writeSep()
			}
		}
		b.WriteRune(unicode.ToLower(r))
		lastUnderscore = false
	}
	return strings.Trim(b.String(), "_")
}

// NormalizeCanonicalTags extracts only unredacted canonical stack/service tag
// key/value pairs from heterogeneous map inputs (`map[string]string` or
// `map[string]any`), omitting redacted marker objects/strings. Raw keys are
// processed in sorted order; if two raw keys normalize to the same canonical
// key with conflicting non-empty values, that key is dropped fail-closed.
func NormalizeCanonicalTags(raw any) map[string]string {
	entries := collectRawTagEntries(raw)
	if len(entries) == 0 {
		return map[string]string{}
	}
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make(map[string]string, len(keys))
	conflicted := make(map[string]struct{})
	for _, k := range keys {
		addNormalizedCanonicalTag(out, conflicted, k, entries[k])
	}
	return out
}

func collectRawTagEntries(raw any) map[string]any {
	switch typed := raw.(type) {
	case map[string]string:
		if len(typed) == 0 {
			return nil
		}
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = v
		}
		return out
	case map[string]any:
		return typed
	default:
		return nil
	}
}

func addNormalizedCanonicalTag(dst map[string]string, conflicted map[string]struct{}, rawKey string, rawVal any) {
	if redact.IsRedactedValue(rawVal) {
		return
	}
	strVal, ok := rawVal.(string)
	if !ok {
		return
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(strVal)), "redacted:") {
		return
	}
	normKey := NormalizeTagKey(rawKey)
	if _, canonical := canonicalStackTagKeys[normKey]; !canonical {
		return
	}
	normVal := strings.ToLower(strings.TrimSpace(strVal))
	if normVal == "" {
		return
	}
	if _, isConflicted := conflicted[normKey]; isConflicted {
		return
	}
	if prev, exists := dst[normKey]; exists && prev != normVal {
		delete(dst, normKey)
		conflicted[normKey] = struct{}{}
		return
	}
	dst[normKey] = normVal
}

// MatchStateToCloudByTags pairs Terraform state resources with live AWS cloud
// resources solely on unique, unambiguous canonical tag matches while refusing
// ambiguous multi-target, multi-source, or coupled bipartite pairs.
func MatchStateToCloudByTags(
	stateCandidates []StateTagCandidate,
	cloudCandidates []CloudTagCandidate,
) TagMatchResult {
	type normState struct {
		candidate StateTagCandidate
		tags      map[string]string
		resType   string
	}
	type normCloud struct {
		candidate CloudTagCandidate
		tags      map[string]string
		resType   string
	}

	states := make([]normState, 0, len(stateCandidates))
	for _, sc := range stateCandidates {
		nt := NormalizeCanonicalTags(sc.RawTags)
		if len(nt) == 0 || strings.TrimSpace(sc.StateResourceUID) == "" {
			continue
		}
		states = append(states, normState{
			candidate: sc,
			tags:      nt,
			resType:   normalizeResourceType(sc.ResourceType),
		})
	}
	clouds := make([]normCloud, 0, len(cloudCandidates))
	for _, cc := range cloudCandidates {
		nt := NormalizeCanonicalTags(cc.Tags)
		if len(nt) == 0 || strings.TrimSpace(cc.CloudResourceUID) == "" {
			continue
		}
		clouds = append(clouds, normCloud{
			candidate: cc,
			tags:      nt,
			resType:   normalizeResourceType(cc.ResourceType),
		})
	}

	type candidateEdge struct {
		stateIdx int
		cloudIdx int
		match    TagCorrelationMatch
	}

	var edges []candidateEdge
	stateDegree := make(map[int]int, len(states))
	cloudDegree := make(map[int]int, len(clouds))

	for si, st := range states {
		for ci, cl := range clouds {
			if !compatibleResourceTypes(st.resType, cl.resType) {
				continue
			}
			keys, ok := canonicalKeysMatch(st.tags, cl.tags)
			if !ok {
				continue
			}
			mode, confidence := classifyTagMatch(keys)
			sig := canonicalSignature(keys, st.tags)
			edges = append(edges, candidateEdge{
				stateIdx: si,
				cloudIdx: ci,
				match: TagCorrelationMatch{
					StateResourceUID:       st.candidate.StateResourceUID,
					CloudResourceUID:       cl.candidate.CloudResourceUID,
					MatchedTagKeys:         keys,
					NormalizedTagSignature: sig,
					MatchCardinality:       MatchCardinalityUnique,
					Confidence:             confidence,
					ResolutionMode:         mode,
				},
			})
			stateDegree[si]++
			cloudDegree[ci]++
		}
	}

	var ambiguousRefused int64
	for _, deg := range stateDegree {
		if deg > 1 {
			ambiguousRefused++
		}
	}
	for _, deg := range cloudDegree {
		if deg > 1 {
			ambiguousRefused++
		}
	}

	out := make([]TagCorrelationMatch, 0, len(edges))
	for _, edge := range edges {
		if stateDegree[edge.stateIdx] != 1 || cloudDegree[edge.cloudIdx] != 1 {
			continue
		}
		out = append(out, edge.match)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].StateResourceUID != out[j].StateResourceUID {
			return out[i].StateResourceUID < out[j].StateResourceUID
		}
		return out[i].CloudResourceUID < out[j].CloudResourceUID
	})

	return TagMatchResult{
		Matches:            out,
		MatchedUnambiguous: int64(len(out)),
		AmbiguousRefused:   ambiguousRefused,
	}
}

func normalizeResourceType(resourceType string) string {
	return strings.ToLower(strings.TrimSpace(resourceType))
}

func compatibleResourceTypes(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	return left == right
}

// canonicalKeysMatch requires exact symmetric canonical keyset equality and
// equal values across all distinguishing canonical tags present on either side,
// plus at least one identifying key (`terraform_stack`, `terraform_workspace`,
// `workspace`, or `service`), preventing single partial keys from matching when
// the other side specifies a distinct stack/workspace/environment scope.
func canonicalKeysMatch(stateTags, cloudTags map[string]string) ([]string, bool) {
	if len(stateTags) == 0 || len(stateTags) != len(cloudTags) {
		return nil, false
	}
	matched := make([]string, 0, len(stateTags))
	hasIdentifying := false
	for k, sv := range stateTags {
		cv, exists := cloudTags[k]
		if !exists || sv != cv {
			return nil, false
		}
		matched = append(matched, k)
		if _, id := identifyingCanonicalTagKeys[k]; id {
			hasIdentifying = true
		}
	}
	if !hasIdentifying || len(matched) == 0 {
		return nil, false
	}
	sort.Strings(matched)
	return matched, true
}

func classifyTagMatch(matchedKeys []string) (string, float64) {
	if len(matchedKeys) >= 2 {
		return ResolutionModeTagMultiKey, ConfidenceTagMultiKey
	}
	return ResolutionModeTagExact, ConfidenceTagExact
}

func canonicalSignature(keys []string, tags map[string]string) string {
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%s", k, tags[k])
	}
	return strings.Join(parts, "|")
}

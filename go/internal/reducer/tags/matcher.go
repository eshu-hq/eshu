// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tags

import (
	"sort"
	"strings"
	"unicode"

	"github.com/eshu-hq/eshu/go/internal/security/redact"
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

const (
	tagSlotEnvironment = iota
	tagSlotService
	tagSlotTerraformStack
	tagSlotTerraformWorkspace
	tagSlotWorkspace
	canonicalTagSlotCount
)

var canonicalTagNames = [canonicalTagSlotCount]string{
	tagSlotEnvironment:        "environment",
	tagSlotService:            "service",
	tagSlotTerraformStack:     "terraform_stack",
	tagSlotTerraformWorkspace: "terraform_workspace",
	tagSlotWorkspace:          "workspace",
}

const identifyingTagSlotMask uint8 = (1 << tagSlotService) |
	(1 << tagSlotTerraformStack) |
	(1 << tagSlotTerraformWorkspace) |
	(1 << tagSlotWorkspace)

func canonicalTagSlot(normKey string) (int, bool) {
	switch normKey {
	case "environment":
		return tagSlotEnvironment, true
	case "service":
		return tagSlotService, true
	case "terraform_stack":
		return tagSlotTerraformStack, true
	case "terraform_workspace":
		return tagSlotTerraformWorkspace, true
	case "workspace":
		return tagSlotWorkspace, true
	default:
		return 0, false
	}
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
// `map[string]any`), omitting redacted marker objects/strings. If two raw keys
// normalize to the same canonical key with conflicting non-empty values, that
// key is dropped fail-closed.
func NormalizeCanonicalTags(raw any) map[string]string {
	vals, present := extractCanonicalTagVector(raw)
	if present == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, canonicalTagSlotCount)
	for slot, name := range canonicalTagNames {
		if present&(uint8(1)<<slot) != 0 {
			out[name] = vals[slot]
		}
	}
	return out
}

func extractCanonicalTagVector(raw any) ([canonicalTagSlotCount]string, uint8) {
	var (
		vals       [canonicalTagSlotCount]string
		present    uint8
		conflicted uint8
	)
	applyString := func(rawKey, strVal string) {
		trimmed := strings.TrimSpace(strVal)
		if trimmed == "" || hasRedactedPrefix(trimmed) {
			return
		}
		slot, ok := canonicalTagSlot(NormalizeTagKey(rawKey))
		if !ok {
			return
		}
		bit := uint8(1) << slot
		if conflicted&bit != 0 {
			return
		}
		normVal := strings.ToLower(trimmed)
		if present&bit != 0 {
			if vals[slot] != normVal {
				vals[slot] = ""
				present &^= bit
				conflicted |= bit
			}
			return
		}
		vals[slot] = normVal
		present |= bit
	}

	switch typed := raw.(type) {
	case map[string]string:
		for k, v := range typed {
			applyString(k, v)
		}
	case map[string]any:
		for k, v := range typed {
			if redact.IsRedactedValue(v) {
				continue
			}
			strVal, ok := v.(string)
			if !ok {
				continue
			}
			applyString(k, strVal)
		}
	}
	return vals, present
}

func hasRedactedPrefix(trimmed string) bool {
	const prefix = "redacted:"
	return len(trimmed) >= len(prefix) && strings.EqualFold(trimmed[:len(prefix)], prefix)
}

// MatchStateToCloudByTags pairs Terraform state resources with live AWS cloud
// resources solely on unique, unambiguous canonical tag matches while refusing
// ambiguous multi-target, multi-source, or coupled bipartite pairs.
//
// Uniqueness scope invariant: matching enforces strict 1:1 bipartite
// uniqueness per reducer batch (one active cloud intent scope evaluated against
// all candidate Terraform state scopes). Because terraform_state_resource facts
// withhold standalone account_id metadata, two state stacks sharing identical
// canonical tags collide within a single cloud batch and are refused fail-closed
// (`AmbiguousRefused`), while distinct cloud account/region intent scopes run
// independent 1:1 passes.
func MatchStateToCloudByTags(
	stateCandidates []StateTagCandidate,
	cloudCandidates []CloudTagCandidate,
) TagMatchResult {
	if len(stateCandidates) == 0 || len(cloudCandidates) == 0 {
		return TagMatchResult{}
	}

	type bucketKey struct {
		resType string
		present uint8
		vals    [canonicalTagSlotCount]string
	}
	type candidateBucket struct {
		states []string
		clouds []string
	}

	buckets := make(map[bucketKey]*candidateBucket, len(cloudCandidates))
	for _, cc := range cloudCandidates {
		uid := strings.TrimSpace(cc.CloudResourceUID)
		if uid == "" {
			continue
		}
		resType := normalizeResourceType(cc.ResourceType)
		if resType == "" {
			continue
		}
		vals, present := extractCanonicalTagVector(cc.Tags)
		if present&identifyingTagSlotMask == 0 {
			continue
		}
		key := bucketKey{
			resType: resType,
			present: present,
			vals:    vals,
		}
		b := buckets[key]
		if b == nil {
			b = &candidateBucket{}
			buckets[key] = b
		}
		b.clouds = append(b.clouds, uid)
	}
	if len(buckets) == 0 {
		return TagMatchResult{}
	}

	for _, sc := range stateCandidates {
		uid := strings.TrimSpace(sc.StateResourceUID)
		if uid == "" {
			continue
		}
		resType := normalizeResourceType(sc.ResourceType)
		if resType == "" {
			continue
		}
		vals, present := extractCanonicalTagVector(sc.RawTags)
		if present&identifyingTagSlotMask == 0 {
			continue
		}
		key := bucketKey{
			resType: resType,
			present: present,
			vals:    vals,
		}
		if b := buckets[key]; b != nil {
			b.states = append(b.states, uid)
		}
	}

	var (
		ambiguousRefused int64
		out              []TagCorrelationMatch
	)
	for key, b := range buckets {
		m := len(b.states)
		n := len(b.clouds)
		if m == 0 || n == 0 {
			continue
		}
		if m == 1 && n == 1 {
			keys := matchedKeysFromVector(key.present)
			mode, confidence := classifyTagMatch(keys)
			out = append(out, TagCorrelationMatch{
				StateResourceUID:       b.states[0],
				CloudResourceUID:       b.clouds[0],
				MatchedTagKeys:         keys,
				NormalizedTagSignature: canonicalSignatureFromVector(key.present, &key.vals),
				MatchCardinality:       MatchCardinalityUnique,
				Confidence:             confidence,
				ResolutionMode:         mode,
			})
			continue
		}
		if n > 1 {
			ambiguousRefused += int64(m)
		}
		if m > 1 {
			ambiguousRefused += int64(n)
		}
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

func matchedKeysFromVector(present uint8) []string {
	keys := make([]string, 0, canonicalTagSlotCount)
	for slot, name := range canonicalTagNames {
		if present&(uint8(1)<<slot) != 0 {
			keys = append(keys, name)
		}
	}
	return keys
}

func classifyTagMatch(matchedKeys []string) (string, float64) {
	if len(matchedKeys) >= 2 {
		return ResolutionModeTagMultiKey, ConfidenceTagMultiKey
	}
	return ResolutionModeTagExact, ConfidenceTagExact
}

func canonicalSignatureFromVector(present uint8, vals *[canonicalTagSlotCount]string) string {
	var b strings.Builder
	first := true
	for slot, name := range canonicalTagNames {
		if present&(uint8(1)<<slot) == 0 {
			continue
		}
		if !first {
			b.WriteByte('|')
		}
		first = false
		b.WriteString(name)
		b.WriteByte('=')
		b.WriteString(vals[slot])
	}
	return b.String()
}

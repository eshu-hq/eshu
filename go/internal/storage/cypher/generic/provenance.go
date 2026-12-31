// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"fmt"
	"reflect"
	"strings"
)

// TruthLevel classifies the epistemic certainty stamped on graph nodes, edges,
// and property updates written through the generic writers.
type TruthLevel string

const (
	// TruthLevelExact denotes graph state directly observed or resolved by an
	// exact immutable identity (such as ARN, digest, or canonical address).
	TruthLevelExact TruthLevel = "exact"
	// TruthLevelDerived denotes graph state computed deterministically from
	// canonical facts by a reducer or declarative correlation rule pack.
	TruthLevelDerived TruthLevel = "derived"
	// TruthLevelHeuristic denotes lower-confidence inferred graph state such
	// as tag-based or name-based correlation.
	TruthLevelHeuristic TruthLevel = "heuristic"
)

// Valid reports whether t is one of the declared TruthLevel values.
func (t TruthLevel) Valid() bool {
	switch t {
	case TruthLevelExact, TruthLevelDerived, TruthLevelHeuristic:
		return true
	default:
		return false
	}
}

// Standardized provenance and epistemic property names stamped on generic
// graph writes.
const (
	PropScopeID         = "scope_id"
	PropGenerationID    = "generation_id"
	PropEvidenceSource  = "evidence_source"
	PropTruthLevel      = "truth_level"
	PropSourceFactID    = "source_fact_id"
	PropRulePack        = "rule_pack"
	PropRulePackVersion = "rule_pack_version"
)

// provenanceProperties lists the standardized provenance property names in
// deterministic Cypher SET / REMOVE order.
var provenanceProperties = []string{
	PropScopeID,
	PropGenerationID,
	PropEvidenceSource,
	PropTruthLevel,
	PropSourceFactID,
	PropRulePack,
	PropRulePackVersion,
}

// Provenance carries the standardized provenance and truth metadata stamped
// onto every row written by GenericNodeWriter, GenericEdgeWriter, and
// GenericNodePropertyWriter.
type Provenance struct {
	ScopeID         string
	GenerationID    string
	EvidenceSource  string
	TruthLevel      TruthLevel
	SourceFactID    string
	RulePack        string
	RulePackVersion string
}

// normalizedProvenance holds trimmed provenance values and pre-boxed explicit-nil
// parameter values precomputed once per batch so per-row stamping avoids
// repeated interface-boxing allocations.
type normalizedProvenance struct {
	scopeID         string
	generationID    string
	evidenceSource  string
	truthLevel      string
	sourceFactID    string
	rulePack        string
	rulePackVersion string

	scopeIDParam         any
	generationIDParam    any
	evidenceSourceParam  any
	truthLevelParam      any
	sourceFactIDParam    any
	rulePackParam        any
	rulePackVersionParam any
}

var emptyStringParam any = ""

func validateProvenance(p Provenance, requireScope bool) (normalizedProvenance, error) {
	np := normalizedProvenance{
		scopeID:         strings.TrimSpace(p.ScopeID),
		generationID:    strings.TrimSpace(p.GenerationID),
		evidenceSource:  strings.TrimSpace(p.EvidenceSource),
		truthLevel:      strings.TrimSpace(string(p.TruthLevel)),
		sourceFactID:    strings.TrimSpace(p.SourceFactID),
		rulePack:        strings.TrimSpace(p.RulePack),
		rulePackVersion: strings.TrimSpace(p.RulePackVersion),
	}
	if np.evidenceSource == "" {
		return normalizedProvenance{}, fmt.Errorf("provenance evidence_source is required")
	}
	if !TruthLevel(np.truthLevel).Valid() {
		return normalizedProvenance{}, fmt.Errorf("provenance truth_level %q must be one of %q, %q, or %q",
			p.TruthLevel, TruthLevelExact, TruthLevelDerived, TruthLevelHeuristic)
	}
	if requireScope && np.scopeID == "" {
		return normalizedProvenance{}, fmt.Errorf("provenance scope_id is required")
	}
	np.scopeIDParam = optionalStringParam(np.scopeID)
	np.generationIDParam = optionalStringParam(np.generationID)
	np.evidenceSourceParam = np.evidenceSource
	np.truthLevelParam = np.truthLevel
	np.sourceFactIDParam = optionalStringParam(np.sourceFactID)
	np.rulePackParam = optionalStringParam(np.rulePack)
	np.rulePackVersionParam = optionalStringParam(np.rulePackVersion)
	return np, nil
}

func optionalStringParam(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// isNestedMapValue reports whether v is a map type that Neo4j cannot store as
// a node or relationship property. Fast-paths common scalar and slice types
// without reflection so per-row sanitization stays allocation-free.
func isNestedMapValue(v any) bool {
	if v == nil {
		return false
	}
	switch v.(type) {
	case string, bool, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64,
		[]string, []int, []int64, []float64, []bool:
		return false
	case map[string]any, map[string]string, map[string]int, map[string]bool:
		return true
	}
	return reflect.TypeOf(v).Kind() == reflect.Map
}

// sanitizeValue returns (value, true) for Neo4j-storable property values, or
// (nil, false) when the value is a nested map that must be stripped.
func sanitizeValue(v any) (any, bool) {
	if isNestedMapValue(v) {
		return nil, false
	}
	return v, true
}

// isOptionalRowProvenanceProperty reports whether name is one of the optional
// provenance properties that individual rows may override on edge writes.
func isOptionalRowProvenanceProperty(name string) bool {
	switch name {
	case PropGenerationID, PropSourceFactID, PropRulePack, PropRulePackVersion:
		return true
	default:
		return false
	}
}

// resolveRowOptionalStringOverride returns a non-empty trimmed string value
// from row[key] when present and different from batchFallback, signaling that
// the row overrides the batch-level default.
func resolveRowOptionalStringOverride(row map[string]any, key string, batchFallback string) (any, bool) {
	raw, ok := row[key]
	if !ok {
		return nil, false
	}
	str, isStr := raw.(string)
	if !isStr || isBlankString(str) {
		return nil, false
	}
	trimmed := str
	if str[0] <= ' ' || str[0] >= 0x80 || str[len(str)-1] <= ' ' || str[len(str)-1] >= 0x80 {
		trimmed = strings.TrimSpace(str)
	}
	if trimmed == batchFallback {
		return nil, false
	}
	if trimmed == str {
		return raw, true
	}
	return trimmed, true
}

// resolveRowOptionalString picks a non-empty trimmed string from row[key],
// falling back to fallback, and returns explicit nil when both are empty.
func resolveRowOptionalString(row map[string]any, key string, fallback string, fallbackParam any) any {
	if raw, ok := row[key]; ok {
		if str, isStr := raw.(string); isStr && !isBlankString(str) {
			trimmed := str
			if str[0] <= ' ' || str[0] >= 0x80 || str[len(str)-1] <= ' ' || str[len(str)-1] >= 0x80 {
				trimmed = strings.TrimSpace(str)
			}
			if trimmed != "" {
				if trimmed == str {
					return raw
				}
				return trimmed
			}
		}
	}
	if fallback != "" {
		return fallbackParam
	}
	return nil
}

// stampOptionalRowProvenance writes the four per-row overridable provenance
// properties (generation_id, source_fact_id, rule_pack, rule_pack_version)
// onto dst using explicit nil for empty optional strings.
func stampOptionalRowProvenance(dst map[string]any, src map[string]any, np normalizedProvenance) {
	if np.generationID != "" {
		dst[PropGenerationID] = np.generationIDParam
	} else {
		dst[PropGenerationID] = resolveRowOptionalString(src, PropGenerationID, "", nil)
	}
	dst[PropSourceFactID] = resolveRowOptionalString(src, PropSourceFactID, np.sourceFactID, np.sourceFactIDParam)
	dst[PropRulePack] = resolveRowOptionalString(src, PropRulePack, np.rulePack, np.rulePackParam)
	dst[PropRulePackVersion] = resolveRowOptionalString(src, PropRulePackVersion, np.rulePackVersion, np.rulePackVersionParam)
}

// stampOptionalRowProvenanceDefaults writes the batch-level default values for
// the four optional provenance properties onto dst when an earlier row is
// promoted to per-row provenance mode.
func stampOptionalRowProvenanceDefaults(dst map[string]any, np normalizedProvenance) {
	dst[PropGenerationID] = np.generationIDParam
	dst[PropSourceFactID] = np.sourceFactIDParam
	dst[PropRulePack] = np.rulePackParam
	dst[PropRulePackVersion] = np.rulePackVersionParam
}

// stampProvenance writes all seven standardized provenance fields onto dst
// using explicit nil for empty optional strings so Neo4j SET clears stale
// values and never encounters missing row keys.
func stampProvenance(dst map[string]any, src map[string]any, np normalizedProvenance, preserveScopeEmptyString bool) {
	if preserveScopeEmptyString {
		// When the Cypher template uses `CASE WHEN coalesce(row.scope_id, '') = '' THEN n.scope_id ELSE row.scope_id END`,
		// supply "" when no scope_id is present (matching CloudResourceNodeWriter).
		if np.scopeID != "" {
			dst[PropScopeID] = np.scopeIDParam
		} else if raw, ok := src[PropScopeID].(string); ok {
			if trimmed := strings.TrimSpace(raw); trimmed != "" {
				dst[PropScopeID] = trimmed
			} else {
				dst[PropScopeID] = emptyStringParam
			}
		} else {
			dst[PropScopeID] = emptyStringParam
		}
	} else {
		if np.scopeID != "" {
			dst[PropScopeID] = np.scopeIDParam
		} else {
			dst[PropScopeID] = resolveRowOptionalString(src, PropScopeID, "", nil)
		}
	}

	if np.generationID != "" {
		dst[PropGenerationID] = np.generationIDParam
	} else {
		dst[PropGenerationID] = resolveRowOptionalString(src, PropGenerationID, "", nil)
	}
	dst[PropEvidenceSource] = np.evidenceSourceParam
	dst[PropTruthLevel] = np.truthLevelParam
	dst[PropSourceFactID] = resolveRowOptionalString(src, PropSourceFactID, np.sourceFactID, np.sourceFactIDParam)
	dst[PropRulePack] = resolveRowOptionalString(src, PropRulePack, np.rulePack, np.rulePackParam)
	dst[PropRulePackVersion] = resolveRowOptionalString(src, PropRulePackVersion, np.rulePackVersion, np.rulePackVersionParam)
}

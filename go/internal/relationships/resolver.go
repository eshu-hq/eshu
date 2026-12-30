// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"

	relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"
)

// DefaultConfidenceThreshold is the minimum confidence for an inferred
// candidate to be promoted to a resolved relationship.
const DefaultConfidenceThreshold = 0.75

const corroborationUpliftShare = 0.25

// DedupeEvidenceFacts aliases the Layer 0 evidence-fact deduplicator.
var DedupeEvidenceFacts = relcontract.DedupeEvidenceFacts

func entityIdentity(entityID, repoID string) string {
	if entityID != "" {
		return entityID
	}
	return repoID
}

// Resolve runs the full resolution algorithm: group evidence into candidates,
// apply assertions (rejections and explicit overrides), filter by confidence,
// and return the resulting candidates and resolved relationships.
func Resolve(
	evidenceFacts []EvidenceFact,
	assertions []Assertion,
	confidenceThreshold float64,
) ([]Candidate, []ResolvedRelationship) {
	if confidenceThreshold <= 0 {
		confidenceThreshold = DefaultConfidenceThreshold
	}

	candidates := buildCandidates(evidenceFacts)
	rejections, explicitAssertions := groupAssertions(assertions)

	resolved := make([]ResolvedRelationship, 0, len(candidates))
	for i := range candidates {
		key := entityTriple{
			SourceEntityID:   candidates[i].SourceEntityID,
			TargetEntityID:   candidates[i].TargetEntityID,
			RelationshipType: candidates[i].RelationshipType,
		}
		if _, rejected := rejections[key]; rejected {
			continue
		}
		if candidates[i].Confidence < confidenceThreshold {
			continue
		}
		resolved = append(resolved, candidateToResolved(candidates[i]))
	}

	resolved = applyExplicitAssertions(resolved, explicitAssertions)
	resolved = dedupeResolved(resolved)
	sortResolved(resolved)

	return candidates, resolved
}

// entityTriple is the composite key for grouping evidence and assertions.
type entityTriple struct {
	SourceEntityID   string
	TargetEntityID   string
	RelationshipType RelationshipType
}

// buildCandidates groups evidence facts by (source, target, type) and
// aggregates them into candidates.
func buildCandidates(facts []EvidenceFact) []Candidate {
	type groupKey = entityTriple
	groups := make(map[groupKey][]EvidenceFact)
	order := make([]groupKey, 0)

	for i := range facts {
		srcID := entityIdentity(facts[i].SourceEntityID, facts[i].SourceRepoID)
		tgtID := entityIdentity(facts[i].TargetEntityID, facts[i].TargetRepoID)
		if srcID == "" || tgtID == "" {
			continue
		}
		key := groupKey{
			SourceEntityID:   srcID,
			TargetEntityID:   tgtID,
			RelationshipType: facts[i].RelationshipType,
		}
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], facts[i])
	}

	sort.Slice(order, func(i, j int) bool {
		if order[i].SourceEntityID != order[j].SourceEntityID {
			return order[i].SourceEntityID < order[j].SourceEntityID
		}
		if order[i].TargetEntityID != order[j].TargetEntityID {
			return order[i].TargetEntityID < order[j].TargetEntityID
		}
		return order[i].RelationshipType < order[j].RelationshipType
	})

	candidates := make([]Candidate, 0, len(order))
	for _, key := range order {
		bucket := groups[key]
		candidates = append(candidates, aggregateCandidate(key, bucket))
	}

	return candidates
}

// aggregateCandidate builds a single candidate from a group of evidence facts.
//
// facts arrive in Postgres row order (observed_at, evidence_id), which is wall
// clock, not content: two indexing runs of the same facts hand them over in a
// different order. Every accumulation below is order-sensitive (the bounded
// preview selection, first-seen rationale dedup, first-non-empty repo,
// first-wins field ties), so the facts are sorted by a content key first. The
// order is a pure function of the fact set, which makes the candidate — and
// therefore the
// projected graph — identical across runs. (#6184)
func aggregateCandidate(key entityTriple, facts []EvidenceFact) Candidate {
	facts = sortEvidenceFactsForAggregation(facts)
	maxConf := 0.0
	confidenceMissProbability := 1.0
	evidenceKinds := make(map[string]struct{})
	rationales := make([]string, 0)
	seenRationale := make(map[string]struct{})
	var srcRepoID, tgtRepoID string
	var sourceRevision, firstPartyRefVersion evidenceFieldWinner

	for i := range facts {
		confidence := clampConfidence(facts[i].Confidence)
		if confidence > maxConf {
			maxConf = confidence
		}
		confidenceMissProbability *= 1 - confidence
		evidenceKinds[string(facts[i].EvidenceKind)] = struct{}{}
		if _, seen := seenRationale[facts[i].Rationale]; !seen && facts[i].Rationale != "" {
			seenRationale[facts[i].Rationale] = struct{}{}
			rationales = append(rationales, facts[i].Rationale)
		}
		if srcRepoID == "" && facts[i].SourceRepoID != "" {
			srcRepoID = facts[i].SourceRepoID
		}
		if tgtRepoID == "" && facts[i].TargetRepoID != "" {
			tgtRepoID = facts[i].TargetRepoID
		}
		// #5441: typed edge-property extraction straight from the raw
		// evidence fact, not from the aggregated Details map below (which
		// deliberately carries only evidence_kinds/evidence_preview). See
		// evidence_edge_fields.go for the per-field source and the winner
		// rule when facts disagree. Each field is skipped once its winner is
		// settled() (already holds a maximum-confidence value), so a
		// possibly-expensive derivation (evidenceFactFirstPartyRefVersion's
		// ExtractTerraformRefPin fallback) is never computed only to be
		// discarded.
		if !sourceRevision.settled() {
			sourceRevision.consider(evidenceFactSourceRevision(facts[i]), confidence)
		}
		if !firstPartyRefVersion.settled() {
			firstPartyRefVersion.consider(evidenceFactFirstPartyRefVersion(facts[i]), confidence)
		}
	}

	preview := buildEvidencePreview(key.RelationshipType, facts)
	sortedKinds := slices.Sorted(maps.Keys(evidenceKinds))
	confidence := aggregateEvidenceConfidence(maxConf, len(facts), confidenceMissProbability)

	return Candidate{
		SourceRepoID:     srcRepoID,
		TargetRepoID:     tgtRepoID,
		SourceEntityID:   key.SourceEntityID,
		TargetEntityID:   key.TargetEntityID,
		RelationshipType: key.RelationshipType,
		Confidence:       confidence,
		EvidenceCount:    len(facts),
		Rationale:        strings.Join(rationales, "; "),
		Details: map[string]any{
			"evidence_kinds":   sortedKinds,
			"evidence_preview": preview,
		},
		SourceRevision:       sourceRevision.value,
		FirstPartyRefVersion: firstPartyRefVersion.value,
	}
}

// maxUsesModulePreviewSourceRefs bounds how many distinct source_refs a
// USES_MODULE candidate's evidence_preview carries (#13585 Wave 1A).
const maxUsesModulePreviewSourceRefs = 64

// buildEvidencePreview builds the candidate evidence_preview from facts that
// sortEvidenceFactsForAggregation already ordered by content, so the result
// is a pure function of the fact set. Most relationship types keep the
// historical first-five cap. USES_MODULE instead keeps one representative per
// distinct source_ref (falling back to matched_value, then to the fact
// itself), sorted by source_ref and bounded at 64: downstream
// resolved_repo_id enrichment reads source_refs out of the preview, and the
// five-row cap silently dropped the 6th+ `//subdir` module source
// (`//vpc`, `//guardduty`, ...) of a multi-subdir module repository.
func buildEvidencePreview(relType RelationshipType, facts []EvidenceFact) []map[string]any {
	entry := func(f EvidenceFact) map[string]any {
		return map[string]any{
			"kind":       string(f.EvidenceKind),
			"confidence": f.Confidence,
			"details":    f.Details,
		}
	}
	if relType != RelUsesModule {
		preview := make([]map[string]any, 0, min(len(facts), 5))
		for i := range facts {
			if len(preview) >= 5 {
				break
			}
			preview = append(preview, entry(facts[i]))
		}
		return preview
	}

	type representative struct {
		ref   string
		index int
		fact  EvidenceFact
	}
	seen := make(map[string]struct{}, len(facts))
	reps := make([]representative, 0, len(facts))
	for i := range facts {
		ref := toDetailsString(facts[i].Details["source_ref"])
		key := ref
		if key == "" {
			key = toDetailsString(facts[i].Details["matched_value"])
		}
		if key == "" {
			// No stable ref: keep the fact as its own representative so the
			// preview never drops unref'd evidence on a shared empty key.
			key = fmt.Sprintf("\x00fact\x00%d", i)
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		reps = append(reps, representative{ref: ref, index: i, fact: facts[i]})
	}
	sort.SliceStable(reps, func(a, b int) bool {
		if (reps[a].ref == "") != (reps[b].ref == "") {
			return reps[a].ref != ""
		}
		if reps[a].ref != reps[b].ref {
			return reps[a].ref < reps[b].ref
		}
		return reps[a].index < reps[b].index
	})
	if len(reps) > maxUsesModulePreviewSourceRefs {
		reps = reps[:maxUsesModulePreviewSourceRefs]
	}
	preview := make([]map[string]any, 0, len(reps))
	for _, rep := range reps {
		preview = append(preview, entry(rep.fact))
	}
	return preview
}

func aggregateEvidenceConfidence(maxConfidence float64, evidenceCount int, missProbability float64) float64 {
	maxConfidence = clampConfidence(maxConfidence)
	if evidenceCount <= 1 {
		return maxConfidence
	}

	bayesianConfidence := clampConfidence(1 - missProbability)
	countSupport := 1 - math.Pow(0.5, float64(evidenceCount-1))
	upliftLimit := maxConfidence + ((1 - maxConfidence) * corroborationUpliftShare * countSupport)
	confidence := min(bayesianConfidence, upliftLimit)
	if confidence < maxConfidence {
		return maxConfidence
	}
	return clampConfidence(confidence)
}

func clampConfidence(confidence float64) float64 {
	if math.IsNaN(confidence) || confidence < 0 {
		return 0
	}
	if confidence > 1 {
		return 1
	}
	return confidence
}

// groupAssertions splits assertions into rejections and explicit assertion maps.
func groupAssertions(assertions []Assertion) (
	map[entityTriple]struct{},
	map[entityTriple]Assertion,
) {
	latest := make(map[entityTriple]Assertion)
	for i := range assertions {
		srcID := entityIdentity(assertions[i].SourceEntityID, assertions[i].SourceRepoID)
		tgtID := entityIdentity(assertions[i].TargetEntityID, assertions[i].TargetRepoID)
		if srcID == "" || tgtID == "" {
			continue
		}
		key := entityTriple{
			SourceEntityID:   srcID,
			TargetEntityID:   tgtID,
			RelationshipType: assertions[i].RelationshipType,
		}
		latest[key] = assertions[i]
	}

	rejections := make(map[entityTriple]struct{})
	explicit := make(map[entityTriple]Assertion)
	for key, assertion := range latest {
		switch assertion.Decision {
		case "reject":
			rejections[key] = struct{}{}
		case "assert":
			explicit[key] = assertion
		}
	}

	return rejections, explicit
}

// candidateToResolved promotes an inferred candidate to a resolved relationship.
func candidateToResolved(c Candidate) ResolvedRelationship {
	details := make(map[string]any, len(c.Details))
	for k, v := range c.Details {
		details[k] = v
	}

	return ResolvedRelationship{
		SourceRepoID:         c.SourceRepoID,
		TargetRepoID:         c.TargetRepoID,
		SourceEntityID:       c.SourceEntityID,
		TargetEntityID:       c.TargetEntityID,
		RelationshipType:     c.RelationshipType,
		Confidence:           c.Confidence,
		EvidenceCount:        c.EvidenceCount,
		Rationale:            c.Rationale,
		ResolutionSource:     ResolutionSourceInferred,
		Details:              details,
		SourceRevision:       c.SourceRevision,
		FirstPartyRefVersion: c.FirstPartyRefVersion,
	}
}

// applyExplicitAssertions merges explicit assertion overrides into the resolved set.
func applyExplicitAssertions(
	resolved []ResolvedRelationship,
	assertions map[entityTriple]Assertion,
) []ResolvedRelationship {
	existingKeys := make(map[entityTriple]struct{}, len(resolved))
	for i := range resolved {
		key := entityTriple{
			SourceEntityID:   resolved[i].SourceEntityID,
			TargetEntityID:   resolved[i].TargetEntityID,
			RelationshipType: resolved[i].RelationshipType,
		}
		existingKeys[key] = struct{}{}
	}

	sortedAssertionKeys := make([]entityTriple, 0, len(assertions))
	for key := range assertions {
		sortedAssertionKeys = append(sortedAssertionKeys, key)
	}
	sort.Slice(sortedAssertionKeys, func(i, j int) bool {
		a, b := sortedAssertionKeys[i], sortedAssertionKeys[j]
		if a.SourceEntityID != b.SourceEntityID {
			return a.SourceEntityID < b.SourceEntityID
		}
		if a.TargetEntityID != b.TargetEntityID {
			return a.TargetEntityID < b.TargetEntityID
		}
		return a.RelationshipType < b.RelationshipType
	})

	for _, key := range sortedAssertionKeys {
		assertion := assertions[key]
		if _, exists := existingKeys[key]; exists {
			for i := range resolved {
				rKey := entityTriple{
					SourceEntityID:   resolved[i].SourceEntityID,
					TargetEntityID:   resolved[i].TargetEntityID,
					RelationshipType: resolved[i].RelationshipType,
				}
				if rKey != key {
					continue
				}
				details := make(map[string]any, len(resolved[i].Details)+1)
				for k, v := range resolved[i].Details {
					details[k] = v
				}
				details["actor"] = assertion.Actor
				resolved[i] = ResolvedRelationship{
					SourceRepoID:     coalesce(resolved[i].SourceRepoID, assertion.SourceRepoID),
					TargetRepoID:     coalesce(resolved[i].TargetRepoID, assertion.TargetRepoID),
					SourceEntityID:   key.SourceEntityID,
					TargetEntityID:   key.TargetEntityID,
					RelationshipType: assertion.RelationshipType,
					Confidence:       1.0,
					EvidenceCount:    resolved[i].EvidenceCount,
					Rationale:        assertion.Reason,
					ResolutionSource: ResolutionSourceAssertion,
					Details:          details,
				}
			}
			continue
		}
		resolved = append(resolved, ResolvedRelationship{
			SourceRepoID:     assertion.SourceRepoID,
			TargetRepoID:     assertion.TargetRepoID,
			SourceEntityID:   key.SourceEntityID,
			TargetEntityID:   key.TargetEntityID,
			RelationshipType: assertion.RelationshipType,
			Confidence:       1.0,
			EvidenceCount:    0,
			Rationale:        assertion.Reason,
			ResolutionSource: ResolutionSourceAssertion,
			Details:          map[string]any{"actor": assertion.Actor},
		})
	}

	return resolved
}

// dedupeResolved removes exact duplicate resolved relationships.
func dedupeResolved(resolved []ResolvedRelationship) []ResolvedRelationship {
	seen := make(map[string]struct{}, len(resolved))
	deduped := make([]ResolvedRelationship, 0, len(resolved))
	for i := range resolved {
		key := fmt.Sprintf(
			"%s|%s|%s",
			resolved[i].SourceEntityID,
			resolved[i].TargetEntityID,
			resolved[i].RelationshipType,
		)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		deduped = append(deduped, resolved[i])
	}
	return deduped
}

// sortResolved sorts resolved relationships by (source, target, type).
func sortResolved(resolved []ResolvedRelationship) {
	sort.Slice(resolved, func(i, j int) bool {
		if resolved[i].SourceEntityID != resolved[j].SourceEntityID {
			return resolved[i].SourceEntityID < resolved[j].SourceEntityID
		}
		if resolved[i].TargetEntityID != resolved[j].TargetEntityID {
			return resolved[i].TargetEntityID < resolved[j].TargetEntityID
		}
		return resolved[i].RelationshipType < resolved[j].RelationshipType
	})
}

func coalesce(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

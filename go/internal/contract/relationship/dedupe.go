// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import "encoding/json"

// DedupeEvidenceFacts collapses exact duplicate evidence facts while
// preserving discovery order.
func DedupeEvidenceFacts(facts []EvidenceFact) []EvidenceFact {
	if len(facts) == 0 {
		return nil
	}

	type dedupeKey struct {
		RelationshipType RelationshipType
		EvidenceKind     EvidenceKind
		SourceRepoID     string
		TargetRepoID     string
		SourceEntityID   string
		TargetEntityID   string
		Confidence       float64
		Rationale        string
		DetailsJSON      string
	}

	seen := make(map[dedupeKey]struct{}, len(facts))
	deduped := make([]EvidenceFact, 0, len(facts))

	for i := range facts {
		detailsJSON, _ := json.Marshal(facts[i].Details)
		key := dedupeKey{
			RelationshipType: facts[i].RelationshipType,
			EvidenceKind:     facts[i].EvidenceKind,
			SourceRepoID:     facts[i].SourceRepoID,
			TargetRepoID:     facts[i].TargetRepoID,
			SourceEntityID:   facts[i].SourceEntityID,
			TargetEntityID:   facts[i].TargetEntityID,
			Confidence:       facts[i].Confidence,
			Rationale:        facts[i].Rationale,
			DetailsJSON:      string(detailsJSON),
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		deduped = append(deduped, facts[i])
	}

	return deduped
}

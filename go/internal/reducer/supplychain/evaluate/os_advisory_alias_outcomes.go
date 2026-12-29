// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import "sort"

// recordAliasGroupOutcomes stores the per-key pass outcome the finding
// constructors read: grouped entries under the group id (members plus
// enrichment provenance), quarantine entries under each fallback key
// (marker, no members). A key holding both a grouped entry and a quarantine
// fallback resolves to the grouped entry: the finding for that key is the
// group's, complete, and carries no marker.
func recordAliasGroupOutcomes(
	index *SupplyChainImpactIndex,
	records []aliasGroupRecord,
	components map[int][]string,
	grouped map[int]string,
	sources map[int]aliasGroupEnrichment,
) {
	if index.AliasGroups == nil {
		index.AliasGroups = make(map[string]SupplyChainAliasGroup, len(records))
	}
	// Grouped entries first: a key holding both a grouped entry and a
	// quarantine fallback resolves to the grouped entry.
	for root, id := range grouped {
		members := components[root]
		enrichment := sources[root]
		if _, exists := index.AliasGroups[id]; exists {
			continue
		}
		index.AliasGroups[id] = SupplyChainAliasGroup{
			Id:              id,
			Members:         members,
			grouped:         true,
			epssSource:      enrichment.epssSource,
			kevSource:       enrichment.kevSource,
			MissingEvidence: "",
		}
	}
	// Quarantine fallbacks in advisory order, so the rare key shared by two
	// quarantined records resolves deterministically. Only records with a
	// marker pay the sort.
	marked := make([]int, 0)
	for i := range records {
		if records[i].outcome.marker != "" {
			marked = append(marked, i)
		}
	}
	sort.Slice(marked, func(a, b int) bool { return records[marked[a]].advisoryID < records[marked[b]].advisoryID })
	for _, i := range marked {
		record := records[i]
		keys := append(append([]string{}, record.cveIDs...), record.advisoryID)
		for _, key := range keys {
			if key == "" {
				continue
			}
			if _, grouped := index.AliasGroups[key]; grouped {
				continue
			}
			index.AliasGroups[key] = SupplyChainAliasGroup{Id: key, MissingEvidence: record.outcome.marker}
		}
	}
}

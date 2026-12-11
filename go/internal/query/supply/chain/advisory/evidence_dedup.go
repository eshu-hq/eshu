// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"slices"
	"sort"
)

// collapseEvidenceRow merges semantically identical observations inside one
// canonical advisory row. The vulnerability-intelligence collector scopes each
// collection window as its own generation, so an advisory seen in several
// windows keeps one active fact per window; those facts carry the same
// content and differ only by fact id. Without this merge every window repeats
// each source, package, reference, and observation, and detail=handles spends
// its EvidenceHandlesMaxItems budget on copies of the same item.
//
// Two observations are identical only when every response field other than
// fact provenance matches, so a changed severity, range, fixed version, or
// score date stays a separate entry. Provenance is never dropped: merged
// source rows carry the sorted union of fact ids, single-handle rows carry the
// lowest contributing fact id, and EvidenceFactIDs already holds every id.
// Output order does not depend on scan order: merged entries are ordered by
// identity key before the stable display sort runs.
func collapseEvidenceRow(row *EvidenceRow) {
	row.Sources = collapseObservations(row.Sources,
		func(v SourceEvidence) string { v.SourceFactIDs = nil; return canonicalJSON(v) },
		func(dst *SourceEvidence, src SourceEvidence) {
			dst.SourceFactIDs = sortedStrings(append(slices.Clone(dst.SourceFactIDs), src.SourceFactIDs...))
		})
	row.AffectedPackages = collapseObservations(row.AffectedPackages,
		func(v AffectedPackage) string { v.SourceFactID = ""; return canonicalJSON(v) },
		func(dst *AffectedPackage, src AffectedPackage) {
			keepLexicographicallyLower(&dst.SourceFactID, src.SourceFactID)
		})
	row.AffectedProducts = collapseObservations(row.AffectedProducts,
		func(v AffectedProduct) string { v.SourceFactID = ""; return canonicalJSON(v) },
		func(dst *AffectedProduct, src AffectedProduct) {
			keepLexicographicallyLower(&dst.SourceFactID, src.SourceFactID)
		})
	row.EPSS = collapseObservations(row.EPSS,
		func(v EPSSObservation) string { v.FactID = ""; return canonicalJSON(v) },
		func(dst *EPSSObservation, src EPSSObservation) {
			keepLexicographicallyLower(&dst.FactID, src.FactID)
		})
	row.KEV = collapseObservations(row.KEV,
		func(v KEVObservation) string { v.FactID = ""; return canonicalJSON(v) },
		func(dst *KEVObservation, src KEVObservation) {
			keepLexicographicallyLower(&dst.FactID, src.FactID)
		})
	row.References = collapseObservations(row.References,
		func(v ReferenceEvidence) string { v.FactID = ""; return canonicalJSON(v) },
		func(dst *ReferenceEvidence, src ReferenceEvidence) {
			keepLexicographicallyLower(&dst.FactID, src.FactID)
		})
}

// collapseObservations groups items by identity key, folds each repeat into
// the first item of its group with merge, and returns the groups ordered by
// key. The key function receives a copy, so clearing its fact-id fields does
// not touch the caller's slice.
func collapseObservations[T any](items []T, key func(T) string, merge func(*T, T)) []T {
	if len(items) == 0 {
		return items
	}
	type keyed struct {
		key  string
		item T
	}
	index := make(map[string]int, len(items))
	groups := make([]keyed, 0, len(items))
	for _, item := range items {
		k := key(item)
		if at, ok := index[k]; ok {
			merge(&groups[at].item, item)
			continue
		}
		index[k] = len(groups)
		groups = append(groups, keyed{key: k, item: item})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].key < groups[j].key })
	out := make([]T, len(groups))
	for i, group := range groups {
		out[i] = group.item
	}
	return out
}

// keepLexicographicallyLower replaces *dst with candidate when candidate is
// non-empty and either *dst is empty or candidate sorts before *dst.
func keepLexicographicallyLower(dst *string, candidate string) {
	if candidate == "" {
		return
	}
	if *dst == "" || candidate < *dst {
		*dst = candidate
	}
}

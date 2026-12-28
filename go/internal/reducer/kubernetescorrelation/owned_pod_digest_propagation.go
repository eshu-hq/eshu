// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetescorrelation

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// maxOwnedPodPropagationDepth bounds upward traversal over structural
// owner_reference edges so deeply nested or pathological hierarchies remain
// bounded while cleanly covering Pod -> ReplicaSet -> Deployment,
// Pod -> StatefulSet, Pod -> DaemonSet, and Pod -> Job -> CronJob.
const maxOwnedPodPropagationDepth = 8

// propagatedImageDigest holds CRI-resolved digest candidates propagated upward
// to an ancestor controller workload from its owned Pods via structural
// owner_reference chains, together with the contributing Pod and edge fact IDs.
type propagatedImageDigest struct {
	resolved        resolvedImageDigest
	evidenceFactIDs []string
}

type ownerRef struct {
	toObjectID string
	factID     string
}

type ownerWalkStep struct {
	objectID    string
	depth       int
	edgeFactIDs []string
}

type propagatedDigestAccumulator struct {
	candidates      []string
	evidenceFactIDs []string
}

// propagateOwnedPodCRIDigests walks upward from each live workload carrying
// direct CRI-resolved digests across non-tombstoned structural owner_reference
// edges (ignoring self-loops, never traversing selector_match or
// ingress_to_service). Matching declared image references on reachable ancestor
// workloads receive the propagated CRI candidates and full evidence provenance
// separately from direct resolvedImageDigests.
func (index *kubernetesCorrelationIndex) propagateOwnedPodCRIDigests() {
	ownerAdj := buildOwnerReferenceAdjacency(index.identityEdges)
	if len(ownerAdj) == 0 {
		return
	}

	workloadIndicesByObjectID := make(map[string][]int, len(index.workloads))
	declaredRefsByWorkload := make([]map[string]struct{}, len(index.workloads))
	for i, w := range index.workloads {
		workloadIndicesByObjectID[w.objectID] = append(workloadIndicesByObjectID[w.objectID], i)
		if len(w.imageRefs) == 0 {
			continue
		}
		declared := make(map[string]struct{}, len(w.imageRefs))
		for _, ref := range w.imageRefs {
			if trimmed := strings.TrimSpace(ref); trimmed != "" {
				declared[trimmed] = struct{}{}
			}
		}
		declaredRefsByWorkload[i] = declared
	}

	accum := make(map[int]map[string]*propagatedDigestAccumulator)

	for _, src := range index.workloads {
		if len(src.resolvedImageDigests) == 0 {
			continue
		}
		visited := map[string]struct{}{src.objectID: {}}
		queue := []ownerWalkStep{{objectID: src.objectID, depth: 0}}

		for len(queue) > 0 {
			step := queue[0]
			queue = queue[1:]
			if step.depth >= maxOwnedPodPropagationDepth {
				continue
			}
			for _, ref := range ownerAdj[step.objectID] {
				if _, seen := visited[ref.toObjectID]; seen {
					continue
				}
				visited[ref.toObjectID] = struct{}{}
				nextEdges := append(slices.Clone(step.edgeFactIDs), ref.factID)

				for _, ancestorIdx := range workloadIndicesByObjectID[ref.toObjectID] {
					declared := declaredRefsByWorkload[ancestorIdx]
					if len(declared) == 0 {
						continue
					}
					for rawRef, resolved := range src.resolvedImageDigests {
						if _, ok := declared[rawRef]; !ok {
							continue
						}
						byRef := accum[ancestorIdx]
						if byRef == nil {
							byRef = make(map[string]*propagatedDigestAccumulator)
							accum[ancestorIdx] = byRef
						}
						entry := byRef[rawRef]
						if entry == nil {
							entry = &propagatedDigestAccumulator{}
							byRef[rawRef] = entry
						}
						entry.candidates = append(entry.candidates, resolved.candidates...)
						if src.factID != "" {
							entry.evidenceFactIDs = append(entry.evidenceFactIDs, src.factID)
						}
						entry.evidenceFactIDs = append(entry.evidenceFactIDs, nextEdges...)
					}
				}

				queue = append(queue, ownerWalkStep{
					objectID:    ref.toObjectID,
					depth:       step.depth + 1,
					edgeFactIDs: nextEdges,
				})
			}
		}
	}

	for wi, byRef := range accum {
		propagated := make(map[string]propagatedImageDigest, len(byRef))
		for rawRef, entry := range byRef {
			candidates := payloadcore.UniqueSortedStrings(entry.candidates)
			propagated[rawRef] = propagatedImageDigest{
				resolved: resolvedImageDigest{
					candidates:      candidates,
					distinctDigests: countDistinctDigestIdentities(candidates),
				},
				evidenceFactIDs: payloadcore.UniqueSortedStrings(entry.evidenceFactIDs),
			}
		}
		index.workloads[wi].propagatedImageDigests = propagated
	}
}

func buildOwnerReferenceAdjacency(edges []kubernetesIdentityEdge) map[string][]ownerRef {
	var adj map[string][]ownerRef
	for _, edge := range edges {
		if edge.relationshipType != relKubernetesOwnerReference {
			continue
		}
		if edge.fromObjectID == "" || edge.toObjectID == "" || edge.fromObjectID == edge.toObjectID {
			continue
		}
		if adj == nil {
			adj = make(map[string][]ownerRef)
		}
		adj[edge.fromObjectID] = append(adj[edge.fromObjectID], ownerRef{
			toObjectID: edge.toObjectID,
			factID:     edge.factID,
		})
	}
	return adj
}

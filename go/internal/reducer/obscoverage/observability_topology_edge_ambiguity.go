// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import "strings"

// singleValuedObservabilityEdges are the observability bridge types whose
// target is functionally single-valued per source: a dashboard or rule
// labels name one service and one runbook repository. Two distinct targets
// under one source prove neither. QUERIES_DATASOURCE (many panels),
// LOGS_FOR and TRACES_WORKLOAD (one service legitimately spans clusters),
// OBSERVES_NAMESPACE (one source can observe a namespace in many
// clusters), and OBSERVED_CALLS (a call graph) stay multi-valued.
var singleValuedObservabilityEdges = map[string]struct{}{
	"OBSERVES_WORKLOAD": {},
	"MONITORS_WORKLOAD": {},
	"DOCUMENTED_IN":     {},
}

// dropAmbiguousSingleValuedEdges removes every edge of a single-valued type
// whose source carries more than one distinct target identity, counting one
// ambiguous outcome per dropped group. Node-level conflict handling cannot
// see these keys when they live only on edges or arrive through different
// facts of one generation.
func dropAmbiguousSingleValuedEdges(edges []map[string]any, singleValued map[string]struct{}, tally *observabilityTopologyTally) []map[string]any {
	targets := map[string]map[string]struct{}{}
	for _, edge := range edges {
		rel, _ := edge["relationship_type"].(string)
		if _, single := singleValued[rel]; !single {
			continue
		}
		group := edgeGroupKey(edge)
		if targets[group] == nil {
			targets[group] = map[string]struct{}{}
		}
		targets[group][edgeTargetKey(edge)] = struct{}{}
	}
	ambiguous := map[string]struct{}{}
	for group, distinct := range targets {
		if len(distinct) > 1 {
			ambiguous[group] = struct{}{}
			tally.ambiguous++
		}
	}
	if len(ambiguous) == 0 {
		return edges
	}
	out := edges[:0]
	for _, edge := range edges {
		rel, _ := edge["relationship_type"].(string)
		if _, single := singleValued[rel]; single {
			if _, bad := ambiguous[edgeGroupKey(edge)]; bad {
				continue
			}
		}
		out = append(out, edge)
	}
	return out
}

// edgeGroupKey groups one source's edges of one relationship type.
func edgeGroupKey(edge map[string]any) string {
	sourceUID, _ := edge["source_uid"].(string)
	rel, _ := edge["relationship_type"].(string)
	return sourceUID + "|" + rel
}

// edgeTargetKey renders the logical target identity used for ambiguity.
// A workload bridge has two graph representations of the same service
// (KubernetesWorkload and Workload), so representation and scope fields do
// not make the targets distinct.
func edgeTargetKey(edge map[string]any) string {
	target, _ := edge["target_key"].(string)
	if repoID, _ := edge["repo_id"].(string); repoID != "" {
		return target + "|" + repoID
	}
	return target
}

// topologyOwnedTarget reports whether a target label is one this extractor
// materializes, so a uid-keyed edge to it can be checked locally.
func topologyOwnedTarget(label any) bool {
	switch label {
	case topologyLabelObservabilitySrc, topologyLabelTempoService:
		return true
	default:
		return false
	}
}

// edgeDedupeKey renders one edge row's full identity for dedupe and sorting.
func edgeDedupeKey(edge map[string]any) string {
	parts := []string{"relationship_type", "source_label", "target_label", "source_uid", "source_key", "target_key", "cluster", "namespace", "repo_id"}
	out := make([]string, 0, len(parts))
	for _, key := range parts {
		value, _ := edge[key].(string)
		out = append(out, value)
	}
	return strings.Join(out, "|")
}

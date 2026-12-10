// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// singleValuedPagerDutyEdges are the PagerDuty bridge types whose target is
// functionally single-valued per source: a service escalates via one
// policy, an incident is triggered by one rule, affects one service, and
// is owned by one repository. PAGES_SERVICE is handled separately below
// because one rule can page a service across many incidents; it ships
// only on positive clean incident support. ROUTES_TO_SCHEDULE (a
// policy has many rules/targets), DEPENDS_ON_SERVICE (a dependency graph),
// and SUPPORTS_WORKLOAD stay multi-valued.
var singleValuedPagerDutyEdges = map[string]struct{}{
	"ESCALATES_VIA":     {},
	"TRIGGERED_BY_RULE": {},
	"AFFECTS_SERVICE":   {},
	"OWNED_BY_REPO":     {},
}

// ambiguousPagerDutyEdgeGroups returns the source and relationship groups
// whose candidate edges carry more than one distinct target identity. The
// scan uses every candidate from a materialized source, before target
// existence filtering, because one absent target does not make the other
// conflicting claim true. These keys (escalation_policy_id and
// triggered_by_rule) live only on edges, never on node rows, so node-level
// conflict handling cannot see them.
func ambiguousPagerDutyEdgeGroups(edges []map[string]any, byUID map[string]map[string]any, tally *pagerdutyTopologyTally) map[string]struct{} {
	targets := map[string]map[string]struct{}{}
	for _, edge := range edges {
		rel, _ := edge["relationship_type"].(string)
		if _, single := singleValuedPagerDutyEdges[rel]; !single {
			continue
		}
		if sourceUID, _ := edge["source_uid"].(string); sourceUID != "" {
			if _, ok := byUID[sourceUID]; !ok {
				continue
			}
		}
		group := pagerdutyEdgeGroupKey(edge)
		if targets[group] == nil {
			targets[group] = map[string]struct{}{}
		}
		targets[group][pagerdutyEdgeTargetKey(edge)] = struct{}{}
	}
	ambiguous := map[string]struct{}{}
	for group, distinct := range targets {
		if len(distinct) > 1 {
			ambiguous[group] = struct{}{}
			tally.ambiguous++
		}
	}
	return ambiguous
}

// cleanPagerDutyDerivedPages returns the PAGES_SERVICE rule and service
// pairs with positive clean incident support: a materialized incident
// with exactly one triggered rule and exactly one affected service. A
// PAGES_SERVICE edge ships only when its pair is in this allowlist, so an
// incident dropped for an identity conflict can never page a service.
func cleanPagerDutyDerivedPages(edges []map[string]any, byUID map[string]map[string]any) map[string]struct{} {
	rulesByIncident := map[string]map[string]struct{}{}
	servicesByIncident := map[string]map[string]struct{}{}
	add := func(values map[string]map[string]struct{}, key, value string) {
		if key == "" || value == "" {
			return
		}
		if values[key] == nil {
			values[key] = map[string]struct{}{}
		}
		values[key][value] = struct{}{}
	}
	for _, edge := range edges {
		incidentUID := payloadcore.AnyToString(edge["source_uid"])
		if incidentUID == "" {
			continue
		}
		if _, ok := byUID[incidentUID]; !ok {
			continue
		}
		switch edge["relationship_type"] {
		case "TRIGGERED_BY_RULE":
			add(rulesByIncident, incidentUID, payloadcore.AnyToString(edge["target_key"]))
		case "AFFECTS_SERVICE":
			serviceID := ""
			if node, ok := byUID[payloadcore.AnyToString(edge["target_key"])]; ok {
				serviceID = payloadcore.AnyToString(node["provider_id"])
			}
			if serviceID == "" {
				if node, ok := byUID[incidentUID]; ok {
					serviceID = payloadcore.AnyToString(node["service_id"])
				}
			}
			add(servicesByIncident, incidentUID, serviceID)
		}
	}
	clean := map[string]struct{}{}
	for incidentUID, rules := range rulesByIncident {
		services := servicesByIncident[incidentUID]
		if len(rules) != 1 || len(services) != 1 {
			continue
		}
		for rule := range rules {
			for serviceID := range services {
				clean[rule+"|"+serviceID] = struct{}{}
			}
		}
	}
	return clean
}

// pagerdutyPageKey renders the exact rule and service pair of a
// PAGES_SERVICE edge.
func pagerdutyPageKey(edge map[string]any) string {
	return payloadcore.AnyToString(edge["source_key"]) + "|" + payloadcore.AnyToString(edge["target_key"])
}

// pagerdutyEdgeGroupKey groups one source's edges of one relationship type.
func pagerdutyEdgeGroupKey(edge map[string]any) string {
	return payloadcore.AnyToString(edge["source_uid"]) + "|" + payloadcore.AnyToString(edge["relationship_type"])
}

// pagerdutyEdgeTargetKey renders an edge's full target identity.
func pagerdutyEdgeTargetKey(edge map[string]any) string {
	parts := []string{"target_label", "target_key", "repo_id", "cluster", "namespace"}
	out := make([]string, 0, len(parts))
	for _, key := range parts {
		out = append(out, payloadcore.AnyToString(edge[key]))
	}
	return strings.Join(out, "|")
}

// pagerdutyEdgeKey renders one edge row's identity for dedupe and sorting.
func pagerdutyEdgeKey(edge map[string]any) string {
	parts := []string{"relationship_type", "source_label", "target_label", "source_uid", "source_key", "target_key", "repo_id"}
	out := make([]string, 0, len(parts))
	for _, key := range parts {
		out = append(out, payloadcore.AnyToString(edge[key]))
	}
	return strings.Join(out, "|")
}

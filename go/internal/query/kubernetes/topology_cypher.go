// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"fmt"
	"strings"
)

// edgeResolution projects the resolution each edge writer stamps: topology
// and bridge edges set resolution_method, RUNS_IMAGE sets resolution_mode
// (edge/writer/kubernetes_correlation.go), and SECRETS_IAM_USES_SERVICE_ACCOUNT
// sets only confidence, which is "exact" because the secrets IAM reducer
// projects exact chains only (cloud/aws/iam/secrets_graph_writer.go).
const edgeResolution = "coalesce(rl.resolution_method, rl.resolution_mode, rl.confidence, '')"

// neighborFields is the projected neighbor shape, in collect() map order.
var neighborFields = []string{
	"neighbor_id", "neighbor_label", "name", "namespace", "cluster_id",
	"resource_type", "evidence_source", "resolution_method",
}

// neighborGrants maps a hop's neighbor label to its ownership rule. A label
// not listed is an in-cluster Kubernetes neighbor (grantClusterEdge).
var neighborGrants = map[string]hopGrant{
	"CloudResource":            grantCloudResource,
	"DNSRecord":                grantDNSRecord,
	"Repository":               grantRepository,
	"WorkloadInstance":         grantWorkloadInstance,
	"SecretsIAMServiceAccount": grantNodeScope,
}

// grantOf returns the rule a hop's neighbors are admitted by.
func grantOf(h topologyHop) hopGrant {
	if h.resolution != "" {
		return grantAnchor
	}
	if g, ok := neighborGrants[neighborLabel(h.pattern)]; ok {
		return g
	}
	return grantClusterEdge
}

// neighborLabel returns the label written on the neighbor variable (m:Label)
// in a hop pattern, or "" for an unlabeled neighbor.
func neighborLabel(pattern string) string {
	i := strings.LastIndex(pattern, "(m:")
	if i < 0 {
		return ""
	}
	rest := pattern[i+len("(m:"):]
	if end := strings.IndexAny(rest, ") {"); end >= 0 {
		return rest[:end]
	}
	return rest
}

// hopCypher renders one hop as a uid-anchored statement that returns a
// single row: neighbors, the granted neighbors bounded by $limit, and
// withheld, the exact count of distinct neighbor ids no path admits.
//
// The grant predicate runs before ORDER BY ... LIMIT, so ungranted rows
// never take a granted neighbor's slot. Both CALL subqueries render the same
// predicate and the same neighbor identity. The withheld subquery filters on
// NOT $all_scopes before it expands, so an unscoped caller pays for one
// expansion, and `$all_scopes OR <predicate>` short-circuits the ownership
// EXISTS. A property-match hop (grantAnchor) has no predicate and no
// withheld subquery. ORDER BY feeds collect(); the reader re-sorts rather
// than rely on collect() keeping that order.
func hopCypher(anchorLabel string, h topologyHop) string {
	evidence, resolution, carry := "rl.evidence_source", edgeResolution, "m, rl"
	if h.resolution != "" {
		evidence, resolution, carry = "'graph_property_match'", "'"+h.resolution+"'", "m"
	}
	id := "m." + h.idProperty
	columns := strings.Join([]string{
		id + " AS neighbor_id", "head(labels(m)) AS neighbor_label", "m.name AS name",
		"m.namespace AS namespace", "m.cluster_id AS cluster_id", "m.resource_type AS resource_type",
		evidence + " AS evidence_source", resolution + " AS resolution_method",
	}, ", ")
	fields := make([]string, 0, len(neighborFields))
	for _, f := range neighborFields {
		fields = append(fields, f+": "+f)
	}
	grant := grantOf(h)
	admit := ""
	if grant != grantAnchor {
		admit = " AND ($all_scopes OR " + grantPredicates[grant] + ")"
	}
	granted := fmt.Sprintf(`CALL {
  WITH a
  %s
  WITH %s
  WHERE %s IS NOT NULL%s
  WITH DISTINCT %s
  ORDER BY neighbor_id
  LIMIT $limit
  RETURN collect({%s}) AS neighbors
}`, h.pattern, carry, id, admit, columns, strings.Join(fields, ", "))
	if grant == grantAnchor {
		return fmt.Sprintf("MATCH (a:%s {uid: $uid})\n%s\nRETURN neighbors, 0 AS withheld", anchorLabel, granted)
	}
	withheld := fmt.Sprintf(`CALL {
  WITH a
  WITH a WHERE NOT $all_scopes
  %s
  WITH %s
  WHERE %s IS NOT NULL
  WITH %s AS neighbor_id, %s AS admitted
  WITH neighbor_id, collect(admitted) AS admissions
  WHERE NONE(x IN admissions WHERE x)
  RETURN count(neighbor_id) AS withheld
}`, h.pattern, carry, id, id, grantPredicates[grant])
	return fmt.Sprintf("MATCH (a:%s {uid: $uid})\n%s\n%s\nRETURN neighbors, withheld", anchorLabel, granted, withheld)
}

// TopologyCypherFor returns every hop statement for anchorLabel in hop order.
// GraphTopologyReader runs exactly these statements, and the Neo4j PROFILE
// proof plans them with scoped and unscoped grant parameters, so the two
// cannot drift.
func TopologyCypherFor(anchorLabel string) []string {
	hops := topologyHops[anchorLabel]
	out := make([]string, 0, len(hops))
	for _, h := range hops {
		out = append(out, hopCypher(anchorLabel, h))
	}
	return out
}

// TopologyGrantParams merges grant's graph parameters into params. Every
// GraphTopologyReader statement binds its parameters through it, and the
// Neo4j PROFILE proof calls it too, so the planned and the served parameters
// cannot drift.
func TopologyGrantParams(grant ResourceGrant, params map[string]any) map[string]any {
	return grant.graphParams(params)
}

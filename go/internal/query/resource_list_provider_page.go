// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import "strings"

// cloudResourceProviderKindCondition stands in for the per-branch collector
// kind predicate while the shared page conditions are assembled.
const cloudResourceProviderKindCondition = "\x00provider-kind\x00"

// cloudResourceMultiKindProviderCollectorKinds returns the fixed collector
// kinds a known multi-kind provider maps to (the same sets
// cloudResourceOwnerProviderCondition matches), or nil for any provider that
// maps to a single collector kind.
func cloudResourceMultiKindProviderCollectorKinds(provider string) []string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "aws", "aws_cloud":
		return []string{"aws", "aws_cloud"}
	case "gcp", "gcp_cloud":
		return []string{"gcp", "gcp_cloud"}
	case "azure", "azure_cloud":
		return []string{"azure", "azure_cloud"}
	default:
		return nil
	}
}

// buildCloudResourceMergedProviderPageQuery selects one keyset page for a
// provider that maps to several collector kinds (#12489).
//
// A single `collector_kind = ANY(ARRAY[...])` predicate cannot return
// (resource_type, uid) order from graph_node_owner_cloud_resource_provider_page_idx,
// so Postgres ran the correlated active-fact probe on every row of the
// provider and sorted them before the LIMIT: measured on a 60k corpus, 60,000
// probes and 422,885 buffer hits for a 101-row page. One branch per collector
// kind puts an equality on the index's leading column, so each branch is an
// ordered index scan that stops after limit eligible rows; the outer ORDER BY
// and LIMIT merge at most kinds*limit rows into the same deterministic page.
//
// Collector kinds are distinct, so UNION ALL cannot duplicate a uid, and the
// global top-limit rows are contained in the union of each branch's
// top-limit rows. Every branch carries the full shared condition list
// (authorization, active-fact probe, filters, keyset) and reuses the same
// bound parameters, so each value is bound once.
func buildCloudResourceMergedProviderPageQuery(conditions, kinds []string, limit string) string {
	branches := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		branchConditions := make([]string, 0, len(conditions))
		for _, condition := range conditions {
			if condition == cloudResourceProviderKindCondition {
				condition = "owner.winning_row->>'collector_kind' = '" + kind + "'"
			}
			// Multi-kind cloud providers (aws/gcp/azure) all write cloud_infra
			// facts; narrow the correlated liveness probe to that partition leaf
			// so partitioned fact_records scans one PK index instead of all 8.
			condition = strings.Replace(
				condition,
				"WHERE fact.fact_id = owner.winning_row->>'source_fact_id'",
				"WHERE fact.domain_family = 'cloud_infra'\n          AND fact.fact_id = owner.winning_row->>'source_fact_id'",
				1,
			)
			branchConditions = append(branchConditions, condition)
		}
		branches = append(branches, `(SELECT owner.uid, owner.winning_row->>'resource_type' AS resource_type
FROM graph_node_owner AS owner
WHERE `+strings.Join(branchConditions, "\n  AND ")+`
ORDER BY owner.winning_row->>'resource_type', owner.uid
LIMIT `+limit+`)`)
	}
	return `
SELECT page.uid, page.resource_type
FROM (
` + strings.Join(branches, "\nUNION ALL\n") + `
) AS page
ORDER BY page.resource_type, page.uid
LIMIT ` + limit
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

// CloudResourceOwnerSearchPartialWhere is the unaliased partial-index WHERE
// predicate for migration 447 (graph_node_owner_cloud_resource_search_trgm_idx).
// Queries must emit the matching aliased predicate so PostgreSQL can prove the
// partial trigram GIN index applies.
const CloudResourceOwnerSearchPartialWhere = "winning_row->>'resource_type' IS NOT NULL"

// CloudResourceOwnerSearchTextSQL returns the 9-field lowercased concatenation
// indexed by migration 447 (graph_node_owner_cloud_resource_search_trgm_idx).
// Pass "" for unaliased DDL (matching migration 447) or a table prefix such as
// "owner." for aliased queries.
func CloudResourceOwnerSearchTextSQL(tablePrefix string) string {
	return "lower(" +
		"COALESCE(" + tablePrefix + "winning_row->>'name', '') || ' ' || " +
		tablePrefix + "uid || ' ' || " +
		"COALESCE(" + tablePrefix + "winning_row->>'arn', '') || ' ' || " +
		"COALESCE(" + tablePrefix + "winning_row->>'resource_type', '') || ' ' || " +
		"COALESCE(" + tablePrefix + "winning_row->>'service_name', '') || ' ' || " +
		"COALESCE(" + tablePrefix + "winning_row->>'service_kind', '') || ' ' || " +
		"COALESCE(" + tablePrefix + "winning_row->>'region', '') || ' ' || " +
		"COALESCE(" + tablePrefix + "winning_row->>'account_id', '') || ' ' || " +
		"COALESCE(" + tablePrefix + "winning_row->>'state', '')" +
		")"
}

// CloudResourceOwnerSearchPartialWhereSQL returns the partial-index WHERE
// predicate for migration 447 with an optional table prefix such as "owner.".
func CloudResourceOwnerSearchPartialWhereSQL(tablePrefix string) string {
	return tablePrefix + CloudResourceOwnerSearchPartialWhere
}

// CloudResourceOwnerRawIdentitySQL returns the normalized provider raw identity
// expression indexed by migration 467 (graph_node_owner_cloud_resource_raw_identity_idx):
// winning_row->>'arn' for AWS, falling back to winning_row->>'resource_id' for
// GCP and Azure resources whose arn field is empty.
func CloudResourceOwnerRawIdentitySQL(tablePrefix string) string {
	return "COALESCE(NULLIF(btrim(" + tablePrefix + "winning_row->>'arn'), ''), NULLIF(btrim(" + tablePrefix + "winning_row->>'resource_id'), ''))"
}

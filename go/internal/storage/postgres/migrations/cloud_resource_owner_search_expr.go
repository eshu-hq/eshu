// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import "fmt"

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

// CloudResourceOwnerAttrsPartialWhere is the unaliased partial-index WHERE
// predicate for migrations 527 and 528 on graph_node_owner allowlisted
// attributes.
const CloudResourceOwnerAttrsPartialWhere = "winning_row->>'resource_type' IS NOT NULL AND winning_row ? 'attributes'"

// CloudResourceOwnerAttrsPartialWhereSQL returns the partial-index WHERE
// predicate for migrations 527 and 528 with an optional table prefix.
func CloudResourceOwnerAttrsPartialWhereSQL(tablePrefix string) string {
	return tablePrefix + "winning_row->>'resource_type' IS NOT NULL AND " + tablePrefix + "winning_row ? 'attributes'"
}

// CloudResourceOwnerAttrsTextSQL returns the lowercased JSONB text expression
// indexed by migration 528 (graph_node_owner_cloud_resource_attrs_trgm_idx).
func CloudResourceOwnerAttrsTextSQL(tablePrefix string) string {
	return "lower(" + tablePrefix + "winning_row->>'attributes')"
}

// CloudResourceOwnerRawIdentitySQL returns the normalized provider raw identity
// expression indexed by migration 467 (graph_node_owner_cloud_resource_raw_identity_idx):
// winning_row->>'arn' for AWS, falling back to winning_row->>'resource_id' for
// GCP and Azure resources whose arn field is empty, with Azure /subscriptions/...
// paths case-folded via lower().
func CloudResourceOwnerRawIdentitySQL(tablePrefix string) string {
	raw := fmt.Sprintf(
		"COALESCE(NULLIF(btrim(%swinning_row->>'arn'), ''), NULLIF(btrim(%swinning_row->>'resource_id'), ''))",
		tablePrefix,
		tablePrefix,
	)
	return fmt.Sprintf("CASE WHEN lower(%s) LIKE '/subscriptions/%%' THEN lower(%s) ELSE %s END", raw, raw, raw)
}

// CloudResourceIdentityRawIdentitySQL returns the normalized raw_identity
// expression indexed by migrations 468 and 469 on reducer_cloud_resource_identity
// fact payloads, case-folding Azure /subscriptions/... paths via lower() so
// mixed-case ARM resource IDs match lowercased graph_node_owner resource_ids.
func CloudResourceIdentityRawIdentitySQL(tablePrefix string) string {
	trimmed := fmt.Sprintf("NULLIF(btrim(%spayload->>'raw_identity'), '')", tablePrefix)
	return fmt.Sprintf("CASE WHEN lower(%s) LIKE '/subscriptions/%%' THEN lower(%s) ELSE %s END", trimmed, trimmed, trimmed)
}

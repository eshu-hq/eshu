// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"slices"
)

// deleteWhere returns the two rows one keyed leftover delete needs: SELECT
// on the columns its WHERE clause reads, and the table-level DELETE.
func deleteWhere(table string, predicate ...string) []Grant {
	columns := slices.Sorted(slices.Values(predicate))
	return []Grant{
		{Kind: ObjectTable, Schema: "public", Table: table, Privilege: PrivilegeSelect, Columns: columns},
		{Kind: ObjectTable, Schema: "public", Table: table, Privilege: PrivilegeDelete},
	}
}

// retirementPurgeGrants cover the purge transaction beyond the scope and
// tombstone tables: the cascade pre-counts (the four grant tables, the
// service evidence snapshots and the derived scope's facts), the keyed
// leftover deletes before and after the scope delete in core's order, and
// the four per-fact key sidecar prunes. Every DELETE is table-level because
// PostgreSQL has no column DELETE; each comes with SELECT on the columns its
// WHERE clause reads. The ingestion_scopes delete cascades to its children
// with no further grant: PostgreSQL runs the referential action as the child
// table's owner, and from PostgreSQL 18 the SECURITY INVOKER AFTER DELETE
// trigger on fact_records (package_manifest_consumption_keys_dirty_delete)
// that the cascade queues fires as that owner too. This manifest therefore
// requires PostgreSQL 18 or later. Before 18 that trigger runs as the calling
// role and the role would also need rows on
// package_manifest_consumption_key_dirty_scopes; ProbeSchema cannot see that
// gap, because no row here covers it. See repository-retirements.md, Cascade.
var retirementPurgeGrants = slices.Concat(
	[]Grant{
		{Kind: ObjectTable, Schema: "public", Table: "tenant_scope_grants", Privilege: PrivilegeSelect, Columns: []string{"scope_id"}},
		{Kind: ObjectTable, Schema: "public", Table: "tenant_repository_grants", Privilege: PrivilegeSelect, Columns: []string{"scope_id"}},
		{Kind: ObjectTable, Schema: "public", Table: "identity_role_scope_targets", Privilege: PrivilegeSelect, Columns: []string{"scope_id"}},
		{
			Kind: ObjectTable, Schema: "public", Table: "identity_role_repository_targets", Privilege: PrivilegeSelect,
			Columns: []string{"scope_id"},
		},
		{
			Kind: ObjectTable, Schema: "public", Table: "service_evidence_snapshots", Privilege: PrivilegeSelect,
			Columns: []string{"generation_id"},
		},
		{Kind: ObjectTable, Schema: "public", Table: "fact_records", Privilege: PrivilegeSelect, Columns: []string{"scope_id"}},
	},
	deleteWhere("repository_reindex_requests", "scope_id"),
	deleteWhere("repository_selection_observations", "scope_id"),
	deleteWhere("content_files", "repo_id"),
	deleteWhere("content_entities", "repo_id"),
	deleteWhere("content_file_references", "repo_id"),
	deleteWhere("repository_refs", "repo_id"),
	deleteWhere("repository_content_coverage_summaries", "repo_id"),
	deleteWhere("code_function_fingerprint", "repo_id"),
	deleteWhere("code_fingerprint_band", "repo_id"),
	deleteWhere("content_file_ref_deltas", "repo_id"),
	deleteWhere("content_file_ref_delta_bases", "repo_id"),
	deleteWhere("function_summaries", "repo"),
	deleteWhere("function_sources", "repo"),
	deleteWhere("function_graph_ids", "repo"),
	deleteWhere("infra_resource_entities", "repo_id"),
	deleteWhere("config_artifact_paths", "repo_id"),
	deleteWhere("shared_projection_intents", "repository_id", "scope_id"),
	deleteWhere("shared_projection_unroutable_intents", "repository_id", "scope_id"),
	deleteWhere("collector_generation_dead_letters", "scope_id"),
	deleteWhere("supply_chain_impact_write_admission", "scope_id"),
	deleteWhere("reducer_readiness_waits", "scope_id"),
	deleteWhere("reducer_waiting_items", "scope_id"),
	deleteWhere("projection_decision_evidence", "decision_id"),
	deleteWhere("projection_decisions", "decision_id", "repository_id"),
	deleteWhere("crossplane_satisfied_by_redrive_state", "xrd_scope_id"),
	deleteWhere("crossplane_satisfied_by_redrive_target_ledger", "target_scope_id"),
	deleteWhere("service_materialization_generations", "generation_id", "scope_id"),
	deleteWhere("relationship_evidence_facts", "generation_id"),
	deleteWhere("relationship_candidates", "generation_id"),
	deleteWhere("relationship_reference_candidate_keys", "generation_id", "scope_id"),
	deleteWhere("package_manifest_consumption_keys", "generation_id", "scope_id"),
	deleteWhere("package_registry_identity_keys", "generation_id", "scope_id"),
	deleteWhere("security_alert_reconciliation_keys", "generation_id", "scope_id"),
	deleteWhere("supply_chain_impact_scope_pass_state", "scope_id"),
	deleteWhere("supply_chain_impact_asset_dirty_triggers", "asset_scope_id"),
	deleteWhere("package_manifest_consumption_key_dirty_scopes", "scope_id"),
	deleteWhere("relationship_generations", "generation_id", "scope"),
)

// retirementPurgeTriggerGrants cover the SECURITY INVOKER triggers the
// purge's own deletes fire. Deleting a TerraformResource content entity runs
// content_entities_infra_dirty_delete, which marks the repository in
// infra_resource_entity_dirty_repos (the purge then deletes that mark, so the
// SELECT row also serves the purge predicate). Deleting content_files runs
// the statement-level content_files_version_fence_delete, even for zero rows,
// which stages the repository in config_artifact_fence_pending; at commit the
// deferred constraint trigger config_artifact_fence_pending_commit bumps
// config_artifact_content_versions and deletes the staged rows. A missing row
// here fails the purge's COMMIT itself.
var retirementPurgeTriggerGrants = []Grant{
	{
		Kind: ObjectTable, Schema: "public", Table: "infra_resource_entity_dirty_repos", Privilege: PrivilegeSelect,
		Columns: []string{"marked_at", "repo_id"},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "infra_resource_entity_dirty_repos", Privilege: PrivilegeInsert,
		Columns: []string{"marked_at", "repo_id"}, Trigger: infraDirtyTrigger,
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "infra_resource_entity_dirty_repos", Privilege: PrivilegeUpdate,
		Columns: []string{"marked_at"}, Trigger: infraDirtyTrigger,
	},
	{Kind: ObjectTable, Schema: "public", Table: "infra_resource_entity_dirty_repos", Privilege: PrivilegeDelete},
	{
		Kind: ObjectTable, Schema: "public", Table: "config_artifact_fence_pending", Privilege: PrivilegeInsert,
		Columns: []string{"bumped_xid", "repo_id"}, Trigger: "content_files_version_fence_delete",
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "config_artifact_fence_pending", Privilege: PrivilegeSelect,
		Columns: []string{"bumped_xid", "repo_id"}, Trigger: fenceCommitTrigger,
	},
	{Kind: ObjectTable, Schema: "public", Table: "config_artifact_fence_pending", Privilege: PrivilegeDelete, Trigger: fenceCommitTrigger},
	{
		Kind: ObjectTable, Schema: "public", Table: "config_artifact_content_versions", Privilege: PrivilegeInsert,
		Columns: []string{"bumped_at", "bumped_xid", "repo_id", "version"}, Trigger: fenceCommitTrigger,
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "config_artifact_content_versions", Privilege: PrivilegeSelect,
		Columns: []string{"bumped_at", "bumped_xid", "repo_id", "version"}, Trigger: fenceCommitTrigger,
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "config_artifact_content_versions", Privilege: PrivilegeUpdate,
		Columns: []string{"bumped_at", "bumped_xid", "version"}, Trigger: fenceCommitTrigger,
	},
}

// The two purge triggers that more than one row names.
const (
	infraDirtyTrigger  = "content_entities_infra_dirty_delete"
	fenceCommitTrigger = "config_artifact_fence_pending_commit"
)

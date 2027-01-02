// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// orderedBootstrapDefinitionNames is the Wave 2A v1.0 bootstrap order:
// the 001 baseline, the 002 PublicOnly authority baseline, then 003
// (renamed from pre-squash 558; 559's retired-table drops are netted
// into the 001 baseline's final catalog). The pre-squash 598-name
// sequence is preserved at archive tag archive/pre-v1-migrations-598.
var orderedBootstrapDefinitionNames = []string{
	"baseline",
	"baseline_public_only",
	"kubernetes_live_object_ownership_current",
	"security_alert_reconciliations_current",
	"dns_records_current_provider_keyset_idx",
	"security_alert_reconciliations_current_backfill",
	"harden_security_definer_search_path",
	"fact_records_active_fact_kind_idx_parent",
	"fact_records_cloud_infra_active_fact_kind_idx",
	"fact_records_code_active_fact_kind_idx",
	"fact_records_documentation_active_fact_kind_idx",
	"fact_records_identity_secrets_active_fact_kind_idx",
	"fact_records_kubernetes_runtime_active_fact_kind_idx",
	"fact_records_operations_active_fact_kind_idx",
	"fact_records_reducer_derived_active_fact_kind_idx",
	"fact_records_supply_chain_active_fact_kind_idx",
	"fact_records_active_fact_kind_idx_attach",
	"fact_records_active_fact_kind_idx_drop_v1",
	"fact_records_active_fact_kind_idx_v2_parent",
	"fact_records_cloud_infra_active_fact_kind_idx_v2",
	"fact_records_code_active_fact_kind_idx_v2",
	"fact_records_documentation_active_fact_kind_idx_v2",
	"fact_records_identity_secrets_active_fact_kind_idx_v2",
	"fact_records_kubernetes_runtime_active_fact_kind_idx_v2",
	"fact_records_operations_active_fact_kind_idx_v2",
	"fact_records_reducer_derived_active_fact_kind_idx_v2",
	"fact_records_supply_chain_active_fact_kind_idx_v2",
	"fact_records_active_fact_kind_idx_v2_attach",
	"relationship_reference_salt_gitfs_nonempty",
	"shared_projection_intents_projection_epoch",
	"shared_projection_intents_repo_dep_epoch_idx",
	"relationship_reference_structured_iac_nonempty",
	"rule_pack_registry",
	"fact_domain_family_canonical_cloud_incident",
}

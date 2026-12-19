// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import "sort"

// StandaloneDisposition classifies how standalone non-repository collector
// scope retirement (#12770) handles a scope-keyed Postgres table.
type StandaloneDisposition string

const (
	// StandaloneDispositionCascade marks tables deleted by FK ON DELETE CASCADE
	// (or an AFTER DELETE trigger on a cascaded parent) when ingestion_scopes
	// is deleted.
	StandaloneDispositionCascade StandaloneDisposition = "cascade"
	// StandaloneDispositionSidecarBeforeScope marks per-fact key sidecars
	// pruned via factkeys.DeleteGenerations (and swept by scope_id) before
	// deleting ingestion_scopes.
	StandaloneDispositionSidecarBeforeScope StandaloneDisposition = "sidecar_before_scope"
	// StandaloneDispositionExplicitBeforeScope marks non-FK scope-keyed tables
	// explicitly deleted before deleting ingestion_scopes.
	StandaloneDispositionExplicitBeforeScope StandaloneDisposition = "explicit_before_scope"
	// StandaloneDispositionExplicitAfterScope marks non-FK scope-keyed tables
	// explicitly deleted after deleting ingestion_scopes to preserve writer
	// lock ordering or clear cascade-triggered marks.
	StandaloneDispositionExplicitAfterScope StandaloneDisposition = "explicit_after_scope"
	// StandaloneDispositionReaped marks tables cleaned by an existing
	// trigger, sweeper, or background maintainer once the scope row is gone.
	StandaloneDispositionReaped StandaloneDisposition = "reaped"
	// StandaloneDispositionKept marks tombstone, audit, cursor, kind/account,
	// or scanner control-plane tables intentionally preserved across scope
	// retirement.
	StandaloneDispositionKept StandaloneDisposition = "kept"
	// StandaloneDispositionNotAKey marks tables whose matching column name is
	// a counter, cursor, or audit pointer rather than a scope foreign key.
	StandaloneDispositionNotAKey StandaloneDisposition = "not_a_key"
	// StandaloneDispositionRepoOnly marks tables keyed exclusively by git
	// repository identity (never standalone collector scopes).
	StandaloneDispositionRepoOnly StandaloneDisposition = "repo_only"
)

// StandaloneTableEntry describes one Postgres table's standalone scope
// retirement disposition (#12770).
type StandaloneTableEntry struct {
	Table           string
	KeyColumns      []string
	Disposition     StandaloneDisposition
	Reason          string
	InvisibleToScan bool
}

// standaloneOverlayOverrides records tables whose standalone scope retirement
// disposition differs from repository retirement's census.go (for example,
// non-repository scope tables that repository retirement leaves kept, or
// explicit scope-keyed tables purged before/after ingestion_scopes).
var standaloneOverlayOverrides = map[string]StandaloneTableEntry{
	"scope_retirements": {
		Table:       "scope_retirements",
		KeyColumns:  []string{"scope_id", "scope_id_hash"},
		Disposition: StandaloneDispositionKept,
		Reason:      "standalone collector scope retirement tombstone history (#12770): outlives the purged scope",
	},
	"shared_projection_intents": {
		Table:       "shared_projection_intents",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"shared_projection_unroutable_intents": {
		Table:       "shared_projection_unroutable_intents",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"collector_generation_dead_letters": {
		Table:       "collector_generation_dead_letters",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"supply_chain_impact_write_admission": {
		Table:       "supply_chain_impact_write_admission",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete (matches writer lock order)",
	},
	"supply_chain_impact_asset_dirty_triggers": {
		Table:       "supply_chain_impact_asset_dirty_triggers",
		KeyColumns:  []string{"asset_scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit asset_scope_id delete before ingestion_scopes delete",
	},
	"reducer_readiness_waits": {
		Table:       "reducer_readiness_waits",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"reducer_waiting_items": {
		Table:       "reducer_waiting_items",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"service_materialization_generations": {
		Table:       "service_materialization_generations",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete (cascades service_evidence_snapshots)",
	},
	"service_evidence_snapshots": {
		Table:           "service_evidence_snapshots",
		KeyColumns:      []string{"generation_id"},
		Disposition:     StandaloneDispositionCascade,
		Reason:          "cascades with service_materialization_generations parent delete",
		InvisibleToScan: true,
	},
	"relationship_evidence_facts": {
		Table:       "relationship_evidence_facts",
		KeyColumns:  []string{"generation_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit generation_id delete over captured and live generations before ingestion_scopes delete",
	},
	"relationship_candidates": {
		Table:       "relationship_candidates",
		KeyColumns:  []string{"generation_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit generation_id delete over captured and live generations before ingestion_scopes delete",
	},
	"workflow_work_items": {
		Table:       "workflow_work_items",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete (terminal items only; live items refused at fence)",
	},
	"collector_terminal_failure_acknowledgements": {
		Table:       "collector_terminal_failure_acknowledgements",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"repository_selection_observations": {
		Table:       "repository_selection_observations",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"repository_reindex_requests": {
		Table:       "repository_reindex_requests",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"crossplane_satisfied_by_redrive_state": {
		Table:       "crossplane_satisfied_by_redrive_state",
		KeyColumns:  []string{"xrd_scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit xrd_scope_id delete before ingestion_scopes delete",
	},
	"crossplane_satisfied_by_redrive_target_ledger": {
		Table:       "crossplane_satisfied_by_redrive_target_ledger",
		KeyColumns:  []string{"target_scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit target_scope_id delete before ingestion_scopes delete",
	},
	"aws_cloud_runtime_drift_write_admission": {
		Table:       "aws_cloud_runtime_drift_write_admission",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"incident_freshness_triggers": {
		Table:       "incident_freshness_triggers",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"gcp_freshness_triggers": {
		Table:       "gcp_freshness_triggers",
		KeyColumns:  []string{"parent_scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit parent_scope_id delete before ingestion_scopes delete",
	},
	"cicd_run_watermarks": {
		Table:       "cicd_run_watermarks",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete",
	},
	"projected_source_edge": {
		Table:       "projected_source_edge",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete (after Neo4j retraction)",
	},
	"code_interproc_projected_edge": {
		Table:       "code_interproc_projected_edge",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete (after Neo4j retraction)",
	},
	"code_taint_evidence_projected_node": {
		Table:       "code_taint_evidence_projected_node",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitBeforeScope,
		Reason:      "explicit scope_id delete before ingestion_scopes delete (after Neo4j retraction)",
	},
	"relationship_reference_candidate_keys": {
		Table:       "relationship_reference_candidate_keys",
		KeyColumns:  []string{"scope_id", "generation_id"},
		Disposition: StandaloneDispositionSidecarBeforeScope,
		Reason:      "factkeys.DeleteGenerations plus scope_id leftover sweep before ingestion_scopes delete",
	},
	"package_manifest_consumption_keys": {
		Table:       "package_manifest_consumption_keys",
		KeyColumns:  []string{"scope_id", "generation_id"},
		Disposition: StandaloneDispositionSidecarBeforeScope,
		Reason:      "factkeys.DeleteGenerations plus scope_id leftover sweep before ingestion_scopes delete",
	},
	"package_registry_identity_keys": {
		Table:       "package_registry_identity_keys",
		KeyColumns:  []string{"scope_id", "generation_id"},
		Disposition: StandaloneDispositionSidecarBeforeScope,
		Reason:      "factkeys.DeleteGenerations plus scope_id leftover sweep before ingestion_scopes delete",
	},
	"security_alert_reconciliation_keys": {
		Table:       "security_alert_reconciliation_keys",
		KeyColumns:  []string{"scope_id", "generation_id"},
		Disposition: StandaloneDispositionSidecarBeforeScope,
		Reason:      "factkeys.DeleteGenerations plus scope_id leftover sweep before ingestion_scopes delete",
	},
	"supply_chain_impact_scope_pass_state": {
		Table:       "supply_chain_impact_scope_pass_state",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitAfterScope,
		Reason:      "explicit scope_id delete after ingestion_scopes delete (matches writer lock order)",
	},
	"package_manifest_consumption_key_dirty_scopes": {
		Table:       "package_manifest_consumption_key_dirty_scopes",
		KeyColumns:  []string{"scope_id"},
		Disposition: StandaloneDispositionExplicitAfterScope,
		Reason:      "explicit scope_id delete after ingestion_scopes delete (clears cascade trigger marks)",
	},
	"relationship_generations": {
		Table:       "relationship_generations",
		KeyColumns:  []string{"scope", "generation_id"},
		Disposition: StandaloneDispositionExplicitAfterScope,
		Reason:      "explicit scope delete after relationship_evidence_facts, relationship_candidates, and ingestion_scopes delete",
	},
	"resolved_relationships": {
		Table:       "resolved_relationships",
		KeyColumns:  []string{"source_repo_id", "target_repo_id", "generation_id"},
		Disposition: StandaloneDispositionKept,
		Reason:      "append-only by contract; relationship_generations delete removes retired generations from generation-joined reads",
	},
}

// standaloneRepoOnlyTables names tables keyed exclusively by repository id
// (never standalone collector scope_id).
var standaloneRepoOnlyTables = map[string]string{
	"content_files":                         "keyed by git repo_id only",
	"content_entities":                      "keyed by git repo_id only",
	"content_file_references":               "keyed by git repo_id only",
	"infra_resource_entities":               "keyed by git repo_id / repository scopes only",
	"infra_resource_entity_dirty_repos":     "keyed by git repo_id only",
	"repository_refs":                       "keyed by git repo_id only",
	"repository_content_coverage_summaries": "keyed by git repo_id only",
	"code_function_fingerprint":             "keyed by git repo_id only",
	"code_fingerprint_band":                 "keyed by git repo_id only",
	"function_summaries":                    "keyed by git repo only",
	"function_sources":                      "keyed by git repo only",
	"function_graph_ids":                    "keyed by git repo only",
	"projection_decisions":                  "keyed by git repository_id only",
	"projection_decision_evidence":          "cascades/keyed by git projection_decisions only",
	"config_artifact_paths":                 "keyed by git repo_id only",
	"content_file_ref_deltas":               "keyed by git repo_id only",
	"content_file_ref_delta_bases":          "keyed by git repo_id only",
}

func init() {
	// Register migration 534's scope_retirements tombstone table in the closed
	// repository-retirement census without editing closed census.go (#12770).
	RetireTableDispositions["scope_retirements"] = RetireTableEntry{
		Table:       "scope_retirements",
		KeyColumns:  []string{"scope_id", "scope_id_hash"},
		RemoveSteps: []string{},
		Disposition: "kept",
		Reason:      "standalone collector scope retirement tombstone history (#12770, migration 534): never deleted by repository retirement",
	}
}

// StandaloneScopeTableDispositions returns the complete, derived disposition
// table for standalone non-repository collector scope retirement (#12770).
// Every scope-keyed table in the migrated schema must resolve here.
func StandaloneScopeTableDispositions() map[string]StandaloneTableEntry {
	out := make(map[string]StandaloneTableEntry, len(RetireTableDispositions)+len(standaloneOverlayOverrides))
	for table, base := range RetireTableDispositions {
		if override, ok := standaloneOverlayOverrides[table]; ok {
			out[table] = override
			continue
		}
		if reason, repoOnly := standaloneRepoOnlyTables[table]; repoOnly {
			out[table] = StandaloneTableEntry{
				Table:           table,
				KeyColumns:      append([]string(nil), base.KeyColumns...),
				Disposition:     StandaloneDispositionRepoOnly,
				Reason:          reason,
				InvisibleToScan: base.InvisibleToScan,
			}
			continue
		}
		var disp StandaloneDisposition
		switch base.Disposition {
		case "2d", "3", "3+count":
			disp = StandaloneDispositionCascade
		case "reaped":
			disp = StandaloneDispositionReaped
		case "kept":
			disp = StandaloneDispositionKept
		case "not_a_key":
			disp = StandaloneDispositionNotAKey
		default:
			disp = StandaloneDispositionKept
		}
		out[table] = StandaloneTableEntry{
			Table:           table,
			KeyColumns:      append([]string(nil), base.KeyColumns...),
			Disposition:     disp,
			Reason:          base.Reason,
			InvisibleToScan: base.InvisibleToScan,
		}
	}
	for table, override := range standaloneOverlayOverrides {
		if _, exists := out[table]; !exists {
			out[table] = override
		}
	}
	return out
}

// StandaloneScopeTableDispositionFor returns the standalone scope retirement
// disposition for one table.
func StandaloneScopeTableDispositionFor(table string) (StandaloneTableEntry, bool) {
	entry, ok := StandaloneScopeTableDispositions()[table]
	return entry, ok
}

// StandaloneExplicitDeleteTables returns the sorted table names deleted
// explicitly (before or after ingestion_scopes) by the standalone scope purge.
func StandaloneExplicitDeleteTables() []string {
	dispositions := StandaloneScopeTableDispositions()
	var tables []string
	for table, entry := range dispositions {
		if entry.Disposition == StandaloneDispositionExplicitBeforeScope ||
			entry.Disposition == StandaloneDispositionExplicitAfterScope {
			tables = append(tables, table)
		}
	}
	sort.Strings(tables)
	return tables
}

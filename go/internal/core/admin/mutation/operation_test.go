// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// sensitiveTables carry operator text or collector configuration; any grant
// on them must name columns.
var sensitiveTables = []string{"collector_instances", "workflow_work_items"}

// forbiddenSelectColumns must never be readable by an operation role.
var forbiddenSelectColumns = []string{"configuration", "last_failure_message", "last_failure_status_code"}

const auditTable = "governance_audit_events"

func TestOperationsListsOnlyProvenOperations(t *testing.T) {
	t.Parallel()
	// One row per operation, in registry order: the satellite adminwrite
	// order. Each name is the satellite adminwrite name; every operation is
	// POST. Refinalize is the one that appends no audit event.
	want := []struct {
		id     mutation.OperationID
		name   string
		path   string
		audits bool
	}{
		{mutation.WorkflowRetireUnclaimed, "workflow_retire_unclaimed", "/api/v0/admin/workflow-retire-unclaimed", true},
		{mutation.CollectorFailuresAcknowledge, "collector_failures_acknowledge", "/api/v0/admin/collector-failures/acknowledge", true},
		{mutation.Replay, "replay", "/api/v0/admin/replay", true},
		{mutation.Reopen, "reopen", "/api/v0/admin/reopen", true},
		{mutation.Refinalize, "refinalize", "/api/v0/admin/refinalize", false},
		{mutation.RecoverGenerations, "recover_generations", "/api/v0/admin/recover-generations", true},
		{mutation.Backfill, "backfill", "/api/v0/admin/backfill", true},
		{mutation.DeadLetter, "dead_letter", "/api/v0/admin/dead-letter", true},
		{mutation.Skip, "skip", "/api/v0/admin/skip", true},
		{mutation.Reindex, "reindex", "/api/v0/admin/reindex", true},
		{mutation.RepositoryRetirements, "repository_retirements", "/api/v0/admin/repository-retirements", true},
		{mutation.ScopeRetirements, "scope_retirements", "/api/v0/admin/scope-retirements", true},
		{mutation.NVDBaselineTripClose, "nvd_baseline_trip_close", "/api/v0/admin/nvd-baseline-trip/close", true},
	}
	ops := mutation.Operations()
	if len(ops) != len(want) {
		t.Fatalf("Operations() has %d entries, want %d (only operations with a live least-privilege proof)", len(ops), len(want))
	}
	for i, w := range want {
		op := ops[i]
		if op.ID != w.id || string(op.ID) != w.name {
			t.Fatalf("operation %d id = %q, want %q (the satellite adminwrite name)", i, op.ID, w.name)
		}
		if op.Method != "POST" || op.Path != w.path {
			t.Fatalf("%s route = %s %s, want POST %s", op.ID, op.Method, op.Path, w.path)
		}
		if op.Audits != w.audits {
			t.Fatalf("%s Audits = %t, want %t (whether core's handler appends governance audit events)", op.ID, op.Audits, w.audits)
		}
	}
}

func TestOperationManifestsFollowGrantRules(t *testing.T) {
	t.Parallel()
	seen := map[mutation.OperationID]bool{}
	for _, op := range mutation.Operations() {
		if seen[op.ID] {
			t.Fatalf("duplicate operation id %q", op.ID)
		}
		seen[op.ID] = true
		if len(op.Grants) == 0 {
			t.Fatalf("operation %q has no grants", op.ID)
		}
		checkManifestRules(t, string(op.ID), op.Grants)
		for _, g := range op.Grants {
			if g.Table == auditTable {
				t.Fatalf("operation %q grants %s on %s; audit appends use the separate audit role", op.ID, g.Privilege, auditTable)
			}
		}
	}
}

func TestAuditAppendGrantsTouchOnlyTheAuditTable(t *testing.T) {
	t.Parallel()
	grants := mutation.AuditAppendGrants()
	if len(grants) == 0 {
		t.Fatal("AuditAppendGrants() is empty")
	}
	checkManifestRules(t, "audit_append", grants)
	hasInsert := false
	for _, g := range grants {
		if g.Kind == mutation.ObjectTable && g.Table != auditTable {
			t.Fatalf("audit role grant on %s; it may hold only %s", g.Table, auditTable)
		}
		if g.Trigger != "" {
			t.Fatalf("audit grant names trigger %q; %s has no trigger", g.Trigger, auditTable)
		}
		if g.Privilege == mutation.PrivilegeInsert {
			hasInsert = true
		}
	}
	if !hasInsert {
		t.Fatal("audit role must hold INSERT on the audit table")
	}
}

// checkManifestRules applies the package invariants to one manifest: every
// row renders, one row per (object, privilege), sorted unique columns,
// column-level grants on tables except table-level DELETE, a schema USAGE
// row, and the sensitive-table rule.
func checkManifestRules(t *testing.T, name string, grants []mutation.Grant) {
	t.Helper()
	type key struct {
		kind          mutation.ObjectKind
		schema, table string
		privilege     mutation.Privilege
	}
	rows := map[key]bool{}
	hasUsage := false
	for _, g := range grants {
		if _, err := g.Statement("manifest_check"); err != nil {
			t.Fatalf("%s: grant %+v does not render: %v", name, g, err)
		}
		k := key{g.Kind, g.Schema, g.Table, g.Privilege}
		if rows[k] {
			t.Fatalf("%s: two rows for %s %s.%s; merge them", name, g.Privilege, g.Schema, g.Table)
		}
		rows[k] = true
		if g.Kind == mutation.ObjectSchema {
			hasUsage = true
			continue
		}
		if !slices.IsSorted(g.Columns) || len(slices.Compact(slices.Clone(g.Columns))) != len(g.Columns) {
			t.Fatalf("%s: columns of %s %s are not sorted and unique: %v", name, g.Privilege, g.Table, g.Columns)
		}
		if slices.Contains(sensitiveTables, g.Table) && (len(g.Columns) == 0 || g.Privilege == mutation.PrivilegeDelete) {
			t.Fatalf("%s: %s on sensitive table %s must be column-level", name, g.Privilege, g.Table)
		}
		if g.Privilege == mutation.PrivilegeSelect {
			for _, c := range g.Columns {
				if slices.Contains(forbiddenSelectColumns, c) {
					t.Fatalf("%s: SELECT on %s.%s is forbidden", name, g.Table, c)
				}
			}
		}
	}
	if !hasUsage {
		t.Fatalf("%s: no schema USAGE row", name)
	}
}

func TestRegistryReturnsCopies(t *testing.T) {
	t.Parallel()
	ops := mutation.Operations()
	original := ops[0].Grants[1].Columns[0]
	ops[0].Grants[1].Columns[0] = "tampered"
	ops[0].Grants[0].Schema = "tampered"
	ops[0].Grants = ops[0].Grants[:0]
	again := mutation.Operations()
	if again[0].Grants[1].Columns[0] != original || again[0].Grants[0].Schema == "tampered" || len(again[0].Grants) == 0 {
		t.Fatal("Operations() shares backing arrays with the registry")
	}

	audit := mutation.AuditAppendGrants()
	originalAudit := audit[1].Columns[0]
	audit[1].Columns[0] = "tampered"
	if mutation.AuditAppendGrants()[1].Columns[0] != originalAudit {
		t.Fatal("AuditAppendGrants() shares backing arrays with the manifest")
	}
}

func TestLiveScenarioCoverage(t *testing.T) {
	t.Parallel()
	ops := mutation.Operations()
	if missing, extra := scenarioCoverageGaps(ops, liveScenarios); len(missing) != 0 || len(extra) != 0 {
		t.Fatalf("live scenario table out of step with Operations(): missing %v, extra %v", missing, extra)
	}
	seeded := append(slices.Clone(ops), mutation.Operation{ID: "seeded_unproven_operation"})
	missing, _ := scenarioCoverageGaps(seeded, liveScenarios)
	if !slices.Equal(missing, []mutation.OperationID{"seeded_unproven_operation"}) {
		t.Fatalf("coverage guard missed a registry row with no live scenario: missing %v", missing)
	}
	_, extra := scenarioCoverageGaps(nil, liveScenarios)
	if len(extra) != len(liveScenarios) {
		t.Fatalf("coverage guard missed a scenario with no registry row: extra %v", extra)
	}
}

// deleteTables are the tables the refinalize manifests may hold table-level
// DELETE on: the three core's refinalize transaction deletes from.
var deleteTables = []string{"fact_work_items", "graph_projection_phase_state", "shared_projection_acceptance"}

// retirementDeleteTables are the 40 tables the retirement manifest holds
// table-level DELETE on: the 35 the purge deletes from, the four key
// sidecars, and the fence-pending rows the commit trigger deletes.
var retirementDeleteTables = []string{
	"code_fingerprint_band", "code_function_fingerprint", "collector_generation_dead_letters", "config_artifact_fence_pending",
	"config_artifact_paths", "content_entities", "content_file_ref_delta_bases", "content_file_ref_deltas",
	"content_file_references", "content_files", "crossplane_satisfied_by_redrive_state",
	"crossplane_satisfied_by_redrive_target_ledger", "function_graph_ids",
	"function_sources", "function_summaries", "infra_resource_entities", "infra_resource_entity_dirty_repos",
	"ingestion_scopes", "package_manifest_consumption_key_dirty_scopes", "package_manifest_consumption_keys",
	"package_registry_identity_keys", "projection_decision_evidence", "projection_decisions", "reducer_readiness_waits",
	"reducer_waiting_items", "relationship_candidates", "relationship_evidence_facts", "relationship_generations",
	"relationship_reference_candidate_keys", "repository_content_coverage_summaries", "repository_refs",
	"repository_reindex_requests", "repository_selection_observations", "security_alert_reconciliation_keys",
	"service_materialization_generations", "shared_projection_intents", "shared_projection_unroutable_intents",
	"supply_chain_impact_asset_dirty_triggers", "supply_chain_impact_scope_pass_state", "supply_chain_impact_write_admission",
}

// TestDeleteRowsOnlyWhereCoreDeletes keeps table-level DELETE to the three
// operations whose core statements delete: the two that run core's
// refinalize transaction, on exactly its three tables, and the retirement,
// on exactly its 40.
func TestDeleteRowsOnlyWhereCoreDeletes(t *testing.T) {
	t.Parallel()
	for _, op := range mutation.Operations() {
		var tables []string
		for _, g := range op.Grants {
			if g.Privilege == mutation.PrivilegeDelete {
				tables = append(tables, g.Table)
			}
		}
		slices.Sort(tables)
		switch op.ID {
		case mutation.Refinalize, mutation.RecoverGenerations:
			if !slices.Equal(tables, deleteTables) {
				t.Fatalf("%s DELETE rows on %v, want exactly %v", op.ID, tables, deleteTables)
			}
		case mutation.RepositoryRetirements:
			if len(retirementDeleteTables) != 40 || !slices.Equal(tables, retirementDeleteTables) {
				t.Fatalf("%s DELETE rows on %v, want exactly the %d tables %v", op.ID, tables, len(retirementDeleteTables), retirementDeleteTables)
			}
		default:
			if len(tables) != 0 {
				t.Fatalf("%s holds DELETE on %v; only refinalize, recover_generations and repository_retirements delete", op.ID, tables)
			}
		}
	}
	for _, g := range mutation.AuditAppendGrants() {
		if g.Privilege == mutation.PrivilegeDelete {
			t.Fatalf("audit role holds DELETE on %s", g.Table)
		}
	}
}

// TestRecoverGenerationsIsRefinalizePlusTheLedger pins how the two
// manifests relate: refinalize holds nothing on the ledger, and
// recover_generations is refinalize's rows followed by the ledger rows
// replay and reopen hold.
func TestRecoverGenerationsIsRefinalizePlusTheLedger(t *testing.T) {
	t.Parallel()
	refinalize := operationGrants(t, mutation.Refinalize)
	for _, g := range refinalize {
		if g.Table == replayLedgerTable {
			t.Fatalf("refinalize grants %s on %s; it claims no key", g.Privilege, replayLedgerTable)
		}
		if g.Trigger != "" || g.RetiredBy != "" {
			t.Fatalf("refinalize row %s %s names Trigger %q RetiredBy %q; no trigger needs a privilege", g.Privilege, g.Table, g.Trigger, g.RetiredBy)
		}
	}
	var ledger []mutation.Grant
	for _, g := range operationGrants(t, mutation.Replay) {
		if g.Table == replayLedgerTable {
			ledger = append(ledger, g)
		}
	}
	want := slices.Concat(refinalize, ledger)
	if got := operationGrants(t, mutation.RecoverGenerations); !slices.EqualFunc(got, want, sameGrant) {
		t.Fatalf("recover_generations grants:\n got  %+v\n want %+v", got, want)
	}
}

func sameGrant(a, b mutation.Grant) bool {
	return a.Kind == b.Kind && a.Schema == b.Schema && a.Table == b.Table && a.Privilege == b.Privilege &&
		slices.Equal(a.Columns, b.Columns) && a.Trigger == b.Trigger && a.RetiredBy == b.RetiredBy
}

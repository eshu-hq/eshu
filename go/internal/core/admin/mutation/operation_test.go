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
	// One row per operation, in registry order. Each name is the satellite
	// adminwrite name; every operation is POST and appends audit events.
	want := []struct {
		id   mutation.OperationID
		name string
		path string
	}{
		{mutation.WorkflowRetireUnclaimed, "workflow_retire_unclaimed", "/api/v0/admin/workflow-retire-unclaimed"},
		{mutation.CollectorFailuresAcknowledge, "collector_failures_acknowledge", "/api/v0/admin/collector-failures/acknowledge"},
		{mutation.Replay, "replay", "/api/v0/admin/replay"},
		{mutation.Reopen, "reopen", "/api/v0/admin/reopen"},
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
		if !op.Audits {
			t.Fatalf("%s appends governance audit events; Audits must be true", op.ID)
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
// column-level grants on tables, a schema USAGE row, and the sensitive-table
// rule.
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
		if slices.Contains(sensitiveTables, g.Table) && len(g.Columns) == 0 {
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

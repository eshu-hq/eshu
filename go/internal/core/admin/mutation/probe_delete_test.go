// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// revokeTableDelete clears the table-level DELETE answer the catalog
// repeats on every column of relation.
func revokeTableDelete(cat *mutation.Catalog, relation string) {
	for i := range cat.Columns {
		if cat.Columns[i].Relation == relation {
			cat.Columns[i].Delete = false
		}
	}
}

// TestEvaluateTableDelete covers a DELETE row, which names no columns: a
// held table privilege is no finding, a missing one is privilege_missing on
// the relation with Column empty, and an absent relation is relation_missing
// alone.
func TestEvaluateTableDelete(t *testing.T) {
	t.Parallel()
	expected := mutation.ExpectedMigrations()
	const table = "graph_projection_phase_state"
	manifest := []mutation.Grant{
		{Kind: mutation.ObjectSchema, Schema: "public", Privilege: mutation.PrivilegeUsage},
		{Kind: mutation.ObjectTable, Schema: "public", Table: table, Privilege: mutation.PrivilegeSelect, Columns: []string{"scope_id"}},
		{Kind: mutation.ObjectTable, Schema: "public", Table: table, Privilege: mutation.PrivilegeDelete},
	}
	probed := probedGrants(manifest)

	requireFindings(t, mutation.Evaluate(probed, compatibleCatalog(), expected), mutation.SchemaCompatible)

	cat := compatibleCatalog()
	revokeTableDelete(&cat, table)
	requireFindings(t, mutation.Evaluate(probed, cat, expected), mutation.SchemaIncompatible, mutation.SchemaFinding{
		Kind: mutation.FindingPrivilegeMissing, Schema: "public", Relation: table, Privilege: mutation.PrivilegeDelete,
	})

	// DELETE on one table says nothing about another: a column-level
	// SELECT on the same table still passes with DELETE missing elsewhere.
	cat = compatibleCatalog()
	revokeTableDelete(&cat, "fact_work_items")
	requireFindings(t, mutation.Evaluate(probed, cat, expected), mutation.SchemaCompatible)

	cat = compatibleCatalog()
	dropColumns(&cat, func(c mutation.CatalogColumn) bool { return c.Relation == table })
	requireFindings(t, mutation.Evaluate(probed, cat, expected), mutation.SchemaIncompatible, mutation.SchemaFinding{
		Kind: mutation.FindingRelationMissing, Schema: "public", Relation: table,
	})
}

// TestProbeSchemaRefusesDeleteWithColumns: a DELETE row naming columns is
// input the probe refuses before any SQL, like Grant.Statement.
func TestProbeSchemaRefusesDeleteWithColumns(t *testing.T) {
	t.Parallel()
	report, err := mutation.ProbeSchema(t.Context(), unreachableDB(t), []mutation.Grant{
		{Kind: mutation.ObjectSchema, Schema: "public", Privilege: mutation.PrivilegeUsage},
		{
			Kind: mutation.ObjectTable, Schema: "public", Table: "fact_work_items", Privilege: mutation.PrivilegeDelete,
			Columns: []string{"scope_id"},
		},
	})
	if !errors.Is(err, mutation.ErrSchemaProbeInput) || len(report.Findings) != 0 {
		t.Fatalf("ProbeSchema = %+v, %v; want ErrSchemaProbeInput and no report", report, err)
	}
}

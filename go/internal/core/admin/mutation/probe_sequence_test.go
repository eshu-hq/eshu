// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// epochSequence is the sequence the ingestion_scopes reset trigger draws
// from: the one sequence any manifest names today.
const epochSequence = "container_image_identity_activation_epoch_seq"

func sequenceRow() mutation.Grant {
	return mutation.Grant{Kind: mutation.ObjectSequence, Schema: "public", Table: epochSequence, Privilege: mutation.PrivilegeUsage}
}

func TestGrantStatementRendersSequenceUsage(t *testing.T) {
	t.Parallel()
	got, err := sequenceRow().Statement("r")
	if err != nil {
		t.Fatalf("Statement: %v", err)
	}
	if want := `GRANT USAGE ON SEQUENCE "public"."` + epochSequence + `" TO "r"`; got != want {
		t.Fatalf("Statement = %q, want %q", got, want)
	}
	quoted := mutation.Grant{
		Kind: mutation.ObjectSequence, Schema: `we"ird`, Table: `s"q`, Privilege: mutation.PrivilegeUsage,
		Trigger: "some_trigger", RetiredBy: "999_x.sql",
	}
	if got, err := quoted.Statement(`r"o`); err != nil || got != `GRANT USAGE ON SEQUENCE "we""ird"."s""q" TO "r""o"` {
		t.Fatalf("Statement = %q, %v; want doubled quotes and no change from Trigger or RetiredBy", got, err)
	}
}

func TestGrantStatementRejectsMalformedSequenceRows(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*mutation.Grant){
		"select on a sequence":  func(g *mutation.Grant) { g.Privilege = mutation.PrivilegeSelect },
		"update on a sequence":  func(g *mutation.Grant) { g.Privilege = mutation.PrivilegeUpdate },
		"delete on a sequence":  func(g *mutation.Grant) { g.Privilege = mutation.PrivilegeDelete },
		"empty sequence name":   func(g *mutation.Grant) { g.Table = " " },
		"sequence with columns": func(g *mutation.Grant) { g.Columns = []string{"last_value"} },
		"sequence empty schema": func(g *mutation.Grant) { g.Schema = "" },
		"usage on a table":      func(g *mutation.Grant) { g.Kind = mutation.ObjectTable },
		"bad retired by":        func(g *mutation.Grant) { g.RetiredBy = "999_x" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := sequenceRow()
			edit(&g)
			if got, err := g.Statement("r"); err == nil || got != "" {
				t.Fatalf("Statement = %q, %v; want no text and an error", got, err)
			}
		})
	}
}

// TestEvaluateSequenceRow covers a sequence row: a held USAGE is no finding,
// a missing one is privilege_missing on the sequence with Column empty, an
// absent sequence is relation_missing alone, and a sequence row never reads
// as a table row.
func TestEvaluateSequenceRow(t *testing.T) {
	t.Parallel()
	expected := mutation.ExpectedMigrations()
	probed := probedGrants([]mutation.Grant{
		{Kind: mutation.ObjectSchema, Schema: "public", Privilege: mutation.PrivilegeUsage},
		sequenceRow(),
	})

	requireFindings(t, mutation.Evaluate(probed, compatibleCatalog(), expected), mutation.SchemaCompatible)

	cat := compatibleCatalog()
	for i := range cat.Sequences {
		cat.Sequences[i].Usage = false
	}
	requireFindings(t, mutation.Evaluate(probed, cat, expected), mutation.SchemaIncompatible, mutation.SchemaFinding{
		Kind: mutation.FindingPrivilegeMissing, Schema: "public", Relation: epochSequence, Privilege: mutation.PrivilegeUsage,
	})

	cat = compatibleCatalog()
	cat.Sequences = nil
	requireFindings(t, mutation.Evaluate(probed, cat, expected), mutation.SchemaIncompatible, mutation.SchemaFinding{
		Kind: mutation.FindingRelationMissing, Schema: "public", Relation: epochSequence,
	})

	// A table of the same name is not the sequence.
	cat.Columns = append(cat.Columns, mutation.CatalogColumn{
		Schema: "public", Relation: epochSequence, Column: "last_value",
		Type: "pg_catalog.int8", Select: true, Insert: true, Update: true, Delete: true,
	})
	requireFindings(t, mutation.Evaluate(probed, cat, expected), mutation.SchemaIncompatible, mutation.SchemaFinding{
		Kind: mutation.FindingRelationMissing, Schema: "public", Relation: epochSequence,
	})
}

// TestProbeSchemaRefusesMalformedSequenceRow: a sequence row naming columns
// is input the probe refuses before any SQL, like Grant.Statement.
func TestProbeSchemaRefusesMalformedSequenceRow(t *testing.T) {
	t.Parallel()
	bad := sequenceRow()
	bad.Columns = []string{"last_value"}
	report, err := mutation.ProbeSchema(t.Context(), unreachableDB(t), []mutation.Grant{
		{Kind: mutation.ObjectSchema, Schema: "public", Privilege: mutation.PrivilegeUsage}, bad,
	})
	if !errors.Is(err, mutation.ErrSchemaProbeInput) || len(report.Findings) != 0 {
		t.Fatalf("ProbeSchema = %+v, %v; want ErrSchemaProbeInput and no report", report, err)
	}
}

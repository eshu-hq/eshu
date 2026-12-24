// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// unreachableDB is a pool whose first connection would fail, so a probe
// refused before any SQL returns ErrSchemaProbeInput and never a driver
// error.
func unreachableDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", "postgres://nobody@127.0.0.1:1/none?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("open unreachable pool: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestProbeSchemaRefusesInputBeforeSQL(t *testing.T) {
	valid := mutation.AuditAppendGrants()
	unshaped := mutation.AuditAppendGrants()
	unshaped[2].Columns = []string{"event_id", "not_a_shaped_column"}
	unknownTable := []mutation.Grant{{
		Kind: mutation.ObjectTable, Schema: "public", Table: "not_a_shaped_table",
		Privilege: mutation.PrivilegeSelect, Columns: []string{"id"},
	}}
	invalid := []mutation.Grant{{Kind: mutation.ObjectTable, Schema: "public", Table: "workflow_work_items", Privilege: mutation.PrivilegeSelect}}

	for _, tc := range []struct {
		name   string
		db     *sql.DB
		grants []mutation.Grant
	}{
		{"nil db", nil, valid},
		{"nil grants", unreachableDB(t), nil},
		{"empty grants", unreachableDB(t), []mutation.Grant{}},
		{"row Grant.Statement refuses", unreachableDB(t), invalid},
		{"column with no shape", unreachableDB(t), unshaped},
		{"table with no shape", unreachableDB(t), unknownTable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report, err := mutation.ProbeSchema(context.Background(), tc.db, tc.grants)
			if !errors.Is(err, mutation.ErrSchemaProbeInput) {
				t.Fatalf("ProbeSchema error = %v, want ErrSchemaProbeInput", err)
			}
			if report.LedgerRead || len(report.Findings) != 0 {
				t.Fatalf("refused probe returned a report: %+v", report)
			}
		})
	}
}

func TestProbeSchemaDriverFailureIsNotInputError(t *testing.T) {
	_, err := mutation.ProbeSchema(context.Background(), unreachableDB(t), mutation.AuditAppendGrants())
	if err == nil || errors.Is(err, mutation.ErrSchemaProbeInput) {
		t.Fatalf("ProbeSchema on an unreachable server = %v, want a driver error", err)
	}
	if !strings.HasPrefix(err.Error(), "schema probe: ") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("driver failure text %q is not the fixed bounded text", err)
	}
}

func TestSchemaProbeGrantsRenderAndCopy(t *testing.T) {
	got := mutation.SchemaProbeGrants()
	want := []string{
		`GRANT USAGE ON SCHEMA "public" TO "lane"`,
		`GRANT SELECT ("checksum_sha256", "path", "variant") ON TABLE "public"."eshu_schema_migrations" TO "lane"`,
	}
	if len(got) != len(want) {
		t.Fatalf("SchemaProbeGrants has %d rows, want %d", len(got), len(want))
	}
	for i, g := range got {
		stmt, err := g.Statement("lane")
		if err != nil {
			t.Fatalf("row %d: %v", i, err)
		}
		if stmt != want[i] {
			t.Errorf("row %d = %s, want %s", i, stmt, want[i])
		}
	}
	got[1].Columns[0] = "mutated"
	got[1].Table = "mutated"
	again := mutation.SchemaProbeGrants()
	if again[1].Columns[0] != "checksum_sha256" || again[1].Table != "eshu_schema_migrations" {
		t.Fatalf("SchemaProbeGrants returned shared rows: %+v", again[1])
	}
}

func TestSchemaVerdictPrecedence(t *testing.T) {
	incompatible := mutation.SchemaFinding{Kind: mutation.FindingColumnMissing}
	unknown := mutation.SchemaFinding{Kind: mutation.FindingMigrationUnrecognized}
	for _, tc := range []struct {
		name   string
		report mutation.SchemaReport
		want   mutation.SchemaVerdict
	}{
		{"zero report", mutation.SchemaReport{}, mutation.SchemaIncompatible},
		{"no findings", mutation.SchemaReport{LedgerRead: true}, mutation.SchemaCompatible},
		{"unknown only", mutation.SchemaReport{LedgerRead: true, Findings: []mutation.SchemaFinding{unknown}}, mutation.SchemaUnknown},
		{"unknown then incompatible", mutation.SchemaReport{LedgerRead: true, Findings: []mutation.SchemaFinding{unknown, incompatible}}, mutation.SchemaIncompatible},
		{"incompatible then unknown", mutation.SchemaReport{LedgerRead: true, Findings: []mutation.SchemaFinding{incompatible, unknown}}, mutation.SchemaIncompatible},
		{"ledger unread, no findings", mutation.SchemaReport{Findings: nil}, mutation.SchemaIncompatible},
	} {
		if got := tc.report.Verdict(); got != tc.want {
			t.Errorf("%s: Verdict() = %q, want %q", tc.name, got, tc.want)
		}
	}

	for kind, want := range map[mutation.SchemaFindingKind]mutation.SchemaVerdict{
		mutation.FindingSchemaMissing:         mutation.SchemaIncompatible,
		mutation.FindingRelationMissing:       mutation.SchemaIncompatible,
		mutation.FindingColumnMissing:         mutation.SchemaIncompatible,
		mutation.FindingColumnType:            mutation.SchemaIncompatible,
		mutation.FindingColumnRequired:        mutation.SchemaIncompatible,
		mutation.FindingPrivilegeMissing:      mutation.SchemaIncompatible,
		mutation.FindingMigrationMissing:      mutation.SchemaIncompatible,
		mutation.FindingIncompatibleFloor:     mutation.SchemaIncompatible,
		mutation.FindingMigrationChanged:      mutation.SchemaUnknown,
		mutation.FindingMigrationUnrecognized: mutation.SchemaUnknown,
		"a_kind_from_the_future":              mutation.SchemaIncompatible,
	} {
		if got := (mutation.SchemaFinding{Kind: kind}).Verdict(); got != want {
			t.Errorf("finding %q verdict = %q, want %q", kind, got, want)
		}
	}
}

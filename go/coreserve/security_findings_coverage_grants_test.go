// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// wantSecurityFindingsCoverageColumns is the exact least-privilege column
// set the coverage warning SQL reads (eshu-hq/eshu#12851): three columns
// the impact reader's census lacked (ingestion_scopes.source_system,
// ingestion_scopes.status, fact_records.observed_at) plus the columns it
// already held for these tables.
var wantSecurityFindingsCoverageColumns = map[string][]string{
	"ingestion_scopes": {"active_generation_id", "scope_id", "source_system", "status"},
	"fact_records":     {"fact_id", "fact_kind", "generation_id", "is_tombstone", "observed_at", "payload", "scope_id"},
}

// TestSecurityFindingsCoverageReadGrantsShape pins the manifest shape: one
// schema USAGE row and one column SELECT row per table the coverage SQL
// reads, sorted, duplicate-free, and renderable as GRANT statements.
func TestSecurityFindingsCoverageReadGrantsShape(t *testing.T) {
	t.Parallel()
	grants := coreserve.SecurityFindingsCoverageReadGrants()
	if len(grants) != 3 {
		t.Fatalf("coverage rows = %d; want 3 (1 schema + 2 tables)", len(grants))
	}
	tables := map[string][]string{}
	for _, g := range grants {
		switch g.Privilege {
		case coreserve.AdminMutationPrivilegeUsage:
			if g.Kind != coreserve.AdminMutationObjectSchema || g.Schema != "public" || g.Table != "" || len(g.Columns) != 0 {
				t.Errorf("USAGE row = %+v; want schema public with no table or columns", g)
			}
		case coreserve.AdminMutationPrivilegeSelect:
			if g.Kind != coreserve.AdminMutationObjectTable || g.Schema != "public" {
				t.Errorf("SELECT row = %+v; want a public table row", g)
			}
			if !slices.IsSorted(g.Columns) {
				t.Errorf("coverage columns on %s are not sorted: %v", g.Table, g.Columns)
			}
			for i, col := range g.Columns {
				if slices.Contains(g.Columns[:i], col) {
					t.Errorf("coverage columns on %s duplicate %s", g.Table, col)
				}
			}
			tables[g.Table] = g.Columns
		default:
			t.Errorf("coverage row %+v holds %s; want SELECT or USAGE only", g, g.Privilege)
		}
		if _, err := g.Statement("eshu_fixture_role"); err != nil {
			t.Errorf("Statement(%+v) = %v; want a GRANT", g, err)
		}
	}
	if len(tables) != len(wantSecurityFindingsCoverageColumns) {
		t.Fatalf("coverage SELECT tables = %v; want %v", tables, wantSecurityFindingsCoverageColumns)
	}
	for table, want := range wantSecurityFindingsCoverageColumns {
		if got := tables[table]; !slices.Equal(got, want) {
			t.Errorf("coverage columns on %s = %v; want %v", table, got, want)
		}
	}
}

// TestSecurityFindingsCoverageReadGrantsMatchesCoverageSQL proves the
// manifest names exactly the columns the three coverage queries reference
// (s.* over ingestion_scopes, fr.* over fact_records in store.go), so a
// SQL change that reads a new column fails here instead of at runtime
// under the restricted impact role with SQLSTATE 42501.
func TestSecurityFindingsCoverageReadGrantsMatchesCoverageSQL(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../internal/storage/postgres/security/coverage/store.go")
	if err != nil {
		t.Fatalf("read coverage store SQL: %v", err)
	}
	// Parse only the SQL constants section: the Go code below it also uses
	// s.reader, which is not a column reference.
	sqlText := string(raw)
	if cut := strings.Index(sqlText, "// Filter restricts"); cut >= 0 {
		sqlText = sqlText[:cut]
	}
	want := map[string]map[string]bool{
		"ingestion_scopes": {},
		"fact_records":     {},
	}
	for _, tc := range []struct {
		table  string
		prefix string
	}{
		{"ingestion_scopes", `s\.`},
		{"fact_records", `fr\.`},
	} {
		re := regexp.MustCompile(`\b` + tc.prefix + `([a-z_][a-z0-9_]*)`)
		for _, m := range re.FindAllStringSubmatch(sqlText, -1) {
			want[tc.table][m[1]] = true
		}
		if len(want[tc.table]) == 0 {
			t.Fatalf("no %s columns parsed from coverage SQL", tc.table)
		}
	}
	got := map[string]map[string]bool{}
	for _, g := range coreserve.SecurityFindingsCoverageReadGrants() {
		if g.Privilege != coreserve.AdminMutationPrivilegeSelect {
			continue
		}
		got[g.Table] = map[string]bool{}
		for _, c := range g.Columns {
			got[g.Table][c] = true
		}
	}
	for table, wantCols := range want {
		for col := range wantCols {
			if !got[table][col] {
				t.Errorf("coverage SQL reads %s.%s but the manifest does not grant it", table, col)
			}
		}
		for col := range got[table] {
			if !wantCols[col] {
				t.Errorf("manifest grants %s.%s but the coverage SQL never reads it", table, col)
			}
		}
	}
}

// TestSecurityFindingsCoverageReadGrantsMatchesCloudTrailSQL proves the
// manifest grants every ingestion_scopes (s.*) and fact_records (fr.*) column
// read by internal/storage/postgres/security/cloudtrail/queries.go so a SQL
// change reading an ungranted column fails here instead of SQLSTATE 42501.
func TestSecurityFindingsCoverageReadGrantsMatchesCloudTrailSQL(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../internal/storage/postgres/security/cloudtrail/queries.go")
	if err != nil {
		t.Fatalf("read cloudtrail SQL: %v", err)
	}
	sqlText := string(raw)
	want := map[string]map[string]bool{
		"ingestion_scopes": {},
		"fact_records":     {},
	}
	for _, tc := range []struct {
		table  string
		prefix string
	}{
		{"ingestion_scopes", `s\.`},
		{"fact_records", `fr\.`},
	} {
		re := regexp.MustCompile(`\b` + tc.prefix + `([a-z_][a-z0-9_]*)`)
		for _, m := range re.FindAllStringSubmatch(sqlText, -1) {
			want[tc.table][m[1]] = true
		}
		if len(want[tc.table]) == 0 {
			t.Fatalf("no %s columns parsed from cloudtrail SQL", tc.table)
		}
	}
	got := map[string]map[string]bool{}
	for _, g := range coreserve.SecurityFindingsCoverageReadGrants() {
		if g.Privilege != coreserve.AdminMutationPrivilegeSelect {
			continue
		}
		got[g.Table] = map[string]bool{}
		for _, c := range g.Columns {
			got[g.Table][c] = true
		}
	}
	for table, wantCols := range want {
		for col := range wantCols {
			if !got[table][col] {
				t.Errorf("cloudtrail SQL reads %s.%s but SecurityFindingsCoverageReadGrants does not grant it", table, col)
			}
		}
	}
}

// TestSecurityFindingsCoverageReadGrantsReturnsCopies proves the getter
// hands out a fresh slice per call, so a host cannot corrupt the shared
// manifest by mutating a result.
func TestSecurityFindingsCoverageReadGrantsReturnsCopies(t *testing.T) {
	t.Parallel()
	first := coreserve.SecurityFindingsCoverageReadGrants()
	for i := range first {
		if len(first[i].Columns) > 0 {
			first[i].Columns[0] = "mutated"
		}
	}
	again := coreserve.SecurityFindingsCoverageReadGrants()
	for _, g := range again {
		if slices.Contains(g.Columns, "mutated") {
			t.Fatal("SecurityFindingsCoverageReadGrants() shares backing arrays with the manifest")
		}
	}
}

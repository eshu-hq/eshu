// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"database/sql"
	"slices"
	"testing"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// The reader satisfies apilib's read-store contract by its declared type, so
// a host hands it to apilib without a conversion.
var _ apilibadmin.TerminalFailureReadStore = coreserve.NewCollectorFailureReader(nil)

// TestNewCollectorFailureReaderNilDB pins that a nil pool gives a literal
// nil interface, so apilib's nil-store 503 applies, and pairs it with a real
// pool, which gives a store.
func TestNewCollectorFailureReaderNilDB(t *testing.T) {
	if store := coreserve.NewCollectorFailureReader(nil); store != nil {
		t.Fatalf("NewCollectorFailureReader(nil) = %#v; want a literal nil interface", store)
	}
	db := sql.OpenDB(&fakeConnector{dialErr: leakError{}})
	t.Cleanup(func() { _ = db.Close() })
	if store := coreserve.NewCollectorFailureReader(db); store == nil {
		t.Fatal("NewCollectorFailureReader(pool) = nil; want a store")
	}
}

// TestCollectorFailureReadGrantsShape pins the reader role's manifest: four
// rows, read-only, and never a configuration, failure-message, status-code,
// or actor-hash column.
func TestCollectorFailureReadGrantsShape(t *testing.T) {
	grants := coreserve.CollectorFailureReadGrants()
	if len(grants) != 4 {
		t.Fatalf("reader rows = %d; want 4", len(grants))
	}
	wantTables := []string{"collector_instances", "collector_terminal_failure_acknowledgements", "workflow_work_items"}
	var tables []string
	forbidden := []string{"actor_id_hash", "configuration", "last_failure_message", "last_failure_status_code"}
	for _, g := range grants {
		switch g.Privilege {
		case coreserve.AdminMutationPrivilegeUsage:
			if g.Kind != coreserve.AdminMutationObjectSchema || g.Schema != "public" {
				t.Errorf("USAGE row = %+v; want schema public", g)
			}
		case coreserve.AdminMutationPrivilegeSelect:
			tables = append(tables, g.Table)
		default:
			t.Errorf("reader row %+v holds %s; want SELECT or USAGE only", g, g.Privilege)
		}
		for _, col := range forbidden {
			if slices.Contains(g.Columns, col) {
				t.Errorf("reader row on %s names %s", g.Table, col)
			}
		}
		if _, err := g.Statement("eshu_fixture_role"); err != nil {
			t.Errorf("Statement(%+v) = %v; want a GRANT", g, err)
		}
	}
	slices.Sort(tables)
	if !slices.Equal(tables, wantTables) {
		t.Errorf("reader SELECT tables = %v; want %v", tables, wantTables)
	}
}

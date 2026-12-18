// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// TestMountCodeFlowCfgSummaryNilMux proves a nil mux is a mount error, so a
// caller cannot silently run with no route registered. It mirrors the parent
// seam's nil-mux contract through the exported surface only.
func TestMountCodeFlowCfgSummaryNilMux(t *testing.T) {
	if err := coreserve.MountCodeFlowCfgSummary(nil, coreserve.CodeFlowCfgSummaryDeps{}); err == nil {
		t.Fatal("MountCodeFlowCfgSummary(nil, _) = nil; want a non-nil error")
	}
}

// TestNewCodeFlowReaderNilDB pins that a nil pool gives a literal nil
// interface, so the mounted handler answers 503, and pairs it with a real
// pool, which gives a store. It mirrors the collector-failure reader
// contract through the exported surface only.
func TestNewCodeFlowReaderNilDB(t *testing.T) {
	if store := coreserve.NewCodeFlowReader(nil); store != nil {
		t.Fatalf("NewCodeFlowReader(nil) = %#v; want a literal nil interface", store)
	}
	db := sql.OpenDB(&fakeConnector{dialErr: leakError{}})
	t.Cleanup(func() { _ = db.Close() })
	if store := coreserve.NewCodeFlowReader(db); store == nil {
		t.Fatal("NewCodeFlowReader(pool) = nil; want a store")
	}
}

// wantCodeFlowColumns is the exact least-privilege column set per table: the
// columns ListActiveCodeFlowFactsSQL names, sorted per the Grant contract.
var wantCodeFlowColumns = map[string][]string{
	"ingestion_scopes":  {"active_generation_id", "scope_id"},
	"scope_generations": {"generation_id", "ingested_at", "scope_id", "status"},
	"fact_records": {
		"domain_family", "fact_id", "fact_kind", "generation_id", "is_tombstone",
		"observed_at", "payload", "scope_id", "stable_fact_key",
	},
}

// TestCodeFlowReadGrantsShape pins the code-flow reader role's manifest: four
// rows, schema USAGE plus SELECT on exactly the three read tables with
// exactly the columns the read SQL names, and nothing wider. The exact
// content match (not only the row count) keeps a widened manifest from
// slipping past a count-only check.
func TestCodeFlowReadGrantsShape(t *testing.T) {
	grants := coreserve.CodeFlowReadGrants()
	if len(grants) != 4 {
		t.Fatalf("reader rows = %d; want 4", len(grants))
	}
	tables := map[string][]string{}
	for _, g := range grants {
		switch g.Privilege {
		case coreserve.AdminMutationPrivilegeUsage:
			if g.Kind != coreserve.AdminMutationObjectSchema || g.Schema != "public" {
				t.Errorf("USAGE row = %+v; want schema public", g)
			}
			if len(g.Columns) != 0 || g.Table != "" {
				t.Errorf("USAGE row = %+v; want no table and no columns", g)
			}
		case coreserve.AdminMutationPrivilegeSelect:
			if g.Kind != coreserve.AdminMutationObjectTable || g.Schema != "public" {
				t.Errorf("SELECT row = %+v; want a public table row", g)
			}
			tables[g.Table] = g.Columns
		default:
			t.Errorf("reader row %+v holds %s; want SELECT or USAGE only", g, g.Privilege)
		}
		for _, col := range []string{"actor_id_hash", "configuration", "last_failure_message"} {
			if slices.Contains(g.Columns, col) {
				t.Errorf("reader row on %s names %s", g.Table, col)
			}
		}
		if _, err := g.Statement("eshu_fixture_role"); err != nil {
			t.Errorf("Statement(%+v) = %v; want a GRANT", g, err)
		}
	}
	if len(tables) != len(wantCodeFlowColumns) {
		t.Fatalf("reader SELECT tables = %v; want %v", tables, wantCodeFlowColumns)
	}
	for table, want := range wantCodeFlowColumns {
		if got := tables[table]; !slices.Equal(got, want) {
			t.Errorf("reader columns on %s = %v; want %v", table, got, want)
		}
	}
}

// TestCodeFlowReadGrantsReturnsCopies proves the manifest getter hands out a
// fresh copy: mutating one result must not move the next, so a host that
// derives a narrower role cannot corrupt the shared manifest.
func TestCodeFlowReadGrantsReturnsCopies(t *testing.T) {
	first := coreserve.CodeFlowReadGrants()
	first[1].Columns[0] = "mutated"
	again := coreserve.CodeFlowReadGrants()
	for _, g := range again {
		if slices.Contains(g.Columns, "mutated") {
			t.Fatal("CodeFlowReadGrants() shares backing arrays with the manifest")
		}
	}
}

// postCodeFlowCfgSummary posts body to the cfg-summary route with no auth
// context, mirroring the parent seam test: the route carries no guard.
func postCodeFlowCfgSummary(t *testing.T, mux http.Handler, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v0/code/flow/cfg-summary", strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

const codeFlowSmokeBody = `{"repo_id":"repo-1","language":"go","limit":5}`

// TestCodeFlowMountNilReaderServes503 proves a mount with no reader keeps the
// staying fail-closed 503 from the handler: a host that has not wired a pool
// answers "code-flow store is unavailable", never a backend leak.
func TestCodeFlowMountNilReaderServes503(t *testing.T) {
	mux := http.NewServeMux()
	if err := coreserve.MountCodeFlowCfgSummary(mux, coreserve.CodeFlowCfgSummaryDeps{}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	code, body := postCodeFlowCfgSummary(t, mux, codeFlowSmokeBody)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("nil-reader status = %d; want 503; body = %s", code, body)
	}
	if !strings.Contains(body, "code-flow store is unavailable") {
		t.Errorf("nil-reader body = %s; want the fixed %q", body, "code-flow store is unavailable")
	}
}

// TestCodeFlowMountReaderThreadedServesStoreError proves the reader built by
// NewCodeFlowReader is the store the mount serves: assigning the admission to
// the deps field compiles (the admission satisfies the handler's store port),
// and a store whose backend fails answers the fixed 500, not the nil-store
// 503. The fake connector fails every dial, so no database is needed.
func TestCodeFlowMountReaderThreadedServesStoreError(t *testing.T) {
	db := sql.OpenDB(&fakeConnector{dialErr: leakError{}})
	t.Cleanup(func() { _ = db.Close() })
	mux := http.NewServeMux()
	deps := coreserve.CodeFlowCfgSummaryDeps{CodeFlow: coreserve.NewCodeFlowReader(db)}
	if err := coreserve.MountCodeFlowCfgSummary(mux, deps); err != nil {
		t.Fatalf("mount: %v", err)
	}
	code, body := postCodeFlowCfgSummary(t, mux, codeFlowSmokeBody)
	if code != http.StatusInternalServerError {
		t.Fatalf("broken-store status = %d; want 500; body = %s", code, body)
	}
	if !strings.Contains(body, "code-flow read failed") {
		t.Errorf("broken-store body = %s; want the fixed %q", body, "code-flow read failed")
	}
	if strings.Contains(body, "code-flow store is unavailable") {
		t.Errorf("broken-store body = %s; the reader must be threaded, not the nil-store path", body)
	}
}

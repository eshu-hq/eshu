// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const (
	retireUnclaimedRoute = "/api/v0/admin/workflow-retire-unclaimed"
	retireUnclaimedBody  = `{"collector_kind":"git","collector_instance_id":"fixture-instance"}`
)

// retireMux mounts the #336 route on a fresh mux, as a consumer would.
func retireMux(t *testing.T, deps coreserve.AdminMutationDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := coreserve.MountAdminWorkflowRetireUnclaimed(mux, deps); err != nil {
		t.Fatalf("MountAdminWorkflowRetireUnclaimed = %v; want nil", err)
	}
	return mux
}

// serveRetire sends one request to the #336 route and returns the status and
// the error detail, if the body carries one.
func serveRetire(t *testing.T, mux http.Handler, method string, shared bool) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, retireUnclaimedRoute, strings.NewReader(retireUnclaimedBody))
	if shared {
		req = req.WithContext(coreserve.ContextWithSharedAuthContext(req.Context()))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var body struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body.Detail
}

// TestMountAdminWorkflowRetireUnclaimedRefusesNilMux pairs the nil-mux
// refusal with a successful mount on a real mux.
func TestMountAdminWorkflowRetireUnclaimedRefusesNilMux(t *testing.T) {
	if err := coreserve.MountAdminWorkflowRetireUnclaimed(nil, coreserve.AdminMutationDeps{}); err == nil {
		t.Fatal("MountAdminWorkflowRetireUnclaimed(nil mux) = nil; want an error")
	}
	mux := retireMux(t, coreserve.AdminMutationDeps{})
	if code, _ := serveRetire(t, mux, http.MethodPost, true); code == http.StatusNotFound {
		t.Fatalf("POST after mount = 404; the route was not registered")
	}
}

// TestMountAdminWorkflowRetireUnclaimedGuardMatrix drives the mounted route
// with no database, the way a host that has not wired its pool would. The
// guard answers before the store: a request without an auth context is a
// host configuration fault, and a shared principal reaches core's nil-store
// answer.
func TestMountAdminWorkflowRetireUnclaimedGuardMatrix(t *testing.T) {
	mux := retireMux(t, coreserve.AdminMutationDeps{})
	cases := []struct {
		name       string
		method     string
		shared     bool
		wantCode   int
		wantDetail string
	}{
		{"no auth context", http.MethodPost, false, http.StatusServiceUnavailable, "admin mutation authorization context is not configured"},
		{"shared principal without a database", http.MethodPost, true, http.StatusServiceUnavailable, "admin store not configured"},
		{"wrong method", http.MethodGet, true, http.StatusMethodNotAllowed, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, detail := serveRetire(t, mux, tc.method, tc.shared)
			if code != tc.wantCode {
				t.Fatalf("status = %d; want %d", code, tc.wantCode)
			}
			if tc.wantDetail != "" && detail != tc.wantDetail {
				t.Fatalf("detail = %q; want %q", detail, tc.wantDetail)
			}
		})
	}
}

// TestMountAdminWorkflowRetireUnclaimedTwicePanics records that the mount
// registers core's own pattern on the caller's mux: a second mount collides.
func TestMountAdminWorkflowRetireUnclaimedTwicePanics(t *testing.T) {
	mux := retireMux(t, coreserve.AdminMutationDeps{})
	defer func() {
		if recover() == nil {
			t.Fatal("second mount on one mux did not panic")
		}
	}()
	_ = coreserve.MountAdminWorkflowRetireUnclaimed(mux, coreserve.AdminMutationDeps{})
}

// TestContextWithSharedAuthContextRoundTrip proves the forwarders write and
// read core's context slot: the shared principal comes back, and a bare
// context carries none.
func TestContextWithSharedAuthContextRoundTrip(t *testing.T) {
	if _, ok := coreserve.AuthContextFromContext(context.Background()); ok {
		t.Fatal("AuthContextFromContext(bare context) ok = true; want false")
	}
	got, ok := coreserve.AuthContextFromContext(coreserve.ContextWithSharedAuthContext(context.Background()))
	if !ok {
		t.Fatal("AuthContextFromContext(shared context) ok = false; want true")
	}
	if got.Mode != coreserve.AuthModeShared || !got.AllScopes || got.SubjectClass != "shared_token" {
		t.Fatalf("shared principal = %+v; want Mode %q, AllScopes, SubjectClass shared_token", got, coreserve.AuthModeShared)
	}
}

// TestAdminMutationOperationsRegistry pins the v0.3.0 registry: retire,
// acknowledge, replay, and reopen in that order, each with its route and a
// manifest that renders.
func TestAdminMutationOperationsRegistry(t *testing.T) {
	want := []struct {
		id   string
		path string
		rows int
	}{
		{"workflow_retire_unclaimed", retireUnclaimedRoute, 7},
		{"collector_failures_acknowledge", "/api/v0/admin/collector-failures/acknowledge", 9},
		{"replay", "/api/v0/admin/replay", 8},
		{"reopen", "/api/v0/admin/reopen", 12},
	}
	ops := coreserve.AdminMutationOperations()
	if len(ops) != len(want) {
		t.Fatalf("operations = %d; want %d (retire, acknowledge, replay, reopen)", len(ops), len(want))
	}
	for i, w := range want {
		op := ops[i]
		if string(op.ID) != w.id {
			t.Errorf("operation %d ID = %q; want %q", i, op.ID, w.id)
		}
		if op.Method != http.MethodPost || op.Path != w.path || !op.Audits {
			t.Errorf("%s route = %s %s audits=%v; want POST %s audits=true", w.id, op.Method, op.Path, op.Audits, w.path)
		}
		if len(op.Grants) != w.rows {
			t.Errorf("%s grant rows = %d; want %d", w.id, len(op.Grants), w.rows)
		}
		for _, g := range op.Grants {
			if g.Table == "governance_audit_events" {
				t.Errorf("%s manifest names governance_audit_events; audit rows belong to the audit role", w.id)
			}
			if _, err := g.Statement("eshu_fixture_role"); err != nil {
				t.Errorf("%s Statement(%+v) = %v; want a GRANT", w.id, g, err)
			}
		}
	}
	if ops[0].ID != coreserve.AdminMutationWorkflowRetireUnclaimed {
		t.Errorf("first operation = %q; want AdminMutationWorkflowRetireUnclaimed", ops[0].ID)
	}
}

// TestAdminMutationManifestsAreDeepCopies edits every returned manifest and
// proves the next call is unchanged, and checks each getter returns its own
// manifest so a cross-wired forwarder fails.
func TestAdminMutationManifestsAreDeepCopies(t *testing.T) {
	getters := []struct {
		name      string
		get       func() []coreserve.AdminMutationGrant
		wantTable string
	}{
		{"retire", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[0].Grants }, "workflow_work_items"},
		{"acknowledge", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[1].Grants }, "collector_terminal_failure_acknowledgements"},
		{"replay", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[2].Grants }, "fact_replay_events"},
		{"reopen", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[3].Grants }, "shared_projection_intents"},
		{"reader", coreserve.CollectorFailureReadGrants, "collector_terminal_failure_acknowledgements"},
		{"audit", coreserve.GovernanceAuditAppendGrants, "governance_audit_events"},
		{"probe", coreserve.AdminMutationSchemaProbeGrants, "eshu_schema_migrations"},
	}
	for _, g := range getters {
		t.Run(g.name, func(t *testing.T) {
			first := g.get()
			if !namesTable(first, g.wantTable) {
				t.Fatalf("%s manifest does not name %s: %+v", g.name, g.wantTable, first)
			}
			idx := firstTableRow(t, first)
			want := first[idx].Columns[0]
			first[idx].Columns[0] = "edited"
			first[idx].Table = "edited"
			again := g.get()
			if again[idx].Columns[0] != want || again[idx].Table == "edited" {
				t.Fatalf("%s manifest changed after editing a returned copy: %+v", g.name, again[idx])
			}
		})
	}
	for _, g := range coreserve.GovernanceAuditAppendGrants() {
		if g.Table == "eshu_schema_migrations" {
			t.Error("audit manifest names eshu_schema_migrations; the probe rows are separate")
		}
	}
}

func namesTable(grants []coreserve.AdminMutationGrant, table string) bool {
	for _, g := range grants {
		if g.Table == table {
			return true
		}
	}
	return false
}

func firstTableRow(t *testing.T, grants []coreserve.AdminMutationGrant) int {
	t.Helper()
	for i, g := range grants {
		if g.Kind == coreserve.AdminMutationObjectTable && len(g.Columns) > 0 {
			return i
		}
	}
	t.Fatal("manifest has no table row")
	return -1
}

// TestProbeAdminMutationSchemaRefusesInput proves input refusals happen
// before any SQL: the pool's connector fails every dial, so only a refusal
// that runs no SQL returns the input sentinel. A valid manifest reaches the
// driver and fails there instead.
func TestProbeAdminMutationSchemaRefusesInput(t *testing.T) {
	ctx := context.Background()
	db := sql.OpenDB(&fakeConnector{dialErr: leakError{}})
	t.Cleanup(func() { _ = db.Close() })

	unknownTable := []coreserve.AdminMutationGrant{{
		Kind: coreserve.AdminMutationObjectTable, Schema: "public", Table: "no_such_table",
		Privilege: coreserve.AdminMutationPrivilegeSelect, Columns: []string{"id"},
	}}
	refusals := []struct {
		name   string
		db     *sql.DB
		grants []coreserve.AdminMutationGrant
	}{
		{"nil db", nil, coreserve.GovernanceAuditAppendGrants()},
		{"empty manifest", db, nil},
		{"table with no expected shape", db, unknownTable},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			report, err := coreserve.ProbeAdminMutationSchema(ctx, tc.db, tc.grants)
			if !errors.Is(err, coreserve.ErrAdminMutationSchemaProbeInput) {
				t.Fatalf("err = %v; want ErrAdminMutationSchemaProbeInput", err)
			}
			if report.Verdict() != coreserve.AdminMutationSchemaIncompatible {
				t.Fatalf("refused report verdict = %q; want incompatible", report.Verdict())
			}
		})
	}

	_, err := coreserve.ProbeAdminMutationSchema(ctx, db, coreserve.GovernanceAuditAppendGrants())
	if err == nil || errors.Is(err, coreserve.ErrAdminMutationSchemaProbeInput) {
		t.Fatalf("valid manifest over a failing pool err = %v; want a driver failure, not an input refusal", err)
	}
}

// TestAdminMutationWireValues pins the verdict, finding-kind, privilege, and
// object-kind strings a consumer records or renders.
func TestAdminMutationWireValues(t *testing.T) {
	cases := []struct{ got, want string }{
		{string(coreserve.AdminMutationSchemaCompatible), "compatible"},
		{string(coreserve.AdminMutationSchemaUnknown), "unknown"},
		{string(coreserve.AdminMutationSchemaIncompatible), "incompatible"},
		{string(coreserve.AdminMutationFindingSchemaMissing), "schema_missing"},
		{string(coreserve.AdminMutationFindingRelationMissing), "relation_missing"},
		{string(coreserve.AdminMutationFindingColumnMissing), "column_missing"},
		{string(coreserve.AdminMutationFindingColumnType), "column_type"},
		{string(coreserve.AdminMutationFindingColumnRequired), "column_required"},
		{string(coreserve.AdminMutationFindingPrivilegeMissing), "privilege_missing"},
		{string(coreserve.AdminMutationFindingMigrationMissing), "migration_missing"},
		{string(coreserve.AdminMutationFindingMigrationChanged), "migration_changed"},
		{string(coreserve.AdminMutationFindingMigrationUnrecognized), "migration_unrecognized"},
		{string(coreserve.AdminMutationPrivilegeUsage), "USAGE"},
		{string(coreserve.AdminMutationPrivilegeSelect), "SELECT"},
		{string(coreserve.AdminMutationPrivilegeInsert), "INSERT"},
		{string(coreserve.AdminMutationPrivilegeUpdate), "UPDATE"},
		{string(coreserve.AdminMutationObjectSchema), "schema"},
		{string(coreserve.AdminMutationObjectTable), "table"},
		{string(coreserve.AdminMutationWorkflowRetireUnclaimed), "workflow_retire_unclaimed"},
		{string(coreserve.AdminMutationCollectorFailuresAcknowledge), "collector_failures_acknowledge"},
		{string(coreserve.AdminMutationReplay), "replay"},
		{string(coreserve.AdminMutationReopen), "reopen"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("wire value = %q; want %q", c.got, c.want)
		}
	}

	var zero coreserve.AdminMutationSchemaReport
	if zero.Verdict() != coreserve.AdminMutationSchemaIncompatible {
		t.Errorf("zero report verdict = %q; want incompatible", zero.Verdict())
	}
	unknown := coreserve.AdminMutationSchemaReport{
		LedgerRead: true,
		Findings:   []coreserve.AdminMutationSchemaFinding{{Kind: coreserve.AdminMutationFindingMigrationUnrecognized}},
	}
	if unknown.Verdict() != coreserve.AdminMutationSchemaUnknown {
		t.Errorf("unrecognized-migration report verdict = %q; want unknown", unknown.Verdict())
	}
	if (coreserve.AdminMutationSchemaReport{LedgerRead: true}).Verdict() != coreserve.AdminMutationSchemaCompatible {
		t.Error("clean report with the ledger read is not compatible")
	}
}

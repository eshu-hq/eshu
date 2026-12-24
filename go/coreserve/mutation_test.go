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
	"slices"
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

// TestAdminMutationOperationsRegistry pins the registry at the pinned parent:
// the thirteen operations in core's order, which is the eshu-api adminwrite
// order, each with its route, its audit flag, and a manifest that renders.
func TestAdminMutationOperationsRegistry(t *testing.T) {
	want := []struct {
		id     coreserve.AdminMutationOperationID
		wireID string
		path   string
		audits bool
		rows   int
	}{
		{coreserve.AdminMutationWorkflowRetireUnclaimed, "workflow_retire_unclaimed", retireUnclaimedRoute, true, 7},
		{coreserve.AdminMutationCollectorFailuresAcknowledge, "collector_failures_acknowledge", "/api/v0/admin/collector-failures/acknowledge", true, 9},
		{coreserve.AdminMutationReplay, "replay", "/api/v0/admin/replay", true, 8},
		{coreserve.AdminMutationReopen, "reopen", "/api/v0/admin/reopen", true, 12},
		{coreserve.AdminMutationRefinalize, "refinalize", "/api/v0/admin/refinalize", false, 18},
		{coreserve.AdminMutationRecoverGenerations, "recover_generations", "/api/v0/admin/recover-generations", true, 21},
		{coreserve.AdminMutationBackfill, "backfill", "/api/v0/admin/backfill", true, 5},
		{coreserve.AdminMutationDeadLetter, "dead_letter", "/api/v0/admin/dead-letter", true, 6},
		{coreserve.AdminMutationSkip, "skip", "/api/v0/admin/skip", true, 8},
		{coreserve.AdminMutationReindex, "reindex", "/api/v0/admin/reindex", true, 11},
		{coreserve.AdminMutationRepositoryRetirements, "repository_retirements", "/api/v0/admin/repository-retirements", true, 105},
		{coreserve.AdminMutationScopeRetirements, "scope_retirements", "/api/v0/admin/scope-retirements", true, 17},
		{coreserve.AdminMutationNVDBaselineTripClose, "nvd_baseline_trip_close", "/api/v0/admin/nvd-baseline-trip/close", true, 3},
	}
	ops := coreserve.AdminMutationOperations()
	if len(ops) != len(want) {
		t.Fatalf("operations = %d; want %d", len(ops), len(want))
	}
	for i, w := range want {
		op := ops[i]
		if op.ID != w.id || string(op.ID) != w.wireID {
			t.Errorf("operation %d ID = %q; want %q, equal to its exported constant %q", i, op.ID, w.wireID, w.id)
		}
		if op.Method != http.MethodPost || op.Path != w.path || op.Audits != w.audits {
			t.Errorf("%s route = %s %s audits=%v; want POST %s audits=%v", w.wireID, op.Method, op.Path, op.Audits, w.path, w.audits)
		}
		if len(op.Grants) != w.rows {
			t.Errorf("%s grant rows = %d; want %d", w.wireID, len(op.Grants), w.rows)
		}
		for _, g := range op.Grants {
			if g.Table == "governance_audit_events" {
				t.Errorf("%s manifest names governance_audit_events; audit rows belong to the audit role", w.wireID)
			}
			if _, err := g.Statement("eshu_fixture_role"); err != nil {
				t.Errorf("%s Statement(%+v) = %v; want a GRANT", w.wireID, g, err)
			}
		}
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
		{"refinalize", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[4].Grants }, "graph_projection_phase_state"},
		{"recover_generations", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[5].Grants }, "admin_replay_requests"},
		{"backfill", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[6].Grants }, "fact_backfill_requests"},
		{"dead_letter", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[7].Grants }, "fact_work_items"},
		{"skip", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[8].Grants }, "scope_generations"},
		{"reindex", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[9].Grants }, "runtime_ingester_control"},
		{"repository_retirements", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[10].Grants }, "repository_retirements"},
		{"scope_retirements", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[11].Grants }, "scope_retirements"},
		{"nvd_baseline_trip_close", func() []coreserve.AdminMutationGrant { return coreserve.AdminMutationOperations()[12].Grants }, "vulnerability_nvd_baseline_trip_latches"},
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

// TestAdminMutationDeleteRows pins the one table-level privilege: refinalize
// and recover_generations each carry exactly three DELETE rows, and
// repository-retirements carries forty, each a table row with no columns
// that renders as a table GRANT, and no other operation carries one. A
// DELETE row that names columns, or a column privilege that names none, is
// refused before any SQL. The retirement role never erases its own
// tombstone: no DELETE row names repository_retirements.
func TestAdminMutationDeleteRows(t *testing.T) {
	wantTables := []string{"fact_work_items", "graph_projection_phase_state", "shared_projection_acceptance"}
	wantRetirementTables := []string{
		"code_fingerprint_band", "code_function_fingerprint",
		"collector_generation_dead_letters", "config_artifact_fence_pending",
		"config_artifact_paths", "content_entities",
		"content_file_ref_delta_bases", "content_file_ref_deltas",
		"content_file_references", "content_files",
		"crossplane_satisfied_by_redrive_state",
		"crossplane_satisfied_by_redrive_target_ledger",
		"function_graph_ids",
		"function_sources", "function_summaries", "infra_resource_entities",
		"infra_resource_entity_dirty_repos", "ingestion_scopes",
		"package_manifest_consumption_key_dirty_scopes",
		"package_manifest_consumption_keys", "package_registry_identity_keys",
		"projection_decision_evidence", "projection_decisions",
		"reducer_readiness_waits", "reducer_waiting_items",
		"relationship_candidates", "relationship_evidence_facts",
		"relationship_generations", "relationship_reference_candidate_keys",
		"repository_content_coverage_summaries",
		"repository_refs", "repository_reindex_requests",
		"repository_selection_observations",
		"security_alert_reconciliation_keys",
		"service_materialization_generations", "shared_projection_intents",
		"shared_projection_unroutable_intents",
		"supply_chain_impact_asset_dirty_triggers",
		"supply_chain_impact_scope_pass_state",
		"supply_chain_impact_write_admission",
	}
	for _, op := range coreserve.AdminMutationOperations() {
		var tables []string
		for _, g := range op.Grants {
			if g.Privilege != coreserve.AdminMutationPrivilegeDelete {
				continue
			}
			tables = append(tables, g.Table)
			if g.Table == "repository_retirements" {
				t.Errorf("%s DELETE row names repository_retirements; the role must never erase a tombstone", op.ID)
			}
			if g.Kind != coreserve.AdminMutationObjectTable || len(g.Columns) != 0 {
				t.Errorf("%s DELETE row = %+v; want a table row with no columns", op.ID, g)
			}
			got, err := g.Statement("eshu_fixture_role")
			want := `GRANT DELETE ON TABLE "public".` + `"` + g.Table + `" TO "eshu_fixture_role"`
			if err != nil || got != want {
				t.Errorf("%s Statement = %q, %v; want %q", op.ID, got, err, want)
			}
		}
		slices.Sort(tables)
		switch op.ID {
		case coreserve.AdminMutationRefinalize, coreserve.AdminMutationRecoverGenerations:
			if !slices.Equal(tables, wantTables) {
				t.Errorf("%s DELETE tables = %v; want %v", op.ID, tables, wantTables)
			}
		case coreserve.AdminMutationRepositoryRetirements:
			if !slices.Equal(tables, wantRetirementTables) {
				t.Errorf("%s DELETE tables = %v; want %v", op.ID, tables, wantRetirementTables)
			}
		default:
			if len(tables) != 0 {
				t.Errorf("%s DELETE tables = %v; want none", op.ID, tables)
			}
		}
	}

	row := func(p coreserve.AdminMutationPrivilege, cols ...string) coreserve.AdminMutationGrant {
		return coreserve.AdminMutationGrant{
			Kind: coreserve.AdminMutationObjectTable, Schema: "public", Table: "fact_work_items",
			Privilege: p, Columns: cols,
		}
	}
	accepted := []coreserve.AdminMutationGrant{
		row(coreserve.AdminMutationPrivilegeDelete),
		row(coreserve.AdminMutationPrivilegeSelect, "work_item_id"),
	}
	for _, g := range accepted {
		if _, err := g.Statement("eshu_fixture_role"); err != nil {
			t.Errorf("Statement(%s, columns %v) = %v; want a GRANT", g.Privilege, g.Columns, err)
		}
	}
	refused := []coreserve.AdminMutationGrant{
		row(coreserve.AdminMutationPrivilegeDelete, "work_item_id"),
		row(coreserve.AdminMutationPrivilegeSelect),
	}
	for _, g := range refused {
		if got, err := g.Statement("eshu_fixture_role"); err == nil {
			t.Errorf("Statement(%s, columns %v) = %q; want a refusal", g.Privilege, g.Columns, got)
		}
	}
}

// TestAdminMutationRefinalizeKeepsAttemptCount pins the v0.8.2 grant move on
// fact_work_items for refinalize and recover_generations: the re-enqueue keeps
// attempt_count, the projector claim fence (eshu-hq/eshu#11185), and reads it
// into replay_attempt_baseline, so the role holds SELECT on attempt_count and
// no UPDATE on it. At the v0.8.1 pin the rows were the other way round.
func TestAdminMutationRefinalizeKeepsAttemptCount(t *testing.T) {
	ops := map[coreserve.AdminMutationOperationID]bool{
		coreserve.AdminMutationRefinalize: false, coreserve.AdminMutationRecoverGenerations: false,
	}
	for _, op := range coreserve.AdminMutationOperations() {
		if _, ok := ops[op.ID]; !ok {
			continue
		}
		ops[op.ID] = true
		var selects, updates int
		for _, g := range op.Grants {
			if g.Table != "fact_work_items" {
				continue
			}
			switch g.Privilege {
			case coreserve.AdminMutationPrivilegeSelect:
				selects++
				if !slices.Contains(g.Columns, "attempt_count") {
					t.Errorf("%s fact_work_items SELECT columns = %v; want attempt_count", op.ID, g.Columns)
				}
			case coreserve.AdminMutationPrivilegeUpdate:
				updates++
				if slices.Contains(g.Columns, "attempt_count") {
					t.Errorf("%s fact_work_items UPDATE columns = %v; want no attempt_count", op.ID, g.Columns)
				}
			}
		}
		if selects != 1 || updates != 1 {
			t.Errorf("%s fact_work_items SELECT/UPDATE rows = %d/%d; want 1/1", op.ID, selects, updates)
		}
	}
	for id, seen := range ops {
		if !seen {
			t.Errorf("operation %s missing from AdminMutationOperations", id)
		}
	}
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
		{string(coreserve.AdminMutationFindingIncompatibleFloor), "incompatible_floor"},
		{string(coreserve.AdminMutationFindingMigrationChanged), "migration_changed"},
		{string(coreserve.AdminMutationFindingMigrationUnrecognized), "migration_unrecognized"},
		{coreserve.AdminMutationIncompatibleFloorVariant, "incompatible_floor"},
		{string(coreserve.AdminMutationPrivilegeUsage), "USAGE"},
		{string(coreserve.AdminMutationPrivilegeSelect), "SELECT"},
		{string(coreserve.AdminMutationPrivilegeInsert), "INSERT"},
		{string(coreserve.AdminMutationPrivilegeUpdate), "UPDATE"},
		{string(coreserve.AdminMutationPrivilegeDelete), "DELETE"},
		{string(coreserve.AdminMutationObjectSchema), "schema"},
		{string(coreserve.AdminMutationObjectTable), "table"},
		{string(coreserve.AdminMutationObjectSequence), "sequence"},
		{string(coreserve.AdminMutationWorkflowRetireUnclaimed), "workflow_retire_unclaimed"},
		{string(coreserve.AdminMutationCollectorFailuresAcknowledge), "collector_failures_acknowledge"},
		{string(coreserve.AdminMutationReplay), "replay"},
		{string(coreserve.AdminMutationReopen), "reopen"},
		{string(coreserve.AdminMutationRefinalize), "refinalize"},
		{string(coreserve.AdminMutationRecoverGenerations), "recover_generations"},
		{string(coreserve.AdminMutationBackfill), "backfill"},
		{string(coreserve.AdminMutationDeadLetter), "dead_letter"},
		{string(coreserve.AdminMutationSkip), "skip"},
		{string(coreserve.AdminMutationReindex), "reindex"},
		{string(coreserve.AdminMutationRepositoryRetirements), "repository_retirements"},
		{string(coreserve.AdminMutationScopeRetirements), "scope_retirements"},
		{string(coreserve.AdminMutationNVDBaselineTripClose), "nvd_baseline_trip_close"},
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
	incompatibleFloor := coreserve.AdminMutationSchemaReport{
		LedgerRead: true,
		Findings:   []coreserve.AdminMutationSchemaFinding{{Kind: coreserve.AdminMutationFindingIncompatibleFloor}},
	}
	if incompatibleFloor.Verdict() != coreserve.AdminMutationSchemaIncompatible {
		t.Errorf("incompatible-floor report verdict = %q; want incompatible", incompatibleFloor.Verdict())
	}
	if (coreserve.AdminMutationSchemaReport{LedgerRead: true}).Verdict() != coreserve.AdminMutationSchemaCompatible {
		t.Error("clean report with the ledger read is not compatible")
	}
}

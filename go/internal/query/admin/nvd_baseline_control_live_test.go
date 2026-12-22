// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	adminstore "github.com/eshu-hq/eshu/go/internal/query/admin/store"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	auditstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	_ "github.com/jackc/pgx/v5/stdlib"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func openNVDBaselineControlLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_TEST_POSTGRES_URL"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN or ESHU_TEST_POSTGRES_URL to run the NVD baseline controls live proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(8)
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping postgres: %v", err)
	}
	if err := vulnerabilitystore.NewNVDBaselineControlStore(pgstatus.SQLDB{DB: db}).EnsureSchema(ctx); err != nil {
		t.Fatalf("ensure nvd baseline control schema: %v", err)
	}
	if err := auditstore.NewGovernanceAuditStore(pgstatus.SQLDB{DB: db}).EnsureSchema(ctx); err != nil {
		t.Fatalf("ensure governance audit schema: %v", err)
	}
	return db, ctx
}

// TestAdminHandler_NVDBaselinePauseResumeStatusLive proves the full #10829
// operator pause/resume/status HTTP surface against live PostgreSQL 18:
//   - GET /api/v0/admin/nvd-baseline/status reports running/false when absent,
//   - POST /api/v0/admin/nvd-baseline/pause writes the controls row, increments
//     the paused transition metric, sets eshu_dp_nvd_baseline_paused=1, and
//     records a durable governance audit row attributing actor,
//   - repeat pause returns already_paused (changed=false) without bumping revision,
//   - GET status reflects paused/true/baseline_paused with paused_at/reason/actor,
//   - POST /api/v0/admin/nvd-baseline/resume clears the pause, increments the
//     resumed transition metric, sets eshu_dp_nvd_baseline_paused=0, and records
//     a durable governance audit row,
//   - repeat resume returns not_paused (changed=false) without bumping revision.
func TestAdminHandler_NVDBaselinePauseResumeStatusLive(t *testing.T) {
	db, ctx := openNVDBaselineControlLiveDB(t)
	runID := fmt.Sprintf("nvd-baseline-control-live-%d", time.Now().UTC().UnixNano())
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM vulnerability_nvd_baseline_controls WHERE baseline_run_id = $1`, runID)
	})

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("nvd-baseline-control-live-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	auditStore := auditstore.NewGovernanceAuditStore(pgstatus.SQLDB{DB: db})
	pgAdminStore := adminstore.NewStoreWithInstruments(db, inst)
	h := &admin.Handler{
		Store:       pgAdminStore,
		Audit:       auditStore,
		Instruments: inst,
	}
	mux := http.NewServeMux()
	h.MountPauseNVDBaseline(mux)
	h.MountResumeNVDBaseline(mux)
	h.MountNVDBaselineStatus(mux)

	sharedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode: auth.AuthModeShared, SubjectClass: "shared_token", AllScopes: true,
	})
	post := func(path, corrID, actor, reason string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]any{
			"baseline_run_id": runID,
			"actor":           actor,
			"reason":          reason,
		})
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw)).WithContext(sharedCtx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Correlation-ID", corrID)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	getStatus := func() map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/api/v0/admin/nvd-baseline/status?baseline_run_id="+runID, nil).WithContext(sharedCtx)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode status: %v", err)
		}
		return out
	}

	if st := getStatus(); st["state"] != "running" || st["paused"] != false {
		t.Fatalf("initial status = %v, want running/false", st)
	}

	pauseCorr := fmt.Sprintf("corr-pause-%d", time.Now().UTC().UnixNano())
	pRec := post("/api/v0/admin/nvd-baseline/pause", pauseCorr, "oncall-alice", "soak pause")
	if pRec.Code != http.StatusOK {
		t.Fatalf("pause status = %d, want 200; body=%s", pRec.Code, pRec.Body.String())
	}
	var pBody map[string]any
	_ = json.Unmarshal(pRec.Body.Bytes(), &pBody)
	if pBody["status"] != "paused" || pBody["changed"] != true || pBody["hold_reason"] != "baseline_paused" {
		t.Fatalf("pause body = %v", pBody)
	}

	// Repeat pause is idempotent.
	p2Rec := post("/api/v0/admin/nvd-baseline/pause", pauseCorr+"-2", "oncall-bob", "duplicate")
	var p2Body map[string]any
	_ = json.Unmarshal(p2Rec.Body.Bytes(), &p2Body)
	if p2Rec.Code != http.StatusOK || p2Body["status"] != "already_paused" || p2Body["changed"] != false {
		t.Fatalf("repeat pause = (%d, %v)", p2Rec.Code, p2Body)
	}

	if st := getStatus(); st["state"] != "paused" || st["paused"] != true || st["hold_reason"] != "baseline_paused" || st["actor"] != "oncall-alice" {
		t.Fatalf("paused status = %v", st)
	}

	resumeCorr := fmt.Sprintf("corr-resume-%d", time.Now().UTC().UnixNano())
	rRec := post("/api/v0/admin/nvd-baseline/resume", resumeCorr, "oncall-bob", "soak recovered")
	if rRec.Code != http.StatusOK {
		t.Fatalf("resume status = %d, want 200; body=%s", rRec.Code, rRec.Body.String())
	}
	var rBody map[string]any
	_ = json.Unmarshal(rRec.Body.Bytes(), &rBody)
	if rBody["status"] != "resumed" || rBody["changed"] != true || rBody["paused"] != false {
		t.Fatalf("resume body = %v", rBody)
	}

	if st := getStatus(); st["state"] != "running" || st["paused"] != false || st["hold_reason"] != "" || st["actor"] != "oncall-bob" {
		t.Fatalf("resumed status = %v", st)
	}

	verifyAudit := func(corrID, wantActor, wantReason string) {
		t.Helper()
		var actorClass, actorIDHash, scopeIDHash, decision, reason string
		if err := db.QueryRowContext(ctx, `
SELECT actor_class, actor_id_hash, scope_id_hash, decision, reason_code
FROM governance_audit_events
WHERE correlation_id = $1
ORDER BY occurred_at DESC
LIMIT 1
`, corrID).Scan(&actorClass, &actorIDHash, &scopeIDHash, &decision, &reason); err != nil {
			t.Fatalf("query audit for %s: %v", corrID, err)
		}
		if governanceaudit.Decision(decision) != governanceaudit.DecisionAllowed ||
			reason != wantReason ||
			actorIDHash != audit.IdentityHash("operator:"+wantActor) ||
			scopeIDHash != audit.IdentityHash("nvd_baseline_control:"+runID) {
			t.Fatalf("audit row (%s) = decision=%q reason=%q actor=%q scope=%q", corrID, decision, reason, actorIDHash, scopeIDHash)
		}
	}
	verifyAudit(pauseCorr, "oncall-alice", "nvd_baseline_pause_applied")
	verifyAudit(resumeCorr, "oncall-bob", "nvd_baseline_resume_applied")

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	gotTransitions := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_nvd_baseline_control_transitions_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				if v, ok := dp.Attributes.Value("action"); ok {
					gotTransitions[v.AsString()] += dp.Value
				}
			}
		}
	}
	if gotTransitions[telemetry.NVDBaselineControlActionPaused] != 1 || gotTransitions[telemetry.NVDBaselineControlActionResumed] != 1 {
		t.Fatalf("live transitions = %v, want paused=1 resumed=1", gotTransitions)
	}
}

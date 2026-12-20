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
	"sync"
	"testing"
	"time"

	coordvuln "github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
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

func openNVDBaselineTripLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_TEST_POSTGRES_URL"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN or ESHU_TEST_POSTGRES_URL to run the NVD baseline trip close live proof")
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
	if err := vulnerabilitystore.NewNVDBaselineTripLatchStore(pgstatus.SQLDB{DB: db}).EnsureSchema(ctx); err != nil {
		t.Fatalf("ensure nvd baseline trip latch schema: %v", err)
	}
	if err := auditstore.NewGovernanceAuditStore(pgstatus.SQLDB{DB: db}).EnsureSchema(ctx); err != nil {
		t.Fatalf("ensure governance audit schema: %v", err)
	}
	return db, ctx
}

// TestAdminHandler_CloseNVDBaselineTripLive proves the full #11135 operator
// close surface against live PostgreSQL:
//   - opens a trip on a seeded latch row (2 hot hourly samples),
//   - refuses early close (422, close_refused metric, denied audit row in Postgres, latch stays open),
//   - folds 6 quiet hourly samples (< 48h oldest-dirty age),
//   - closes cleanly through POST /api/v0/admin/nvd-baseline-trip/close (200, closed metric,
//     allowed audit row in Postgres with hashed operator identity, latch zeroed and shut),
//   - subsequent close on shut latch returns 200 nothing_to_close without moving revision,
//   - a sample after a gap folds onto the shut latch and keeps it shut,
//   - concurrent closes race on the revision CAS so exactly one clears and the loser sees 409 or nothing_to_close.
func TestAdminHandler_CloseNVDBaselineTripLive(t *testing.T) {
	db, ctx := openNVDBaselineTripLiveDB(t)
	runID := fmt.Sprintf("nvd-baseline-close-live-%d", time.Now().UTC().UnixNano())
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM vulnerability_nvd_baseline_trip_latches WHERE baseline_run_id = $1`, runID)
	})

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("nvd-baseline-trip-live-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	auditStore := auditstore.NewGovernanceAuditStore(pgstatus.SQLDB{DB: db})
	pgAdminStore := adminstore.NewStoreWithInstruments(db, inst)
	latchProvider, ok := pgAdminStore.(admin.NVDBaselineTripLatchProvider)
	if !ok {
		t.Fatal("adminstore.NewStoreWithInstruments does not implement admin.NVDBaselineTripLatchProvider")
	}
	latchStore := latchProvider.NVDBaselineTripLatchStore()

	h := &admin.Handler{
		Store:       pgAdminStore,
		Audit:       auditStore,
		Instruments: inst,
	}
	mux := http.NewServeMux()
	h.MountCloseNVDBaselineTrip(mux)

	sharedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode: auth.AuthModeShared, SubjectClass: "shared_token", AllScopes: true,
	})
	postClose := func(corrID, actor, reason string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]any{
			"baseline_run_id": runID,
			"actor":           actor,
			"reason":          reason,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/nvd-baseline-trip/close", bytes.NewReader(raw)).WithContext(sharedCtx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Correlation-ID", corrID)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		obs, err := coordvuln.ObserveNVDBaselineTrip(ctx, latchStore, runID, coordvuln.NVDBaselineTripSample{
			At:                    at,
			DirtyProxyRowsPerHour: 16000,
			OldestDirtyAge:        60 * time.Hour,
		}, false, at)
		if err != nil || obs.Outcome != coordvuln.NVDBaselineTripLatchApplied {
			t.Fatalf("seed hot sample %d = (%+v, %v), want applied", i, obs, err)
		}
		at = at.Add(time.Hour)
	}

	// Early close before 6 quiet hours must be refused with 422.
	earlyCorr := fmt.Sprintf("corr-early-%d", time.Now().UTC().UnixNano())
	early := postClose(earlyCorr, "oncall-alice", "early close check")
	if early.Code != http.StatusUnprocessableEntity {
		t.Fatalf("early close status = %d, want 422; body: %s", early.Code, early.Body.String())
	}
	load, err := coordvuln.LoadNVDBaselineTripLatch(ctx, latchStore, runID)
	if err != nil || !load.Open {
		t.Fatalf("latch after early close = (%+v, %v), want still open", load, err)
	}

	// Fold 6 quiet hourly samples under 48h oldest-dirty age.
	for i := 0; i < coordvuln.NVDBaselineTripReEnableSamples; i++ {
		obs, err := coordvuln.ObserveNVDBaselineTrip(ctx, latchStore, runID, coordvuln.NVDBaselineTripSample{
			At:                    at,
			DirtyProxyRowsPerHour: 100,
			OldestDirtyAge:        2 * time.Hour,
		}, false, at)
		if err != nil || obs.Outcome != coordvuln.NVDBaselineTripLatchApplied {
			t.Fatalf("seed quiet sample %d = (%+v, %v), want applied", i, obs, err)
		}
		at = at.Add(time.Hour)
	}

	// Eligible close succeeds and persists cleared latch + audit record.
	clearCorr := fmt.Sprintf("corr-clear-%d", time.Now().UTC().UnixNano())
	cleared := postClose(clearCorr, "oncall-alice", "six quiet hours confirmed")
	if cleared.Code != http.StatusOK {
		t.Fatalf("eligible close status = %d, want 200; body: %s", cleared.Code, cleared.Body.String())
	}
	var clearedBody map[string]any
	if err := json.Unmarshal(cleared.Body.Bytes(), &clearedBody); err != nil {
		t.Fatalf("decode cleared body: %v", err)
	}
	if clearedBody["status"] != "closed" || clearedBody["outcome"] != "cleared" {
		t.Fatalf("cleared body = %v, want closed/cleared", clearedBody)
	}

	load, err = coordvuln.LoadNVDBaselineTripLatch(ctx, latchStore, runID)
	if err != nil || load.Open || load.Latch.State != (coordvuln.NVDBaselineTripState{}) {
		t.Fatalf("latch after close = (%+v, %v), want shut zero state", load, err)
	}
	revAfterClose := load.Latch.Revision

	// Repeat close on shut latch is deterministic nothing_to_close with no write.
	repeatCorr := fmt.Sprintf("corr-repeat-%d", time.Now().UTC().UnixNano())
	repeat := postClose(repeatCorr, "oncall-alice", "idempotent repeat check")
	if repeat.Code != http.StatusOK {
		t.Fatalf("repeat close status = %d, want 200; body: %s", repeat.Code, repeat.Body.String())
	}
	var repeatBody map[string]any
	if err := json.Unmarshal(repeat.Body.Bytes(), &repeatBody); err != nil {
		t.Fatalf("decode repeat body: %v", err)
	}
	if repeatBody["status"] != "nothing_to_close" || repeatBody["outcome"] != "nothing" {
		t.Fatalf("repeat body = %v, want nothing_to_close/nothing", repeatBody)
	}
	load, err = coordvuln.LoadNVDBaselineTripLatch(ctx, latchStore, runID)
	if err != nil || load.Latch.Revision != revAfterClose {
		t.Fatalf("repeat close changed revision: got %d, want %d", load.Latch.Revision, revAfterClose)
	}

	// Verify a sample after a gap folds cleanly and keeps the shut latch shut.
	afterGapAt := at.Add(3 * time.Hour)
	obs, err := coordvuln.ObserveNVDBaselineTrip(ctx, latchStore, runID, coordvuln.NVDBaselineTripSample{
		At:                    afterGapAt,
		DirtyProxyRowsPerHour: 500,
		OldestDirtyAge:        time.Hour,
	}, true, afterGapAt)
	if err != nil || obs.Open || obs.Outcome != coordvuln.NVDBaselineTripLatchAppliedAfterGap {
		t.Fatalf("post-close gap sample = (%+v, %v), want applied_after_gap and shut", obs, err)
	}

	// Verify durable governance audit rows in Postgres for refusal and clear.
	verifyAuditRow := func(corrID, wantReason string, wantDecision governanceaudit.Decision) {
		t.Helper()
		var actorClass, actorIDHash, scopeIDHash, decision, reason string
		if err := db.QueryRowContext(ctx, `
SELECT actor_class, actor_id_hash, scope_id_hash, decision, reason_code
FROM governance_audit_events
WHERE correlation_id = $1
ORDER BY occurred_at DESC
LIMIT 1
`, corrID).Scan(&actorClass, &actorIDHash, &scopeIDHash, &decision, &reason); err != nil {
			t.Fatalf("query governance_audit_events for %s: %v", corrID, err)
		}
		if reason != wantReason || governanceaudit.Decision(decision) != wantDecision {
			t.Fatalf("audit row (%s) = decision=%q reason=%q, want %q/%q", corrID, decision, reason, wantDecision, wantReason)
		}
		if actorClass != string(governanceaudit.ActorClassSharedToken) ||
			actorIDHash != audit.IdentityHash("operator:oncall-alice") ||
			scopeIDHash != audit.IdentityHash("nvd_baseline_trip:"+runID) {
			t.Fatalf("audit attribution (%s) = class=%q actor=%q scope=%q", corrID, actorClass, actorIDHash, scopeIDHash)
		}
	}
	verifyAuditRow(earlyCorr, "nvd_baseline_trip_close_refused_not_eligible", governanceaudit.DecisionDenied)
	verifyAuditRow(clearCorr, "nvd_baseline_trip_close_cleared", governanceaudit.DecisionAllowed)

	// Verify metric transitions emitted on live path (1 close_refused, 1 closed).
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	gotTransitions := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_nvd_baseline_trip_transitions_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				if val, ok := dp.Attributes.Value("transition"); ok {
					gotTransitions[val.AsString()] += dp.Value
				}
			}
		}
	}
	if gotTransitions[telemetry.NVDBaselineTripCloseRefused] != 1 || gotTransitions[telemetry.NVDBaselineTripClosed] != 1 {
		t.Fatalf("live transitions = %v, want closed=1 close_refused=1", gotTransitions)
	}

	// Re-open + make eligible on a fresh run and race two concurrent closes against Postgres.
	raceRunID := runID + "-race"
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM vulnerability_nvd_baseline_trip_latches WHERE baseline_run_id = $1`, raceRunID)
	})
	if applied, err := latchStore.WriteNVDBaselineTripLatch(ctx, raceRunID, coordvuln.NVDBaselineTripLatch{
		State:     coordvuln.NVDBaselineTripState{Open: true, ReEnableSamples: 6, ReEnableEligible: true},
		SampledAt: at,
	}, 0); err != nil || !applied {
		t.Fatalf("seed race latch = (%v, %v), want applied", applied, err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	codes := make([]int, 2)
	statuses := make([]string, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			raw, _ := json.Marshal(map[string]any{
				"baseline_run_id": raceRunID,
				"actor":           fmt.Sprintf("operator-%d", idx),
				"reason":          "concurrent close race proof",
			})
			req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/nvd-baseline-trip/close", bytes.NewReader(raw)).WithContext(sharedCtx)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			codes[idx] = rec.Code
			var body map[string]any
			if json.Unmarshal(rec.Body.Bytes(), &body) == nil {
				statuses[idx], _ = body["status"].(string)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	clearedCount := 0
	for i := range codes {
		if codes[i] == http.StatusOK && statuses[i] == "closed" {
			clearedCount++
			continue
		}
		if codes[i] == http.StatusConflict || (codes[i] == http.StatusOK && statuses[i] == "nothing_to_close") {
			continue
		}
		t.Fatalf("unexpected concurrent close result[%d]: code=%d status=%q", i, codes[i], statuses[i])
	}
	if clearedCount != 1 {
		t.Fatalf("concurrent closes cleared=%d, want exactly 1 (codes=%v statuses=%v)", clearedCount, codes, statuses)
	}
}

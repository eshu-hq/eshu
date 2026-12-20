// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11765 disposable PostgreSQL proof of claim-time CAS expiry for stale admin_replay_requests in_progress rows: a stale same-fingerprint in_progress row whose owner died is reclaimed after threshold and runs exactly once under 8-way concurrency; a fresh in_progress row is never reclaimed (409); a stale different-fingerprint row is never reclaimed (key-reuse 409 + deny audit); a displaced owner's late finalize fenced by created_at affects 0 rows and returns ErrReplayIdempotencyClaimLost without overwriting the reclaimed row; reclaim is counted (expired_reclaimed outcome + stranded gauge) and audited; backfill is explicitly excluded from reclaim because fact_backfill_requests is insert-only; isolated schema
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/query/admin/store"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	auditstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func seedCASExpiryScope(t *testing.T, ctx context.Context, base *sql.DB, scopeID, genID, workItemID string, at time.Time) {
	t.Helper()
	interleaveExec(t, ctx, base, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, NULL, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`, scopeID, at, genID)
	interleaveExec(t, ctx, base, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'test', $3, $3, 'active', '{}'::jsonb)`, genID, scopeID, at)
	interleaveExec(t, ctx, base, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, failure_class, failure_message, created_at, updated_at, payload)
VALUES ($1, $2, $3, 'reducer', 'runtime', 'dead_letter',
    1, 'transient_error', 'synthetic dead letter', $4, $4, '{}'::jsonb)`, workItemID, scopeID, genID, at)
}

func casReplayLedgerCounter(t *testing.T, reader *sdkmetric.ManualReader, op, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_admin_replay_ledger_outcomes_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				var gotOp, gotOutcome string
				for _, kv := range dp.Attributes.ToSlice() {
					switch string(kv.Key) {
					case telemetry.MetricDimensionOperation:
						gotOp = kv.Value.AsString()
					case telemetry.MetricDimensionOutcome:
						gotOutcome = kv.Value.AsString()
					}
				}
				if gotOp == op && gotOutcome == outcome {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func casStrandedGaugeValue(t *testing.T, reader *sdkmetric.ManualReader) (int64, bool) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_admin_replay_ledger_stranded_in_progress" {
				continue
			}
			if g, ok := m.Data.(metricdata.Gauge[int64]); ok && len(g.DataPoints) > 0 {
				return g.DataPoints[0].Value, true
			}
		}
	}
	return 0, false
}

func TestAdminReplayCASExpiryLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11765 admin replay CAS expiry proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	schema := fmt.Sprintf("admin_cas_expiry_%d", time.Now().UnixNano())
	base := interleaveConn(t, ctx, dsn, schema, true)
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: base}); err != nil {
		t.Fatalf("bootstrap schema: %v", err)
	}

	pool := keyedLivePool(t, dsn, schema, 12)
	auditLog := &keyedLiveAudit{inner: auditstore.NewGovernanceAuditStore(postgres.SQLDB{DB: pool})}

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("admin-cas-expiry-live"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	seedCASExpiryScope(t, ctx, base, "cas-scope-1", "cas-gen-1", "cas-item-1", now.Add(-3*time.Hour))

	adminStore := store.NewStoreWithInstruments(pool, inst)
	h := &admin.Handler{
		Store:       adminStore,
		Audit:       auditLog,
		Instruments: inst,
		Clock:       func() time.Time { return now },
	}
	mux := testutil.MountAdminHandler(h)

	// Run one completed probe to obtain the exact production replay fingerprint.
	probeRec := testutil.PostJSON(mux, "/api/v0/admin/replay", map[string]any{
		"scope_id":        "cas-scope-1",
		"stage":           "reducer",
		"reason":          "cas expiry proof",
		"idempotency_key": "cas-fp-probe",
	})
	if probeRec.Code != http.StatusOK {
		t.Fatalf("probe replay status = %d, want 200; body = %s", probeRec.Code, probeRec.Body.String())
	}
	var replayFP string
	if err := base.QueryRowContext(ctx, `SELECT request_fingerprint FROM admin_replay_requests WHERE idempotency_key = 'cas-fp-probe'`).Scan(&replayFP); err != nil {
		t.Fatalf("read probe fingerprint: %v", err)
	}

	t.Run("stale same-fingerprint in_progress row reclaimed once under 8-way concurrency with metric gauge and audit", func(t *testing.T) {
		interleaveExec(t, ctx, base, `DELETE FROM fact_replay_events WHERE scope_id = 'cas-scope-1'`)
		interleaveExec(t, ctx, base, `UPDATE fact_work_items SET status = 'dead_letter', failure_class = 'transient_error' WHERE work_item_id = 'cas-item-1'`)

		key := "cas-stale-replay-key"
		// Plant the target stale row plus a second stale sibling so the
		// opportunistic stranded gauge observes >= 1 remaining stranded row.
		staleAt := now.Add(-2 * time.Hour)
		interleaveExec(t, ctx, base, `
INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at)
VALUES ($1, $2, 'in_progress', $3), ('cas-other-stranded', 'other-fp', 'in_progress', $3)`, key, replayFP, staleAt)

		const workers = 8
		codes := make([]int, workers)
		bodies := make([]map[string]any, workers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				rec := testutil.PostJSON(mux, "/api/v0/admin/replay", map[string]any{
					"scope_id":        "cas-scope-1",
					"stage":           "reducer",
					"reason":          "cas expiry proof",
					"idempotency_key": key,
				})
				codes[idx] = rec.Code
				var body map[string]any
				_ = json.Unmarshal(rec.Body.Bytes(), &body)
				bodies[idx] = body
			}(i)
		}
		close(start)
		wg.Wait()

		freshWinners := 0
		for i := 0; i < workers; i++ {
			switch {
			case codes[i] == http.StatusOK && bodies[i]["duplicate"] == false:
				freshWinners++
			case codes[i] == http.StatusOK && bodies[i]["duplicate"] == true:
			case codes[i] == http.StatusConflict:
			default:
				t.Fatalf("unexpected worker %d status=%d body=%v", i, codes[i], bodies[i])
			}
		}
		if freshWinners != 1 {
			t.Fatalf("fresh winners under 8-way reclaim = %d, want exactly 1 (codes=%v bodies=%v)", freshWinners, codes, bodies)
		}
		var eventCount int
		if err := base.QueryRowContext(ctx, `SELECT count(*) FROM fact_replay_events WHERE scope_id = 'cas-scope-1'`).Scan(&eventCount); err != nil {
			t.Fatalf("count replay events: %v", err)
		}
		if eventCount != 1 {
			t.Fatalf("replay events = %d, want exactly 1", eventCount)
		}
		if got := casReplayLedgerCounter(t, reader, telemetry.AdminReplayLedgerOperationReplay, telemetry.AdminReplayLedgerOutcomeExpiredReclaimed); got != 1 {
			t.Fatalf("expired_reclaimed counter = %d, want 1", got)
		}
		if gaugeVal, ok := casStrandedGaugeValue(t, reader); !ok || gaugeVal < 1 {
			t.Fatalf("stranded gauge ok=%v val=%d, want true and >= 1", ok, gaugeVal)
		}
		var auditCount int
		if err := base.QueryRowContext(ctx, `SELECT count(*) FROM governance_audit_events WHERE reason_code = 'replay_idempotency_claim_reclaimed'`).Scan(&auditCount); err != nil {
			t.Fatalf("count reclaim audit events: %v", err)
		}
		if auditCount != 1 {
			t.Fatalf("replay_idempotency_claim_reclaimed audit count = %d, want 1", auditCount)
		}
		interleaveExec(t, ctx, base, `DELETE FROM admin_replay_requests WHERE idempotency_key = 'cas-other-stranded'`)
	})

	t.Run("fresh in_progress row is never reclaimed", func(t *testing.T) {
		interleaveExec(t, ctx, base, `UPDATE fact_work_items SET status = 'dead_letter', failure_class = 'transient_error' WHERE work_item_id = 'cas-item-1'`)
		key := "cas-fresh-in-progress"
		freshAt := now.Add(-10 * time.Minute)
		interleaveExec(t, ctx, base, `
INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at)
VALUES ($1, $2, 'in_progress', $3)`, key, replayFP, freshAt)

		rec := testutil.PostJSON(mux, "/api/v0/admin/replay", map[string]any{
			"scope_id":        "cas-scope-1",
			"stage":           "reducer",
			"reason":          "cas expiry proof",
			"idempotency_key": key,
		})
		if rec.Code != http.StatusConflict {
			t.Fatalf("fresh in_progress status = %d, want 409; body = %s", rec.Code, rec.Body.String())
		}
		var status string
		if err := base.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = 'cas-item-1'`).Scan(&status); err != nil {
			t.Fatalf("read work item: %v", err)
		}
		if status != "dead_letter" {
			t.Fatalf("work item status = %q, want dead_letter untouched", status)
		}
	})

	t.Run("stale different-fingerprint row is never reclaimed", func(t *testing.T) {
		key := "cas-stale-diff-fp"
		staleAt := now.Add(-2 * time.Hour)
		interleaveExec(t, ctx, base, `
INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at)
VALUES ($1, 'different-fingerprint', 'in_progress', $2)`, key, staleAt)

		rec := testutil.PostJSON(mux, "/api/v0/admin/replay", map[string]any{
			"scope_id":        "cas-scope-1",
			"stage":           "reducer",
			"reason":          "cas expiry proof",
			"idempotency_key": key,
		})
		if rec.Code != http.StatusConflict {
			t.Fatalf("stale different-fp status = %d, want 409; body = %s", rec.Code, rec.Body.String())
		}
		var createdAt time.Time
		if err := base.QueryRowContext(ctx, `SELECT created_at FROM admin_replay_requests WHERE idempotency_key = $1`, key).Scan(&createdAt); err != nil {
			t.Fatalf("read created_at: %v", err)
		}
		if !createdAt.UTC().Equal(staleAt) {
			t.Fatalf("created_at changed to %v, want %v untouched", createdAt.UTC(), staleAt)
		}
	})

	t.Run("fenced CompleteReplayIdempotency rejects displaced owner with 0 rows affected", func(t *testing.T) {
		key := "cas-fenced-complete"
		t0 := now.Add(-2 * time.Hour)
		c1, err := adminStore.ClaimReplayIdempotency(ctx, key, "fence-fp", t0, time.Hour)
		if err != nil || !c1.Claimed || c1.Reclaimed {
			t.Fatalf("initial claim = %+v, err = %v", c1, err)
		}
		c2, err := adminStore.ClaimReplayIdempotency(ctx, key, "fence-fp", now, time.Hour)
		if err != nil || !c2.Claimed || !c2.Reclaimed {
			t.Fatalf("reclaim = %+v, err = %v", c2, err)
		}
		if c2.ClaimedAt.Equal(c1.ClaimedAt) {
			t.Fatalf("reclaimed ClaimedAt %v equals original %v", c2.ClaimedAt, c1.ClaimedAt)
		}
		// Displaced original owner attempts late finalize with old ClaimedAt.
		err = adminStore.CompleteReplayIdempotency(ctx, key, c1.ClaimedAt, 99, []string{"stale"}, now.Add(time.Second))
		if !errors.Is(err, admin.ErrReplayIdempotencyClaimLost) {
			t.Fatalf("stale owner finalize err = %v, want ErrReplayIdempotencyClaimLost", err)
		}
		// Row must still be in_progress owned by c2.
		var status string
		var gotCreatedAt time.Time
		if err := base.QueryRowContext(ctx, `SELECT status, created_at FROM admin_replay_requests WHERE idempotency_key = $1`, key).Scan(&status, &gotCreatedAt); err != nil {
			t.Fatalf("read row: %v", err)
		}
		if status != admin.ReplayRequestStatusInProgress || !gotCreatedAt.UTC().Equal(c2.ClaimedAt.UTC()) {
			t.Fatalf("row after stale finalize = (%q, %v), want (in_progress, %v)", status, gotCreatedAt.UTC(), c2.ClaimedAt.UTC())
		}
		// Reclaimer's finalize with new ClaimedAt succeeds.
		if err := adminStore.CompleteReplayIdempotency(ctx, key, c2.ClaimedAt, 1, []string{"fresh"}, now.Add(2*time.Second)); err != nil {
			t.Fatalf("reclaimer finalize err = %v, want nil", err)
		}
	})

	t.Run("backfill is explicitly excluded from reclaim", func(t *testing.T) {
		// Obtain exact production backfill fingerprint from a probe request.
		probeReq := httptest.NewRequest(http.MethodPost, "/api/v0/admin/backfill", strings.NewReader(`{"scope_id":"cas-scope-1","operator_note":"cas-bf"}`))
		probeReq.Header.Set("Content-Type", "application/json")
		probeReq.Header.Set("Idempotency-Key", "cas-bf-probe")
		probeW := httptest.NewRecorder()
		mux.ServeHTTP(probeW, probeReq)
		if probeW.Code != http.StatusOK {
			t.Fatalf("probe backfill status = %d, want 200; body = %s", probeW.Code, probeW.Body.String())
		}
		var bfFP string
		if err := base.QueryRowContext(ctx, `SELECT request_fingerprint FROM admin_replay_requests WHERE idempotency_key = 'cas-bf-probe'`).Scan(&bfFP); err != nil {
			t.Fatalf("read backfill fp: %v", err)
		}
		var beforeRows int
		if err := base.QueryRowContext(ctx, `SELECT count(*) FROM fact_backfill_requests WHERE scope_id = 'cas-scope-1'`).Scan(&beforeRows); err != nil {
			t.Fatalf("count backfill rows: %v", err)
		}

		// Plant a stale in_progress backfill row (simulating post-commit finalize failure).
		staleKey := "cas-bf-stale-in-progress"
		interleaveExec(t, ctx, base, `
INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at)
VALUES ($1, $2, 'in_progress', $3)`, staleKey, bfFP, now.Add(-2*time.Hour))

		retryReq := httptest.NewRequest(http.MethodPost, "/api/v0/admin/backfill", strings.NewReader(`{"scope_id":"cas-scope-1","operator_note":"cas-bf"}`))
		retryReq.Header.Set("Content-Type", "application/json")
		retryReq.Header.Set("Idempotency-Key", staleKey)
		retryW := httptest.NewRecorder()
		mux.ServeHTTP(retryW, retryReq)
		if retryW.Code != http.StatusConflict {
			t.Fatalf("stale backfill retry status = %d, want 409 (backfill must not reclaim); body = %s", retryW.Code, retryW.Body.String())
		}
		var afterRows int
		if err := base.QueryRowContext(ctx, `SELECT count(*) FROM fact_backfill_requests WHERE scope_id = 'cas-scope-1'`).Scan(&afterRows); err != nil {
			t.Fatalf("count backfill rows after retry: %v", err)
		}
		if afterRows != beforeRows {
			t.Fatalf("backfill rows grew from %d to %d on stale key retry, want unchanged", beforeRows, afterRows)
		}
	})
}

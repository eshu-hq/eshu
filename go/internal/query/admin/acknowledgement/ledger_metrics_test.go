// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package acknowledgement

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestAcknowledgeReplayLedgerOutcomes(t *testing.T) {
	t.Parallel()

	p := fixture(t)
	baseTime := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	now := baseTime
	p.handler.Clock = func() time.Time { return now }

	var logBuf bytes.Buffer
	p.handler.Logger = slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("ack-ledger-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	p.handler.Instruments = inst

	// Negative: pre-claim target resolution failure must not record a ledger outcome.
	p.store.resolveErr = pgstorage.ErrTerminalFailureAckInstanceNotFound
	if rec := post(p.handler.acknowledge, acknowledgeRoute, goodBody, adminAuth()); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown target status = %d, want 404", rec.Code)
	}
	p.store.resolveErr = nil

	// 1. Claimed (leave in_progress by failing complete)
	p.ledger.completeErr = errors.New("ledger complete down")
	if rec := post(p.handler.acknowledge, acknowledgeRoute, goodBody, adminAuth()); rec.Code != http.StatusInternalServerError {
		t.Fatalf("claimed->finalize fail status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	// 2. In progress (within expiry window)
	now = baseTime.Add(10 * time.Minute)
	if rec := post(p.handler.acknowledge, acknowledgeRoute, goodBody, adminAuth()); rec.Code != http.StatusConflict {
		t.Fatalf("in_progress status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	// 3. Key reuse (even past expiry, a different target must never reclaim)
	reclaimAt := baseTime.Add(admin.DefaultInProgressExpiry + time.Minute)
	now = reclaimAt
	differentTarget := `{"collector_kind":"security_alert","instance_id":"alerts","scope_id":"org:other","reason":"org left the program","idempotency_key":"key-1"}`
	if rec := post(p.handler.acknowledge, acknowledgeRoute, differentTarget, adminAuth()); rec.Code != http.StatusConflict {
		t.Fatalf("key_reuse status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	// 4. Expired reclaim (same fingerprint past DefaultInProgressExpiry)
	p.ledger.completeErr = nil
	if rec := post(p.handler.acknowledge, acknowledgeRoute, goodBody, adminAuth()); rec.Code != http.StatusOK {
		t.Fatalf("expired_reclaimed status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !p.ledger.lastCompletedClaimedAt.Equal(reclaimAt) {
		t.Fatalf("CompleteReplayIdempotency received claimedAt=%v, want refreshed reclaimAt=%v", p.ledger.lastCompletedClaimedAt, reclaimAt)
	}
	// Stale original owner attempting to finalize with baseTime must fail the fence.
	if err := p.ledger.CompleteReplayIdempotency(context.Background(), "key-1", baseTime, 1, []string{"stale"}, reclaimAt); !errors.Is(err, admin.ErrReplayIdempotencyClaimLost) {
		t.Fatalf("stale owner finalize error = %v, want ErrReplayIdempotencyClaimLost", err)
	}
	wantScopeHash := ackScopeHash("security_alert", "alerts", "org:example")
	foundReclaimAudit := false
	p.appender.mu.Lock()
	for _, ev := range p.appender.events {
		if ev.ReasonCode == "ack_idempotency_claim_reclaimed" {
			foundReclaimAudit = true
			if ev.Decision != governanceaudit.DecisionAllowed {
				t.Fatalf("reclaim audit decision = %q, want allowed", ev.Decision)
			}
			if ev.ScopeIDHash != wantScopeHash {
				t.Fatalf("reclaim audit ScopeIDHash = %q, want %q", ev.ScopeIDHash, wantScopeHash)
			}
		}
	}
	p.appender.mu.Unlock()
	if !foundReclaimAudit {
		t.Fatalf("missing ack_idempotency_claim_reclaimed audit event")
	}
	foundReclaimWarn := false
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if entry["event_name"] != admin.ReclaimExpiredInProgressEvent {
			continue
		}
		foundReclaimWarn = true
		if entry["level"] != "WARN" {
			t.Fatalf("reclaim log level = %v, want WARN", entry["level"])
		}
		if entry["operation"] != telemetry.AdminReplayLedgerOperationAcknowledge {
			t.Fatalf("reclaim log operation = %v, want %q", entry["operation"], telemetry.AdminReplayLedgerOperationAcknowledge)
		}
		if entry["route"] != acknowledgeRoute {
			t.Fatalf("reclaim log route = %v, want %q", entry["route"], acknowledgeRoute)
		}
		if gotSec, _ := entry["expiry_seconds"].(float64); int64(gotSec) != int64(admin.DefaultInProgressExpiry.Seconds()) {
			t.Fatalf("reclaim log expiry_seconds = %v, want %d", entry["expiry_seconds"], int64(admin.DefaultInProgressExpiry.Seconds()))
		}
		if strings.Contains(line, "key-1") || strings.Contains(line, "org:example") {
			t.Fatalf("reclaim WARN log leaked key or scope: %s", line)
		}
	}
	if !foundReclaimWarn {
		t.Fatalf("missing WARN log with event_name=%q in:\n%s", admin.ReclaimExpiredInProgressEvent, logBuf.String())
	}

	// 5. Claimed again with new key -> completes -> duplicate
	bodyKey2 := `{"collector_kind":"security_alert","instance_id":"alerts","scope_id":"org:example","reason":"org left the program","idempotency_key":"key-2"}`
	if rec := post(p.handler.acknowledge, acknowledgeRoute, bodyKey2, adminAuth()); rec.Code != http.StatusOK {
		t.Fatalf("key-2 fresh status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := post(p.handler.acknowledge, acknowledgeRoute, bodyKey2, adminAuth()); rec.Code != http.StatusOK {
		t.Fatalf("key-2 duplicate status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_admin_replay_ledger_outcomes_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				op, _ := dp.Attributes.Value(telemetry.MetricDimensionOperation)
				out, _ := dp.Attributes.Value(telemetry.MetricDimensionOutcome)
				if dp.Attributes.Len() != 2 {
					t.Fatalf("unexpected attributes: %v", dp.Attributes.ToSlice())
				}
				got[op.AsString()+"/"+out.AsString()] += dp.Value
			}
		}
	}
	want := map[string]int64{
		"acknowledge/claimed":           2,
		"acknowledge/in_progress":       1,
		"acknowledge/key_reuse":         1,
		"acknowledge/expired_reclaimed": 1,
		"acknowledge/duplicate":         1,
	}
	if len(got) != len(want) {
		t.Fatalf("counts = %v, want exactly %v", got, want)
	}
	for k, wantV := range want {
		if got[k] != wantV {
			t.Fatalf("counts[%q] = %d, want %d (all=%v)", k, got[k], wantV, got)
		}
	}
}

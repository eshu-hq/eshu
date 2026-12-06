// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package acknowledgement

import (
	"context"
	"errors"
	"net/http"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestAcknowledgeReplayLedgerOutcomes(t *testing.T) {
	t.Parallel()

	p := fixture(t)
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
	// 2. In progress
	if rec := post(p.handler.acknowledge, acknowledgeRoute, goodBody, adminAuth()); rec.Code != http.StatusConflict {
		t.Fatalf("in_progress status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	// 3. Key reuse
	differentTarget := `{"collector_kind":"security_alert","instance_id":"alerts","scope_id":"org:other","reason":"org left the program","idempotency_key":"key-1"}`
	if rec := post(p.handler.acknowledge, acknowledgeRoute, differentTarget, adminAuth()); rec.Code != http.StatusConflict {
		t.Fatalf("key_reuse status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	// 4. Claimed again with new key -> completes -> duplicate
	p.ledger.completeErr = nil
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
		"acknowledge/claimed":     2,
		"acknowledge/in_progress": 1,
		"acknowledge/key_reuse":   1,
		"acknowledge/duplicate":   1,
	}
	for k, wantV := range want {
		if got[k] != wantV {
			t.Fatalf("counts[%q] = %d, want %d (all=%v)", k, got[k], wantV, got)
		}
	}
}

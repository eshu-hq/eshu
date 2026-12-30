// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type capturedLogRecord struct {
	level slog.Level
	msg   string
	attrs map[string]slog.Value
}

type logCaptureHandler struct {
	mu      sync.Mutex
	records []capturedLogRecord
}

func (h *logCaptureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *logCaptureHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]slog.Value)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, capturedLogRecord{level: r.Level, msg: r.Message, attrs: attrs})
	h.mu.Unlock()
	return nil
}

func (h *logCaptureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *logCaptureHandler) WithGroup(string) slog.Handler      { return h }

func priorDeferralIntent(cycleStart, firstDeferredAt time.Time) reducercontract.Intent {
	intent := advisoryGroupIntent(EntityKey("CVE-2026-12030"))
	intent.EnqueuedAt = cycleStart
	intent.CycleStartedAt = cycleStart
	intent.Failure = &reducercontract.FailureRecord{
		FailureClass: WinnersWatermarkNotReadyFailureClass,
		Message:      "prior deferral",
		Details: fmt.Sprintf(
			"advisory group projection waiting for supply chain impact winners rebuilt at %s to reach the intent enqueue time %s\n%s%s cycle-started-at=%s",
			cycleStart.Add(-time.Hour).UTC().Format(time.RFC3339),
			cycleStart.UTC().Format(time.RFC3339),
			winnersWatermarkDeferralMarkerPrefix,
			firstDeferredAt.UTC().Format(time.RFC3339Nano),
			cycleStart.UTC().Format(time.RFC3339Nano),
		),
	}
	return intent
}

func assertFailureClass(t *testing.T, err error, wantClass string, wantExpectedWait bool) string {
	t.Helper()
	if err == nil {
		t.Fatalf("Handle() error = nil, want %q", wantClass)
	}
	if !reducercontract.IsRetryable(err) {
		t.Fatalf("error must be retryable: %v", err)
	}
	if got := reducercontract.IsExpectedWait(err); got != wantExpectedWait {
		t.Fatalf("IsExpectedWait(%v) = %v, want %v", err, got, wantExpectedWait)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) || classified.FailureClass() != wantClass {
		t.Fatalf("FailureClass = %v, want %q", err, wantClass)
	}
	var detailed interface{ FailureDetails() string }
	if !errors.As(err, &detailed) {
		t.Fatalf("error %v missing FailureDetails()", err)
	}
	return detailed.FailureDetails()
}

func collectSweepHoldCounts(t *testing.T, reader *sdkmetric.ManualReader) (map[string]int64, float64, int64) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	holds := map[string]int64{}
	postClaimSum := -1.0
	markerLoss := int64(0)
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_advisory_group_projection_watermark_sweep_holds_total":
				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("sweep_holds_total type = %T, want Sum[int64]", m.Data)
				}
				for _, pt := range sum.DataPoints {
					// Enforce strict closed label set: only domain and hold_state, zero high-cardinality labels.
					if pt.Attributes.Len() != 2 {
						t.Fatalf("sweep_holds_total attributes len = %d (%v), want exactly 2 (domain, hold_state)", pt.Attributes.Len(), pt.Attributes)
					}
					for _, banned := range []string{"full_id", "group_id", "scope_id"} {
						if _, present := pt.Attributes.Value(attribute.Key(banned)); present {
							t.Fatalf("sweep_holds_total must not carry high-cardinality label %q", banned)
						}
					}
					dom, okDom := pt.Attributes.Value(attribute.Key("domain"))
					hs, okHS := pt.Attributes.Value(attribute.Key("hold_state"))
					if !okDom || dom.AsString() != string(reducercontract.DomainAdvisoryGroupProjection) || !okHS {
						t.Fatalf("unexpected sweep_holds_total attributes: %v", pt.Attributes)
					}
					holds[hs.AsString()] += pt.Value
				}
			case "eshu_dp_advisory_group_projection_post_claim_deferral_seconds":
				if hist, ok := m.Data.(metricdata.Histogram[float64]); ok && len(hist.DataPoints) == 1 {
					postClaimSum = hist.DataPoints[0].Sum
				}
			case "eshu_dp_advisory_group_projection_watermark_deferral_marker_missing_total":
				if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
					for _, pt := range sum.DataPoints {
						markerLoss += pt.Value
					}
				}
			}
		}
	}
	return holds, postClaimSum, markerLoss
}

// TestAdvisoryGroupHandlerFullSweepActive81mDefersNotReady is the #12030
// failing-first regression: during a healthy 81-minute bounded full sweep
// (UpdatedAt 2m old, deferralStart 45m old), the handler must defer as
// not_ready (IsExpectedWait == true), preserve the original first-deferred-at
// marker and post_claim_deferral_seconds anchor, and record active_sweep.
func TestAdvisoryGroupHandlerFullSweepActive81mDefersNotReady(t *testing.T) {
	ctx := context.Background()
	capture := &logCaptureHandler{}
	logging.CaptureSlogDefault(t, func(io.Writer) slog.Handler { return capture })

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	cycleStart := handlerTestEnqueuedAt
	firstDeferredAt := cycleStart
	now := cycleStart.Add(45 * time.Minute)
	sweepUpdatedAt := now.Add(-2 * time.Minute)
	winners := &fakeWinnersReader{
		watermark: cycleStart.Add(-81 * time.Minute),
		sweepState: WinnersFullSweepState{
			Running:     true,
			FullID:      42,
			BatchesDone: 17,
			UpdatedAt:   sweepUpdatedAt,
		},
	}
	handler := Handler{
		Winners:     winners,
		Writer:      &fakeWriter{},
		Instruments: inst,
		Now:         func() time.Time { return now },
	}

	_, err = handler.Handle(ctx, priorDeferralIntent(cycleStart, firstDeferredAt))
	details := assertFailureClass(t, err, WinnersWatermarkNotReadyFailureClass, true)

	wantMarker := winnersWatermarkDeferralMarkerPrefix + firstDeferredAt.UTC().Format(time.RFC3339Nano)
	if !strings.Contains(details, wantMarker) {
		t.Fatalf("FailureDetails() = %q, want original first-deferred-at marker %q preserved", details, wantMarker)
	}
	holds, postClaimSum, markerLoss := collectSweepHoldCounts(t, reader)
	if holds[telemetry.AdvisoryGroupWatermarkSweepHoldActive] != 1 || len(holds) != 1 {
		t.Fatalf("sweep_holds_total = %v, want {active_sweep: 1}", holds)
	}
	if postClaimSum < 45*60-1 || postClaimSum > 45*60+1 {
		t.Fatalf("post_claim_deferral_seconds = %v, want ~%v (anchored on deferralStart, not sweep.UpdatedAt)", postClaimSum, 45*60)
	}
	if markerLoss != 0 {
		t.Fatalf("marker_loss = %d, want 0", markerLoss)
	}
	if len(capture.records) == 0 {
		t.Fatal("expected structured INFO log for active_sweep hold")
	}
	rec := capture.records[len(capture.records)-1]
	if rec.level != slog.LevelInfo {
		t.Fatalf("active_sweep log level = %v, want INFO", rec.level)
	}
	if got := rec.attrs["full_id"].Int64(); got != 42 {
		t.Fatalf("log full_id = %d, want 42", got)
	}
	if got := rec.attrs["batches_done"].Int64(); got != 17 {
		t.Fatalf("log batches_done = %d, want 17", got)
	}
	if got := rec.attrs["stale"].Bool(); got {
		t.Fatalf("log stale = true, want false")
	}
	if !rec.attrs["deferral_anchor"].Time().Equal(sweepUpdatedAt) {
		t.Fatalf("log deferral_anchor = %v, want %v", rec.attrs["deferral_anchor"].Time(), sweepUpdatedAt)
	}
}

// TestAdvisoryGroupHandlerFullSweepStallAndPostSweepDrainMatrix verifies every
// Option A branch: stalled sweep within budget, stalled sweep past budget,
// fresh deferral during already-stalled sweep, running sweep with zero
// UpdatedAt, post-sweep drain within/past grace, and aborted sweep.
func TestAdvisoryGroupHandlerFullSweepStallAndPostSweepDrainMatrix(t *testing.T) {
	ctx := context.Background()
	cycleStart := handlerTestEnqueuedAt

	cases := []struct {
		name             string
		nowOffset        time.Duration
		firstDeferredAt  time.Time
		hasPriorFailure  bool
		sweep            WinnersFullSweepState
		wantClass        string
		wantExpectedWait bool
		wantHoldState    string
		wantLogLevel     slog.Level
	}{
		{
			name: "stalled_15m_within_budget", nowOffset: 45 * time.Minute, firstDeferredAt: cycleStart, hasPriorFailure: true,
			sweep:     WinnersFullSweepState{Running: true, FullID: 7, BatchesDone: 3, UpdatedAt: cycleStart.Add(30 * time.Minute)},
			wantClass: WinnersWatermarkNotReadyFailureClass, wantExpectedWait: true,
			wantHoldState: telemetry.AdvisoryGroupWatermarkSweepHoldStalled, wantLogLevel: slog.LevelWarn,
		},
		{
			name: "stalled_31m_past_budget", nowOffset: 45 * time.Minute, firstDeferredAt: cycleStart, hasPriorFailure: true,
			sweep:     WinnersFullSweepState{Running: true, FullID: 7, BatchesDone: 3, UpdatedAt: cycleStart.Add(14 * time.Minute)},
			wantClass: WinnersWatermarkStaleFailureClass, wantExpectedWait: false,
			wantHoldState: telemetry.AdvisoryGroupWatermarkSweepHoldStalled, wantLogLevel: slog.LevelWarn,
		},
		{
			name: "fresh_deferral_during_already_stalled_sweep", nowOffset: 45 * time.Minute, hasPriorFailure: false,
			sweep:     WinnersFullSweepState{Running: true, FullID: 8, BatchesDone: 1, UpdatedAt: cycleStart.Add(10 * time.Minute)},
			wantClass: WinnersWatermarkNotReadyFailureClass, wantExpectedWait: true,
			wantHoldState: telemetry.AdvisoryGroupWatermarkSweepHoldStalled, wantLogLevel: slog.LevelWarn,
		},
		{
			name: "running_zero_updated_at_35m_deferral", nowOffset: 35 * time.Minute, firstDeferredAt: cycleStart, hasPriorFailure: true,
			sweep:     WinnersFullSweepState{Running: true, FullID: 9},
			wantClass: WinnersWatermarkStaleFailureClass, wantExpectedWait: false,
			wantHoldState: telemetry.AdvisoryGroupWatermarkSweepHoldStalled, wantLogLevel: slog.LevelWarn,
		},
		{
			name: "post_sweep_drain_5m_within_grace", nowOffset: 45 * time.Minute, firstDeferredAt: cycleStart, hasPriorFailure: true,
			sweep:     WinnersFullSweepState{Running: false, FullID: 10, BatchesDone: 20, LastFullCompletedAt: cycleStart.Add(40 * time.Minute)},
			wantClass: WinnersWatermarkNotReadyFailureClass, wantExpectedWait: true,
			wantHoldState: telemetry.AdvisoryGroupWatermarkSweepHoldPostSweepDrain, wantLogLevel: slog.LevelInfo,
		},
		{
			name: "post_sweep_drain_31m_past_grace", nowOffset: 45 * time.Minute, firstDeferredAt: cycleStart, hasPriorFailure: true,
			sweep:     WinnersFullSweepState{Running: false, FullID: 10, BatchesDone: 20, LastFullCompletedAt: cycleStart.Add(14 * time.Minute)},
			wantClass: WinnersWatermarkStaleFailureClass, wantExpectedWait: false,
			wantHoldState: telemetry.AdvisoryGroupWatermarkSweepHoldPostSweepDrain, wantLogLevel: slog.LevelInfo,
		},
		{
			name: "aborted_sweep_zero_last_completed_35m_stale", nowOffset: 35 * time.Minute, firstDeferredAt: cycleStart, hasPriorFailure: true,
			sweep:     WinnersFullSweepState{Running: false, FullID: 11},
			wantClass: WinnersWatermarkStaleFailureClass, wantExpectedWait: false, wantHoldState: "",
		},
		{
			name: "aborted_sweep_old_last_completed_before_deferral_35m_stale", nowOffset: 35 * time.Minute, firstDeferredAt: cycleStart, hasPriorFailure: true,
			sweep:     WinnersFullSweepState{Running: false, FullID: 12, LastFullCompletedAt: cycleStart.Add(-5 * time.Minute)},
			wantClass: WinnersWatermarkStaleFailureClass, wantExpectedWait: false, wantHoldState: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capture := &logCaptureHandler{}
			logging.CaptureSlogDefault(t, func(io.Writer) slog.Handler { return capture })

			reader := sdkmetric.NewManualReader()
			inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
			if err != nil {
				t.Fatalf("NewInstruments: %v", err)
			}
			now := cycleStart.Add(tc.nowOffset)
			intent := advisoryGroupIntent(EntityKey("CVE-2026-12030"))
			intent.CycleStartedAt = cycleStart
			if tc.hasPriorFailure {
				intent = priorDeferralIntent(cycleStart, tc.firstDeferredAt)
			}
			handler := Handler{
				Winners: &fakeWinnersReader{
					watermark:  cycleStart.Add(-time.Hour),
					sweepState: tc.sweep,
				},
				Writer:      &fakeWriter{},
				Instruments: inst,
				Now:         func() time.Time { return now },
			}
			_, err = handler.Handle(ctx, intent)
			assertFailureClass(t, err, tc.wantClass, tc.wantExpectedWait)

			holds, _, _ := collectSweepHoldCounts(t, reader)
			if tc.wantHoldState == "" {
				if len(holds) != 0 {
					t.Fatalf("sweep_holds_total = %v, want empty for steady-state/aborted sweep", holds)
				}
				return
			}
			if holds[tc.wantHoldState] != 1 || len(holds) != 1 {
				t.Fatalf("sweep_holds_total = %v, want {%s: 1}", holds, tc.wantHoldState)
			}
			if len(capture.records) == 0 {
				t.Fatalf("expected structured log for %s", tc.wantHoldState)
			}
			rec := capture.records[len(capture.records)-1]
			if rec.level != tc.wantLogLevel {
				t.Fatalf("log level = %v, want %v", rec.level, tc.wantLogLevel)
			}
			_, hasUpdatedAt := rec.attrs["sweep_updated_at"]
			if hasUpdatedAt == tc.sweep.UpdatedAt.IsZero() {
				t.Fatalf("sweep_updated_at presence = %v, want %v", hasUpdatedAt, !tc.sweep.UpdatedAt.IsZero())
			}
			_, hasCompletedAt := rec.attrs["last_full_completed_at"]
			if hasCompletedAt == tc.sweep.LastFullCompletedAt.IsZero() {
				t.Fatalf("last_full_completed_at presence = %v, want %v", hasCompletedAt, !tc.sweep.LastFullCompletedAt.IsZero())
			}
		})
	}
}

// TestAdvisoryGroupHandlerFreshWatermarkSkipsSweepStateLookup verifies zero
// sweep-state SQL calls when the watermark already covers the intent bound.
func TestAdvisoryGroupHandlerFreshWatermarkSkipsSweepStateLookup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	winners := &fakeWinnersReader{
		watermark: handlerTestEnqueuedAt,
		sweepErr:  errors.New("must never be called on fresh watermark"),
	}
	handler := Handler{
		Winners: winners,
		Writer:  &fakeWriter{},
		Now:     func() time.Time { return handlerTestEnqueuedAt.Add(time.Minute) },
	}
	if _, err := handler.Handle(ctx, advisoryGroupIntent(EntityKey("CVE-2026-fresh"))); err != nil {
		t.Fatalf("Handle(fresh watermark) error = %v", err)
	}
	if winners.sweepCalls != 0 {
		t.Fatalf("AdvisoryGroupWinnersFullSweepState calls = %d, want 0 on fresh watermark", winners.sweepCalls)
	}
}

// TestAdvisoryGroupHandlerFullSweepClockSkewProtection verifies that Postgres
// clock_timestamp() values slightly ahead of Go h.now() never trip stale and
// never overwrite first-deferred-at (so the next evaluation never counts
// future_dated marker loss).
func TestAdvisoryGroupHandlerFullSweepClockSkewProtection(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cycleStart := handlerTestEnqueuedAt
	firstDeferredAt := cycleStart
	now := cycleStart.Add(45 * time.Minute)

	for _, tc := range []struct {
		name      string
		sweep     WinnersFullSweepState
		wantState string
	}{
		{
			name: "running_updated_at_5s_ahead",
			sweep: WinnersFullSweepState{
				Running:   true,
				FullID:    21,
				UpdatedAt: now.Add(5 * time.Second),
			},
			wantState: telemetry.AdvisoryGroupWatermarkSweepHoldActive,
		},
		{
			name: "post_sweep_completed_at_5s_ahead",
			sweep: WinnersFullSweepState{
				Running:             false,
				FullID:              22,
				LastFullCompletedAt: now.Add(5 * time.Second),
			},
			wantState: telemetry.AdvisoryGroupWatermarkSweepHoldPostSweepDrain,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reader := sdkmetric.NewManualReader()
			inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
			if err != nil {
				t.Fatalf("NewInstruments: %v", err)
			}
			clock := now
			handler := Handler{
				Winners: &fakeWinnersReader{
					watermark:  cycleStart.Add(-time.Hour),
					sweepState: tc.sweep,
				},
				Writer:      &fakeWriter{},
				Instruments: inst,
				Now:         func() time.Time { return clock },
			}

			intent := priorDeferralIntent(cycleStart, firstDeferredAt)
			_, err = handler.Handle(ctx, intent)
			details := assertFailureClass(t, err, WinnersWatermarkNotReadyFailureClass, true)

			// Re-evaluate 1s later with the persisted FailureDetails: if first-deferred-at
			// had been overwritten with now+5s, this evaluation would see a future-dated
			// marker and increment marker_missing_total{reason="future_dated"}.
			clock = now.Add(time.Second)
			intent.Failure = &reducercontract.FailureRecord{
				FailureClass: WinnersWatermarkNotReadyFailureClass,
				Details:      details,
			}
			_, err = handler.Handle(ctx, intent)
			assertFailureClass(t, err, WinnersWatermarkNotReadyFailureClass, true)

			holds, _, markerLoss := collectSweepHoldCounts(t, reader)
			if holds[tc.wantState] != 2 {
				t.Fatalf("sweep_holds_total[%s] = %d, want 2", tc.wantState, holds[tc.wantState])
			}
			if markerLoss != 0 {
				t.Fatalf("watermark_deferral_marker_missing_total = %d, want 0 (clock skew must not poison marker)", markerLoss)
			}
		})
	}
}

// TestAdvisoryGroupHandlerFullSweepReadErrorPropagatesWrapped proves a DB read
// error from AdvisoryGroupWinnersFullSweepState propagates wrapped.
func TestAdvisoryGroupHandlerFullSweepReadErrorPropagatesWrapped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	boom := errors.New("sweep table read failed")
	handler := Handler{
		Winners: &fakeWinnersReader{
			watermark: handlerTestEnqueuedAt.Add(-time.Minute),
			sweepErr:  boom,
		},
		Writer: &fakeWriter{},
		Now:    func() time.Time { return handlerTestEnqueuedAt.Add(time.Minute) },
	}
	_, err := handler.Handle(ctx, advisoryGroupIntent(EntityKey("CVE-2026-err")))
	if !errors.Is(err, boom) {
		t.Fatalf("Handle() error = %v, want wrapped %v", err, boom)
	}
}

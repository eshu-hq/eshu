// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
)

func TestPacedLookupLimiterEnforcesOneReqPerSecondBurstOne(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	var sleeps []time.Duration
	limiter := NewPacedLookupLimiter(
		time.Second,
		func() time.Time { return now },
		func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			now = now.Add(d)
			return nil
		},
	)

	// 1st call: immediate (burst 1).
	if err := limiter.Wait(context.Background()); err != nil {
		t.Fatalf("Wait 1: %v", err)
	}
	// 2nd call 200ms later: must wait 800ms.
	now = now.Add(200 * time.Millisecond)
	if err := limiter.Wait(context.Background()); err != nil {
		t.Fatalf("Wait 2: %v", err)
	}
	// 3rd call after 5s idle: immediate (burst stays 1, never accumulates).
	now = now.Add(5 * time.Second)
	if err := limiter.Wait(context.Background()); err != nil {
		t.Fatalf("Wait 3: %v", err)
	}
	// 4th call immediately after 3rd: must wait 1s.
	if err := limiter.Wait(context.Background()); err != nil {
		t.Fatalf("Wait 4: %v", err)
	}

	want := []time.Duration{800 * time.Millisecond, time.Second}
	if len(sleeps) != len(want) || sleeps[0] != want[0] || sleeps[1] != want[1] {
		t.Fatalf("sleeps = %v, want %v", sleeps, want)
	}
}

func TestEnrichEmitsHashedSpanOutcomeCounterAndAuditLogWithoutEventContent(t *testing.T) {
	// Not parallel: swaps global OTel MeterProvider for this test.
	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	prevMP := otel.GetMeterProvider()
	otel.SetMeterProvider(mp)
	resetLookupTelemetryForTest()
	t.Cleanup(func() {
		otel.SetMeterProvider(prevMP)
		resetLookupTelemetryForTest()
		_ = mp.Shutdown(context.Background())
	})

	spanRecorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	secretKey := "ASIASECRETANCHORKEY99"
	eventCanary := "CANARY_EVENT_NAME_DO_NOT_LOG"
	client := &fakeActivityLookupClient{
		fn: func(context.Context, ActivityLookupRequest) (ActivityLookupResult, error) {
			return ActivityLookupResult{
				Events: []awsv1.CloudTrailActivityEvent{{
					EventID:     "evt-1",
					EventTime:   "2026-12-15T10:30:00Z",
					EventSource: "s3.amazonaws.com",
					EventName:   eventCanary,
					AWSRegion:   "us-east-1",
				}},
			}, nil
		},
	}

	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	enricher := &ActivityEnricher{
		Client:       client,
		TargetConfig: LookupConfig{Enabled: true},
		EnvEnabled:   true,
		Tracer:       tp.Tracer("test"),
		Logger:       logger,
	}
	_, err := enricher.Enrich(context.Background(), testLookupBoundary(), []FindingAnchor{{
		FindingUID:    "finding-audit-1",
		UpdatedAt:     "2026-12-15T11:00:00Z",
		SeverityLabel: "CRITICAL",
		AnchorKind:    awsv1.CloudTrailAnchorKindAccessKeyID,
		AnchorValue:   secretKey,
		WindowStart:   base,
		WindowEnd:     base.Add(2 * time.Hour),
	}})
	if err != nil {
		t.Fatalf("Enrich() error = %v", err)
	}

	spans := spanRecorder.Ended()
	if len(spans) != 1 || spans[0].Name() != SpanAWSCloudTrailLookupAnchor {
		t.Fatalf("spans = %d, want 1 %s", len(spans), SpanAWSCloudTrailLookupAnchor)
	}
	attrMap := map[string]string{}
	for _, kv := range spans[0].Attributes() {
		val := kv.Value.String()
		attrMap[string(kv.Key)] = val
		if strings.Contains(val, secretKey) || strings.Contains(val, eventCanary) {
			t.Fatalf("span leaked raw anchor or event content in %s=%s", kv.Key, val)
		}
	}
	if attrMap["cloudtrail.anchor_hash"] != hashLookupAnchor(awsv1.CloudTrailAnchorKindAccessKeyID, secretKey) {
		t.Fatalf("anchor_hash = %q", attrMap["cloudtrail.anchor_hash"])
	}
	if attrMap["cloudtrail.event_count"] != "1" {
		t.Fatalf("event_count = %q, want 1", attrMap["cloudtrail.event_count"])
	}

	logText := logBuf.String()
	if strings.Contains(logText, eventCanary) || strings.Contains(logText, secretKey) {
		t.Fatalf("audit log leaked event content or raw anchor: %s", logText)
	}
	var logEntry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &logEntry); err != nil {
		t.Fatalf("parse audit log JSON: %v (raw=%s)", err, logText)
	}
	for _, key := range []string{"finding_uid", "account_id", "region", "window_start", "window_end", "event_count"} {
		if _, ok := logEntry[key]; !ok {
			t.Fatalf("audit log missing required key %q: %+v", key, logEntry)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	foundCounter := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != MetricAWSCloudTrailLookupOutcomesTotal {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data type = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				if val, exists := dp.Attributes.Value("outcome"); exists && val.AsString() == LookupOutcomeOK && dp.Value == 1 {
					foundCounter = true
				}
			}
		}
	}
	if !foundCounter {
		t.Fatalf("missing %s{outcome=ok}=1 in collected metrics", MetricAWSCloudTrailLookupOutcomesTotal)
	}
}

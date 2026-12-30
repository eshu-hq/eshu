// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestServiceRunLogsAckFailureWithQueueContext(t *testing.T) {
	t.Parallel()

	intent := reducercontract.Intent{
		IntentID:        "intent-ack",
		ScopeID:         "scope-ack",
		GenerationID:    "generation-ack",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainRepoDependency,
		Cause:           "typed relationship follow-up",
		EntityKeys:      []string{"repo:eshu"},
		RelatedScopeIDs: []string{"scope-related"},
		EnqueuedAt:      time.Date(2026, time.April, 16, 11, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 16, 11, 0, 0, 0, time.UTC),
		Status:          reducercontract.IntentStatusPending,
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	metricReader := metric.NewManualReader()
	meterProvider := metric.NewMeterProvider(metric.WithReader(metricReader))
	instruments, err := telemetry.NewInstruments(meterProvider.Meter("reducer-ack"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	service := Service{
		PollInterval: 10 * time.Millisecond,
		WorkSource:   &stubReducerWorkSource{intents: []reducercontract.Intent{intent}},
		Executor: &stubReducerExecutor{
			result: reducercontract.Result{
				IntentID: intent.IntentID,
				Domain:   intent.Domain,
				Status:   reducercontract.ResultStatusSucceeded,
			},
		},
		WorkSink:    &stubReducerWorkSink{ackErr: errors.New("ack lease update failed")},
		Wait:        func(context.Context, time.Duration) error { return context.Canceled },
		Logger:      logger,
		Instruments: instruments,
	}

	err = service.Run(context.Background())
	if err == nil {
		t.Fatal("Run() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "ack reducer work") {
		t.Fatalf("Run() error = %v, want ack reducer work", err)
	}

	sink := service.WorkSink.(*stubReducerWorkSink)
	if got, want := sink.ackCalls, 1; got != want {
		t.Fatalf("ack calls = %d, want %d", got, want)
	}
	if got, want := sink.failCalls, 0; got != want {
		t.Fatalf("fail calls = %d, want %d", got, want)
	}

	logOutput := logs.String()
	for _, want := range []string{
		`"msg":"reducer ack failed"`,
		`"failure_class":"ack_failure"`,
		`"queue":"reducer"`,
		`"status":"ack_failed"`,
		`"intent_id":"intent-ack"`,
	} {
		if !strings.Contains(logOutput, want) {
			t.Fatalf("logs missing %s in %s", want, logOutput)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	if got := reducerCounterValue(t, rm, "eshu_dp_reducer_executions_total", map[string]string{
		"queue":  "reducer",
		"status": "ack_failed",
		"domain": string(intent.Domain),
	}); got != 1 {
		t.Fatalf("eshu_dp_reducer_executions_total ack_failed value = %d, want 1", got)
	}
}

func TestServiceRunRecordsStaleAckWithoutSuccess(t *testing.T) {
	t.Parallel()

	intent := reducercontract.Intent{
		IntentID:     "intent-stale-ack",
		ScopeID:      "scope-stale-ack",
		GenerationID: "generation-stale-ack",
		Domain:       reducercontract.DomainRepoDependency,
		AvailableAt:  time.Now().UTC(),
	}
	var logs bytes.Buffer
	reader := metric.NewManualReader()
	provider := metric.NewMeterProvider(metric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("reducer-stale-ack"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	sink := &stubReducerWorkSink{ackErr: reducercontract.ErrExecutionClaimRejected}
	service := Service{
		PollInterval: time.Millisecond,
		WorkSource:   &stubReducerWorkSource{intents: []reducercontract.Intent{intent}},
		Executor: &stubReducerExecutor{result: reducercontract.Result{
			IntentID: intent.IntentID,
			Domain:   intent.Domain,
			Status:   reducercontract.ResultStatusSucceeded,
		}},
		WorkSink:    sink,
		Wait:        func(context.Context, time.Duration) error { return context.Canceled },
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
		Instruments: instruments,
	}

	if err := service.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v, want nil for stale ACK", err)
	}
	if sink.ackCalls != 1 || sink.failCalls != 0 {
		t.Fatalf("Ack() calls = %d, Fail() calls = %d, want 1 and 0", sink.ackCalls, sink.failCalls)
	}
	output := logs.String()
	for _, want := range []string{
		`"msg":"reducer ack rejected stale claim"`,
		`"failure_class":"execution_claim_rejected"`,
		`"status":"ack_claim_rejected"`,
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("logs missing %s in %s", want, output)
		}
	}
	if strings.Contains(output, `"msg":"reducer execution succeeded"`) || strings.Contains(output, `"status":"succeeded"`) {
		t.Fatalf("stale ACK logged success: %s", output)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := reducerCounterValue(t, rm, "eshu_dp_reducer_executions_total", map[string]string{
		"queue":  "reducer",
		"status": "ack_claim_rejected",
		"domain": string(intent.Domain),
	}); got != 1 {
		t.Fatalf("reducer executions for rejected ACK = %d, want 1", got)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_reducer_executions_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || len(sum.DataPoints) != 1 {
				t.Fatalf("reducer executions data = %T with %d series, want one rejected-ACK series", m.Data, len(sum.DataPoints))
			}
		}
	}
	if got := reducerHistogramCount(t, rm, "eshu_dp_reducer_run_duration_seconds", map[string]string{
		"domain": string(intent.Domain),
	}); got != 1 {
		t.Fatalf("reducer run duration count = %d, want 1", got)
	}
	if got := reducerHistogramCount(t, rm, "eshu_dp_reducer_queue_wait_seconds", map[string]string{
		"domain": string(intent.Domain),
	}); got != 1 {
		t.Fatalf("reducer queue wait count = %d, want 1", got)
	}
}

// TestServiceRunLogsClassifiedExecutionFailure covers a plain, non-retryable
// self-classified error: it logs at ERROR with its own failure_class. It uses a
// synthetic class on purpose and does not model the expected-wait path, which
// service_expected_wait_test.go covers (#8826).
func TestServiceRunLogsClassifiedExecutionFailure(t *testing.T) {
	t.Parallel()

	intent := reducercontract.Intent{
		IntentID:        "intent-classified-failure",
		ScopeID:         "scope-security-alert",
		GenerationID:    "generation-security-alert",
		SourceSystem:    "security_alert",
		Domain:          reducercontract.DomainSecurityAlertReconciliation,
		Cause:           "provider security alert evidence observed",
		EntityKeys:      []string{"security-alert:github:acme/api"},
		RelatedScopeIDs: []string{"repo://github/acme/api"},
		EnqueuedAt:      time.Date(2026, time.April, 16, 11, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 16, 11, 0, 0, 0, time.UTC),
		Status:          reducercontract.IntentStatusPending,
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	wantErr := classifiedReducerExecutionError{
		message:      "handler failed with a self-classified, non-retryable error",
		failureClass: "test_self_classified_failure",
	}
	service := Service{
		PollInterval: 10 * time.Millisecond,
		WorkSource:   &stubReducerWorkSource{intents: []reducercontract.Intent{intent}},
		Executor:     &stubReducerExecutor{executeErr: wantErr},
		WorkSink:     &stubReducerWorkSink{},
		Wait:         func(context.Context, time.Duration) error { return context.Canceled },
		Logger:       logger,
	}

	if err := service.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}

	logOutput := logs.String()
	if !strings.Contains(logOutput, `"msg":"reducer execution failed"`) {
		t.Fatalf("logs missing reducer failure message in %s", logOutput)
	}
	if !strings.Contains(logOutput, `"failure_class":"test_self_classified_failure"`) {
		t.Fatalf("logs missing self-classified failure in %s", logOutput)
	}
	if strings.Contains(logOutput, `"failure_class":"reducer_failure"`) {
		t.Fatalf("logs used generic reducer failure for self-classified failure: %s", logOutput)
	}
}

func TestServiceRunRecordsReducerQueueWait(t *testing.T) {
	t.Parallel()

	availableAt := time.Now().UTC().Add(-2 * time.Minute)
	intent := reducercontract.Intent{
		IntentID:        "intent-wait",
		ScopeID:         "scope-wait",
		GenerationID:    "generation-wait",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainSemanticEntityMaterialization,
		Cause:           "semantic follow-up",
		EntityKeys:      []string{"semantic:repo-a"},
		RelatedScopeIDs: []string{"scope-wait"},
		EnqueuedAt:      availableAt.Add(-30 * time.Second),
		AvailableAt:     availableAt,
		Status:          reducercontract.IntentStatusPending,
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	metricReader := metric.NewManualReader()
	meterProvider := metric.NewMeterProvider(metric.WithReader(metricReader))
	instruments, err := telemetry.NewInstruments(meterProvider.Meter("reducer-wait"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	service := Service{
		PollInterval: 10 * time.Millisecond,
		WorkSource:   &stubReducerWorkSource{intents: []reducercontract.Intent{intent}},
		Executor: &stubReducerExecutor{
			result: reducercontract.Result{
				IntentID: intent.IntentID,
				Domain:   intent.Domain,
				Status:   reducercontract.ResultStatusSucceeded,
			},
		},
		WorkSink:    &stubReducerWorkSink{},
		Wait:        func(context.Context, time.Duration) error { return context.Canceled },
		Logger:      logger,
		Instruments: instruments,
	}

	if err := service.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}

	logOutput := logs.String()
	for _, want := range []string{
		`"msg":"reducer execution succeeded"`,
		`"queue_wait_seconds":`,
		`"handler_duration_seconds":`,
	} {
		if !strings.Contains(logOutput, want) {
			t.Fatalf("logs missing %s in %s", want, logOutput)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	if got := reducerHistogramCount(t, rm, "eshu_dp_reducer_queue_wait_seconds", map[string]string{
		"domain": string(intent.Domain),
	}); got != 1 {
		t.Fatalf("eshu_dp_reducer_queue_wait_seconds count = %d, want 1", got)
	}
}

func reducerCounterValue(t *testing.T, rm metricdata.ResourceMetrics, metricName string, wantAttrs map[string]string) int64 {
	t.Helper()

	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != metricName {
				continue
			}

			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s data = %T, want metricdata.Sum[int64]", metricName, m.Data)
			}

			for _, dp := range sum.DataPoints {
				if hasAttrs(dp.Attributes.ToSlice(), wantAttrs) {
					return dp.Value
				}
			}
		}
	}

	t.Fatalf("metric %s with attrs %v not found", metricName, wantAttrs)
	return 0
}

func reducerHistogramCount(t *testing.T, rm metricdata.ResourceMetrics, metricName string, wantAttrs map[string]string) uint64 {
	t.Helper()

	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != metricName {
				continue
			}

			histogram, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("metric %s data = %T, want metricdata.Histogram[float64]", metricName, m.Data)
			}

			for _, dp := range histogram.DataPoints {
				if hasAttrs(dp.Attributes.ToSlice(), wantAttrs) {
					return dp.Count
				}
			}
		}
	}

	t.Fatalf("metric %s with attrs %v not found", metricName, wantAttrs)
	return 0
}

func hasAttrs(actual []attribute.KeyValue, want map[string]string) bool {
	if len(actual) != len(want) {
		return false
	}

	for _, attr := range actual {
		if want[string(attr.Key)] != attr.Value.AsString() {
			return false
		}
	}

	return true
}

type classifiedReducerExecutionError struct {
	message      string
	failureClass string
}

func (e classifiedReducerExecutionError) Error() string {
	return e.message
}

func (e classifiedReducerExecutionError) FailureClass() string {
	return e.failureClass
}

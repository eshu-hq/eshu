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

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// outcomeItem builds the batch ack item under test: a succeeded handler result
// carrying sub-timing and sub-signal diagnostics, so the tests below can tell
// whether the recorded outcome preserved or zeroed the handler result.
func outcomeItem() batchAckItem {
	intent := makeTestIntents(1)[0]
	return batchAckItem{
		intent: intent,
		result: reducercontract.Result{
			IntentID:     intent.IntentID,
			Domain:       intent.Domain,
			Status:       reducercontract.ResultStatusSucceeded,
			SubDurations: map[string]float64{"exec": 1.5},
			SubSignals:   map[string]float64{"written_rows": 3},
		},
		duration:  1.5,
		queueWait: 0.25,
		workerID:  3,
	}
}

// TestRecordBatchAckOutcomePreservesResultOnSuccess pins the success path: a
// "succeeded" status records the handler result as-is, so its sub-timing and
// sub-signal diagnostics reach the success log line.
func TestRecordBatchAckOutcomePreservesResultOnSuccess(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	instruments, reader := batchTelemetry(t)
	svc := Service{
		Instruments: instruments,
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
	}

	svc.recordBatchAckOutcome(context.Background(), outcomeItem(), "succeeded", nil)

	counts, _ := batchMetricStatusCounts(t, reader)
	if counts["succeeded"] != 1 {
		t.Fatalf("reducer execution statuses = %v, want one succeeded", counts)
	}
	out := logs.String()
	if !strings.Contains(out, "reducer execution succeeded") {
		t.Errorf("log = %q, want the success line", out)
	}
	if !strings.Contains(out, "sub_duration_exec_seconds") {
		t.Errorf("log = %q, want the preserved handler sub-timing", out)
	}
	if !strings.Contains(out, "sub_signal_written_rows") {
		t.Errorf("log = %q, want the preserved handler sub-signal", out)
	}
}

// TestRecordBatchAckOutcomeZeroesResultOnFailure pins the failure path: any
// non-"succeeded" status records an empty result, so a failed ack never
// carries handler diagnostics that describe work whose commit is unknown.
func TestRecordBatchAckOutcomeZeroesResultOnFailure(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	instruments, reader := batchTelemetry(t)
	svc := Service{
		Instruments: instruments,
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
	}

	svc.recordBatchAckOutcome(context.Background(), outcomeItem(), "ack_failed", errors.New("batch ack unavailable"))

	counts, _ := batchMetricStatusCounts(t, reader)
	if counts["ack_failed"] != 1 {
		t.Fatalf("reducer execution statuses = %v, want one ack_failed", counts)
	}
	out := logs.String()
	if !strings.Contains(out, "reducer ack failed") {
		t.Errorf("log = %q, want the ack-failure line", out)
	}
	if strings.Contains(out, "sub_duration_exec_seconds") {
		t.Errorf("log = %q, want no handler sub-timing on a failed ack", out)
	}
	if strings.Contains(out, "sub_signal_written_rows") {
		t.Errorf("log = %q, want no handler sub-signal on a failed ack", out)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// requeueMetric is the per-reason reducer requeue counter (#11615).
const requeueMetric = "eshu_dp_reducer_requeue_total"

// requeuePoints returns the requeue counter's data points keyed by reason.
func requeuePoints(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	points := map[string]int64{}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != requeueMetric {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data = %T, want Sum[int64]", requeueMetric, m.Data)
			}
			for _, p := range sum.DataPoints {
				for _, attr := range p.Attributes.ToSlice() {
					if string(attr.Key) == telemetry.MetricDimensionReason {
						points[attr.Value.AsString()] += p.Value
					}
				}
			}
		}
	}
	return points
}

func requireRequeuePoints(t *testing.T, got, want map[string]int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s points = %v, want %v", requeueMetric, got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s points = %v, want %v", requeueMetric, got, want)
		}
	}
}

// flaggedFailQueue builds a reducer queue whose fail dead-letter path answers
// the staged post-update outcome: matched, post-status, post-flag.
func flaggedFailQueue(
	t *testing.T,
	db *fakeExecQueryer,
	inst *telemetry.Instruments,
	leasedIntent reducercontract.Intent,
) ReducerQueue {
	t.Helper()
	return ReducerQueue{
		database: db, LeaseOwner: "reducer-1", LeaseDuration: time.Minute,
		MaxAttempts: 3, Now: func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) },
		Instruments: inst,
	}
}

// TestFailReducerWorkQueryReopensFlaggedSafeFailure pins the #11159 Option C
// fail shape: a flagged row failing in a safe class reopens to pending with
// the full reopen reset, while a flagged row failing in an unsafe class
// dead-letters with the flag preserved.
func TestFailReducerWorkQueryReopensFlaggedSafeFailure(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"fail": failReducerWorkQuery,
		"twin": failContainerImageIdentityReducerWorkQuery,
	} {
		for _, want := range []string{
			// The safe-reopen arm returns the row to pending.
			"THEN 'pending'",
			// The unsafe arm dead-letters with the flag preserved.
			"cross_scope_replay_required = CASE",
			// #11184: every attempt_count = 0 writer also resets the baseline.
			"replay_attempt_baseline = CASE",
			// The reopen stamps the closed-vocabulary reason.
			"last_requeue_reason = CASE",
			"'cross_scope_replay'",
			// Both arms strip the one-hop stamp (#11173).
			"payload - '" + supplychaincore.PayloadKeyFanOutOrigin + "'",
			// The unsafe set arrives as a bound array, never a literal list.
			"ANY(",
			// The outcome reports post-update truth to failIntent.
			"post_status",
			"post_flag",
		} {
			if !strings.Contains(query, want) {
				t.Errorf("%s query lacks %q:\n%s", name, want, query)
			}
		}
	}
	if !strings.Contains(failReducerWorkQuery, "$8::text[]") {
		t.Errorf("fail query lacks the $8 unsafe-classes array:\n%s", failReducerWorkQuery)
	}
	if !strings.Contains(failContainerImageIdentityReducerWorkQuery, "$9::text[]") {
		t.Errorf("container twin lacks the $9 unsafe-classes array:\n%s", failContainerImageIdentityReducerWorkQuery)
	}
	if strings.Contains(failReducerWorkQuery, "projection_bug") ||
		strings.Contains(failContainerImageIdentityReducerWorkQuery, "projection_bug") {
		t.Error("fail queries must take the unsafe set as a bound array, never a hardcoded class list")
	}
}

// TestRetryReducerWorkQueryStripsFanoutOriginWhenFlagged pins the #11173
// retry shape: a flagged retry strips the one-hop stamp gated on the
// pre-UPDATE flag while the flag still clears as today.
func TestRetryReducerWorkQueryStripsFanoutOriginWhenFlagged(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"retry": retryReducerWorkQuery,
		"twin":  retryContainerImageIdentityReducerWorkQuery,
	} {
		for _, want := range []string{
			"WHEN cross_scope_replay_required THEN payload - '" + supplychaincore.PayloadKeyFanOutOrigin + "'",
			"ELSE payload END",
			"cross_scope_replay_required = FALSE",
		} {
			if !strings.Contains(query, want) {
				t.Errorf("%s query lacks %q:\n%s", name, want, query)
			}
		}
	}
}

// deadLetterTerminalCause is a non-retryable cause, so Fail takes the
// dead-letter path with a safe triage class.
type deadLetterTerminalCause struct{}

func (deadLetterTerminalCause) Error() string { return "terminal reducer failure" }

// TestReducerFailSafeReopenOutcomeRequeues pins the #11159 failIntent branch:
// a post-update pending outcome (flagged safe fail) counts a
// cross_scope_replay requeue and never a dead letter.
func TestReducerFailSafeReopenOutcomeRequeues(t *testing.T) {
	t.Parallel()

	inst, reader := newDeadLetterInstruments(t)
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{int64(1), "pending", false}}}}}
	queue := flaggedFailQueue(t, db, inst, reducercontract.Intent{IntentID: "intent-1", AttemptCount: 1})
	var logs bytes.Buffer
	queue.Logger = slog.New(slog.NewJSONHandler(&logs, nil))

	if err := queue.Fail(context.Background(), reducercontract.Intent{IntentID: "intent-1", AttemptCount: 1}, deadLetterTerminalCause{}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	requirePoints(t, deadLetterPoints(t, reader), map[string]int64{})
	requireRequeuePoints(t, requeuePoints(t, reader), map[string]int64{string(telemetry.RequeueReasonCrossScopeReplay): 1})
	for _, want := range []string{`"level":"INFO"`, `"work_item_id":"intent-1"`, `"requeue_reason":"cross_scope_replay"`} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("INFO log lacks %s:\n%s", want, logs.String())
		}
	}
}

// TestReducerFailUnsafePreservedOutcomeDeadLetters pins the #11159 failIntent
// branch: a post-update dead_letter outcome with the flag preserved (flagged
// unsafe fail) counts exactly one dead letter and no requeue.
func TestReducerFailUnsafePreservedOutcomeDeadLetters(t *testing.T) {
	t.Parallel()

	inst, reader := newDeadLetterInstruments(t)
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{int64(1), "dead_letter", true}}}}}
	queue := flaggedFailQueue(t, db, inst, reducercontract.Intent{IntentID: "intent-1", AttemptCount: 1})
	var logs bytes.Buffer
	queue.Logger = slog.New(slog.NewJSONHandler(&logs, nil))

	if err := queue.Fail(context.Background(), reducercontract.Intent{IntentID: "intent-1", AttemptCount: 1}, deadLetterTerminalCause{}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	stored, _ := db.queries[0].args[1].(string)
	requirePoints(t, deadLetterPoints(t, reader), map[string]int64{"reducer/" + stored: 1})
	requireRequeuePoints(t, requeuePoints(t, reader), map[string]int64{})
	for _, want := range []string{`"level":"WARN"`, `"work_item_id":"intent-1"`, `"cross_scope_replay_preserved":true`} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("WARN log lacks %s:\n%s", want, logs.String())
		}
	}
}

// TestReducerFailPassesUnsafeReplayClasses pins the #11159 single source:
// the dead-letter UPDATE binds recovery.UnsafeReplayFailureClasses() as its
// trailing array argument, so the SQL unsafe predicate cannot drift from the
// admin replay's set.
func TestReducerFailPassesUnsafeReplayClasses(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	queue := flaggedFailQueue(t, db, nil, reducercontract.Intent{IntentID: "intent-1", AttemptCount: 1})

	if err := queue.Fail(context.Background(), reducercontract.Intent{IntentID: "intent-1", AttemptCount: 1}, errors.New("bad input")); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.queries))
	}
	args := db.queries[0].args
	got, ok := args[len(args)-1].([]string)
	if !ok {
		t.Fatalf("trailing fail arg = %T, want []string", args[len(args)-1])
	}
	want := recovery.UnsafeReplayFailureClasses()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("trailing fail arg = %v, want UnsafeReplayFailureClasses() %v", got, want)
	}
}

// failQueryErrorQueryer fails every outcome query with err, so the fail path
// proves it wraps (not merely formats) the database cause.
type failQueryErrorQueryer struct {
	db.ExecQueryer
	err error
}

func (q failQueryErrorQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return nil, q.err
}

// TestReducerFailOutcomeErrorsWrapCauses pins the fail outcome's error
// contract: a query failure, a scan failure, and an iteration failure each
// surface wrapped (%w), so callers can still errors.Is/As the cause.
func TestReducerFailOutcomeErrorsWrapCauses(t *testing.T) {
	t.Parallel()

	intent := reducercontract.Intent{IntentID: "intent-1", AttemptCount: 1}
	base := flaggedFailQueue(t, &fakeExecQueryer{}, nil, intent)

	t.Run("query", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("outcome query proof")
		queue := base
		queue.database = failQueryErrorQueryer{ExecQueryer: base.database, err: sentinel}
		err := queue.Fail(context.Background(), intent, deadLetterTerminalCause{})
		if !errors.Is(err, sentinel) {
			t.Fatalf("Fail() error = %v, want wrapped %v", err, sentinel)
		}
	})
	t.Run("scan", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{"not-a-count"}}}}}
		queue := base
		queue.database = db
		err := queue.Fail(context.Background(), intent, deadLetterTerminalCause{})
		if err == nil || !strings.Contains(err.Error(), "scan fail outcome") {
			t.Fatalf("Fail() error = %v, want a scan failure", err)
		}
		if errors.Unwrap(err) == nil {
			t.Fatalf("Fail() error = %v, want the scan cause wrapped", err)
		}
	})
	t.Run("rows", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("outcome rows proof")
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{int64(1), "dead_letter", false}}, rowErr: sentinel}}}
		queue := base
		queue.database = db
		err := queue.Fail(context.Background(), intent, deadLetterTerminalCause{})
		if !errors.Is(err, sentinel) {
			t.Fatalf("Fail() error = %v, want wrapped %v", err, sentinel)
		}
	})
}

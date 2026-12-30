// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const baseMissingReindexMetric = "eshu_dp_projector_delta_base_missing_reindex_total"

// reindexQueryFailureDB fails the reindex watermark statement with err and
// serves every other statement from the embedded recorder.
type reindexQueryFailureDB struct {
	recordingExecQueryer
	err error
}

func (d *reindexQueryFailureDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if query == reset.RequestReindexQuery {
		d.queries = append(d.queries, recordedExecCall{query: query, args: append([]any(nil), args...)})
		return nil, d.err
	}
	return d.recordingExecQueryer.QueryContext(ctx, query, args...)
}

// errRows yields no rows and reports err from Err.
type errRows struct{ err error }

func (r *errRows) Next() bool        { return false }
func (r *errRows) Scan(...any) error { return nil }
func (r *errRows) Err() error        { return r.err }
func (r *errRows) Close() error      { return nil }

// storedRows yields n watermark rows.
type storedRows struct{ n, i int }

func (r *storedRows) Next() bool        { r.i++; return r.i <= r.n }
func (r *storedRows) Scan(...any) error { return nil }
func (r *storedRows) Err() error        { return nil }
func (r *storedRows) Close() error      { return nil }

// assertBaseMissingReindexOutcome fails unless the reindex counter holds want
// for outcome and nothing for every other closed outcome when want is zero.
func assertBaseMissingReindexOutcome(t *testing.T, reader sdkmetric.Reader, outcome string, want int64) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	got := sumPoints(t, rm, baseMissingReindexMetric, map[string]string{telemetry.MetricDimensionOutcome: outcome})
	if got != want {
		t.Fatalf("%s{outcome=%q} = %d, want %d", baseMissingReindexMetric, outcome, got, want)
	}
	if total, wantTotal := counterTotal(rm, baseMissingReindexMetric), want; total != wantTotal {
		t.Fatalf("%s total = %d, want %d: a refusal must count exactly one outcome", baseMissingReindexMetric, total, wantTotal)
	}
}

func refuseBaseMissing(t *testing.T, queue ProjectorQueue, scopeID string) error {
	t.Helper()
	work := projector.ScopeGenerationWork{
		WorkItemID:   "work-under-test",
		Scope:        scope.IngestionScope{ScopeID: scopeID},
		Generation:   scope.ScopeGeneration{GenerationID: "gen-d"},
		AttemptCount: 3,
	}
	return queue.RefuseDeltaBaseline(context.Background(), work, projector.DeltaBaselineRefusal{
		Phase: projector.DeltaBaselinePhasePreflight, Outcome: projector.DeltaBaselineRefusedBaseMissing,
		State: projector.DeltaBaselineState{TargetFound: true, IsDelta: true, BaselineCommitSHA: "B"},
	})
}

// TestProjectorQueueDeltaBaseMissingReindexOutcomes pins the operator signal for
// the best-effort watermark statement: every refusal counts exactly one
// closed outcome, and a watermark problem never changes the refusal result.
func TestProjectorQueueDeltaBaseMissingReindexOutcomes(t *testing.T) {
	t.Parallel()
	const gitScope = "git-repository-scope:owner/repo"
	tests := []struct {
		name    string
		scopeID string
		db      func() db.ExecQueryer
		outcome string
	}{
		{
			name:    "query error counts failed",
			scopeID: gitScope,
			db: func() db.ExecQueryer {
				fake := &reindexQueryFailureDB{err: errors.New("permission denied for table repository_reindex_requests")}
				fake.queryRows = []db.Rows{&markRows{work: 1, generation: 1}}
				return fake
			},
			outcome: baseMissingReindexFailed,
		},
		{
			name:    "no watermark stored counts incomplete",
			scopeID: gitScope,
			db: func() db.ExecQueryer {
				return &recordingExecQueryer{queryRows: []db.Rows{&markRows{work: 1, generation: 1}, &storedRows{n: 0}}}
			},
			outcome: baseMissingReindexIncomplete,
		},
		{
			name:    "two watermarks stored counts incomplete",
			scopeID: gitScope,
			db: func() db.ExecQueryer {
				return &recordingExecQueryer{queryRows: []db.Rows{&markRows{work: 1, generation: 1}, &storedRows{n: 2}}}
			},
			outcome: baseMissingReindexIncomplete,
		},
		{
			name:    "rows error counts incomplete",
			scopeID: gitScope,
			db: func() db.ExecQueryer {
				return &recordingExecQueryer{queryRows: []db.Rows{&markRows{work: 1, generation: 1}, &errRows{err: errors.New("connection reset")}}}
			},
			outcome: baseMissingReindexIncomplete,
		},
		{
			name:    "non git scope counts skipped_unsupported_scope",
			scopeID: "scope-7319",
			db: func() db.ExecQueryer {
				return &recordingExecQueryer{queryRows: []db.Rows{&markRows{work: 1, generation: 1}}}
			},
			outcome: baseMissingReindexSkippedUnsupportedScope,
		},
		{
			name:    "one watermark stored counts requested",
			scopeID: gitScope,
			db: func() db.ExecQueryer {
				return &recordingExecQueryer{queryRows: []db.Rows{&markRows{work: 1, generation: 1}, &storedRows{n: 1}}}
			},
			outcome: baseMissingReindexRequested,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			queue := NewProjectorQueue(tt.db(), "projector-1", time.Minute)
			instruments, reader := newEnqueueInstruments(t)
			queue.Instruments = instruments
			err := refuseBaseMissing(t, queue, tt.scopeID)
			if !errors.Is(err, failure.ErrWorkSuperseded) || supersededFailureClass(err) != projector.DeltaBaselineBaseMissingClass {
				t.Fatalf("RefuseDeltaBaseline() = %v, want ErrWorkSuperseded with the base-missing class", err)
			}
			assertBaseMissingReindexOutcome(t, reader, tt.outcome, 1)
		})
	}
}

// TestProjectorQueueDeltaBaseMissingReindexNilInstrumentsIsSafe keeps the counter
// optional: a queue without instruments still refuses and requests the
// watermark.
func TestProjectorQueueDeltaBaseMissingReindexNilInstrumentsIsSafe(t *testing.T) {
	t.Parallel()
	fake := &recordingExecQueryer{queryRows: []db.Rows{&markRows{work: 1, generation: 1}, &storedRows{n: 1}}}
	queue := NewProjectorQueue(fake, "projector-1", time.Minute)
	if err := refuseBaseMissing(t, queue, "git-repository-scope:owner/repo"); !errors.Is(err, failure.ErrWorkSuperseded) {
		t.Fatalf("RefuseDeltaBaseline() = %v, want ErrWorkSuperseded", err)
	}
	if got, want := len(fake.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
}

// sumPoints sums one counter's data points matching want attributes.
// Copied from the content writer outcome tests, which moved with the
// content writer; this projector proof shares the metric-reading helper.
func sumPoints(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]string) int64 {
	t.Helper()
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s data = %T, want Sum[int64]", name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				match := true
				for k, v := range want {
					if got, _ := dp.Attributes.Value(attrKey(k)); got.AsString() != v {
						match = false
					}
				}
				if match {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func attrKey(k string) attribute.Key { return attribute.Key(k) }

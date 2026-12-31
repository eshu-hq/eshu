// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

var (
	deriveDeltaOverlayBaseQuery   = factoverlay.DeriveBaseQuery
	countDeltaOverlayFactBranches = factoverlay.CountFactBranches
	placeholderUsed               = factoverlay.PlaceholderUsed
)

type fakeExecCall struct {
	query string
	args  []any
}

type fakeQueryCall struct {
	query string
	args  []any
}

type fakeExecQueryer struct {
	mu             sync.Mutex
	execs          []fakeExecCall
	execErrors     []error
	execResults    []sql.Result
	queries        []fakeQueryCall
	queryResponses []queueFakeRows
}

func (f *fakeExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, fakeExecCall{query: query, args: args})
	if len(f.execErrors) > 0 {
		err := f.execErrors[0]
		f.execErrors = f.execErrors[1:]
		return nil, err
	}
	if len(f.execResults) > 0 {
		result := f.execResults[0]
		f.execResults = f.execResults[1:]
		return result, nil
	}
	return rowsAffectedResult{rowsAffected: 1}, nil
}

func (f *fakeExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, fakeQueryCall{query: query, args: args})
	if strings.Contains(query, "JOIN fact_work_items AS w ON w.work_item_id = t.work_item_id") {
		return &queueFakeRows{}, nil
	}
	if len(f.queryResponses) == 0 {
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	rows := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	return &rows, nil
}

func (f *fakeExecQueryer) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return fakeExecTx{parent: f}, nil
}

type fakeExecTx struct{ parent *fakeExecQueryer }

func (t fakeExecTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.parent.ExecContext(ctx, query, args...)
}

func (t fakeExecTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.parent.QueryContext(ctx, query, args...)
}

func (fakeExecTx) Commit() error   { return nil }
func (fakeExecTx) Rollback() error { return nil }

type rowsAffectedResult struct{ rowsAffected int64 }

func (r rowsAffectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r rowsAffectedResult) RowsAffected() (int64, error) { return r.rowsAffected, nil }

type queueFakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
}

func (r *queueFakeRows) Next() bool { return r.index < len(r.rows) }

func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := fixtures.PadQueueFakeRow(r.rows[r.index], len(dest))
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want bool", i, row[i])
			}
			*target = value
		case *[]byte:
			value, ok := row[i].([]byte)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []byte", i, row[i])
			}
			*target = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want time.Time", i, row[i])
			}
			*target = value
		case *int:
			value, ok := row[i].(int)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int", i, row[i])
			}
			*target = value
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64", i, row[i])
			}
			*target = value
		case *float64:
			value, ok := row[i].(float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want float64", i, row[i])
			}
			*target = value
		case *[]float64:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *array.Float64Array:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *sql.NullString:
			value, ok := row[i].(sql.NullString)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullString", i, row[i])
			}
			*target = value
		case *sql.NullBool:
			value, ok := row[i].(sql.NullBool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullBool", i, row[i])
			}
			*target = value
		case *sql.NullInt64:
			value, ok := row[i].(sql.NullInt64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullInt64", i, row[i])
			}
			*target = value
		case *sql.NullTime:
			value, ok := row[i].(sql.NullTime)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullTime", i, row[i])
			}
			*target = value
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *queueFakeRows) Err() error   { return r.rowErr }
func (r *queueFakeRows) Close() error { return nil }

func stringSlicesEqual(a, b []string) bool {
	return slices.Equal(a, b)
}

func newEnqueueInstruments(t *testing.T) (*telemetry.Instruments, sdkmetric.Reader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func assertCounterPresentWithLabels(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]string) {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				match := true
				for wantKey, wantVal := range want {
					gotVal, ok := dp.Attributes.Value(attribute.Key(wantKey))
					if !ok || gotVal.AsString() != wantVal {
						match = false
						break
					}
				}
				if match {
					return
				}
			}
		}
	}
	t.Fatalf("counter %q absent or missing labels %v in collected metrics", name, want)
}

func counterTotal(rm metricdata.ResourceMetrics, name string) int64 {
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				total += dp.Value
			}
		}
	}
	return total
}

type stubAWSRuntimeDriftConfigResolver struct {
	anchors      map[string]tfstatebackend.CommitAnchor
	calls        []string
	err          error
	errByBackend map[string]error
}

func (s *stubAWSRuntimeDriftConfigResolver) ResolveConfigCommitForBackend(
	_ context.Context,
	backendKind string,
	locatorHash string,
) (tfstatebackend.CommitAnchor, error) {
	s.calls = append(s.calls, backendKind+":"+locatorHash)
	if err := s.errByBackend[backendKind+":"+locatorHash]; err != nil {
		return tfstatebackend.CommitAnchor{}, err
	}
	if s.err != nil {
		return tfstatebackend.CommitAnchor{}, s.err
	}
	anchor, ok := s.anchors[backendKind+":"+locatorHash]
	if !ok {
		return tfstatebackend.CommitAnchor{}, tfstatebackend.ErrNoConfigRepoOwnsBackend
	}
	return anchor, nil
}

type configStateDriftTriggerHookFake struct {
	log         *[]string
	triggerArgs *[][2]string
	triggerErr  error
}

func (f configStateDriftTriggerHookFake) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	*f.log = append(*f.log, "exec")
	return rowsAffectedResult{rowsAffected: 1}, nil
}

func (f configStateDriftTriggerHookFake) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query == projectorqueue.DeltaBaselineFenceQuery {
		return &queueFakeRows{}, nil
	}
	if query == reducerqueue.TerminalGenerationActiveWaitKeysQuery {
		return &queueFakeRows{}, nil
	}
	if strings.Contains(query, "reducer_waiting_items") {
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	}
	return nil, errors.New("query not expected in this test")
}

func (f configStateDriftTriggerHookFake) Begin(context.Context) (db.Transaction, error) {
	return f, nil
}

func (f configStateDriftTriggerHookFake) Commit() error {
	*f.log = append(*f.log, "commit")
	return nil
}

func (f configStateDriftTriggerHookFake) Rollback() error {
	*f.log = append(*f.log, "rollback")
	return nil
}

func (f configStateDriftTriggerHookFake) TriggerConfigStateDrift(_ context.Context, scopeID, generationID string) error {
	*f.log = append(*f.log, "hook-trigger")
	*f.triggerArgs = append(*f.triggerArgs, [2]string{scopeID, generationID})
	return f.triggerErr
}

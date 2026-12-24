// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awsstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestAWSPaginationCheckpointSchemaSQL(t *testing.T) {
	t.Parallel()

	sql := AWSPaginationCheckpointSchemaSQL()
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS aws_scan_pagination_checkpoints",
		"collector_instance_id TEXT NOT NULL",
		"account_id TEXT NOT NULL",
		"region TEXT NOT NULL",
		"service_kind TEXT NOT NULL",
		"resource_parent TEXT NOT NULL DEFAULT ''",
		"operation TEXT NOT NULL",
		"generation_id TEXT NOT NULL",
		"fencing_token BIGINT NOT NULL",
		"page_token TEXT NOT NULL DEFAULT ''",
		"page_number INTEGER NOT NULL DEFAULT 0",
		"payload JSONB NOT NULL DEFAULT '{}'::jsonb",
		"PRIMARY KEY (collector_instance_id, account_id, region, service_kind, resource_parent, operation)",
		"aws_scan_pagination_checkpoints_scope_idx",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("AWSPaginationCheckpointSchemaSQL() missing %q:\n%s", want, sql)
		}
	}
}

func TestAWSPaginationCheckpointStoreSaveRejectsOlderFence(t *testing.T) {
	t.Parallel()

	database := &awsCheckpointStoreTestDB{execResults: []sql.Result{awsCheckpointRowsResult{rowsAffected: 0}}}
	store := NewAWSPaginationCheckpointStore(database)
	err := store.Save(context.Background(), Checkpoint{
		Key:        testAWSCheckpointKey(),
		PageToken:  "token-1",
		PageNumber: 2,
		UpdatedAt:  time.Date(2026, 5, 13, 12, 0, 0, 0, time.UTC),
	})
	if !errors.Is(err, ErrCheckpointStaleFence) {
		t.Fatalf("Save() error = %v, want ErrCheckpointStaleFence", err)
	}
	if len(database.execs) != 1 {
		t.Fatalf("exec count = %d, want 1", len(database.execs))
	}
	query := database.execs[0].query
	for _, want := range []string{
		"ON CONFLICT (collector_instance_id, account_id, region, service_kind, resource_parent, operation) DO UPDATE",
		"WHERE aws_scan_pagination_checkpoints.fencing_token <= EXCLUDED.fencing_token",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("Save() query missing %q:\n%s", want, query)
		}
	}
}

func TestAWSPaginationCheckpointStoreExpireStaleScopesByGeneration(t *testing.T) {
	t.Parallel()

	database := &awsCheckpointStoreTestDB{execResults: []sql.Result{awsCheckpointRowsResult{rowsAffected: 3}}}
	store := NewAWSPaginationCheckpointStore(database)
	expired, err := store.ExpireStale(context.Background(), testAWSCheckpointScope())
	if err != nil {
		t.Fatalf("ExpireStale() error = %v, want nil", err)
	}
	if expired != 3 {
		t.Fatalf("ExpireStale() = %d, want 3", expired)
	}
	query := database.execs[0].query
	for _, want := range []string{
		"DELETE FROM aws_scan_pagination_checkpoints",
		"collector_instance_id = $1",
		"account_id = $2",
		"region = $3",
		"service_kind = $4",
		"generation_id <> $5",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("ExpireStale() query missing %q:\n%s", want, query)
		}
	}
}

func TestAWSPaginationCheckpointStoreRecordsStableEventKinds(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	database := &awsCheckpointStoreTestDB{
		execResults: []sql.Result{
			awsCheckpointRowsResult{rowsAffected: 1},
			awsCheckpointRowsResult{rowsAffected: 1},
		},
	}
	store := NewAWSPaginationCheckpointStore(database)
	store.Instruments = instruments

	if err := store.Complete(context.Background(), testAWSCheckpointKey()); err != nil {
		t.Fatalf("Complete() error = %v, want nil", err)
	}
	if _, err := store.ExpireStale(context.Background(), testAWSCheckpointScope()); err != nil {
		t.Fatalf("ExpireStale() error = %v, want nil", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	assertAWSCheckpointCounter(t, rm, map[string]string{
		telemetry.MetricDimensionService:   "ecr",
		telemetry.MetricDimensionAccount:   "123456789012",
		telemetry.MetricDimensionRegion:    "us-east-1",
		telemetry.MetricDimensionOperation: "DescribeImages",
		telemetry.MetricDimensionEventKind: "complete",
		telemetry.MetricDimensionResult:    "success",
	})
	assertAWSCheckpointCounter(t, rm, map[string]string{
		telemetry.MetricDimensionService:   "ecr",
		telemetry.MetricDimensionAccount:   "123456789012",
		telemetry.MetricDimensionRegion:    "us-east-1",
		telemetry.MetricDimensionOperation: "all",
		telemetry.MetricDimensionEventKind: "expiry",
		telemetry.MetricDimensionResult:    "success",
	})
}

func TestAWSPaginationCheckpointStoreRecordEventAllowsPartialInstruments(t *testing.T) {
	t.Parallel()

	store := AWSPaginationCheckpointStore{Instruments: &telemetry.Instruments{}}
	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("recordEvent() panic = %v, want nil", recovered)
		}
	}()
	store.recordEvent(context.Background(), testAWSCheckpointScope(), "DescribeImages", "save", "success")
}

func TestAWSPaginationCheckpointStoreLoadHitAndMiss(t *testing.T) {
	t.Parallel()

	t.Run("hit", func(t *testing.T) {
		t.Parallel()

		loc := time.FixedZone("EST", -5*3600)
		updatedAt := time.Date(2026, 5, 13, 7, 30, 0, 0, loc)
		rows := &awsCheckpointTestRows{
			hasRow:     true,
			pageToken:  "next-page-2",
			pageNumber: 2,
			rawPayload: []byte(`{"cursor":"abc"}`),
			updatedAt:  updatedAt,
		}
		database := &awsCheckpointStoreTestDB{queryRows: rows}
		store := NewAWSPaginationCheckpointStore(database)
		key := testAWSCheckpointKey()

		got, found, err := store.Load(context.Background(), key)
		if err != nil {
			t.Fatalf("Load() error = %v, want nil", err)
		}
		if !found {
			t.Fatal("Load() found = false, want true")
		}
		if !rows.closed {
			t.Fatal("Load() did not close rows")
		}
		if got.Key != key {
			t.Fatalf("Load() key = %+v, want %+v", got.Key, key)
		}
		if got.PageToken != "next-page-2" || got.PageNumber != 2 {
			t.Fatalf("Load() page = (%q, %d), want (%q, %d)", got.PageToken, got.PageNumber, "next-page-2", 2)
		}
		if got.Payload["cursor"] != "abc" {
			t.Fatalf("Load() payload = %v, want cursor=abc", got.Payload)
		}
		if got.UpdatedAt.Location() != time.UTC || !got.UpdatedAt.Equal(updatedAt) {
			t.Fatalf("Load() updatedAt = %v (%v), want UTC %v", got.UpdatedAt, got.UpdatedAt.Location(), updatedAt.UTC())
		}
	})

	t.Run("miss", func(t *testing.T) {
		t.Parallel()

		rows := &awsCheckpointTestRows{hasRow: false}
		database := &awsCheckpointStoreTestDB{queryRows: rows}
		store := NewAWSPaginationCheckpointStore(database)

		got, found, err := store.Load(context.Background(), testAWSCheckpointKey())
		if err != nil {
			t.Fatalf("Load() error = %v, want nil", err)
		}
		if found {
			t.Fatalf("Load() found = true (%+v), want false", got)
		}
		if !rows.closed {
			t.Fatal("Load() did not close rows")
		}
	})
}

func TestAWSPaginationCheckpointStoreLoadErrors(t *testing.T) {
	t.Parallel()

	queryErr := errors.New("query boom")
	emptyRowsErr := errors.New("rows iteration boom")
	scanErr := errors.New("scan boom")
	postScanRowsErr := errors.New("post-scan rows boom")

	cases := []struct {
		name           string
		store          func() (AWSPaginationCheckpointStore, *awsCheckpointTestRows)
		key            func() CheckpointKey
		wantSentinel   error
		wantJSONSyntax bool
		wantRowsClosed bool
	}{
		{
			name: "nil_database",
			store: func() (AWSPaginationCheckpointStore, *awsCheckpointTestRows) {
				return NewAWSPaginationCheckpointStore(nil), nil
			},
			key: testAWSCheckpointKey,
		},
		{
			name: "invalid_key",
			store: func() (AWSPaginationCheckpointStore, *awsCheckpointTestRows) {
				return NewAWSPaginationCheckpointStore(&awsCheckpointStoreTestDB{}), nil
			},
			key: func() CheckpointKey {
				key := testAWSCheckpointKey()
				key.Operation = ""
				return key
			},
		},
		{
			name: "query_error",
			store: func() (AWSPaginationCheckpointStore, *awsCheckpointTestRows) {
				return NewAWSPaginationCheckpointStore(&awsCheckpointStoreTestDB{queryErr: queryErr}), nil
			},
			key:          testAWSCheckpointKey,
			wantSentinel: queryErr,
		},
		{
			name: "empty_rows_error",
			store: func() (AWSPaginationCheckpointStore, *awsCheckpointTestRows) {
				rows := &awsCheckpointTestRows{hasRow: false, rowsErr: emptyRowsErr}
				return NewAWSPaginationCheckpointStore(&awsCheckpointStoreTestDB{queryRows: rows}), rows
			},
			key:            testAWSCheckpointKey,
			wantSentinel:   emptyRowsErr,
			wantRowsClosed: true,
		},
		{
			name: "scan_error",
			store: func() (AWSPaginationCheckpointStore, *awsCheckpointTestRows) {
				rows := &awsCheckpointTestRows{hasRow: true, scanErr: scanErr}
				return NewAWSPaginationCheckpointStore(&awsCheckpointStoreTestDB{queryRows: rows}), rows
			},
			key:            testAWSCheckpointKey,
			wantSentinel:   scanErr,
			wantRowsClosed: true,
		},
		{
			name: "post_scan_rows_error",
			store: func() (AWSPaginationCheckpointStore, *awsCheckpointTestRows) {
				rows := &awsCheckpointTestRows{
					hasRow:     true,
					pageToken:  "tok-1",
					pageNumber: 1,
					rawPayload: []byte(`{}`),
					updatedAt:  time.Date(2026, 5, 13, 12, 0, 0, 0, time.UTC),
					rowsErr:    postScanRowsErr,
				}
				return NewAWSPaginationCheckpointStore(&awsCheckpointStoreTestDB{queryRows: rows}), rows
			},
			key:            testAWSCheckpointKey,
			wantSentinel:   postScanRowsErr,
			wantRowsClosed: true,
		},
		{
			name: "invalid_payload_json",
			store: func() (AWSPaginationCheckpointStore, *awsCheckpointTestRows) {
				rows := &awsCheckpointTestRows{
					hasRow:     true,
					pageToken:  "tok-1",
					pageNumber: 1,
					rawPayload: []byte(`{invalid`),
					updatedAt:  time.Date(2026, 5, 13, 12, 0, 0, 0, time.UTC),
				}
				return NewAWSPaginationCheckpointStore(&awsCheckpointStoreTestDB{queryRows: rows}), rows
			},
			key:            testAWSCheckpointKey,
			wantJSONSyntax: true,
			wantRowsClosed: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			store, rows := tc.store()
			got, found, err := store.Load(context.Background(), tc.key())
			if err == nil {
				t.Fatalf("Load() error = nil, want non-nil (got=%+v, found=%v)", got, found)
			}
			if found {
				t.Fatalf("Load() found = true, want false (err=%v)", err)
			}
			if tc.wantSentinel != nil && !errors.Is(err, tc.wantSentinel) {
				t.Fatalf("Load() error = %v, want errors.Is %v", err, tc.wantSentinel)
			}
			if tc.wantJSONSyntax {
				var syntaxErr *json.SyntaxError
				if !errors.As(err, &syntaxErr) {
					t.Fatalf("Load() error = %v, want *json.SyntaxError", err)
				}
			}
			if tc.wantRowsClosed && (rows == nil || !rows.closed) {
				t.Fatal("Load() did not close rows")
			}
		})
	}
}

func testAWSCheckpointKey() CheckpointKey {
	return CheckpointKey{
		Scope: CheckpointScope{
			CollectorInstanceID: "aws-prod",
			AccountID:           "123456789012",
			Region:              "us-east-1",
			ServiceKind:         "ecr",
			GenerationID:        "generation-1",
			FencingToken:        4,
		},
		ResourceParent: "arn:aws:ecr:us-east-1:123456789012:repository/team/api",
		Operation:      "DescribeImages",
	}
}

func testAWSCheckpointScope() CheckpointScope {
	return testAWSCheckpointKey().Scope
}

type awsCheckpointStoreTestDB struct {
	execs       []awsCheckpointExec
	execResults []sql.Result
	queryRows   db.Rows
	queryErr    error
}

func (database *awsCheckpointStoreTestDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	database.execs = append(database.execs, awsCheckpointExec{query: query, args: args})
	if len(database.execResults) == 0 {
		return awsCheckpointRowsResult{rowsAffected: 1}, nil
	}
	result := database.execResults[0]
	database.execResults = database.execResults[1:]
	return result, nil
}

func (database *awsCheckpointStoreTestDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if database.queryErr != nil {
		return nil, database.queryErr
	}
	if database.queryRows != nil {
		return database.queryRows, nil
	}
	return nil, errors.New("unexpected QueryContext")
}

type awsCheckpointTestRows struct {
	hasRow     bool
	nextCalls  int
	pageToken  string
	pageNumber int
	rawPayload []byte
	updatedAt  time.Time
	scanErr    error
	rowsErr    error
	closed     bool
}

func (r *awsCheckpointTestRows) Next() bool {
	r.nextCalls++
	return r.hasRow && r.nextCalls == 1
}

func (r *awsCheckpointTestRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if len(dest) != 4 {
		return fmt.Errorf("unexpected scan destination count: %d", len(dest))
	}
	pageToken, ok := dest[0].(*string)
	if !ok {
		return fmt.Errorf("dest[0] type = %T, want *string", dest[0])
	}
	pageNumber, ok := dest[1].(*int)
	if !ok {
		return fmt.Errorf("dest[1] type = %T, want *int", dest[1])
	}
	rawPayload, ok := dest[2].(*[]byte)
	if !ok {
		return fmt.Errorf("dest[2] type = %T, want *[]byte", dest[2])
	}
	updatedAt, ok := dest[3].(*time.Time)
	if !ok {
		return fmt.Errorf("dest[3] type = %T, want *time.Time", dest[3])
	}
	*pageToken = r.pageToken
	*pageNumber = r.pageNumber
	*rawPayload = r.rawPayload
	*updatedAt = r.updatedAt
	return nil
}

func (r *awsCheckpointTestRows) Err() error {
	return r.rowsErr
}

func (r *awsCheckpointTestRows) Close() error {
	r.closed = true
	return nil
}

type awsCheckpointExec struct {
	query string
	args  []any
}

type awsCheckpointRowsResult struct {
	rowsAffected int64
}

func (r awsCheckpointRowsResult) LastInsertId() (int64, error) { return 0, nil }
func (r awsCheckpointRowsResult) RowsAffected() (int64, error) { return r.rowsAffected, nil }

func assertAWSCheckpointCounter(
	t *testing.T,
	rm metricdata.ResourceMetrics,
	wantAttrs map[string]string,
) {
	t.Helper()

	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metricRecord := range scopeMetrics.Metrics {
			if metricRecord.Name != "eshu_dp_aws_pagination_checkpoint_events_total" {
				continue
			}
			sum, ok := metricRecord.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want metricdata.Sum[int64]", metricRecord.Data)
			}
			for _, dp := range sum.DataPoints {
				if awsCheckpointAttrsMatch(dp.Attributes.ToSlice(), wantAttrs) && dp.Value == 1 {
					return
				}
			}
		}
	}
	t.Fatalf("checkpoint counter with attrs %v not found", wantAttrs)
}

func awsCheckpointAttrsMatch(actual []attribute.KeyValue, want map[string]string) bool {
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

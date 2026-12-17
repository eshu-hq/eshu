// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// conflict11081StubDB fails every claim statement with the given Postgres
// error, proving the counter/log path without a live wedge.
type conflict11081StubDB struct{ err error }

func (s conflict11081StubDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, s.err
}

func (s conflict11081StubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, s.err
}

// rowsErr11081Rows is an empty result whose iteration ends in err, proving
// the rows.Err deferral branch of a claim.
type rowsErr11081Rows struct{ err error }

func (r rowsErr11081Rows) Next() bool        { return false }
func (r rowsErr11081Rows) Scan(...any) error { return r.err }
func (r rowsErr11081Rows) Err() error        { return r.err }
func (r rowsErr11081Rows) Close() error      { return nil }

// rowsErr11081StubDB returns a fresh rowsErr11081Rows per query.
type rowsErr11081StubDB struct{ err error }

func (s rowsErr11081StubDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return rowsErr11081Rows(s), nil
}

func (s rowsErr11081StubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, s.err
}

// liveLeaseConflictCounterSum collects the #11081 conflict counter total for
// one claim_mode/constraint label pair from a manual reader.
func liveLeaseConflictCounterSum(
	t *testing.T,
	ctx context.Context,
	reader *sdkmetric.ManualReader,
	claimMode, constraint string,
) int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var total int64
	for _, scope := range collected.ScopeMetrics {
		for _, metric := range scope.Metrics {
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok || metric.Name != "eshu_dp_reducer_claim_live_lease_conflicts_total" {
				continue
			}
			for _, dp := range sum.DataPoints {
				mode, _ := dp.Attributes.Value("claim_mode")
				cstr, _ := dp.Attributes.Value("constraint")
				if mode.AsString() == claimMode && cstr.AsString() == constraint {
					total += dp.Value
				}
			}
		}
	}
	return total
}

// TestReducerQueue11081LiveLeaseConflictIsObserved is the #11081 AC2
// regression: a claim deferred by the main live-lease unique constraint
// (fact_work_items_reducer_live_lease_uniq) must count the conflict counter
// (with closed claim_mode/constraint labels) and log one Warn line. Since
// #12918 PR 1 Claim delegates to ClaimBatch (claim_mode=batch), and since
// #12918 PR 2 the retired mirror constraint is no longer classified as a
// live-lease conflict and surfaces as an error.
func TestReducerQueue11081LiveLeaseConflictIsObserved(t *testing.T) {
	ctx := context.Background()
	mainErr := &pgconn.PgError{Code: "23505", ConstraintName: reducerLiveLeaseUniqueConstraint}

	for _, tc := range []struct {
		name      string
		claimMode string
		claim     func(q ReducerQueue) error
	}{
		{"batch", "batch", func(q ReducerQueue) error {
			_, err := q.ClaimBatch(ctx, 8)
			return err
		}},
		{"single", "batch", func(q ReducerQueue) error {
			_, _, err := q.Claim(ctx)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			instruments, err := telemetry.NewInstruments(
				sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("live-lease-conflict-proof"))
			require.NoError(t, err)
			require.NotNil(t, instruments.ReducerClaimLiveLeaseConflicts,
				"ReducerClaimLiveLeaseConflicts counter should be registered")
			var logs bytes.Buffer
			queue := ReducerQueue{
				database:      conflict11081StubDB{err: mainErr},
				LeaseOwner:    "conflict-proof-owner",
				LeaseDuration: time.Minute,
				Instruments:   instruments,
				Logger:        slog.New(slog.NewJSONHandler(&logs, nil)),
			}
			if err := tc.claim(queue); err != nil {
				t.Fatalf("deferred claim err = %v, want nil deferral", err)
			}
			if got := liveLeaseConflictCounterSum(t, ctx, reader, tc.claimMode, "main"); got != 1 {
				t.Fatalf("conflict counter = %d, want 1", got)
			}
			if !strings.Contains(logs.String(), "reducer claim deferred by live lease conflict") {
				t.Fatalf("missing defer Warn line, got: %q", logs.String())
			}
		})
	}

	t.Run("retired mirror constraint is not deferred", func(t *testing.T) {
		mirrorErr := &pgconn.PgError{Code: "23505", ConstraintName: "fact_work_item_leases_live_lease_uniq"}
		queue := ReducerQueue{
			database:      conflict11081StubDB{err: mirrorErr},
			LeaseOwner:    "conflict-proof-owner",
			LeaseDuration: time.Minute,
		}
		_, err := queue.ClaimBatch(ctx, 8)
		require.ErrorIs(t, err, mirrorErr)
	})
}

// TestReducerQueue11081RowsErrConflictIsObserved covers a live-lease conflict
// surfacing through rows.Err after a clean query start on the main-table fence
// (constraint=main). The batch claim must defer to empty with a nil error,
// count once, and log once.
func TestReducerQueue11081RowsErrConflictIsObserved(t *testing.T) {
	ctx := context.Background()
	mainErr := &pgconn.PgError{
		Code:           "23505",
		ConstraintName: reducerLiveLeaseUniqueConstraint,
	}
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("rows-err-conflict-proof"))
	require.NoError(t, err)
	var logs bytes.Buffer
	queue := ReducerQueue{
		database:      rowsErr11081StubDB{err: mainErr},
		LeaseOwner:    "rows-err-proof-owner",
		LeaseDuration: time.Minute,
		Instruments:   instruments,
		Logger:        slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	intents, err := queue.ClaimBatch(ctx, 8)
	require.NoError(t, err, "rows.Err conflict must defer, not fail")
	require.Empty(t, intents)
	if got := liveLeaseConflictCounterSum(t, ctx, reader, "batch", "main"); got != 1 {
		t.Fatalf("conflict counter (batch, main) = %d, want 1", got)
	}
	if !strings.Contains(logs.String(), "reducer claim deferred by live lease conflict") {
		t.Fatalf("missing defer Warn line, got: %q", logs.String())
	}
}

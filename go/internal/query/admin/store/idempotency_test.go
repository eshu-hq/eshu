// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type scriptedIdempotencyRows struct {
	data [][]any
	idx  int
}

func (r *scriptedIdempotencyRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *scriptedIdempotencyRows) Scan(dest ...any) error {
	row := r.data[r.idx-1]
	for i, target := range dest {
		switch ptr := target.(type) {
		case *string:
			*ptr = row[i].(string)
		case *int:
			*ptr = row[i].(int)
		case *int64:
			*ptr = row[i].(int64)
		case *[]byte:
			*ptr = row[i].([]byte)
		case *time.Time:
			*ptr = row[i].(time.Time)
		default:
			return errors.New("unsupported scan target")
		}
	}
	return nil
}

func (*scriptedIdempotencyRows) Err() error   { return nil }
func (*scriptedIdempotencyRows) Close() error { return nil }

// scriptedExecQueryer serves canned query results in order and records query and exec calls.
type scriptedExecQueryer struct {
	queries   []*scriptedIdempotencyRows
	querySQLs []string
	queryArgs [][]any
	queryIdx  int
	execQuery string
	execArgs  []any
}

func (s *scriptedExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	s.querySQLs = append(s.querySQLs, query)
	s.queryArgs = append(s.queryArgs, args)
	if s.queryIdx >= len(s.queries) {
		return &scriptedIdempotencyRows{}, nil
	}
	rows := s.queries[s.queryIdx]
	s.queryIdx++
	return rows, nil
}

func (s *scriptedExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	s.execQuery = query
	s.execArgs = args
	return sqlResultStub{}, nil
}

type sqlResultStub struct{}

func (sqlResultStub) LastInsertId() (int64, error) { return 0, nil }
func (sqlResultStub) RowsAffected() (int64, error) { return 1, nil }

type zeroRowsResultStub struct{}

func (zeroRowsResultStub) LastInsertId() (int64, error) { return 0, nil }
func (zeroRowsResultStub) RowsAffected() (int64, error) { return 0, nil }

type zeroRowsExecQueryer struct {
	scriptedExecQueryer
}

func (z *zeroRowsExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	z.execQuery = query
	z.execArgs = args
	return zeroRowsResultStub{}, nil
}

func TestClaimReplayIdempotencyWinsOnInsert(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	database := &scriptedExecQueryer{queries: []*scriptedIdempotencyRows{
		{data: [][]any{{now}}}, // INSERT ... RETURNING created_at → claimed
	}}
	store := &postgresStore{database: database, now: func() time.Time { return now }}

	claim, err := store.ClaimReplayIdempotency(context.Background(), "k1", "fp", now, time.Hour)
	if err != nil {
		t.Fatalf("ClaimReplayIdempotency() error = %v", err)
	}
	if !claim.Claimed || claim.Reclaimed || !claim.ClaimedAt.Equal(now) {
		t.Fatalf("expected fresh Claimed=true with ClaimedAt=%v, got %+v", now, claim)
	}
}

func TestClaimReplayIdempotencyReturnsPriorOnConflict(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	database := &scriptedExecQueryer{queries: []*scriptedIdempotencyRows{
		{data: nil}, // INSERT conflicted → no row
		{data: [][]any{{"fp", admin.ReplayRequestStatusCompleted, 2, []byte(`["a","b"]`), now.Add(-2 * time.Hour)}}},
	}}
	store := &postgresStore{database: database, now: func() time.Time { return now }}

	claim, err := store.ClaimReplayIdempotency(context.Background(), "k1", "fp", now, time.Hour)
	if err != nil {
		t.Fatalf("ClaimReplayIdempotency() error = %v", err)
	}
	if claim.Claimed {
		t.Fatalf("expected Claimed=false on conflict, got %+v", claim)
	}
	if claim.Status != admin.ReplayRequestStatusCompleted || claim.Fingerprint != "fp" || claim.ReplayedCount != 2 {
		t.Fatalf("prior outcome not returned: %+v", claim)
	}
	if len(claim.WorkItemIDs) != 2 || claim.WorkItemIDs[0] != "a" {
		t.Fatalf("prior work item ids not decoded: %+v", claim.WorkItemIDs)
	}
}

func TestClaimReplayIdempotencyReclaimsStaleSameFingerprint(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	staleAt := now.Add(-2 * time.Hour)
	database := &scriptedExecQueryer{queries: []*scriptedIdempotencyRows{
		{data: nil}, // INSERT conflicted
		{data: [][]any{{"fp", admin.ReplayRequestStatusInProgress, 0, []byte(`[]`), staleAt}}}, // SELECT existing stale
		{data: [][]any{{now}}}, // CAS reclaim UPDATE ... RETURNING created_at
	}}
	store := &postgresStore{database: database, now: func() time.Time { return now }}

	claim, err := store.ClaimReplayIdempotency(context.Background(), "k1", "fp", now, time.Hour)
	if err != nil {
		t.Fatalf("ClaimReplayIdempotency() error = %v", err)
	}
	if !claim.Claimed || !claim.Reclaimed || !claim.ClaimedAt.Equal(now) {
		t.Fatalf("expected reclaimed claim with ClaimedAt=%v, got %+v", now, claim)
	}
	if len(database.querySQLs) != 3 || !strings.Contains(database.querySQLs[2], "UPDATE admin_replay_requests") {
		t.Fatalf("expected CAS reclaim UPDATE as 3rd query, got %v", database.querySQLs)
	}
	if !strings.Contains(database.querySQLs[2], "reason_code = ''") || !strings.Contains(database.querySQLs[2], "created_at < $3") {
		t.Fatalf("CAS reclaim query missing expected clauses: %s", database.querySQLs[2])
	}
}

func TestClaimReplayIdempotencyDoesNotReclaimFreshOrDifferentFingerprintOrDisabled(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	cases := []struct {
		name        string
		existingFP  string
		existingAt  time.Time
		expiry      time.Duration
		wantQueries int
	}{
		{
			name:        "fresh in_progress row",
			existingFP:  "fp",
			existingAt:  now.Add(-30 * time.Minute),
			expiry:      time.Hour,
			wantQueries: 2,
		},
		{
			name:        "stale different fingerprint",
			existingFP:  "other-fp",
			existingAt:  now.Add(-2 * time.Hour),
			expiry:      time.Hour,
			wantQueries: 2,
		},
		{
			name:        "stale same fingerprint with reclaim disabled",
			existingFP:  "fp",
			existingAt:  now.Add(-2 * time.Hour),
			expiry:      0,
			wantQueries: 2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			database := &scriptedExecQueryer{queries: []*scriptedIdempotencyRows{
				{data: nil},
				{data: [][]any{{tc.existingFP, admin.ReplayRequestStatusInProgress, 0, []byte(`[]`), tc.existingAt}}},
			}}
			store := &postgresStore{database: database, now: func() time.Time { return now }}
			claim, err := store.ClaimReplayIdempotency(context.Background(), "k1", "fp", now, tc.expiry)
			if err != nil {
				t.Fatalf("ClaimReplayIdempotency() error = %v", err)
			}
			if claim.Claimed || claim.Reclaimed {
				t.Fatalf("expected Claimed=false, Reclaimed=false, got %+v", claim)
			}
			if len(database.querySQLs) != tc.wantQueries {
				t.Fatalf("query count = %d, want %d (must not issue CAS reclaim UPDATE)", len(database.querySQLs), tc.wantQueries)
			}
		})
	}
}

func TestClaimReplayIdempotencyLostCASRaceReReadsRow(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	staleAt := now.Add(-2 * time.Hour)
	database := &scriptedExecQueryer{queries: []*scriptedIdempotencyRows{
		{data: nil},
		{data: [][]any{{"fp", admin.ReplayRequestStatusInProgress, 0, []byte(`[]`), staleAt}}},
		{data: nil}, // CAS UPDATE matched 0 rows (another reclaimer won)
		{data: [][]any{{"fp", admin.ReplayRequestStatusInProgress, 0, []byte(`[]`), now}}}, // re-read fresh row
	}}
	store := &postgresStore{database: database, now: func() time.Time { return now }}

	claim, err := store.ClaimReplayIdempotency(context.Background(), "k1", "fp", now, time.Hour)
	if err != nil {
		t.Fatalf("ClaimReplayIdempotency() error = %v", err)
	}
	if claim.Claimed || claim.Reclaimed || claim.Status != admin.ReplayRequestStatusInProgress || !claim.ClaimedAt.Equal(now) {
		t.Fatalf("expected non-claimed fresh in_progress after lost CAS race, got %+v", claim)
	}
	if len(database.querySQLs) != 4 {
		t.Fatalf("query count = %d, want 4 (insert, select, cas update, re-select)", len(database.querySQLs))
	}
}

func TestClaimReplayIdempotencyUpdatesStrandedGauge(t *testing.T) {
	ctx := context.Background()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(ctx) })
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	now := time.Unix(1700000000, 0).UTC()
	database := &scriptedExecQueryer{queries: []*scriptedIdempotencyRows{
		{data: [][]any{{now}}},      // INSERT win
		{data: [][]any{{int64(3)}}}, // SELECT COUNT(*) stranded
	}}
	store := &postgresStore{database: database, instruments: inst, now: func() time.Time { return now }}

	if _, err := store.ClaimReplayIdempotency(ctx, "k1", "fp", now, time.Hour); err != nil {
		t.Fatalf("ClaimReplayIdempotency() error = %v", err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var found bool
	var got int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_admin_replay_ledger_stranded_in_progress" {
				if g, ok := m.Data.(metricdata.Gauge[int64]); ok && len(g.DataPoints) > 0 {
					found = true
					got = g.DataPoints[0].Value
				}
			}
		}
	}
	if !found || got != 3 {
		t.Fatalf("stranded gauge found=%v value=%d, want true and 3", found, got)
	}
}

func TestCompleteReplayIdempotencyEncodesIDsAndFencesCreatedAt(t *testing.T) {
	claimedAt := time.Unix(1700000000, 0).UTC()
	completedAt := claimedAt.Add(time.Second)
	database := &scriptedExecQueryer{}
	store := &postgresStore{database: database, now: func() time.Time { return completedAt }}

	if err := store.CompleteReplayIdempotency(context.Background(), "k1", claimedAt, 2, []string{"a", "b"}, completedAt); err != nil {
		t.Fatalf("CompleteReplayIdempotency() error = %v", err)
	}
	if !strings.Contains(database.execQuery, "WHERE idempotency_key = $1") ||
		!strings.Contains(database.execQuery, "AND status = $6") ||
		!strings.Contains(database.execQuery, "AND created_at = $7") {
		t.Fatalf("update must fence on key, in_progress status, and created_at: %s", database.execQuery)
	}
	if len(database.execArgs) != 7 {
		t.Fatalf("expected 7 args, got %d: %v", len(database.execArgs), database.execArgs)
	}
	encoded, ok := database.execArgs[3].([]byte)
	if !ok || string(encoded) != `["a","b"]` {
		t.Fatalf("work_item_ids arg = %v, want JSON [\"a\",\"b\"]", database.execArgs[3])
	}
	if database.execArgs[5] != admin.ReplayRequestStatusInProgress {
		t.Fatalf("guard arg = %v, want in_progress", database.execArgs[5])
	}
	if gotClaimedAt, ok := database.execArgs[6].(time.Time); !ok || !gotClaimedAt.Equal(claimedAt) {
		t.Fatalf("claimedAt fence arg = %v, want %v", database.execArgs[6], claimedAt)
	}
}

func TestCompleteReplayIdempotencyErrorsWhenClaimLostZeroRows(t *testing.T) {
	database := &zeroRowsExecQueryer{}
	store := &postgresStore{database: database, now: func() time.Time { return time.Unix(0, 0).UTC() }}

	err := store.CompleteReplayIdempotency(context.Background(), "k1", time.Unix(100, 0).UTC(), 1, []string{"a"}, time.Unix(200, 0).UTC())
	if !errors.Is(err, admin.ErrReplayIdempotencyClaimLost) {
		t.Fatalf("CompleteReplayIdempotency() error = %v, want ErrReplayIdempotencyClaimLost", err)
	}
}

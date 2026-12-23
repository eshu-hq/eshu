// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

// fakeRows is a scripted db.Rows queue for the claim store unit tests.
type fakeRows struct {
	rows [][]any
	idx  int
	err  error
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

var errFakeScanArity = errors.New("scan arity mismatch")

func (r *fakeRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	if len(dest) != len(row) {
		return errFakeScanArity
	}
	for i, d := range dest {
		switch p := d.(type) {
		case *string:
			*p, _ = row[i].(string)
		case *int:
			*p, _ = row[i].(int)
		case *int64:
			*p, _ = row[i].(int64)
		case *bool:
			*p, _ = row[i].(bool)
		case *time.Time:
			*p, _ = row[i].(time.Time)
		case *sql.NullString:
			if row[i] == nil {
				*p = sql.NullString{}
			} else {
				*p = sql.NullString{String: row[i].(string), Valid: true}
			}
		case *sql.NullTime:
			if row[i] == nil {
				*p = sql.NullTime{}
			} else {
				*p = sql.NullTime{Time: row[i].(time.Time), Valid: true}
			}
		default:
			return errors.New("unsupported scan type")
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return r.err }
func (r *fakeRows) Close() error { return nil }

// fakeResult is a scripted sql.Result for ExecContext statements.
type fakeResult struct {
	affected int64
	err      error
}

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return r.affected, r.err }

// fakeDB answers QueryContext from a scripted queue and records queries and args.
type fakeDB struct {
	results     [][][]any
	queryErr    error
	queryErrs   []error
	rowsErr     error
	rowsErrs    []error
	queries     []string
	args        [][]any
	execRows    []int64
	execRowsErr error
	execErrs    []error
	execQueries []string
	execArgs    [][]any
}

func (f *fakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	if len(f.queryErrs) > 0 {
		err := f.queryErrs[0]
		f.queryErrs = f.queryErrs[1:]
		if err != nil {
			return nil, err
		}
	} else if f.queryErr != nil {
		return nil, f.queryErr
	}
	rErr := f.rowsErr
	if len(f.rowsErrs) > 0 {
		rErr = f.rowsErrs[0]
		f.rowsErrs = f.rowsErrs[1:]
	}
	if len(f.results) == 0 {
		return &fakeRows{err: rErr}, nil
	}
	rows := f.results[0]
	f.results = f.results[1:]
	return &fakeRows{rows: rows, err: rErr}, nil
}

func (f *fakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execQueries = append(f.execQueries, query)
	f.execArgs = append(f.execArgs, args)
	if len(f.execErrs) > 0 {
		err := f.execErrs[0]
		f.execErrs = f.execErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	if len(f.execRows) == 0 {
		return fakeResult{affected: 0, err: f.execRowsErr}, nil
	}
	affected := f.execRows[0]
	f.execRows = f.execRows[1:]
	return fakeResult{affected: affected, err: f.execRowsErr}, nil
}

func claimRow(now time.Time) []any {
	return []any{
		"rr_1", "repo-1", "scope-1", "running", "fenced", 0, "owner-a", int64(3),
		now.Add(5 * time.Minute), 2, now.Add(-time.Hour), nil, "plan-a",
		"/repo/one", `["scope-1"]`, now.Add(-time.Minute), now.Add(-2 * time.Hour), false, nil,
	}
}

func TestClaimNextScansClaimedRow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	fake := &fakeDB{results: [][][]any{{claimRow(now)}}}
	rec, err := retirement.NewStore(fake).ClaimNext(context.Background(), "owner-a", 5*time.Minute)
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if rec == nil || rec.RetirementID != "rr_1" || rec.LeaseEpoch != 3 || rec.TookOver {
		t.Fatalf("record = %+v, want rr_1 epoch 3 no takeover", rec)
	}
	if rec.GraphRepoRoot != "/repo/one" || len(rec.GraphScopeIDs) != 1 || rec.GraphScopeIDs[0] != "scope-1" {
		t.Fatalf("graph keys = %q %v", rec.GraphRepoRoot, rec.GraphScopeIDs)
	}
	if !strings.Contains(fake.queries[0], "FOR UPDATE SKIP LOCKED") ||
		!strings.Contains(fake.queries[0], "fenced_at IS NOT NULL") ||
		!strings.Contains(fake.queries[0], "state IN ('pending', 'running', 'blocked', 'repairing_graph')") {
		t.Fatalf("claim SQL missing due/fenced/partial-index predicates:\n%s", fake.queries[0])
	}
}

func TestClaimNextEmptyAndValidation(t *testing.T) {
	t.Parallel()
	fake := &fakeDB{}
	rec, err := retirement.NewStore(fake).ClaimNext(context.Background(), "owner-a", time.Minute)
	if err != nil || rec != nil {
		t.Fatalf("empty claim = %v, %v; want nil, nil", rec, err)
	}
	if _, err := retirement.NewStore(fake).ClaimNext(context.Background(), " ", time.Minute); err == nil {
		t.Fatal("empty owner accepted")
	}
	if _, err := retirement.NewStore(fake).ClaimNext(context.Background(), "owner-a", 0); err == nil {
		t.Fatal("zero TTL accepted")
	}
}

func TestHeartbeatLeaseLost(t *testing.T) {
	t.Parallel()
	fake := &fakeDB{results: [][][]any{nil}}
	_, err := retirement.NewStore(fake).Heartbeat(context.Background(), "rr_1", "owner-a", 3, time.Minute)
	if !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("err = %v, want ErrLeaseLost", err)
	}
}

func TestCompareAndSetPlanHashDistinguishesMismatchFromLeaseLost(t *testing.T) {
	t.Parallel()
	// CAS matches 0 rows but the lease probe finds the row: mismatch.
	fake := &fakeDB{results: [][][]any{nil, {{"stored-hash"}}}}
	err := retirement.NewStore(fake).CompareAndSetPlanHash(context.Background(), "rr_1", "owner-a", 3, "", "new-hash")
	if !errors.Is(err, retirement.ErrPlanHashMismatch) {
		t.Fatalf("mismatch err = %v", err)
	}
	// CAS matches 0 rows and the probe finds nothing: lease lost.
	fake = &fakeDB{results: [][][]any{nil, nil}}
	err = retirement.NewStore(fake).CompareAndSetPlanHash(context.Background(), "rr_1", "owner-a", 3, "", "new-hash")
	if !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("lease lost err = %v", err)
	}
	// CAS matches: nil and no probe.
	fake = &fakeDB{results: [][][]any{{{"rr_1"}}}}
	if err := retirement.NewStore(fake).CompareAndSetPlanHash(context.Background(), "rr_1", "owner-a", 3, "", "new-hash"); err != nil {
		t.Fatalf("cas success err = %v", err)
	}
	if len(fake.queries) != 1 {
		t.Fatalf("queries = %d, want 1 on the success path", len(fake.queries))
	}
}

func TestParkAndFailLeaseGuard(t *testing.T) {
	t.Parallel()
	nextAt := time.Date(2026, 12, 22, 13, 0, 0, 0, time.FixedZone("EST", -5*3600))
	fake := &fakeDB{results: [][][]any{{{"rr_1"}}}}
	if err := retirement.NewStore(fake).Park(context.Background(), "rr_1", "owner-a", 3, "", nextAt); err != nil {
		t.Fatalf("Park pending: %v", err)
	}
	if !strings.Contains(fake.queries[0], "lease_epoch = $3") {
		t.Fatalf("park SQL missing lease guard:\n%s", fake.queries[0])
	}
	if fake.args[0][3] != "pending" || fake.args[0][4] != "" || !fake.args[0][5].(time.Time).Equal(nextAt.UTC()) {
		t.Fatalf("Park pending args = %v", fake.args[0])
	}

	// Non-empty blockedReason parks into state="blocked".
	fake = &fakeDB{results: [][][]any{{{"rr_1"}}}}
	if err := retirement.NewStore(fake).Park(context.Background(), "rr_1", "owner-a", 3, "graph_unavailable", nextAt); err != nil {
		t.Fatalf("Park blocked: %v", err)
	}
	if fake.args[0][3] != "blocked" || fake.args[0][4] != "graph_unavailable" {
		t.Fatalf("Park blocked args = %v, want state=blocked reason=graph_unavailable", fake.args[0])
	}

	// Park 0 rows -> ErrLeaseLost.
	fake = &fakeDB{results: [][][]any{nil}}
	if err := retirement.NewStore(fake).Park(context.Background(), "rr_1", "owner-a", 3, "", nextAt); !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("Park lost err = %v, want ErrLeaseLost", err)
	}

	// Fail with blank details defaults to "{}" and succeeds on 1 row.
	fake = &fakeDB{results: [][][]any{{{"rr_1"}}}}
	if err := retirement.NewStore(fake).Fail(context.Background(), "rr_1", "owner-a", 3, "boom", []byte("  ")); err != nil {
		t.Fatalf("Fail blank details: %v", err)
	}
	if fake.args[0][4] != "{}" {
		t.Fatalf("Fail blank details arg = %q, want {}", fake.args[0][4])
	}

	// Fail with explicit JSON preserves it; 0 rows -> ErrLeaseLost.
	fake = &fakeDB{results: [][][]any{nil}}
	if err := retirement.NewStore(fake).Fail(context.Background(), "rr_1", "owner-a", 3, "boom", []byte(`{"k":1}`)); !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("Fail err = %v, want ErrLeaseLost", err)
	}
	if fake.args[0][4] != `{"k":1}` {
		t.Fatalf("Fail explicit details arg = %q", fake.args[0][4])
	}
}

func TestStoreTakeoverHeartbeatValidationAndErrorWrapping(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	takeoverAt := now.Add(-5 * time.Second)
	row := claimRow(now)
	row[11] = takeoverAt
	row[17] = true
	fake := &fakeDB{results: [][][]any{{row}}}
	rec, err := retirement.NewStore(fake).ClaimNext(context.Background(), "owner-b", time.Minute)
	if err != nil {
		t.Fatalf("ClaimNext takeover: %v", err)
	}
	if !rec.TookOver || !rec.TakeoverAt.Equal(takeoverAt) || rec.FencedAt.IsZero() {
		t.Fatalf("takeover record = %+v", rec)
	}

	// Invalid JSON graph_scope_ids fails scan with wrapped json.SyntaxError.
	badRow := claimRow(now)
	badRow[14] = "not-json"
	var synErr *json.SyntaxError
	if _, err := retirement.NewStore(&fakeDB{results: [][][]any{{badRow}}}).ClaimNext(context.Background(), "owner-b", time.Minute); !errors.As(err, &synErr) {
		t.Fatalf("invalid graph_scope_ids err = %v, want wrapped *json.SyntaxError", err)
	}

	// Scan error wrapping across ClaimNext, Heartbeat, and execCount (Park).
	if _, err := retirement.NewStore(&fakeDB{results: [][][]any{{{"too-short"}}}}).ClaimNext(context.Background(), "owner-b", time.Minute); !errors.Is(err, errFakeScanArity) {
		t.Fatalf("ClaimNext scan wrap = %v, want errFakeScanArity", err)
	}
	if _, err := retirement.NewStore(&fakeDB{results: [][][]any{{{"a", "b"}}}}).Heartbeat(context.Background(), "rr_1", "owner-a", 1, time.Minute); !errors.Is(err, errFakeScanArity) {
		t.Fatalf("Heartbeat scan wrap = %v, want errFakeScanArity", err)
	}
	if err := retirement.NewStore(&fakeDB{results: [][][]any{{{"a", "b"}}}}).Park(context.Background(), "rr_1", "owner-a", 1, "", now); !errors.Is(err, errFakeScanArity) {
		t.Fatalf("Park scan wrap = %v, want errFakeScanArity", err)
	}

	// Heartbeat success returns UTC expiry; invalid TTL / empty args rejected.
	expiry := time.Date(2026, 12, 22, 12, 5, 0, 0, time.FixedZone("EST", -5*3600))
	gotExpiry, err := retirement.NewStore(&fakeDB{results: [][][]any{{{expiry}}}}).Heartbeat(context.Background(), "rr_1", "owner-a", 3, time.Minute)
	if err != nil || !gotExpiry.Equal(expiry.UTC()) {
		t.Fatalf("Heartbeat success = %v, %v", gotExpiry, err)
	}
	store := retirement.NewStore(&fakeDB{})
	if _, err := store.Heartbeat(context.Background(), "", "owner-a", 1, time.Minute); err == nil {
		t.Fatal("empty retirement id accepted")
	}
	if _, err := store.Heartbeat(context.Background(), "rr_1", " ", 1, time.Minute); err == nil {
		t.Fatal("empty lease owner accepted")
	}
	if _, err := store.Heartbeat(context.Background(), "rr_1", "owner-a", 1, 0); err == nil {
		t.Fatal("zero heartbeat TTL accepted")
	}
	if err := store.CompareAndSetPlanHash(context.Background(), "", "owner-a", 1, "", "p"); err == nil {
		t.Fatal("CAS empty retirement id accepted")
	}
	if err := store.Park(context.Background(), "rr_1", "", 1, "", now); err == nil {
		t.Fatal("Park empty lease owner accepted")
	}
	if err := store.Fail(context.Background(), "", "owner-a", 1, "boom", nil); err == nil {
		t.Fatal("Fail empty retirement id accepted")
	}

	// DB query errors stay wrapped across all store methods.
	dbErr := errors.New("pg down")
	errStore := retirement.NewStore(&fakeDB{queryErr: dbErr})
	if _, err := errStore.ClaimNext(context.Background(), "owner-a", time.Minute); !errors.Is(err, dbErr) {
		t.Fatalf("ClaimNext wrap: %v", err)
	}
	if _, err := errStore.Heartbeat(context.Background(), "rr_1", "owner-a", 1, time.Minute); !errors.Is(err, dbErr) {
		t.Fatalf("Heartbeat wrap: %v", err)
	}
	if err := errStore.CompareAndSetPlanHash(context.Background(), "rr_1", "owner-a", 1, "", "p"); !errors.Is(err, dbErr) {
		t.Fatalf("CAS wrap: %v", err)
	}
	if err := errStore.Park(context.Background(), "rr_1", "owner-a", 1, "", now); !errors.Is(err, dbErr) {
		t.Fatalf("Park wrap: %v", err)
	}
	if err := errStore.Fail(context.Background(), "rr_1", "owner-a", 1, "boom", nil); !errors.Is(err, dbErr) {
		t.Fatalf("Fail wrap: %v", err)
	}

	// rows.Err() propagates cleanly both on empty and post-scan rows, plus CAS probe errors.
	rErr := errors.New("rows broken")
	rowsErrStore := retirement.NewStore(&fakeDB{rowsErr: rErr})
	if _, err := rowsErrStore.ClaimNext(context.Background(), "owner-a", time.Minute); !errors.Is(err, rErr) {
		t.Fatalf("ClaimNext rows.Err: %v", err)
	}
	if _, err := retirement.NewStore(&fakeDB{results: [][][]any{{claimRow(now)}}, rowsErr: rErr}).ClaimNext(context.Background(), "owner-a", time.Minute); !errors.Is(err, rErr) {
		t.Fatalf("ClaimNext post-scan rows.Err: %v", err)
	}
	if _, err := rowsErrStore.Heartbeat(context.Background(), "rr_1", "owner-a", 1, time.Minute); !errors.Is(err, rErr) {
		t.Fatalf("Heartbeat rows.Err: %v", err)
	}
	if _, err := retirement.NewStore(&fakeDB{results: [][][]any{{{expiry}}}, rowsErr: rErr}).Heartbeat(context.Background(), "rr_1", "owner-a", 1, time.Minute); !errors.Is(err, rErr) {
		t.Fatalf("Heartbeat post-scan rows.Err: %v", err)
	}
	if err := rowsErrStore.Park(context.Background(), "rr_1", "owner-a", 1, "", now); !errors.Is(err, rErr) {
		t.Fatalf("Park rows.Err: %v", err)
	}
	probeErr := errors.New("probe boom")
	if err := retirement.NewStore(&fakeDB{results: [][][]any{nil}, queryErrs: []error{nil, probeErr}}).CompareAndSetPlanHash(context.Background(), "rr_1", "owner-a", 1, "", "p"); !errors.Is(err, probeErr) {
		t.Fatalf("CAS probe queryErr: %v", err)
	}
	if err := retirement.NewStore(&fakeDB{results: [][][]any{nil, nil}, rowsErrs: []error{nil, rErr}}).CompareAndSetPlanHash(context.Background(), "rr_1", "owner-a", 1, "", "p"); !errors.Is(err, rErr) {
		t.Fatalf("CAS probe rowsErr: %v", err)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement_test

import (
	"context"
	"database/sql"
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
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	if len(dest) != len(row) {
		return errors.New("scan arity mismatch")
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

func (r *fakeRows) Err() error   { return nil }
func (r *fakeRows) Close() error { return nil }

// fakeDB answers QueryContext from a scripted queue and records queries.
type fakeDB struct {
	results [][][]any
	queries []string
}

func (f *fakeDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	if len(f.results) == 0 {
		return &fakeRows{}, nil
	}
	rows := f.results[0]
	f.results = f.results[1:]
	return &fakeRows{rows: rows}, nil
}

func (f *fakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("exec not used by the claim store")
}

func claimRow(now time.Time) []any {
	return []any{
		"rr_1", "repo-1", "scope-1", "running", "fenced", 0, "owner-a", int64(3),
		now.Add(5 * time.Minute), 2, now.Add(-time.Hour), nil, "plan-a",
		"/repo/one", `["scope-1"]`, now.Add(-time.Minute), now.Add(-2 * time.Hour), false,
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
	if !strings.Contains(fake.queries[0], "FOR UPDATE SKIP LOCKED") || !strings.Contains(fake.queries[0], "fenced_at IS NOT NULL") {
		t.Fatalf("claim SQL missing due/fenced predicates:\n%s", fake.queries[0])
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
	fake := &fakeDB{results: [][][]any{{{"rr_1"}}}}
	if err := retirement.NewStore(fake).Park(context.Background(), "rr_1", "owner-a", 3, "", time.Now()); err != nil {
		t.Fatalf("Park pending: %v", err)
	}
	if !strings.Contains(fake.queries[0], "lease_epoch = $3") {
		t.Fatalf("park SQL missing lease guard:\n%s", fake.queries[0])
	}
	fake = &fakeDB{results: [][][]any{nil}}
	if err := retirement.NewStore(fake).Fail(context.Background(), "rr_1", "owner-a", 3, "boom", nil); !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("Fail err = %v, want ErrLeaseLost", err)
	}
}

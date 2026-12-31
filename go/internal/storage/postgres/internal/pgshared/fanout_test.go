// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestClassifyFanOutReadError(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	tests := []struct {
		name    string
		err     error
		timeout bool
	}{
		{name: "deadline exceeded", err: context.DeadlineExceeded, timeout: true},
		{name: "wrapped deadline exceeded", err: fmt.Errorf("read: %w", context.DeadlineExceeded), timeout: true},
		{name: "statement timeout SQLSTATE", err: &pgconn.PgError{Code: "57014"}, timeout: true},
		{name: "wrapped statement timeout", err: fmt.Errorf("read: %w", &pgconn.PgError{Code: "57014"}), timeout: true},
		{name: "other SQLSTATE stays generic", err: &pgconn.PgError{Code: "42P01"}},
		{name: "plain error stays generic", err: boom},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := pgshared.ClassifyFanOutReadError(tc.err)
			if tc.timeout {
				if !errors.Is(got, contractsupply.ErrFanOutReadTimeout) {
					t.Fatalf("ClassifyFanOutReadError(%v) = %v, want ErrFanOutReadTimeout wrap", tc.err, got)
				}
				if !errors.Is(got, tc.err) {
					t.Fatalf("ClassifyFanOutReadError(%v) = %v, want cause preserved", tc.err, got)
				}
			} else {
				if errors.Is(got, contractsupply.ErrFanOutReadTimeout) {
					t.Fatalf("ClassifyFanOutReadError(%v) = %v, want generic wrap", tc.err, got)
				}
				if !errors.Is(got, tc.err) || !strings.HasPrefix(got.Error(), "find supply chain impact holders: ") {
					t.Fatalf("ClassifyFanOutReadError(%v) = %v, want holders wrap preserving cause", tc.err, got)
				}
			}
		})
	}
}

func TestClaimedAtValue(t *testing.T) {
	t.Parallel()

	if got := pgshared.ClaimedAtValue(reducercontract.Intent{}); !got.IsZero() {
		t.Fatalf("ClaimedAtValue(unclaimed) = %v, want zero time", got)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("plus2", 2*60*60))
	got := pgshared.ClaimedAtValue(reducercontract.Intent{ClaimedAt: &at})
	want := time.Date(2026, 1, 2, 1, 4, 5, 0, time.UTC)
	if !got.Equal(want) || got.Location() != time.UTC {
		t.Fatalf("ClaimedAtValue(claimed) = %v, want %v in UTC", got, want)
	}
}

func TestUniqueNonEmptyStringsFanOut(t *testing.T) {
	t.Parallel()

	got := pgshared.UniqueNonEmptyStrings([]string{" b ", "", "a", "b", "  ", "a", "c"})
	want := []string{"b", "a", "c"}
	if len(got) != len(want) {
		t.Fatalf("UniqueNonEmptyStrings = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("UniqueNonEmptyStrings = %q, want %q", got, want)
		}
	}
}

// freshnessRows is a db.Rows serving at most one freshness row.
type freshnessRows struct {
	hasRow  bool
	active  sql.NullString
	intent  sql.NullString
	newer   bool
	scanErr error
	iterErr error
	served  bool
}

func (r *freshnessRows) Next() bool {
	if r.served || !r.hasRow {
		return false
	}
	r.served = true
	return true
}

func (r *freshnessRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	*dest[0].(*sql.NullString) = r.active
	*dest[1].(*sql.NullString) = r.intent
	*dest[2].(*bool) = r.newer
	return nil
}

func (r *freshnessRows) Err() error   { return r.iterErr }
func (r *freshnessRows) Close() error { return nil }

type freshnessQueryer struct {
	rows db.Rows
	err  error
}

func (q freshnessQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, q.err
}

func (q freshnessQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult{}, nil
}

type fakeResult struct{}

func (fakeResult) RowsAffected() (int64, error) { return 0, nil }

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }

func ns(value string) sql.NullString { return sql.NullString{String: value, Valid: true} }

func TestNewGenerationFreshnessCheck(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	ctx := context.Background()

	t.Run("query error wraps", func(t *testing.T) {
		t.Parallel()
		check := pgshared.NewGenerationFreshnessCheck(freshnessQueryer{err: boom})
		active, err := check(ctx, "scope-a", "gen-1")
		if active || !errors.Is(err, boom) || !strings.Contains(err.Error(), "query active generation for scope scope-a: ") {
			t.Fatalf("check = (%v, %v), want wrapped query error", active, err)
		}
	})

	t.Run("no row is active and rows.Err wraps", func(t *testing.T) {
		t.Parallel()
		check := pgshared.NewGenerationFreshnessCheck(freshnessQueryer{rows: &freshnessRows{iterErr: boom}})
		active, err := check(ctx, "scope-a", "gen-1")
		if active || !errors.Is(err, boom) {
			t.Fatalf("check = (%v, %v), want wrapped rows.Err", active, err)
		}
		check = pgshared.NewGenerationFreshnessCheck(freshnessQueryer{rows: &freshnessRows{}})
		active, err = check(ctx, "scope-a", "gen-1")
		if !active || err != nil {
			t.Fatalf("check unknown scope = (%v, %v), want (true, nil)", active, err)
		}
	})

	t.Run("scan error wraps", func(t *testing.T) {
		t.Parallel()
		rows := &freshnessRows{hasRow: true, scanErr: boom}
		check := pgshared.NewGenerationFreshnessCheck(freshnessQueryer{rows: rows})
		active, err := check(ctx, "scope-a", "gen-1")
		if active || !errors.Is(err, boom) || !strings.Contains(err.Error(), "scan active generation for scope scope-a: ") {
			t.Fatalf("check = (%v, %v), want wrapped scan error", active, err)
		}
	})

	tests := []struct {
		name         string
		active       sql.NullString
		intent       sql.NullString
		newer        bool
		wantActive   bool
		wantNotYet   bool
		wantActiveID string
	}{
		{name: "no active, no intent row"},
		{name: "no active, intent pending", intent: ns(string(scope.GenerationStatusPending)), wantNotYet: true},
		{name: "no active, intent failed", intent: ns(string(scope.GenerationStatusFailed))},
		{name: "no active, intent superseded", intent: ns(string(scope.GenerationStatusSuperseded))},
		{name: "no active, intent other status", intent: ns("active"), wantActive: true},
		{name: "intent is active generation", active: ns("gen-1"), intent: ns(string(scope.GenerationStatusPending)), wantActive: true},
		{name: "other active, intent pending and newer", active: ns("gen-2"), intent: ns(string(scope.GenerationStatusPending)), newer: true, wantNotYet: true, wantActiveID: "gen-2"},
		{name: "other active, intent pending not newer", active: ns("gen-2"), intent: ns(string(scope.GenerationStatusPending))},
		{name: "other active, intent not pending", active: ns("gen-2"), intent: ns("active"), newer: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows := &freshnessRows{hasRow: true, active: tc.active, intent: tc.intent, newer: tc.newer}
			check := pgshared.NewGenerationFreshnessCheck(freshnessQueryer{rows: rows})
			active, err := check(ctx, "scope-a", "gen-1")
			if tc.wantNotYet {
				var notYet reducercontract.GenerationNotYetActiveError
				if active || !errors.As(err, &notYet) {
					t.Fatalf("check = (%v, %v), want GenerationNotYetActiveError", active, err)
				}
				if notYet.ScopeID != "scope-a" || notYet.GenerationID != "gen-1" || notYet.ActiveGenerationID != tc.wantActiveID {
					t.Fatalf("notYet = %+v, want scope-a/gen-1/%q", notYet, tc.wantActiveID)
				}
				return
			}
			if active != tc.wantActive || err != nil {
				t.Fatalf("check = (%v, %v), want (%v, nil)", active, err, tc.wantActive)
			}
		})
	}
}

func TestBeginBoundedFanOutRead(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	ctx := context.Background()

	t.Run("nil beginner is rejected", func(t *testing.T) {
		t.Parallel()
		tx, err := pgshared.BeginBoundedFanOutRead(ctx, pgshared.FanOutHandles{})
		if tx != nil || err == nil || !strings.Contains(err.Error(), "supply chain impact fan-out beginner is required") {
			t.Fatalf("BeginBoundedFanOutRead = (%v, %v), want beginner-required error", tx, err)
		}
	})

	t.Run("begin error wraps", func(t *testing.T) {
		t.Parallel()
		beginner := &fake.Beginner{BeginErr: boom}
		tx, err := pgshared.BeginBoundedFanOutRead(ctx, pgshared.FanOutHandles{Beginner: beginner})
		if tx != nil || !errors.Is(err, boom) || !strings.Contains(err.Error(), "begin supply chain impact fan-out read: ") {
			t.Fatalf("BeginBoundedFanOutRead = (%v, %v), want wrapped begin error", tx, err)
		}
	})

	t.Run("read-only exec error rolls back and wraps", func(t *testing.T) {
		t.Parallel()
		tx := &fake.Tx{}
		tx.ExecErrors = []error{boom}
		beginner := &fake.Beginner{Txs: []*fake.Tx{tx}}
		got, err := pgshared.BeginBoundedFanOutRead(ctx, pgshared.FanOutHandles{Beginner: beginner})
		if got != nil || !errors.Is(err, boom) || !strings.Contains(err.Error(), "set supply chain impact fan-out read read-only: ") {
			t.Fatalf("BeginBoundedFanOutRead = (%v, %v), want wrapped read-only error", got, err)
		}
		if !tx.RolledBack {
			t.Fatal("tx was not rolled back after read-only failure")
		}
	})

	t.Run("timeout query error rolls back and wraps", func(t *testing.T) {
		t.Parallel()
		tx := &fake.Tx{}
		tx.QueryResponses = []fake.Rows{{FailWith: boom}}
		beginner := &fake.Beginner{Txs: []*fake.Tx{tx}}
		got, err := pgshared.BeginBoundedFanOutRead(ctx, pgshared.FanOutHandles{Beginner: beginner})
		if got != nil || !errors.Is(err, boom) || !strings.Contains(err.Error(), "set supply chain impact fan-out read timeout: ") {
			t.Fatalf("BeginBoundedFanOutRead = (%v, %v), want wrapped timeout error", got, err)
		}
		if !tx.RolledBack {
			t.Fatal("tx was not rolled back after timeout failure")
		}
	})

	t.Run("success applies default timeout", func(t *testing.T) {
		t.Parallel()
		tx := &fake.Tx{}
		tx.QueryResponses = []fake.Rows{{}}
		beginner := &fake.Beginner{Txs: []*fake.Tx{tx}}
		got, err := pgshared.BeginBoundedFanOutRead(ctx, pgshared.FanOutHandles{Beginner: beginner})
		if err != nil {
			t.Fatalf("BeginBoundedFanOutRead: %v", err)
		}
		if got != db.Transaction(tx) {
			t.Fatalf("BeginBoundedFanOutRead tx = %T, want the staged tx", got)
		}
		if len(tx.Execs) != 1 || tx.Execs[0].Query != "SET TRANSACTION READ ONLY" {
			t.Fatalf("execs = %+v, want one SET TRANSACTION READ ONLY", tx.Execs)
		}
		if len(tx.Queries) != 1 || tx.Queries[0].Query != pgshared.SetFanOutReadTimeoutQuery {
			t.Fatalf("queries = %+v, want timeout scoped to tx", tx.Queries)
		}
		if arg := tx.Queries[0].Args[0]; arg != "10000ms" {
			t.Fatalf("timeout arg = %v, want 10000ms (FanOutReadTimeout)", arg)
		}
		if pgshared.FanOutReadTimeout != 10*time.Second {
			t.Fatalf("FanOutReadTimeout = %v, want 10s", pgshared.FanOutReadTimeout)
		}
	})

	t.Run("success applies explicit read timeout", func(t *testing.T) {
		t.Parallel()
		tx := &fake.Tx{}
		tx.QueryResponses = []fake.Rows{{}}
		beginner := &fake.Beginner{Txs: []*fake.Tx{tx}}
		_, err := pgshared.BeginBoundedFanOutRead(ctx, pgshared.FanOutHandles{Beginner: beginner, ReadTimeout: 1500 * time.Millisecond})
		if err != nil {
			t.Fatalf("BeginBoundedFanOutRead: %v", err)
		}
		if arg := tx.Queries[0].Args[0]; arg != "1500ms" {
			t.Fatalf("timeout arg = %v, want 1500ms", arg)
		}
	})
}

// stubBatchEnqueuer records the seam call.
type stubBatchEnqueuer struct {
	count int64
	err   error

	database   db.ExecQueryer
	leaseOwner string
	batch      []projectorcontract.ReducerIntent[reducercontract.Domain]
	now        time.Time
}

func (s *stubBatchEnqueuer) EnqueueReducerBatch(
	_ context.Context,
	batch []projectorcontract.ReducerIntent[reducercontract.Domain],
	now time.Time,
) (int64, error) {
	s.batch = batch
	s.now = now
	return s.count, s.err
}

func TestEnqueueReducerBatch(t *testing.T) {
	// Not parallel: the test swaps the package-level seam.
	ctx := context.Background()
	database := &fake.ExecQueryer{}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	batch := []projectorcontract.ReducerIntent[reducercontract.Domain]{{ScopeID: "scope-a"}}

	previous := pgshared.NewReducerBatchEnqueuer
	defer func() { pgshared.NewReducerBatchEnqueuer = previous }()

	pgshared.NewReducerBatchEnqueuer = nil
	count, err := pgshared.EnqueueReducerBatch(ctx, database, "owner", batch, now)
	if count != 0 || err == nil || !strings.Contains(err.Error(), "reducer batch enqueuer is not registered") {
		t.Fatalf("EnqueueReducerBatch(unregistered) = (%d, %v), want registration error", count, err)
	}

	stub := &stubBatchEnqueuer{count: 3}
	pgshared.NewReducerBatchEnqueuer = func(gotDB db.ExecQueryer, leaseOwner string) pgshared.ReducerBatchEnqueuer {
		stub.database = gotDB
		stub.leaseOwner = leaseOwner
		return stub
	}
	count, err = pgshared.EnqueueReducerBatch(ctx, database, "owner", batch, now)
	if err != nil || count != 3 {
		t.Fatalf("EnqueueReducerBatch = (%d, %v), want (3, nil)", count, err)
	}
	if stub.database != db.ExecQueryer(database) || stub.leaseOwner != "owner" || len(stub.batch) != 1 || !stub.now.Equal(now) {
		t.Fatalf("seam call = (owner=%q batch=%d now=%v), want passthrough", stub.leaseOwner, len(stub.batch), stub.now)
	}

	stub.err = errors.New("queue boom")
	count, err = pgshared.EnqueueReducerBatch(ctx, database, "owner", batch, now)
	if count != 3 || err == nil || !strings.Contains(err.Error(), "queue boom") {
		t.Fatalf("EnqueueReducerBatch(queue error) = (%d, %v), want propagated stub result", count, err)
	}
}

func TestSupplyChainImpactKnownExploitedFillMarker(t *testing.T) {
	t.Parallel()
	if got := pgshared.SupplyChainImpactKnownExploitedFillMarker; got != "supply_chain_impact_known_exploited_fill_v1" {
		t.Fatalf("SupplyChainImpactKnownExploitedFillMarker = %q, want supply_chain_impact_known_exploited_fill_v1", got)
	}
}

func TestAuthorizedImpactFactStoreSeamsRegistration(t *testing.T) {
	prev := pgshared.GetAuthorizedImpactFactStoreSeams()
	t.Cleanup(func() { pgshared.RegisterAuthorizedImpactFactStoreSeams(prev) })

	called := false
	pgshared.RegisterAuthorizedImpactFactStoreSeams(pgshared.AuthorizedImpactFactStoreSeams{
		FactStoreFactory: func(db.ExecQueryer, *telemetry.Instruments, *slog.Logger, db.LSNFencedReader) factload.FactLoader[facts.Envelope] {
			called = true
			return nil
		},
	})
	got := pgshared.GetAuthorizedImpactFactStoreSeams()
	if got.FactStoreFactory == nil {
		t.Fatal("GetAuthorizedImpactFactStoreSeams().FactStoreFactory = nil, want registered hook")
	}
	_ = got.FactStoreFactory(nil, nil, nil, nil)
	if !called {
		t.Fatal("registered FactStoreFactory was not invoked")
	}
}

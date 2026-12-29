// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/invariant"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// refusingDatabase fails the test if any statement reaches the database.
type refusingDatabase struct{ t *testing.T }

func (r refusingDatabase) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	r.t.Fatal("argument validation must refuse before any query")
	return nil, nil
}

func (r refusingDatabase) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	r.t.Fatal("argument validation must refuse before any exec")
	return nil, nil
}

func (r refusingDatabase) Begin(context.Context) (db.Transaction, error) {
	r.t.Fatal("argument validation must refuse before any transaction")
	return nil, nil
}

func TestStoreRefusesInvalidArgumentsBeforeTouchingTheDatabase(t *testing.T) {
	t.Parallel()
	store := NewStore(refusingDatabase{t: t})
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"claim blank owner":    func() error { _, err := store.Claim(ctx, "  ", time.Minute); return err },
		"claim zero lease":     func() error { _, err := store.Claim(ctx, "owner", 0); return err },
		"catch up zero page":   func() error { _, err := store.CatchUp(ctx, "", 0); return err },
		"prune zero limit":     func() error { _, err := store.Prune(ctx, time.Hour, 0); return err },
		"prune negative keep":  func() error { _, err := store.Prune(ctx, -time.Second, 1); return err },
		"catch up negative pg": func() error { _, err := store.CatchUp(ctx, "", -1); return err },
	} {
		if err := call(); err == nil {
			t.Errorf("%s: error = nil, want refusal", name)
		}
	}
}

// recordingExecutor captures the one statement Insert runs.
type recordingExecutor struct {
	query string
	args  []any
	err   error
}

func (r *recordingExecutor) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	r.query, r.args = query, args
	return nil, r.err
}

func TestInsertWritesOneIdempotentRowForTheExactGeneration(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	if err := Insert(context.Background(), exec, "scope-a", "gen-a", "projector_scope-a_gen-a"); err != nil {
		t.Fatalf("Insert() = %v", err)
	}
	for _, want := range []string{
		"INSERT INTO activation_obligations (scope_id, generation_id, work_item_id)",
		"ON CONFLICT (scope_id, generation_id) DO UPDATE",
		"WHERE activation_obligations.state = 'obsolete'",
	} {
		if !strings.Contains(exec.query, want) {
			t.Fatalf("Insert query missing %q:\n%s", want, exec.query)
		}
	}
	if len(exec.args) != 3 || exec.args[0] != "scope-a" || exec.args[1] != "gen-a" ||
		exec.args[2] != "projector_scope-a_gen-a" {
		t.Fatalf("Insert args = %v", exec.args)
	}
	exec.err = errors.New("boom")
	if err := Insert(context.Background(), exec, "s", "g", "w"); !errors.Is(err, exec.err) {
		t.Fatalf("Insert() error = %v, want wrapped cause", err)
	}
}

// claimActivationRows is a one-row db.Rows stub for ClaimProducerActivation:
// Next yields one row, then exhaustion. Scan fills the six claim columns in
// the order ClaimProducerActivation scans them.
type claimActivationRows struct {
	returned bool
	token    int64
	rowErr   error
}

func (r *claimActivationRows) Next() bool {
	if r.returned {
		return false
	}
	r.returned = true
	return true
}

func (r *claimActivationRows) Scan(dest ...any) error {
	if len(dest) != 6 {
		return errors.New("claim rows: want 6 scan destinations")
	}
	*dest[0].(*string) = "scope-a"
	*dest[1].(*string) = "gen-a"
	*dest[2].(*string) = "owner-a"
	*dest[3].(*int64) = r.token
	*dest[4].(*time.Time) = time.Unix(1, 0).UTC()
	*dest[5].(*time.Time) = time.Unix(2, 0).UTC()
	return nil
}

func (r *claimActivationRows) Err() error { return r.rowErr }

func (r *claimActivationRows) Close() error { return nil }

// claimActivationDatabase serves one canned claim row and refuses everything
// else, so the claim path is exercised without a live database.
type claimActivationDatabase struct {
	rows db.Rows
}

func (d claimActivationDatabase) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return d.rows, nil
}

func (d claimActivationDatabase) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (d claimActivationDatabase) Begin(context.Context) (db.Transaction, error) {
	return nil, errors.New("unexpected begin")
}

// TestClaimProducerActivationKeepsPositiveFencingToken is the #12388 read
// gate: claim_token starts at 0 and increments on every claim, so a claimed
// row carries the positive fencing token the settle fence compares against.
func TestClaimProducerActivationKeepsPositiveFencingToken(t *testing.T) {
	t.Parallel()
	store := NewStore(claimActivationDatabase{rows: &claimActivationRows{token: 2}})
	work, err := store.ClaimProducerActivation(context.Background(), "owner-a", time.Minute)
	if err != nil {
		t.Fatalf("ClaimProducerActivation() error = %v, want nil", err)
	}
	if work == nil {
		t.Fatal("ClaimProducerActivation() = nil, want claimed obligation")
	}
	if work.LeaseToken != 2 {
		t.Fatalf("ClaimProducerActivation() LeaseToken = %d, want 2", work.LeaseToken)
	}
}

// TestClaimProducerActivationRefusesZeroFencingToken pins the #12388
// tripwire: a claimed row with a non-positive token means the bump was lost,
// so the activation.lease_token_positive assertion must fire. invariant.Always
// panics under go test, so a zero token must panic with that name.
func TestClaimProducerActivationRefusesZeroFencingToken(t *testing.T) {
	t.Parallel()
	store := NewStore(claimActivationDatabase{rows: &claimActivationRows{token: 0}})
	defer func() {
		r := recover()
		if r == nil {
			t.Error("ClaimProducerActivation() with zero token did not panic, want activation.lease_token_positive tripwire")
			return
		}
		msg, ok := r.(string)
		if !ok || !strings.Contains(msg, "activation.lease_token_positive") {
			t.Errorf("ClaimProducerActivation() panic = %v, want activation.lease_token_positive", r)
		}
	}()
	_, _ = store.ClaimProducerActivation(context.Background(), "owner-a", time.Minute)
}

// TestClaimProducerActivationRowErrorSkipsLeaseTokenTripwire pins the ordering
// of the claim read validation: a rows.Err failure must surface as the read
// error without firing the lease-token tripwire, even when the scanned row
// carries token 0. Firing there would misattribute a failed read as a lost
// token bump (and panic in test/tagged builds). Not parallel: it installs a
// counting violation reporter to prove the tripwire stays silent on the
// read-error path.
func TestClaimProducerActivationRowErrorSkipsLeaseTokenTripwire(t *testing.T) {
	readErr := errors.New("simulated row iteration failure")
	for _, token := range []int64{2, 0} {
		store := NewStore(claimActivationDatabase{rows: &claimActivationRows{token: token, rowErr: readErr}})
		var reported []string
		invariant.SetViolationReporter(func(name string, _ ...any) { reported = append(reported, name) })
		func() {
			defer invariant.SetViolationReporter(nil)
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("ClaimProducerActivation() with rows.Err() failure panicked: %v, want the read error", r)
				}
			}()
			_, err := store.ClaimProducerActivation(context.Background(), "owner-a", time.Minute)
			if !errors.Is(err, readErr) {
				t.Fatalf("ClaimProducerActivation() with rows.Err() failure error = %v, want %v", err, readErr)
			}
		}()
		if len(reported) != 0 {
			t.Fatalf("ClaimProducerActivation() with rows.Err() failure reported %v, want no invariant report", reported)
		}
	}
}

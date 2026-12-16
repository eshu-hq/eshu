// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var wakeQueryLimits = regexp.MustCompile(`(?m)^\s*LIMIT (\d+)\s*$`)

// TestWakeQueryLimitEqualsWakeBatchLimit pins the literal batch cap in
// wakeQuery to the exported WakeBatchLimit contract, so the two cannot drift
// apart without failing the blocking hermetic lane.
func TestWakeQueryLimitEqualsWakeBatchLimit(t *testing.T) {
	t.Parallel()
	limits := wakeQueryLimits.FindAllStringSubmatch(wakeQuery, -1)
	if len(limits) != 1 {
		t.Fatalf("wakeQuery must carry exactly one LIMIT clause, found %d", len(limits))
	}
	got, err := strconv.Atoi(limits[0][1])
	if err != nil {
		t.Fatalf("parse wakeQuery LIMIT %q: %v", limits[0][1], err)
	}
	if got != WakeBatchLimit {
		t.Fatalf("wakeQuery LIMIT %d, WakeBatchLimit %d", got, WakeBatchLimit)
	}
}

// TestClaimObligationQueryPrioritizesPendingOverExpiredLeasedRetries pins that
// fresh pending obligations claim ahead of expired leased retries and expired
// retries rotate by lease_until so failing or held obligations cannot starve
// newer repository activations.
func TestClaimObligationQueryPrioritizesPendingOverExpiredLeasedRetries(t *testing.T) {
	t.Parallel()
	const wantOrder = "ORDER BY (state = 'leased'), COALESCE(lease_until, created_at), created_at, scope_id, generation_id"
	if !strings.Contains(claimObligationQuery, wantOrder) {
		t.Fatalf("claimObligationQuery missing starvation-resistant ordering %q:\n%s", wantOrder, claimObligationQuery)
	}
}

// TestWakeAndRemainingQueriesCoverStaleAndDeadLetterBackwardEvidence pins that
// both wakeQuery and remainingWorkQuery cover cross_repo_backward_evidence_stale
// and dead_letter rows so slow Phase 1 completions self-heal dead-lettered
// deployment_mapping items (#12876).
func TestWakeAndRemainingQueriesCoverStaleAndDeadLetterBackwardEvidence(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"'cross_repo_backward_evidence_not_ready'",
		"'cross_repo_backward_evidence_stale'",
		"status = 'dead_letter'",
		"THEN 'pending'",
		"reopened_at =",
	} {
		if !strings.Contains(wakeQuery, want) {
			t.Fatalf("wakeQuery missing %q:\n%s", want, wakeQuery)
		}
	}
	for _, want := range []string{
		"'cross_repo_backward_evidence_not_ready'",
		"'cross_repo_backward_evidence_stale'",
		"status = 'dead_letter'",
	} {
		if !strings.Contains(remainingWorkQuery, want) {
			t.Fatalf("remainingWorkQuery missing %q:\n%s", want, remainingWorkQuery)
		}
	}
}

type fakeSQLResult int64

func (r fakeSQLResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeSQLResult) RowsAffected() (int64, error) { return int64(r), nil }

type fakeActivationRows struct {
	vals []any
	done bool
}

func (r *fakeActivationRows) Next() bool {
	if r.done || r.vals == nil {
		return false
	}
	r.done = true
	return true
}

func (r *fakeActivationRows) Scan(dest ...any) error {
	for i := range dest {
		switch d := dest[i].(type) {
		case *sql.NullString:
			*d = r.vals[i].(sql.NullString)
		case *int64:
			*d = r.vals[i].(int64)
		case *string:
			*d = r.vals[i].(string)
		case *bool:
			*d = r.vals[i].(bool)
		}
	}
	return nil
}

func (r *fakeActivationRows) Err() error   { return nil }
func (r *fakeActivationRows) Close() error { return nil }

type fakeActivationTx struct {
	activeGen        string
	leaseToken       int64
	leaseOwner       string
	state            string
	unexpired        bool
	phaseReady       bool
	hasRepoFact      bool
	inapplicableRows int64
	wokenRows        int64
	remainingWork    bool
	stillOwned       bool
	requeueRows      int64
	requeueCalls     int
	requeueArgs      []any
	requeueErr       error
	retireErr        error
	wakeErr          error
	wakeCalls        int
	committed        bool
	rolledBack       bool
}

func (tx *fakeActivationTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	switch {
	case strings.Contains(query, "set_config"):
		return fakeSQLResult(0), nil
	case strings.Contains(query, "SET state = 'inapplicable'"):
		if tx.retireErr != nil {
			return nil, tx.retireErr
		}
		return fakeSQLResult(tx.inapplicableRows), nil
	case strings.Contains(query, "SET lease_until = LEAST"):
		tx.requeueCalls++
		tx.requeueArgs = args
		if tx.requeueErr != nil {
			return nil, tx.requeueErr
		}
		return fakeSQLResult(tx.requeueRows), nil
	case strings.Contains(query, "UPDATE fact_work_items"):
		tx.wakeCalls++
		if tx.wakeErr != nil {
			return nil, tx.wakeErr
		}
		return fakeSQLResult(tx.wokenRows), nil
	default:
		return fakeSQLResult(1), nil
	}
}

func (tx *fakeActivationTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	switch {
	case strings.Contains(query, "FROM ingestion_scopes"):
		return &fakeActivationRows{vals: []any{sql.NullString{String: tx.activeGen, Valid: tx.activeGen != ""}}}, nil
	case strings.Contains(query, "SELECT EXISTS") && strings.Contains(query, "FROM fact_work_items"):
		return &fakeActivationRows{vals: []any{tx.remainingWork}}, nil
	case strings.Contains(query, "SELECT EXISTS") && strings.Contains(query, "FROM activation_obligations") && strings.Contains(query, "claim_token = $3"):
		return &fakeActivationRows{vals: []any{tx.stillOwned}}, nil
	case strings.Contains(query, "FROM activation_obligations"):
		return &fakeActivationRows{vals: []any{tx.leaseToken, tx.leaseOwner, tx.state, tx.unexpired}}, nil
	case strings.Contains(query, "FROM graph_projection_phase_state"):
		return &fakeActivationRows{vals: []any{tx.phaseReady}}, nil
	case strings.Contains(query, "FROM fact_records"):
		return &fakeActivationRows{vals: []any{tx.hasRepoFact}}, nil
	default:
		return &fakeActivationRows{}, nil
	}
}

func (tx *fakeActivationTx) Commit() error   { tx.committed = true; return nil }
func (tx *fakeActivationTx) Rollback() error { tx.rolledBack = true; return nil }

type fakeActivationDB struct {
	tx           *fakeActivationTx
	inapplicable bool
	lastQuery    string
	lastArgs     []any
}

func (d *fakeActivationDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeSQLResult(0), nil
}

func (d *fakeActivationDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	d.lastQuery = query
	d.lastArgs = args
	if strings.Contains(query, "state = 'inapplicable'") {
		return &fakeActivationRows{vals: []any{d.inapplicable}}, nil
	}
	return &fakeActivationRows{}, nil
}

func (d *fakeActivationDB) Begin(context.Context) (db.Transaction, error) {
	return d.tx, nil
}

// TestRetireInapplicableWakesWaitingDeploymentMappingRows pins that retiring an
// activation obligation as inapplicable (both via Finalize when no repository
// fact exists and via RetireInapplicable for a repo_id collision loser) wakes
// parked deployment_mapping rows waiting on backward_evidence_committed once
// the lease-fenced state update succeeds, and never wakes when the lease fence
// rejects the retire.
func TestRetireInapplicableWakesWaitingDeploymentMappingRows(t *testing.T) {
	t.Parallel()

	work := Obligation{
		ScopeID:      "git:collision-loser",
		GenerationID: "gen-loser-1",
		LeaseOwner:   "owner-1",
		LeaseToken:   3,
	}

	t.Run("retire_inapplicable_wakes_parked_deployment_mapping", func(t *testing.T) {
		t.Parallel()
		tx := &fakeActivationTx{
			activeGen:        work.GenerationID,
			leaseToken:       work.LeaseToken,
			leaseOwner:       work.LeaseOwner,
			state:            string(StateLeased),
			unexpired:        true,
			inapplicableRows: 1,
			wokenRows:        2,
		}
		store := NewStore(&fakeActivationDB{tx: tx})
		res, err := store.RetireInapplicable(context.Background(), work)
		if err != nil {
			t.Fatalf("RetireInapplicable() error = %v", err)
		}
		if res.Outcome != OutcomeInapplicable || res.Woken != 2 {
			t.Fatalf("RetireInapplicable() = %+v, want outcome=inapplicable woken=2", res)
		}
		if tx.wakeCalls != 1 || !tx.committed {
			t.Fatalf("wakeCalls=%d committed=%v, want 1 and true", tx.wakeCalls, tx.committed)
		}
	})

	t.Run("finalize_without_repo_fact_wakes_parked_deployment_mapping", func(t *testing.T) {
		t.Parallel()
		tx := &fakeActivationTx{
			activeGen:        work.GenerationID,
			leaseToken:       work.LeaseToken,
			leaseOwner:       work.LeaseOwner,
			state:            string(StateLeased),
			unexpired:        true,
			phaseReady:       false,
			hasRepoFact:      false,
			inapplicableRows: 1,
			wokenRows:        1,
		}
		store := NewStore(&fakeActivationDB{tx: tx})
		res, err := store.Finalize(context.Background(), work)
		if err != nil {
			t.Fatalf("Finalize() error = %v", err)
		}
		if res.Outcome != OutcomeInapplicable || res.Woken != 1 {
			t.Fatalf("Finalize() = %+v, want outcome=inapplicable woken=1", res)
		}
		if tx.wakeCalls != 1 || !tx.committed {
			t.Fatalf("wakeCalls=%d committed=%v, want 1 and true", tx.wakeCalls, tx.committed)
		}
	})

	t.Run("lost_lease_fence_does_not_wake", func(t *testing.T) {
		t.Parallel()
		tx := &fakeActivationTx{
			activeGen:        work.GenerationID,
			leaseToken:       work.LeaseToken,
			leaseOwner:       work.LeaseOwner,
			state:            string(StateLeased),
			unexpired:        true,
			inapplicableRows: 0,
			wokenRows:        2,
		}
		store := NewStore(&fakeActivationDB{tx: tx})
		res, err := store.RetireInapplicable(context.Background(), work)
		if err != nil {
			t.Fatalf("RetireInapplicable() error = %v", err)
		}
		if res.Outcome != OutcomeNotOwner || res.Woken != 0 {
			t.Fatalf("RetireInapplicable(lost fence) = %+v, want not_owner and 0 woken", res)
		}
		if tx.wakeCalls != 0 || tx.committed {
			t.Fatalf("wakeCalls=%d committed=%v, want 0 and false on lost lease fence", tx.wakeCalls, tx.committed)
		}
	})

	t.Run("retire_and_wake_errors_wrap_cause", func(t *testing.T) {
		t.Parallel()
		retireErr := errors.New("retire update failed")
		txRetire := &fakeActivationTx{
			activeGen:  work.GenerationID,
			leaseToken: work.LeaseToken,
			leaseOwner: work.LeaseOwner,
			state:      string(StateLeased),
			unexpired:  true,
			retireErr:  retireErr,
		}
		if _, err := NewStore(&fakeActivationDB{tx: txRetire}).RetireInapplicable(context.Background(), work); !errors.Is(err, retireErr) {
			t.Fatalf("RetireInapplicable(retireErr) = %v, want wrapped %v", err, retireErr)
		}

		wakeErr := errors.New("wake update failed")
		txWake := &fakeActivationTx{
			activeGen:        work.GenerationID,
			leaseToken:       work.LeaseToken,
			leaseOwner:       work.LeaseOwner,
			state:            string(StateLeased),
			unexpired:        true,
			inapplicableRows: 1,
			wakeErr:          wakeErr,
		}
		if _, err := NewStore(&fakeActivationDB{tx: txWake}).RetireInapplicable(context.Background(), work); !errors.Is(err, wakeErr) {
			t.Fatalf("RetireInapplicable(wakeErr) = %v, want wrapped %v", err, wakeErr)
		}
	})
}

func TestIsInapplicableLookup(t *testing.T) {
	t.Parallel()

	if got, err := IsInapplicable(context.Background(), nil, "scope-1", "gen-1"); err == nil || got {
		t.Fatalf("IsInapplicable(nil) = (%v, %v), want (false, queryer-required error)", got, err)
	}

	dbFake := &fakeActivationDB{inapplicable: true}
	got, err := IsInapplicable(context.Background(), dbFake, "  ", "gen-1")
	if err != nil || got || dbFake.lastQuery != "" {
		t.Fatalf("blank scope: got=%v err=%v query=%q, want false, nil, empty", got, err, dbFake.lastQuery)
	}

	got, err = IsInapplicable(context.Background(), dbFake, "git:loser", "gen-loser")
	if err != nil || !got {
		t.Fatalf("IsInapplicable(true) = (%v, %v), want (true, nil)", got, err)
	}
	if !strings.Contains(dbFake.lastQuery, "state = 'inapplicable'") || len(dbFake.lastArgs) != 2 {
		t.Fatalf("unexpected query=%q args=%v", dbFake.lastQuery, dbFake.lastArgs)
	}

	dbFake.inapplicable = false
	got, err = IsInapplicable(context.Background(), dbFake, "git:active", "gen-active")
	if err != nil || got {
		t.Fatalf("IsInapplicable(false) = (%v, %v), want (false, nil)", got, err)
	}
}

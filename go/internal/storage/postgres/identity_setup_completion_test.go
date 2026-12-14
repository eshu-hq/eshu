// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestCompleteSetupMFAHappyPathLocksRotatesAndConsumes proves the SQL text
// and Go control flow: the advisory lock is acquired before the consumed-
// state check, MFA is rotated, and the bootstrap credential is consumed —
// all inside one transaction that commits.
func TestCompleteSetupMFAHappyPathLocksRotatesAndConsumes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			// selectBootstrapSetupCompletedState: not sealed, not consumed.
			queryResponses: []queueFakeRows{{rows: [][]any{{false, false}}}},
			// consumeBootstrapCredentialQuery affects one row.
			execResults: []sql.Result{fakeResultWithRowsAffected{rowsAffected: 1}},
		},
	}
	store := NewIdentitySubjectStore(db)

	completed, err := store.CompleteSetupMFA(context.Background(), CompleteSetupMFAInput{
		TenantID:      "default",
		WorkspaceID:   "default",
		SubjectIDHash: "sha256:owner-subject",
		MFA: LocalIdentityMFAReset{
			UserID:             "user-1",
			MFAFactorID:        "mfa-factor-1",
			MFAFactorKind:      "recovery_code",
			RecoveryCodeHashes: []string{"sha256:code-a", "sha256:code-b"},
			ResetAt:            now,
		},
	})
	if err != nil {
		t.Fatalf("CompleteSetupMFA() error = %v", err)
	}
	if !completed {
		t.Fatal("CompleteSetupMFA() completed = false, want true on a clean unconsumed row")
	}
	if !db.committed || db.rolledBack {
		t.Fatalf("transaction committed=%t rolledBack=%t, want commit only", db.committed, db.rolledBack)
	}
	if len(db.execs) == 0 || !strings.Contains(db.execs[0].query, "pg_advisory_xact_lock(3456)") {
		t.Fatalf("first exec did not acquire advisory lock 3456: %#v", db.execs)
	}
	// The per-user MFA-reset advisory lock is taken second — after 3456, before
	// any factor mutation — so a concurrent ResetLocalIdentityMFA (which takes
	// only that per-user key) serializes against this rotation.
	if len(db.execs) < 2 || !strings.Contains(db.execs[1].query, "pg_advisory_xact_lock($1") {
		t.Fatalf("second exec did not acquire the per-user MFA-reset advisory lock: %#v", db.execs)
	}
	var sawRevokeRecoveryCodes, sawRevokeFactors, sawInsertFactor, sawConsume bool
	for _, exec := range db.execs {
		switch {
		case strings.Contains(exec.query, "UPDATE identity_mfa_recovery_codes"):
			sawRevokeRecoveryCodes = true
		case strings.Contains(exec.query, "UPDATE identity_mfa_factors"):
			sawRevokeFactors = true
		case strings.Contains(exec.query, "INSERT INTO identity_mfa_factors"):
			sawInsertFactor = true
		case strings.Contains(exec.query, "UPDATE identity_bootstrap_credentials"):
			sawConsume = true
		}
	}
	if !sawRevokeRecoveryCodes || !sawRevokeFactors || !sawInsertFactor || !sawConsume {
		t.Fatalf("missing expected statement(s): revokeCodes=%t revokeFactors=%t insertFactor=%t consume=%t",
			sawRevokeRecoveryCodes, sawRevokeFactors, sawInsertFactor, sawConsume)
	}
}

// TestCompleteSetupMFADetectsConcurrentCompletionAndDoesNotMutateMFA proves
// the P1 fix (#4990): when the consumed-state check (run under the advisory
// lock) finds the credential already consumed by a racing completion,
// CompleteSetupMFA returns completed=false with no error and issues NO MFA
// mutation statements — a losing racer's generated recovery codes are never
// persisted (never orphaned).
func TestCompleteSetupMFADetectsConcurrentCompletionAndDoesNotMutateMFA(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			// selectBootstrapSetupCompletedState: already sealed by a
			// concurrent winner inside the same critical section.
			queryResponses: []queueFakeRows{{rows: [][]any{{true, true}}}},
		},
	}
	store := NewIdentitySubjectStore(db)

	completed, err := store.CompleteSetupMFA(context.Background(), CompleteSetupMFAInput{
		TenantID:      "default",
		WorkspaceID:   "default",
		SubjectIDHash: "sha256:owner-subject",
		MFA: LocalIdentityMFAReset{
			UserID:             "user-1",
			MFAFactorID:        "mfa-factor-loser",
			MFAFactorKind:      "recovery_code",
			RecoveryCodeHashes: []string{"sha256:orphaned-code"},
			ResetAt:            time.Now().UTC(),
		},
	})
	if err != nil {
		t.Fatalf("CompleteSetupMFA() error = %v", err)
	}
	if completed {
		t.Fatal("CompleteSetupMFA() completed = true, want false when the credential was already consumed")
	}
	for _, exec := range db.execs {
		if strings.Contains(exec.query, "identity_mfa_factors") || strings.Contains(exec.query, "identity_mfa_recovery_codes") {
			t.Fatalf("mutated MFA tables after detecting a concurrent completion: %#v", db.execs)
		}
	}
	if db.committed {
		t.Fatal("transaction committed on a losing race — must roll back without mutating anything")
	}
}

// TestCompleteSetupMFAFailsClosedWhenConsumeAffectsNoRows covers the
// defensive belt-and-braces path: even though the consumed-state check
// (under the same lock) should make this unreachable in practice, if the
// final UPDATE somehow affects zero rows, CompleteSetupMFA must not commit
// a half-applied state (MFA rotated but credential not actually consumed).
func TestCompleteSetupMFAFailsClosedWhenConsumeAffectsNoRows(t *testing.T) {
	t.Parallel()

	// The fake's execResults queue is positional (FIFO across every
	// ExecContext call, not routed by query text), so it must be padded to
	// the exact call count preceding the consume UPDATE this test cares
	// about: lock 3456, per-user MFA-reset lock, revoke recovery codes,
	// revoke mfa factors, insert mfa factor, insert one recovery code hash —
	// six calls — before the consume UPDATE (the seventh) returns the
	// zero-rows-affected result.
	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{false, false}}}},
			execResults: []sql.Result{
				fakeResultWithRowsAffected{rowsAffected: 1},
				fakeResultWithRowsAffected{rowsAffected: 1},
				fakeResultWithRowsAffected{rowsAffected: 1},
				fakeResultWithRowsAffected{rowsAffected: 1},
				fakeResultWithRowsAffected{rowsAffected: 1},
				fakeResultWithRowsAffected{rowsAffected: 1},
				fakeResultWithRowsAffected{rowsAffected: 0},
			},
		},
	}
	store := NewIdentitySubjectStore(db)

	completed, err := store.CompleteSetupMFA(context.Background(), CompleteSetupMFAInput{
		TenantID:      "default",
		WorkspaceID:   "default",
		SubjectIDHash: "sha256:owner-subject",
		MFA: LocalIdentityMFAReset{
			UserID:             "user-1",
			MFAFactorID:        "mfa-factor-1",
			MFAFactorKind:      "recovery_code",
			RecoveryCodeHashes: []string{"sha256:code-a"},
			ResetAt:            time.Now().UTC(),
		},
	})
	if err != nil {
		t.Fatalf("CompleteSetupMFA() error = %v", err)
	}
	if completed {
		t.Fatal("CompleteSetupMFA() completed = true, want false when the consume update affected zero rows")
	}
	if db.committed {
		t.Fatal("transaction committed despite the consume update affecting zero rows")
	}
}

func TestCompleteSetupMFARequiresTenantWorkspaceAndSubject(t *testing.T) {
	t.Parallel()

	store := NewIdentitySubjectStore(&fakeBeginnerExecQueryer{})
	validMFA := LocalIdentityMFAReset{
		UserID:             "user-1",
		MFAFactorID:        "mfa-factor-1",
		MFAFactorKind:      "recovery_code",
		RecoveryCodeHashes: []string{"sha256:code-a"},
		ResetAt:            time.Now().UTC(),
	}
	cases := []CompleteSetupMFAInput{
		{TenantID: "", WorkspaceID: "default", SubjectIDHash: "sha256:s", MFA: validMFA},
		{TenantID: "default", WorkspaceID: "", SubjectIDHash: "sha256:s", MFA: validMFA},
		{TenantID: "default", WorkspaceID: "default", SubjectIDHash: "", MFA: validMFA},
	}
	for i, in := range cases {
		if _, err := store.CompleteSetupMFA(context.Background(), in); err == nil {
			t.Fatalf("case %d: expected a validation error, got nil", i)
		}
	}
}

type setupScriptedRows struct {
	vals            [][]any
	idx             int
	scanErr, rowErr error
}

func (r *setupScriptedRows) Next() bool   { return r.idx < len(r.vals) }
func (r *setupScriptedRows) Err() error   { return r.rowErr }
func (r *setupScriptedRows) Close() error { return nil }
func (r *setupScriptedRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.vals[r.idx]
	r.idx++
	for i := range dest {
		*dest[i].(*bool) = row[i].(bool)
	}
	return nil
}

type setupScriptedExec struct {
	affected        int64
	execErr, rowErr error
}

func (r setupScriptedExec) LastInsertId() (int64, error) { return 0, nil }
func (r setupScriptedExec) RowsAffected() (int64, error) { return r.affected, r.rowErr }

type setupScriptedQuery struct {
	vals                 [][]any
	err, scanErr, rowErr error
}

type setupScriptedDB struct {
	beginErr, commitErr   error
	queries               []setupScriptedQuery
	failStep              int
	failExec              setupScriptedExec
	execArgs              [][]any
	committed, rolledBack bool
}

func (d *setupScriptedDB) Begin(context.Context) (db.Transaction, error) {
	if d.beginErr != nil {
		return nil, d.beginErr
	}
	return d, nil
}

func (d *setupScriptedDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if len(d.queries) == 0 {
		return &setupScriptedRows{}, nil
	}
	q := d.queries[0]
	d.queries = d.queries[1:]
	if q.err != nil {
		return nil, q.err
	}
	return &setupScriptedRows{vals: q.vals, scanErr: q.scanErr, rowErr: q.rowErr}, nil
}

func (d *setupScriptedDB) ExecContext(_ context.Context, _ string, args ...any) (sql.Result, error) {
	d.execArgs = append(d.execArgs, args)
	if d.failStep == len(d.execArgs) {
		if d.failExec.execErr != nil {
			return nil, d.failExec.execErr
		}
		return d.failExec, nil
	}
	return setupScriptedExec{affected: 1}, nil
}

func (d *setupScriptedDB) Commit() error {
	if d.commitErr != nil {
		return d.commitErr
	}
	d.committed = true
	return nil
}

func (d *setupScriptedDB) Rollback() error { d.rolledBack = true; return nil }

func assertSetupErrOutcome(t *testing.T, err, wantErrIs error, wantErr bool, d *setupScriptedDB, wantRB bool) {
	t.Helper()
	if wantErrIs != nil && !errors.Is(err, wantErrIs) {
		t.Fatalf("err = %v, want errors.Is(%v)", err, wantErrIs)
	} else if wantErrIs == nil && wantErr != (err != nil) {
		t.Fatalf("err = %v, wantErr = %t", err, wantErr)
	}
	if wantRB && (!d.rolledBack || d.committed) {
		t.Fatalf("committed=%t rolledBack=%t, want rollback only", d.committed, d.rolledBack)
	}
}

func TestSelectBootstrapSetupCompletedStateErrorsAndEmptyRow(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("boom-select-state")
	cases := []struct {
		name               string
		q                  setupScriptedQuery
		wantSeal, wantCons bool
		wantErrIs          error
	}{
		{"query_error", setupScriptedQuery{err: sentinel}, false, false, sentinel},
		{"rows_err_on_empty", setupScriptedQuery{rowErr: sentinel}, false, false, sentinel},
		{"missing_row_fails_closed", setupScriptedQuery{}, true, true, nil},
		{"scan_error", setupScriptedQuery{vals: [][]any{{false, false}}, scanErr: sentinel}, false, false, sentinel},
		{"unsealed_unconsumed", setupScriptedQuery{vals: [][]any{{false, false}}}, false, false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := &setupScriptedDB{queries: []setupScriptedQuery{tc.q}}
			sealed, consumed, err := selectBootstrapSetupCompletedState(context.Background(), d, "default", "default", "sha256:owner")
			if sealed != tc.wantSeal || consumed != tc.wantCons {
				t.Fatalf("got (%t, %t), want (%t, %t)", sealed, consumed, tc.wantSeal, tc.wantCons)
			}
			assertSetupErrOutcome(t, err, tc.wantErrIs, tc.wantErrIs != nil, d, false)
		})
	}
}

func assertSetupBoolQueryErrors(t *testing.T, call func(*IdentitySubjectStore, context.Context, string, string) (bool, error)) {
	t.Helper()
	sentinel := errors.New("boom-setup-bool")
	cases := []struct {
		name, tenant, workspace string
		nilDB, wantErr          bool
		q                       setupScriptedQuery
		wantErrIs               error
	}{
		{"nil_database", "default", "default", true, true, setupScriptedQuery{}, nil},
		{"empty_tenant", "", "default", false, true, setupScriptedQuery{}, nil},
		{"empty_workspace", "default", "", false, true, setupScriptedQuery{}, nil},
		{"query_error", "default", "default", false, true, setupScriptedQuery{err: sentinel}, sentinel},
		{"empty_rows", "default", "default", false, false, setupScriptedQuery{}, nil},
		{"empty_rows_err", "default", "default", false, true, setupScriptedQuery{rowErr: sentinel}, sentinel},
		{"scan_error", "default", "default", false, true, setupScriptedQuery{vals: [][]any{{true}}, scanErr: sentinel}, sentinel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := &setupScriptedDB{queries: []setupScriptedQuery{tc.q}}
			var eq db.ExecQueryer = d
			if tc.nilDB {
				eq = nil
			}
			got, err := call(NewIdentitySubjectStore(eq), context.Background(), tc.tenant, tc.workspace)
			if got {
				t.Fatal("got = true, want false")
			}
			assertSetupErrOutcome(t, err, tc.wantErrIs, tc.wantErr, d, false)
		})
	}
}

func TestSetupNeededErrorsAndValidation(t *testing.T) {
	t.Parallel()
	assertSetupBoolQueryErrors(t, (*IdentitySubjectStore).SetupNeeded)
}

func TestSetupClaimOpenErrorsAndValidation(t *testing.T) {
	t.Parallel()
	assertSetupBoolQueryErrors(t, (*IdentitySubjectStore).SetupClaimOpen)
}

func TestReopenSetupErrorsAndValidation(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("boom-reopen")
	cases := []struct {
		name, tenant, workspace string
		db                      *setupScriptedDB
		wantErrIs               error
		rb                      bool
	}{
		{"empty_tenant", "", "default", &setupScriptedDB{}, nil, false},
		{"empty_workspace", "default", "", &setupScriptedDB{}, nil, false},
		{"begin_error", "default", "default", &setupScriptedDB{beginErr: sentinel}, sentinel, false},
		{"lock_error", "default", "default", &setupScriptedDB{failStep: 1, failExec: setupScriptedExec{execErr: sentinel}}, sentinel, true},
		{"update_error", "default", "default", &setupScriptedDB{failStep: 2, failExec: setupScriptedExec{execErr: sentinel}}, sentinel, true},
		{"rows_affected_error", "default", "default", &setupScriptedDB{failStep: 2, failExec: setupScriptedExec{rowErr: sentinel}}, sentinel, true},
		{"not_found_rolls_back", "default", "default", &setupScriptedDB{failStep: 2, failExec: setupScriptedExec{affected: 0}}, ErrBootstrapCredentialNotFound, true},
		{"commit_error", "default", "default", &setupScriptedDB{commitErr: sentinel}, sentinel, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertSetupErrOutcome(t, NewIdentitySubjectStore(tc.db).ReopenSetup(context.Background(), tc.tenant, tc.workspace), tc.wantErrIs, true, tc.db, tc.rb)
		})
	}
}

func TestCompleteSetupErrorsAndValidation(t *testing.T) {
	t.Parallel()
	sentinel, now := errors.New("boom-complete"), time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	unsealed := []setupScriptedQuery{{vals: [][]any{{false}}}}
	cases := []struct {
		name, tenant, workspace string
		at                      time.Time
		db                      *setupScriptedDB
		wantComp, wantErr, rb   bool
		wantErrIs               error
	}{
		{"empty_tenant", "", "default", now, &setupScriptedDB{}, false, true, false, nil},
		{"empty_workspace", "default", "", now, &setupScriptedDB{}, false, true, false, nil},
		{"zero_time_defaults_utc", "default", "default", time.Time{}, &setupScriptedDB{queries: unsealed}, true, false, false, nil},
		{"begin_error", "default", "default", now, &setupScriptedDB{beginErr: sentinel}, false, true, false, sentinel},
		{"lock_error", "default", "default", now, &setupScriptedDB{failStep: 1, failExec: setupScriptedExec{execErr: sentinel}}, false, true, true, sentinel},
		{"state_query_error", "default", "default", now, &setupScriptedDB{queries: []setupScriptedQuery{{err: sentinel}}}, false, true, true, sentinel},
		{"state_rows_err", "default", "default", now, &setupScriptedDB{queries: []setupScriptedQuery{{rowErr: sentinel}}}, false, true, true, sentinel},
		{"state_missing_row", "default", "default", now, &setupScriptedDB{queries: []setupScriptedQuery{{}}}, false, false, true, nil},
		{"state_scan_error", "default", "default", now, &setupScriptedDB{queries: []setupScriptedQuery{{vals: [][]any{{false}}, scanErr: sentinel}}}, false, true, true, sentinel},
		{"seal_exec_error", "default", "default", now, &setupScriptedDB{queries: unsealed, failStep: 2, failExec: setupScriptedExec{execErr: sentinel}}, false, true, true, sentinel},
		{"rows_affected_error", "default", "default", now, &setupScriptedDB{queries: unsealed, failStep: 2, failExec: setupScriptedExec{rowErr: sentinel}}, false, true, true, sentinel},
		{"zero_rows_affected", "default", "default", now, &setupScriptedDB{queries: unsealed, failStep: 2, failExec: setupScriptedExec{affected: 0}}, false, false, true, nil},
		{"commit_error", "default", "default", now, &setupScriptedDB{queries: unsealed, commitErr: sentinel}, false, true, true, sentinel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			completed, err := NewIdentitySubjectStore(tc.db).CompleteSetup(context.Background(), tc.tenant, tc.workspace, tc.at)
			if completed != tc.wantComp {
				t.Fatalf("completed = %t, want %t", completed, tc.wantComp)
			}
			assertSetupErrOutcome(t, err, tc.wantErrIs, tc.wantErr, tc.db, tc.rb)
			if tc.wantComp && (len(tc.db.execArgs) < 2 || tc.db.execArgs[1][2].(time.Time).IsZero()) {
				t.Fatalf("expected non-zero seal timestamp arg, got %#v", tc.db.execArgs)
			}
		})
	}
}

func TestUpdateSetupAdminErrorsAndValidation(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("boom-admin")
	base := SetupAdminUpdate{
		TenantID: "default", WorkspaceID: "default", CurrentSubjectIDHash: "sha256:admin", NewSubjectIDHash: "sha256:alice",
		Password: LocalIdentityPasswordReset{
			UserID: "user-1", CredentialID: "cred-2", PasswordHash: "$2a$10$h",
			PasswordAlgorithm: "bcrypt", PasswordParametersHash: "sha256:p", ResetAt: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
		},
	}
	open, qs := setupScriptedQuery{vals: [][]any{{false, false}}}, []setupScriptedQuery{{vals: [][]any{{false, false}}}, {vals: [][]any{{false}}}}
	execErr, rowErr, zero := setupScriptedExec{execErr: sentinel}, setupScriptedExec{rowErr: sentinel}, setupScriptedExec{affected: 0}
	cases := []struct {
		name      string
		mutate    func(*SetupAdminUpdate)
		db        *setupScriptedDB
		wantErrIs error
		rb        bool
	}{
		{"empty_tenant", func(u *SetupAdminUpdate) { u.TenantID = "" }, &setupScriptedDB{}, nil, false},
		{"empty_workspace", func(u *SetupAdminUpdate) { u.WorkspaceID = "" }, &setupScriptedDB{}, nil, false},
		{"empty_subject", func(u *SetupAdminUpdate) { u.CurrentSubjectIDHash = "" }, &setupScriptedDB{}, nil, false},
		{"begin_error", nil, &setupScriptedDB{beginErr: sentinel}, sentinel, false},
		{"lock_error", nil, &setupScriptedDB{failStep: 1, failExec: execErr}, sentinel, true},
		{"slot_query_error", nil, &setupScriptedDB{queries: []setupScriptedQuery{{err: sentinel}}}, sentinel, true},
		{"slot_rows_err", nil, &setupScriptedDB{queries: []setupScriptedQuery{{rowErr: sentinel}}}, sentinel, true},
		{"slot_missing_row", nil, &setupScriptedDB{queries: []setupScriptedQuery{{}}}, ErrSetupAlreadyCompleted, true},
		{"slot_scan_error", nil, &setupScriptedDB{queries: []setupScriptedQuery{{vals: [][]any{{false, false}}, scanErr: sentinel}}}, sentinel, true},
		{"collision_query_error", nil, &setupScriptedDB{queries: []setupScriptedQuery{open, {err: sentinel}}}, sentinel, true},
		{"collision_scan_error", nil, &setupScriptedDB{queries: []setupScriptedQuery{open, {vals: [][]any{{false}}, scanErr: sentinel}}}, sentinel, true},
		{"rename_exec_error", nil, &setupScriptedDB{queries: qs, failStep: 2, failExec: execErr}, sentinel, true},
		{"rename_rows_err", nil, &setupScriptedDB{queries: qs, failStep: 2, failExec: rowErr}, sentinel, true},
		{"rename_zero_rows", nil, &setupScriptedDB{queries: qs, failStep: 2, failExec: zero}, nil, true},
		{"boot_exec_error", nil, &setupScriptedDB{queries: qs, failStep: 3, failExec: execErr}, sentinel, true},
		{"boot_rows_err", nil, &setupScriptedDB{queries: qs, failStep: 3, failExec: rowErr}, sentinel, true},
		{"boot_zero_rows", nil, &setupScriptedDB{queries: qs, failStep: 3, failExec: zero}, nil, true},
		{"revoke_error", nil, &setupScriptedDB{queries: qs, failStep: 4, failExec: execErr}, sentinel, true},
		{"insert_error", nil, &setupScriptedDB{queries: qs, failStep: 5, failExec: execErr}, sentinel, true},
		{"clear_attempts_error", nil, &setupScriptedDB{queries: qs, failStep: 6, failExec: execErr}, sentinel, true},
		{"commit_error", nil, &setupScriptedDB{queries: qs, commitErr: sentinel}, sentinel, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := base
			if tc.mutate != nil {
				tc.mutate(&in)
			}
			assertSetupErrOutcome(t, NewIdentitySubjectStore(tc.db).UpdateSetupAdmin(context.Background(), in), tc.wantErrIs, true, tc.db, tc.rb)
		})
	}
}

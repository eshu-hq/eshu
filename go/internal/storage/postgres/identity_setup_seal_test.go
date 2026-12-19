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
)

func TestSetupNeededReadsSetupCompletedAtIsNull(t *testing.T) {
	t.Parallel()

	for _, want := range []bool{true, false} {
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{want}}}},
		}
		store := NewIdentitySubjectStore(db)
		got, err := store.SetupNeeded(context.Background(), BootstrapAdminTenantID, BootstrapAdminWorkspaceID)
		if err != nil {
			t.Fatalf("SetupNeeded() error = %v", err)
		}
		if got != want {
			t.Fatalf("SetupNeeded() = %t, want %t", got, want)
		}
		if len(db.queries) != 1 || !strings.Contains(db.queries[0].query, "setup_completed_at IS NULL") {
			t.Fatalf("SetupNeeded query must check setup_completed_at IS NULL: %#v", db.queries)
		}
	}
}

func TestResetBootstrapCredentialDoesNotClearSetupCompletedAt(t *testing.T) {
	t.Parallel()

	if strings.Contains(resetBootstrapCredentialQuery, "setup_completed_at") {
		t.Fatalf("resetBootstrapCredentialQuery must never touch setup_completed_at:\n%s", resetBootstrapCredentialQuery)
	}
}

func TestConsumeBootstrapCredentialAlsoSetsSetupCompletedAtOnlyWhenEnvelopePresent(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"setup_completed_at = COALESCE(setup_completed_at, $4)",
		"envelope_present = TRUE",
	} {
		if !strings.Contains(consumeBootstrapCredentialQuery, want) {
			t.Fatalf("consumeBootstrapCredentialQuery must contain %q:\n%s", want, consumeBootstrapCredentialQuery)
		}
	}
}

func TestSetupClaimOpenRequiresUnsealedAndUnconsumed(t *testing.T) {
	t.Parallel()

	for _, want := range []bool{true, false} {
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{want}}}},
		}
		got, err := NewIdentitySubjectStore(db).SetupClaimOpen(context.Background(), BootstrapAdminTenantID, BootstrapAdminWorkspaceID)
		if err != nil {
			t.Fatalf("SetupClaimOpen() error = %v", err)
		}
		if got != want {
			t.Fatalf("SetupClaimOpen() = %t, want %t", got, want)
		}
		if len(db.queries) != 1 || !strings.Contains(db.queries[0].query, "setup_completed_at IS NULL") || !strings.Contains(db.queries[0].query, "consumed_at IS NULL") {
			t.Fatalf("SetupClaimOpen query must check both setup_completed_at IS NULL and consumed_at IS NULL: %#v", db.queries)
		}
	}
}

func TestCompleteSetupMFARejectsImmediateSealAfterDeferredConsume(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			// setup_completed_at=false, consumed_at=true (an earlier defer_seal=true already ran)
			queryResponses: []queueFakeRows{{rows: [][]any{{false, true}}}},
		},
	}
	completed, err := NewIdentitySubjectStore(db).CompleteSetupMFA(context.Background(), CompleteSetupMFAInput{
		TenantID:      BootstrapAdminTenantID,
		WorkspaceID:   BootstrapAdminWorkspaceID,
		SubjectIDHash: "sha256:owner",
		DeferSeal:     false,
		MFA: LocalIdentityMFAReset{
			UserID:             "user-1",
			MFAFactorID:        "factor-second",
			MFAFactorKind:      "recovery_code",
			RecoveryCodeHashes: []string{"sha256:orphaned-code"},
			ResetAt:            time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
		},
	})
	if err != nil {
		t.Fatalf("CompleteSetupMFA(DeferSeal=false) error = %v", err)
	}
	if completed {
		t.Fatal("CompleteSetupMFA(DeferSeal=false) must fail closed after earlier defer_seal=true consumed step 3")
	}
	for _, exec := range db.execs {
		if strings.Contains(exec.query, "identity_mfa_") {
			t.Fatalf("mutated MFA table after consumed_at was already set: %#v", db.execs)
		}
	}
	if db.committed {
		t.Fatal("must roll back without committing")
	}
}

func TestResetBootstrapCredentialRejectsMismatchedUsernameAfterRename(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	makeInput := func(usernameHash string) ResetBootstrapCredentialInput {
		return ResetBootstrapCredentialInput{
			TenantID: BootstrapAdminTenantID, WorkspaceID: BootstrapAdminWorkspaceID,
			UsernameHash: usernameHash, SealedCredential: "ESK1.key1.nonce.ct", KeyID: "key1",
			PasswordHash: "$2a$10$hash", PasswordAlgorithm: "bcrypt", PasswordParametersHash: "sha256:bcrypt",
			MFAFactorID: "factor-1", RecoveryCodeHash: "sha256:rc", ResetAt: now,
		}
	}

	t.Run("old pre-rename username rejected without mutating password or MFA", func(t *testing.T) {
		t.Parallel()
		db := &fakeBeginnerExecQueryer{
			fakeExecQueryer: fakeExecQueryer{
				queryResponses: []queueFakeRows{
					{rows: [][]any{{"sha256:alice"}}}, // selectBootstrapCredentialSubjectQuery
					{rows: [][]any{{"sha256:alice"}}}, // selectBootstrapCredentialUsernameHashQuery
				},
			},
		}
		err := NewIdentitySubjectStore(db).ResetBootstrapCredential(context.Background(), makeInput("sha256:admin"))
		if !errors.Is(err, ErrBootstrapCredentialUsernameMismatch) {
			t.Fatalf("ResetBootstrapCredential() error = %v, want ErrBootstrapCredentialUsernameMismatch", err)
		}
		if db.committed {
			t.Fatal("must not commit on username mismatch")
		}
		for _, exec := range db.execs {
			if strings.Contains(exec.query, "identity_local_credentials") || strings.Contains(exec.query, "identity_mfa_") {
				t.Fatalf("mutated credential/MFA on username mismatch: %#v", db.execs)
			}
		}
	})

	t.Run("current renamed username succeeds", func(t *testing.T) {
		t.Parallel()
		db := &fakeBeginnerExecQueryer{
			fakeExecQueryer: fakeExecQueryer{
				queryResponses: []queueFakeRows{
					{rows: [][]any{{"sha256:alice"}}}, // selectBootstrapCredentialSubjectQuery
					{rows: [][]any{{"sha256:alice"}}}, // selectBootstrapCredentialUsernameHashQuery
					{rows: [][]any{{"user-alice"}}},   // selectBootstrapCredentialOwnerUserIDQuery
				},
				execResults: []sql.Result{
					fakeResultWithRowsAffected{rowsAffected: 1}, // lock 3456
					fakeResultWithRowsAffected{rowsAffected: 1}, // resetBootstrapCredentialQuery
					fakeResultWithRowsAffected{rowsAffected: 1}, // rotateBootstrapCredentialPasswordQuery
				},
			},
		}
		if err := NewIdentitySubjectStore(db).ResetBootstrapCredential(context.Background(), makeInput("sha256:alice")); err != nil {
			t.Fatalf("ResetBootstrapCredential(matching username) error = %v", err)
		}
		if !db.committed {
			t.Fatal("expected commit")
		}
	})
}

func TestReopenSetupClearsSetupCompletedAtUnderAdvisoryLock(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			execResults: []sql.Result{
				fakeResultWithRowsAffected{rowsAffected: 1}, // lock 3456
				fakeResultWithRowsAffected{rowsAffected: 1}, // UPDATE reopen
			},
		},
	}
	store := NewIdentitySubjectStore(db)
	if err := store.ReopenSetup(context.Background(), BootstrapAdminTenantID, BootstrapAdminWorkspaceID); err != nil {
		t.Fatalf("ReopenSetup() error = %v", err)
	}
	if !db.committed || db.rolledBack {
		t.Fatalf("committed=%t rolledBack=%t, want commit", db.committed, db.rolledBack)
	}
	if len(db.execs) != 2 || !strings.Contains(db.execs[0].query, "pg_advisory_xact_lock(3456)") {
		t.Fatalf("expected advisory lock 3456 first, got %#v", db.execs)
	}
	if !strings.Contains(db.execs[1].query, "setup_completed_at = NULL") {
		t.Fatalf("reopen query must clear setup_completed_at: %s", db.execs[1].query)
	}
}

func TestReopenSetupReturnsNotFoundWhenNoBootstrapRow(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			execResults: []sql.Result{
				fakeResultWithRowsAffected{rowsAffected: 1}, // lock 3456
				fakeResultWithRowsAffected{rowsAffected: 0}, // no row updated
			},
		},
	}
	store := NewIdentitySubjectStore(db)
	err := store.ReopenSetup(context.Background(), BootstrapAdminTenantID, BootstrapAdminWorkspaceID)
	if !errors.Is(err, ErrBootstrapCredentialNotFound) {
		t.Fatalf("ReopenSetup() error = %v, want ErrBootstrapCredentialNotFound", err)
	}
	if db.committed {
		t.Fatal("ReopenSetup must not commit when no row matched")
	}
}

func TestCompleteSetupSealsAtomicallyAndRejectsConcurrentLoser(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	t.Run("winner seals setup_completed_at", func(t *testing.T) {
		t.Parallel()
		db := &fakeBeginnerExecQueryer{
			fakeExecQueryer: fakeExecQueryer{
				queryResponses: []queueFakeRows{{rows: [][]any{{false}}}},
				execResults: []sql.Result{
					fakeResultWithRowsAffected{rowsAffected: 1}, // lock 3456
					fakeResultWithRowsAffected{rowsAffected: 1}, // seal UPDATE
				},
			},
		}
		store := NewIdentitySubjectStore(db)
		completed, err := store.CompleteSetup(context.Background(), BootstrapAdminTenantID, BootstrapAdminWorkspaceID, now)
		if err != nil {
			t.Fatalf("CompleteSetup() error = %v", err)
		}
		if !completed {
			t.Fatal("CompleteSetup() completed = false, want true")
		}
		if !db.committed || db.rolledBack {
			t.Fatalf("committed=%t rolledBack=%t, want commit", db.committed, db.rolledBack)
		}
		if len(db.execs) != 2 || !strings.Contains(db.execs[1].query, "setup_completed_at = $3") {
			t.Fatalf("expected seal UPDATE setting setup_completed_at, got %#v", db.execs)
		}
	})

	t.Run("concurrent loser rolls back untouched", func(t *testing.T) {
		t.Parallel()
		db := &fakeBeginnerExecQueryer{
			fakeExecQueryer: fakeExecQueryer{
				queryResponses: []queueFakeRows{{rows: [][]any{{true}}}},
			},
		}
		store := NewIdentitySubjectStore(db)
		completed, err := store.CompleteSetup(context.Background(), BootstrapAdminTenantID, BootstrapAdminWorkspaceID, now)
		if err != nil {
			t.Fatalf("CompleteSetup() error = %v", err)
		}
		if completed {
			t.Fatal("CompleteSetup() completed = true, want false when already sealed")
		}
		if db.committed {
			t.Fatal("transaction must not commit when already sealed")
		}
	})
}

func TestCompleteSetupMFADeferSealLeavesSetupCompletedAtUnset(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	t.Run("deferred seal consumes envelope without setting setup_completed_at", func(t *testing.T) {
		t.Parallel()
		db := &fakeBeginnerExecQueryer{
			fakeExecQueryer: fakeExecQueryer{
				queryResponses: []queueFakeRows{{rows: [][]any{{false, false}}}},
				execResults:    []sql.Result{fakeResultWithRowsAffected{rowsAffected: 1}},
			},
		}
		store := NewIdentitySubjectStore(db)
		completed, err := store.CompleteSetupMFA(context.Background(), CompleteSetupMFAInput{
			TenantID:      BootstrapAdminTenantID,
			WorkspaceID:   BootstrapAdminWorkspaceID,
			SubjectIDHash: "sha256:owner",
			DeferSeal:     true,
			MFA: LocalIdentityMFAReset{
				UserID:             "user-1",
				MFAFactorID:        "factor-1",
				MFAFactorKind:      "recovery_code",
				RecoveryCodeHashes: []string{"sha256:code-1"},
				ResetAt:            now,
			},
		})
		if err != nil {
			t.Fatalf("CompleteSetupMFA(DeferSeal=true) error = %v", err)
		}
		if !completed {
			t.Fatal("CompleteSetupMFA(DeferSeal=true) completed = false, want true")
		}
		if !db.committed {
			t.Fatal("expected commit")
		}
		lastExec := db.execs[len(db.execs)-1].query
		if strings.Contains(lastExec, "setup_completed_at = $4") {
			t.Fatalf("deferred seal must not set setup_completed_at:\n%s", lastExec)
		}
		if !strings.Contains(lastExec, "consumed_at = $4") {
			t.Fatalf("deferred seal must consume bootstrap credential:\n%s", lastExec)
		}
	})

	t.Run("second racing deferred call does not mutate MFA", func(t *testing.T) {
		t.Parallel()
		db := &fakeBeginnerExecQueryer{
			fakeExecQueryer: fakeExecQueryer{
				// setup_completed_at=false, consumed_at=true (racer already enrolled MFA)
				queryResponses: []queueFakeRows{{rows: [][]any{{false, true}}}},
			},
		}
		store := NewIdentitySubjectStore(db)
		completed, err := store.CompleteSetupMFA(context.Background(), CompleteSetupMFAInput{
			TenantID:      BootstrapAdminTenantID,
			WorkspaceID:   BootstrapAdminWorkspaceID,
			SubjectIDHash: "sha256:owner",
			DeferSeal:     true,
			MFA: LocalIdentityMFAReset{
				UserID:             "user-1",
				MFAFactorID:        "factor-2",
				MFAFactorKind:      "recovery_code",
				RecoveryCodeHashes: []string{"sha256:code-2"},
				ResetAt:            now,
			},
		})
		if err != nil {
			t.Fatalf("CompleteSetupMFA() error = %v", err)
		}
		if completed {
			t.Fatal("CompleteSetupMFA() completed = true, want false on concurrent deferred call")
		}
		for _, exec := range db.execs {
			if strings.Contains(exec.query, "identity_mfa_") {
				t.Fatalf("mutated MFA table on losing deferred race: %#v", db.execs)
			}
		}
	})
}

func TestUpdateSetupAdminRenamesUsernameAndRotatesPasswordAtomically(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: [][]any{{false, false}}}, // setup_completed_at=false, consumed_at=false
				{rows: [][]any{{false}}},        // collision check -> false
			},
			execResults: []sql.Result{
				fakeResultWithRowsAffected{rowsAffected: 1}, // lock 3456
				fakeResultWithRowsAffected{rowsAffected: 1}, // UPDATE identity_users
				fakeResultWithRowsAffected{rowsAffected: 1}, // UPDATE identity_bootstrap_credentials
				fakeResultWithRowsAffected{rowsAffected: 1}, // revoke credentials
				fakeResultWithRowsAffected{rowsAffected: 1}, // insert credential
				fakeResultWithRowsAffected{rowsAffected: 1}, // clear failed attempts
			},
		},
	}
	store := NewIdentitySubjectStore(db)
	err := store.UpdateSetupAdmin(context.Background(), SetupAdminUpdate{
		TenantID:             BootstrapAdminTenantID,
		WorkspaceID:          BootstrapAdminWorkspaceID,
		CurrentSubjectIDHash: "sha256:admin",
		NewSubjectIDHash:     "sha256:alice",
		NewProfileHandleHash: "sha256:alice",
		Password: LocalIdentityPasswordReset{
			UserID:                 "user-1",
			CredentialID:           "cred-2",
			PasswordHash:           "$2a$10$newhash",
			PasswordAlgorithm:      "bcrypt",
			PasswordParametersHash: "sha256:bcrypt",
			ResetAt:                now,
		},
	})
	if err != nil {
		t.Fatalf("UpdateSetupAdmin() error = %v", err)
	}
	if !db.committed || db.rolledBack {
		t.Fatalf("committed=%t rolledBack=%t, want commit", db.committed, db.rolledBack)
	}
	var sawRenameUser, sawUpdateBootstrap, sawInsertCred bool
	for _, exec := range db.execs {
		switch {
		case strings.Contains(exec.query, "UPDATE identity_users"):
			sawRenameUser = true
		case strings.Contains(exec.query, "UPDATE identity_bootstrap_credentials"):
			sawUpdateBootstrap = true
		case strings.Contains(exec.query, "INSERT INTO identity_local_credentials"):
			sawInsertCred = true
		}
	}
	if !sawRenameUser || !sawUpdateBootstrap || !sawInsertCred {
		t.Fatalf("missing updates: renameUser=%t updateBootstrap=%t insertCred=%t",
			sawRenameUser, sawUpdateBootstrap, sawInsertCred)
	}
}

func TestUpdateSetupAdminRejectsUsernameCollisionAndSealedState(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	baseUpdate := SetupAdminUpdate{
		TenantID:             BootstrapAdminTenantID,
		WorkspaceID:          BootstrapAdminWorkspaceID,
		CurrentSubjectIDHash: "sha256:admin",
		NewSubjectIDHash:     "sha256:taken",
		NewProfileHandleHash: "sha256:taken",
		Password: LocalIdentityPasswordReset{
			UserID:                 "user-1",
			CredentialID:           "cred-2",
			PasswordHash:           "$2a$10$newhash",
			PasswordAlgorithm:      "bcrypt",
			PasswordParametersHash: "sha256:bcrypt",
			ResetAt:                now,
		},
	}

	t.Run("collision returns ErrLocalIdentityUsernameConflict", func(t *testing.T) {
		t.Parallel()
		db := &fakeBeginnerExecQueryer{
			fakeExecQueryer: fakeExecQueryer{
				queryResponses: []queueFakeRows{
					{rows: [][]any{{false, false}}}, // unsealed, unconsumed
					{rows: [][]any{{true}}},         // collision!
				},
			},
		}
		err := NewIdentitySubjectStore(db).UpdateSetupAdmin(context.Background(), baseUpdate)
		if !errors.Is(err, ErrLocalIdentityUsernameConflict) {
			t.Fatalf("UpdateSetupAdmin() error = %v, want ErrLocalIdentityUsernameConflict", err)
		}
		if db.committed {
			t.Fatal("must not commit on collision")
		}
	})

	t.Run("already sealed returns ErrSetupAlreadyCompleted", func(t *testing.T) {
		t.Parallel()
		db := &fakeBeginnerExecQueryer{
			fakeExecQueryer: fakeExecQueryer{
				queryResponses: []queueFakeRows{
					{rows: [][]any{{true, true}}}, // already sealed!
				},
			},
		}
		err := NewIdentitySubjectStore(db).UpdateSetupAdmin(context.Background(), baseUpdate)
		if !errors.Is(err, ErrSetupAlreadyCompleted) {
			t.Fatalf("UpdateSetupAdmin() error = %v, want ErrSetupAlreadyCompleted", err)
		}
		if db.committed {
			t.Fatal("must not commit when sealed")
		}
	})

	t.Run("step 3 consumed returns ErrSetupCredentialsConsumed", func(t *testing.T) {
		t.Parallel()
		db := &fakeBeginnerExecQueryer{
			fakeExecQueryer: fakeExecQueryer{
				queryResponses: []queueFakeRows{
					{rows: [][]any{{false, true}}}, // unsealed, but step 3 already consumed!
				},
			},
		}
		err := NewIdentitySubjectStore(db).UpdateSetupAdmin(context.Background(), baseUpdate)
		if !errors.Is(err, ErrSetupCredentialsConsumed) {
			t.Fatalf("UpdateSetupAdmin() error = %v, want ErrSetupCredentialsConsumed", err)
		}
		if db.committed {
			t.Fatal("must not commit after step 3 consumed")
		}
	})
}

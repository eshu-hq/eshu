// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupSealLiveProofDSN() string {
	for _, envVar := range []string{
		"ESHU_POSTGRES_DSN",
		"ESHU_BOOTSTRAP_CREDENTIAL_PROOF_DSN",
		"ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN",
	} {
		if dsn := strings.TrimSpace(os.Getenv(envVar)); dsn != "" {
			return dsn
		}
	}
	return ""
}

func requireSetupSealLiveDSN(t *testing.T) string {
	t.Helper()
	dsn := setupSealLiveProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #12776 setup seal live Postgres proof")
	}
	return dsn
}

type liveBootstrapCredentialRowState struct {
	SubjectIDHash    string
	UsernameHash     string
	SealedCredential string
	ConsumedAt       sql.NullTime
	SetupCompletedAt sql.NullTime
}

func readLiveBootstrapCredentialRow(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	tenantID, workspaceID string,
) liveBootstrapCredentialRowState {
	t.Helper()
	var state liveBootstrapCredentialRowState
	row := db.QueryRowContext(ctx, `
SELECT subject_id_hash, username_hash, sealed_credential, consumed_at, setup_completed_at
FROM identity_bootstrap_credentials
WHERE tenant_id = $1 AND workspace_id = $2
`, tenantID, workspaceID)
	if err := row.Scan(
		&state.SubjectIDHash,
		&state.UsernameHash,
		&state.SealedCredential,
		&state.ConsumedAt,
		&state.SetupCompletedAt,
	); err != nil {
		t.Fatalf("read identity_bootstrap_credentials row: %v", err)
	}
	return state
}

func seedLiveSetupSealFixture(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	tenantID, workspaceID, userID, subjectIDHash, usernameHash string,
	now time.Time,
) *IdentitySubjectStore {
	t.Helper()
	seedBootstrapCredentialFixture(t, ctx, db, tenantID, workspaceID, userID, subjectIDHash, now)
	store := NewIdentitySubjectStore(SQLDB{DB: db})
	inserted, err := store.GenerateBootstrapCredential(ctx, BootstrapCredentialSeal{
		TenantID:         tenantID,
		WorkspaceID:      workspaceID,
		SubjectIDHash:    subjectIDHash,
		UsernameHash:     usernameHash,
		SealedCredential: "ESK1.key1.nonce.ciphertext",
		KeyID:            "key1",
		GeneratedAt:      now,
	})
	if err != nil {
		t.Fatalf("seed GenerateBootstrapCredential() error = %v", err)
	}
	if !inserted {
		t.Fatal("seed GenerateBootstrapCredential() inserted = false, want true")
	}
	return store
}

func assertLiveMFARowCounts(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	userID, wantFactorID, wantRecoveryHash string,
) {
	t.Helper()
	var totalFactors, matchingActiveFactors int
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*), COUNT(*) FILTER (WHERE factor_id = $2 AND status = 'active' AND revoked_at IS NULL)
FROM identity_mfa_factors
WHERE user_id = $1
`, userID, wantFactorID).Scan(&totalFactors, &matchingActiveFactors); err != nil {
		t.Fatalf("read identity_mfa_factors counts: %v", err)
	}
	if totalFactors != 1 || matchingActiveFactors != 1 {
		t.Fatalf("identity_mfa_factors total=%d matching_active=%d for factor %q, want 1/1 (zero orphan factors)",
			totalFactors, matchingActiveFactors, wantFactorID)
	}

	var totalCodes, matchingActiveCodes int
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*), COUNT(*) FILTER (WHERE recovery_code_hash = $2 AND status = 'active' AND revoked_at IS NULL)
FROM identity_mfa_recovery_codes
WHERE user_id = $1
`, userID, wantRecoveryHash).Scan(&totalCodes, &matchingActiveCodes); err != nil {
		t.Fatalf("read identity_mfa_recovery_codes counts: %v", err)
	}
	if totalCodes != 1 || matchingActiveCodes != 1 {
		t.Fatalf("identity_mfa_recovery_codes total=%d matching_active=%d for hash %q, want 1/1 (zero orphan codes)",
			totalCodes, matchingActiveCodes, wantRecoveryHash)
	}
}

// TestIdentitySetupSealLiveDeferredThenImmediateCompleteSetupMFA proves on live
// PostgreSQL (#12776): a deferred (DeferSeal=true) CompleteSetupMFA consumes the
// bootstrap credential without setting setup_completed_at, and a follow-up
// immediate (DeferSeal=false) CompleteSetupMFA on the same row fails closed
// (completed=false, err=nil) without sealing setup_completed_at or writing any
// orphan MFA factor or recovery code rows.
func TestIdentitySetupSealLiveDeferredThenImmediateCompleteSetupMFA(t *testing.T) {
	dsn := requireSetupSealLiveDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	db, _ := openBootstrapCredentialSchemaFixture(t, ctx, dsn)
	now := time.Now().UTC().Truncate(time.Millisecond)
	const (
		tenantID      = "tenant-seal-defer-then-imm"
		workspaceID   = "workspace-seal-defer-then-imm"
		userID        = "user-seal-defer-then-imm"
		subjectIDHash = "sha256:subject-seal-defer-then-imm"
		usernameHash  = "sha256:username-seal-defer-then-imm"
	)
	store := seedLiveSetupSealFixture(t, ctx, db, tenantID, workspaceID, userID, subjectIDHash, usernameHash, now)

	completed, err := store.CompleteSetupMFA(ctx, CompleteSetupMFAInput{
		TenantID:      tenantID,
		WorkspaceID:   workspaceID,
		SubjectIDHash: subjectIDHash,
		DeferSeal:     true,
		MFA: LocalIdentityMFAReset{
			UserID:             userID,
			MFAFactorID:        "factor-deferred",
			MFAFactorKind:      "recovery_code",
			RecoveryCodeHashes: []string{"sha256:code-deferred"},
			ResetAt:            now.Add(time.Second),
		},
	})
	if err != nil {
		t.Fatalf("CompleteSetupMFA(DeferSeal=true) error = %v", err)
	}
	if !completed {
		t.Fatal("CompleteSetupMFA(DeferSeal=true) completed = false, want true")
	}

	row := readLiveBootstrapCredentialRow(t, ctx, db, tenantID, workspaceID)
	if row.SealedCredential != "" || !row.ConsumedAt.Valid || row.SetupCompletedAt.Valid {
		t.Fatalf("after defer_seal row = %+v, want empty sealed_credential, consumed_at set, setup_completed_at NULL", row)
	}
	if needed, err := store.SetupNeeded(ctx, tenantID, workspaceID); err != nil || !needed {
		t.Fatalf("SetupNeeded() after defer_seal = (%t, %v), want (true, nil)", needed, err)
	}
	if claimOpen, err := store.SetupClaimOpen(ctx, tenantID, workspaceID); err != nil || claimOpen {
		t.Fatalf("SetupClaimOpen() after defer_seal = (%t, %v), want (false, nil)", claimOpen, err)
	}

	// Follow-up immediate seal on the already-consumed row MUST fail closed.
	completed, err = store.CompleteSetupMFA(ctx, CompleteSetupMFAInput{
		TenantID:      tenantID,
		WorkspaceID:   workspaceID,
		SubjectIDHash: subjectIDHash,
		DeferSeal:     false,
		MFA: LocalIdentityMFAReset{
			UserID:             userID,
			MFAFactorID:        "factor-immediate-loser",
			MFAFactorKind:      "recovery_code",
			RecoveryCodeHashes: []string{"sha256:code-immediate-loser"},
			ResetAt:            now.Add(2 * time.Second),
		},
	})
	if err != nil {
		t.Fatalf("follow-up CompleteSetupMFA(DeferSeal=false) error = %v", err)
	}
	if completed {
		t.Fatal("follow-up CompleteSetupMFA(DeferSeal=false) completed = true, want false (fail closed)")
	}

	row = readLiveBootstrapCredentialRow(t, ctx, db, tenantID, workspaceID)
	if row.SealedCredential != "" || !row.ConsumedAt.Valid || row.SetupCompletedAt.Valid {
		t.Fatalf("after blocked follow-up row = %+v, want setup_completed_at still NULL", row)
	}
	assertLiveMFARowCounts(t, ctx, db, userID, "factor-deferred", "sha256:code-deferred")
}

// TestIdentitySetupSealLiveMixedDeferAndImmediateConcurrentRace proves on live
// PostgreSQL (#12776) that racing DeferSeal=true and DeferSeal=false calls to
// CompleteSetupMFA on independent connections serialize under advisory lock
// 3456: exactly one wins, the loser fails closed (completed=false, err=nil),
// and zero orphan MFA factor or recovery code rows are left behind.
func TestIdentitySetupSealLiveMixedDeferAndImmediateConcurrentRace(t *testing.T) {
	dsn := requireSetupSealLiveDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	const rounds = 5
	for round := 0; round < rounds; round++ {
		round := round
		t.Run(fmt.Sprintf("round-%d", round), func(t *testing.T) {
			ownerDB, schemaName := openBootstrapCredentialSchemaFixture(t, ctx, dsn)
			now := time.Now().UTC().Truncate(time.Millisecond)
			tenantID := fmt.Sprintf("tenant-mixed-race-%d", round)
			workspaceID := fmt.Sprintf("workspace-mixed-race-%d", round)
			userID := fmt.Sprintf("user-mixed-race-%d", round)
			subjectIDHash := fmt.Sprintf("sha256:subject-mixed-race-%d", round)
			usernameHash := fmt.Sprintf("sha256:username-mixed-race-%d", round)
			ownerStore := seedLiveSetupSealFixture(t, ctx, ownerDB, tenantID, workspaceID, userID, subjectIDHash, usernameHash, now)

			type racerOutcome struct {
				deferSeal bool
				factorID  string
				codeHash  string
				completed bool
				err       error
			}
			outcomes := make(chan racerOutcome, 2)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for _, deferSeal := range []bool{true, false} {
				deferSeal := deferSeal
				label := "immediate"
				if deferSeal {
					label = "deferred"
				}
				factorID := fmt.Sprintf("factor-%s-%d", label, round)
				codeHash := fmt.Sprintf("sha256:code-%s-%d", label, round)
				wg.Add(1)
				go func() {
					defer wg.Done()
					conn := openBootstrapCredentialConn(t, ctx, dsn, schemaName)
					store := NewIdentitySubjectStore(SQLDB{DB: conn})
					<-start
					completed, err := store.CompleteSetupMFA(ctx, CompleteSetupMFAInput{
						TenantID:      tenantID,
						WorkspaceID:   workspaceID,
						SubjectIDHash: subjectIDHash,
						DeferSeal:     deferSeal,
						MFA: LocalIdentityMFAReset{
							UserID:             userID,
							MFAFactorID:        factorID,
							MFAFactorKind:      "recovery_code",
							RecoveryCodeHashes: []string{codeHash},
							ResetAt:            time.Now().UTC(),
						},
					})
					outcomes <- racerOutcome{
						deferSeal: deferSeal,
						factorID:  factorID,
						codeHash:  codeHash,
						completed: completed,
						err:       err,
					}
				}()
			}
			close(start)
			wg.Wait()
			close(outcomes)

			var winners []racerOutcome
			for out := range outcomes {
				if out.err != nil {
					t.Fatalf("racer deferSeal=%t error = %v", out.deferSeal, out.err)
				}
				if out.completed {
					winners = append(winners, out)
				}
			}
			if len(winners) != 1 {
				t.Fatalf("winners = %d, want exactly 1", len(winners))
			}
			winner := winners[0]
			assertLiveMFARowCounts(t, ctx, ownerDB, userID, winner.factorID, winner.codeHash)

			row := readLiveBootstrapCredentialRow(t, ctx, ownerDB, tenantID, workspaceID)
			if row.SealedCredential != "" || !row.ConsumedAt.Valid {
				t.Fatalf("post-race row = %+v, want empty sealed_credential and consumed_at set", row)
			}
			if winner.deferSeal && row.SetupCompletedAt.Valid {
				t.Fatalf("deferred winner left setup_completed_at set: %+v", row)
			}
			if !winner.deferSeal && !row.SetupCompletedAt.Valid {
				t.Fatalf("immediate winner left setup_completed_at NULL: %+v", row)
			}
			if claimOpen, err := ownerStore.SetupClaimOpen(ctx, tenantID, workspaceID); err != nil || claimOpen {
				t.Fatalf("SetupClaimOpen() post-race = (%t, %v), want (false, nil)", claimOpen, err)
			}
		})
	}
}

// TestIdentitySetupSealLiveReopenThenConsumeBootstrapCredentialIsNoOp proves on
// live PostgreSQL (#12776) that after sealing and calling ReopenSetup (leaving
// sealed_credential = ” and clearing setup_completed_at and consumed_at), a
// real ConsumeBootstrapCredential call (as run on normal owner login) is a
// no-op that preserves setup_completed_at IS NULL and SetupClaimOpen == true.
func TestIdentitySetupSealLiveReopenThenConsumeBootstrapCredentialIsNoOp(t *testing.T) {
	dsn := requireSetupSealLiveDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	db, _ := openBootstrapCredentialSchemaFixture(t, ctx, dsn)
	now := time.Now().UTC().Truncate(time.Millisecond)
	const (
		tenantID      = "tenant-reopen-consume"
		workspaceID   = "workspace-reopen-consume"
		userID        = "user-reopen-consume"
		subjectIDHash = "sha256:subject-reopen-consume"
		usernameHash  = "sha256:username-reopen-consume"
	)
	store := seedLiveSetupSealFixture(t, ctx, db, tenantID, workspaceID, userID, subjectIDHash, usernameHash, now)

	sealed, err := store.CompleteSetup(ctx, tenantID, workspaceID, now.Add(time.Second))
	if err != nil || !sealed {
		t.Fatalf("CompleteSetup() = (%t, %v), want (true, nil)", sealed, err)
	}
	if needed, err := store.SetupNeeded(ctx, tenantID, workspaceID); err != nil || needed {
		t.Fatalf("SetupNeeded() after seal = (%t, %v), want (false, nil)", needed, err)
	}

	if err := store.ReopenSetup(ctx, tenantID, workspaceID); err != nil {
		t.Fatalf("ReopenSetup() error = %v", err)
	}
	row := readLiveBootstrapCredentialRow(t, ctx, db, tenantID, workspaceID)
	if row.SealedCredential != "" || row.SetupCompletedAt.Valid || row.ConsumedAt.Valid {
		t.Fatalf("after ReopenSetup row = %+v, want sealed_credential='', setup_completed_at NULL, consumed_at NULL", row)
	}

	consumed, err := store.ConsumeBootstrapCredential(ctx, tenantID, workspaceID, subjectIDHash, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("ConsumeBootstrapCredential() after reopen error = %v", err)
	}
	if consumed {
		t.Fatal("ConsumeBootstrapCredential() after reopen = true, want false (must be a no-op when sealed_credential='')")
	}

	row = readLiveBootstrapCredentialRow(t, ctx, db, tenantID, workspaceID)
	if row.SealedCredential != "" || row.SetupCompletedAt.Valid || row.ConsumedAt.Valid {
		t.Fatalf("after ConsumeBootstrapCredential no-op row = %+v, want setup_completed_at and consumed_at still NULL", row)
	}
	if needed, err := store.SetupNeeded(ctx, tenantID, workspaceID); err != nil || !needed {
		t.Fatalf("SetupNeeded() after reopen + consume no-op = (%t, %v), want (true, nil)", needed, err)
	}
	if claimOpen, err := store.SetupClaimOpen(ctx, tenantID, workspaceID); err != nil || !claimOpen {
		t.Fatalf("SetupClaimOpen() after reopen + consume no-op = (%t, %v), want (true, nil)", claimOpen, err)
	}
}

// TestIdentitySetupSealLiveUpdateSetupAdminAfterConsumeFailsClosed proves on
// live PostgreSQL (#12776) that UpdateSetupAdmin fails closed after credential
// consumption (returning ErrSetupCredentialsConsumed after DeferSeal=true and
// ErrSetupAlreadyCompleted after ConsumeBootstrapCredential) and leaves the
// owner's username hash and active password hash completely unchanged.
func TestIdentitySetupSealLiveUpdateSetupAdminAfterConsumeFailsClosed(t *testing.T) {
	dsn := requireSetupSealLiveDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cases := []struct {
		name        string
		consumeStep func(t *testing.T, store *IdentitySubjectStore, tenantID, workspaceID, userID, subjectIDHash string, at time.Time)
		wantErr     error
	}{
		{
			name: "after_defer_seal_consume",
			consumeStep: func(t *testing.T, store *IdentitySubjectStore, tenantID, workspaceID, userID, subjectIDHash string, at time.Time) {
				t.Helper()
				completed, err := store.CompleteSetupMFA(ctx, CompleteSetupMFAInput{
					TenantID:      tenantID,
					WorkspaceID:   workspaceID,
					SubjectIDHash: subjectIDHash,
					DeferSeal:     true,
					MFA: LocalIdentityMFAReset{
						UserID:             userID,
						MFAFactorID:        "factor-defer-admin-guard",
						MFAFactorKind:      "recovery_code",
						RecoveryCodeHashes: []string{"sha256:code-defer-admin-guard"},
						ResetAt:            at,
					},
				})
				if err != nil || !completed {
					t.Fatalf("CompleteSetupMFA(DeferSeal=true) = (%t, %v), want (true, nil)", completed, err)
				}
			},
			wantErr: ErrSetupCredentialsConsumed,
		},
		{
			name: "after_consume_bootstrap_credential",
			consumeStep: func(t *testing.T, store *IdentitySubjectStore, tenantID, workspaceID, _, subjectIDHash string, at time.Time) {
				t.Helper()
				consumed, err := store.ConsumeBootstrapCredential(ctx, tenantID, workspaceID, subjectIDHash, at)
				if err != nil || !consumed {
					t.Fatalf("ConsumeBootstrapCredential() = (%t, %v), want (true, nil)", consumed, err)
				}
			},
			wantErr: ErrSetupAlreadyCompleted,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			db, _ := openBootstrapCredentialSchemaFixture(t, ctx, dsn)
			now := time.Now().UTC().Truncate(time.Millisecond)
			tenantID := "tenant-update-guard-" + tc.name
			workspaceID := "workspace-update-guard-" + tc.name
			userID := "user-update-guard-" + tc.name
			origSubjectHash := "sha256:subject-orig-" + tc.name
			origUsernameHash := "sha256:username-orig-" + tc.name

			store := seedLiveSetupSealFixture(t, ctx, db, tenantID, workspaceID, userID, origSubjectHash, origUsernameHash, now)
			tc.consumeStep(t, store, tenantID, workspaceID, userID, origSubjectHash, now.Add(time.Second))

			err := store.UpdateSetupAdmin(ctx, SetupAdminUpdate{
				TenantID:             tenantID,
				WorkspaceID:          workspaceID,
				CurrentSubjectIDHash: origSubjectHash,
				NewSubjectIDHash:     "sha256:attacker-renamed",
				NewProfileHandleHash: "sha256:attacker-renamed",
				Password: LocalIdentityPasswordReset{
					UserID:                 userID,
					CredentialID:           "cred-attacker-attempt",
					PasswordHash:           "bcrypt:attacker-password-hash",
					PasswordAlgorithm:      "bcrypt",
					PasswordParametersHash: "sha256:bcrypt-cost",
					ResetAt:                now.Add(2 * time.Second),
				},
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("UpdateSetupAdmin() error = %v, want %v", err, tc.wantErr)
			}

			var userSubjectHash string
			if err := db.QueryRowContext(ctx, `SELECT subject_id_hash FROM identity_users WHERE user_id = $1`, userID).Scan(&userSubjectHash); err != nil {
				t.Fatalf("read identity_users.subject_id_hash: %v", err)
			}
			if userSubjectHash != origSubjectHash {
				t.Fatalf("identity_users.subject_id_hash = %q, want unchanged %q", userSubjectHash, origSubjectHash)
			}

			row := readLiveBootstrapCredentialRow(t, ctx, db, tenantID, workspaceID)
			if row.SubjectIDHash != origSubjectHash || row.UsernameHash != origUsernameHash {
				t.Fatalf("bootstrap row subject/username mutated: got (%q, %q), want (%q, %q)",
					row.SubjectIDHash, row.UsernameHash, origSubjectHash, origUsernameHash)
			}

			var activePasswordHash string
			var totalCreds int
			if err := db.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(MAX(password_hash) FILTER (WHERE status = 'active' AND revoked_at IS NULL), '')
FROM identity_local_credentials
WHERE user_id = $1
`, userID).Scan(&totalCreds, &activePasswordHash); err != nil {
				t.Fatalf("read identity_local_credentials: %v", err)
			}
			if totalCreds != 1 || activePasswordHash != "bcrypt:initial-hash" {
				t.Fatalf("identity_local_credentials total=%d active_hash=%q, want 1 and %q",
					totalCreds, activePasswordHash, "bcrypt:initial-hash")
			}
		})
	}
}

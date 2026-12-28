// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestAcceptLocalIdentityInvitationRequiresActiveInvite(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			queryResponses: []queueFakeRows{{}},
		},
	}
	store := NewIdentitySubjectStore(db)

	err := store.AcceptLocalIdentityInvitation(context.Background(), LocalIdentityInvitationAcceptance{
		InviteCodeHash:         "sha256:missing-invite",
		UserID:                 "user_member",
		SubjectIDHash:          "sha256:member-subject",
		PasswordHash:           "bcrypt:member-password-hash",
		PasswordAlgorithm:      "bcrypt",
		PasswordParametersHash: "sha256:bcrypt-cost",
		AcceptedAt:             time.Date(2026, 6, 22, 12, 30, 0, 0, time.UTC),
	})
	if !errors.Is(err, ErrLocalIdentityInvitationRequired) {
		t.Fatalf("AcceptLocalIdentityInvitation() error = %v, want ErrLocalIdentityInvitationRequired", err)
	}
	if db.committed || !db.rolledBack {
		t.Fatalf("transaction committed=%t rolledBack=%t, want rollback only", db.committed, db.rolledBack)
	}
	if !strings.Contains(db.queries[0].query, "FOR UPDATE") {
		t.Fatalf("invitation acceptance query missing row lock:\n%s", db.queries[0].query)
	}
}

func TestResolveLocalIdentityBreakGlassDisabledByDefault(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	store := NewIdentitySubjectStore(db)

	_, err := store.ResolveLocalIdentityBreakGlass(context.Background(), LocalIdentityBreakGlassAttempt{
		BreakGlassCodeHash: "sha256:break-glass",
		Now:                time.Date(2026, 6, 22, 12, 35, 0, 0, time.UTC),
	})
	if !errors.Is(err, ErrLocalIdentityBreakGlassUnavailable) {
		t.Fatalf("ResolveLocalIdentityBreakGlass() error = %v, want ErrLocalIdentityBreakGlassUnavailable", err)
	}
	query := db.queries[0].query
	for _, want := range []string{
		"UPDATE identity_break_glass_windows",
		"used_at = $2",
		"status = 'active'",
		"expires_at > $2",
		"RETURNING tenant_id",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("break-glass query missing %q:\n%s", want, query)
		}
	}
}

func completeBootstrapRecord() LocalIdentityBootstrapRecord {
	now := time.Date(2026, 6, 22, 12, 10, 0, 0, time.UTC)
	return LocalIdentityBootstrapRecord{
		TenantID:               "tenant_local",
		WorkspaceID:            "workspace_local",
		UserID:                 "user_owner",
		SubjectIDHash:          "sha256:owner-subject",
		PasswordHash:           "bcrypt:owner-password-hash",
		PasswordAlgorithm:      "bcrypt",
		PasswordParametersHash: "sha256:bcrypt-cost",
		MFAFactorID:            "mfa_owner",
		MFAFactorKind:          "recovery_code",
		MFACredentialHandle:    "handle:owner-mfa",
		RecoveryCodeHashes:     []string{"sha256:recovery-a"},
		PolicyRevisionHash:     "sha256:policy",
		CreatedAt:              now,
	}
}

func localIdentityAuthDB(t *testing.T, password string, row []any) *fakeExecQueryer {
	t.Helper()
	if row[4] == "" {
		row[4] = mustBcryptHash(t, password)
	}
	// Non-admin logins resolve role IDs and then permission grants after the
	// credential select. Admin logins short-circuit before those queries, so the
	// trailing empty responses are simply unused for the admin case.
	return &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{row}},
		{rows: [][]any{}},
		{rows: [][]any{}},
	}}
}

func mustBcryptHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("GenerateFromPassword() error = %v", err)
	}
	return string(hash)
}

func fakeQueriesContain(queries []fakeQueryCall, want string) bool {
	for _, q := range queries {
		if strings.Contains(q.query, want) {
			return true
		}
	}
	return false
}

func fakeExecsContainQuery(execs []fakeExecCall, want string) bool {
	for _, exec := range execs {
		if strings.Contains(exec.query, want) {
			return true
		}
	}
	return false
}

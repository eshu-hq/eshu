// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// TestBootstrapLocalIdentityEnvSeededSetsMustChangePassword proves the
// env-seeded bootstrap path (go/cmd/core-api/seed.go
// seedCoreBootstrapAdminFromEnv) threads MustChangePassword=true all the way
// through BootstrapLocalIdentity into the credential INSERT (issue #4976).
func TestBootstrapLocalIdentityEnvSeededSetsMustChangePassword(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{int64(0)}}}},
		},
	}
	store := NewIdentitySubjectStore(db)

	record := completeBootstrapRecord()
	record.MustChangePassword = true
	if err := store.BootstrapLocalIdentity(context.Background(), record); err != nil {
		t.Fatalf("BootstrapLocalIdentity() error = %v", err)
	}
	if !db.committed || db.rolledBack {
		t.Fatalf("transaction committed=%t rolledBack=%t, want commit only", db.committed, db.rolledBack)
	}

	var credentialExec *fakeExecCall
	for i := range db.execs {
		if strings.Contains(db.execs[i].query, "INSERT INTO identity_local_credentials") {
			credentialExec = &db.execs[i]
			break
		}
	}
	if credentialExec == nil {
		t.Fatalf("bootstrap did not insert a local identity credential: %#v", db.execs)
	}
	if len(credentialExec.args) != 7 {
		t.Fatalf("credential insert arg count = %d, want 7 (includes must_change_password): %#v", len(credentialExec.args), credentialExec.args)
	}
	if got := credentialExec.args[6]; got != true {
		t.Fatalf("credential insert must_change_password arg = %v, want true", got)
	}
}

// TestBootstrapLocalIdentityGeneratedModeClearsMustChangePassword is the
// regression guard for ESHU_AUTH_BOOTSTRAP_MODE=generated (and invitation
// acceptance, which never sets the field): the credential INSERT must carry
// must_change_password=false when the caller does not opt in, since the
// generated path already achieves effective rotation through the first-run
// setup wizard (#4965).
func TestBootstrapLocalIdentityGeneratedModeClearsMustChangePassword(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{int64(0)}}}},
		},
	}
	store := NewIdentitySubjectStore(db)

	record := completeBootstrapRecord()
	record.MustChangePassword = false
	if err := store.BootstrapLocalIdentity(context.Background(), record); err != nil {
		t.Fatalf("BootstrapLocalIdentity() error = %v", err)
	}

	var credentialExec *fakeExecCall
	for i := range db.execs {
		if strings.Contains(db.execs[i].query, "INSERT INTO identity_local_credentials") {
			credentialExec = &db.execs[i]
			break
		}
	}
	if credentialExec == nil {
		t.Fatalf("bootstrap did not insert a local identity credential: %#v", db.execs)
	}
	if got := credentialExec.args[6]; got != false {
		t.Fatalf("credential insert must_change_password arg = %v, want false", got)
	}
}

// mustChangePasswordAuthCredentialRow returns the
// selectLocalIdentityCredentialQuery row shape for an admin credential
// flagged must_change_password=true, mirroring the env-seeded bootstrap
// admin's shape (always has an MFA recovery-code factor).
func mustChangePasswordAuthCredentialRow(t *testing.T, password string) []any {
	t.Helper()
	return []any{
		"user_owner",
		"tenant_local",
		"workspace_local",
		"sha256:owner-subject",
		mustBcryptHash(t, password),
		"active",
		sql.NullTime{},
		sql.NullTime{},
		int64(0),
		true, // has_admin_role
		true, // has_active_mfa
		"sha256:policy",
		true, // must_change_password
	}
}

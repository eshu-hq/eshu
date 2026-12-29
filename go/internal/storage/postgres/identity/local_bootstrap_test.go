// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBootstrapLocalIdentityUsesTransactionLockAndHashOnlySecrets(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{int64(0)}}}},
		},
	}
	store := NewIdentitySubjectStore(db)

	err := store.BootstrapLocalIdentity(context.Background(), LocalIdentityBootstrapRecord{
		TenantID:               "tenant_local",
		WorkspaceID:            "workspace_local",
		UserID:                 "user_owner",
		SubjectIDHash:          "sha256:owner-subject",
		ProfileHandleHash:      "sha256:owner-handle",
		PasswordHash:           "bcrypt:owner-password-hash",
		PasswordAlgorithm:      "bcrypt",
		PasswordParametersHash: "sha256:bcrypt-cost",
		MFAFactorID:            "mfa_owner",
		MFAFactorKind:          "recovery_code",
		MFACredentialHandle:    "handle:owner-mfa",
		RecoveryCodeHashes:     []string{"sha256:recovery-a", "sha256:recovery-b"},
		PolicyRevisionHash:     "sha256:policy",
		CreatedAt:              now,
	})
	if err != nil {
		t.Fatalf("BootstrapLocalIdentity() error = %v", err)
	}
	if !db.committed || db.rolledBack {
		t.Fatalf("transaction committed=%t rolledBack=%t, want commit only", db.committed, db.rolledBack)
	}
	if len(db.execs) == 0 || !strings.Contains(db.execs[0].query, "pg_advisory_xact_lock") {
		t.Fatalf("first exec did not acquire advisory transaction lock: %#v", db.execs)
	}
	for _, want := range []string{
		"INSERT INTO tenants",
		"INSERT INTO workspaces",
		"INSERT INTO identity_users",
		"INSERT INTO identity_local_credentials",
		"INSERT INTO identity_mfa_factors",
		"INSERT INTO identity_mfa_recovery_codes",
		"INSERT INTO identity_roles",
		"INSERT INTO identity_tenant_memberships",
		"INSERT INTO identity_membership_roles",
	} {
		if !fakeExecsContainQuery(db.execs, want) {
			t.Fatalf("bootstrap execs missing %q: %#v", want, db.execs)
		}
	}
	for _, exec := range db.execs {
		if fakeExecArgsContain(exec.args, "owner@example.test") || fakeExecArgsContain(exec.args, "plaintext") {
			t.Fatalf("bootstrap args leaked raw setup secret: %#v", exec.args)
		}
	}
}

func TestBootstrapLocalIdentityRejectsMissingAdminMFA(t *testing.T) {
	t.Parallel()

	store := NewIdentitySubjectStore(&fakeBeginnerExecQueryer{})
	err := store.BootstrapLocalIdentity(context.Background(), LocalIdentityBootstrapRecord{
		TenantID:               "tenant_local",
		WorkspaceID:            "workspace_local",
		UserID:                 "user_owner",
		SubjectIDHash:          "sha256:owner-subject",
		PasswordHash:           "bcrypt:owner-password-hash",
		PasswordAlgorithm:      "bcrypt",
		PasswordParametersHash: "sha256:bcrypt-cost",
		PolicyRevisionHash:     "sha256:policy",
		CreatedAt:              time.Date(2026, 6, 22, 12, 5, 0, 0, time.UTC),
	})
	if !errors.Is(err, ErrLocalIdentityAdminMFARequired) {
		t.Fatalf("BootstrapLocalIdentity() error = %v, want ErrLocalIdentityAdminMFARequired", err)
	}
}

func TestBootstrapLocalIdentityRejectsSecondBootstrap(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{int64(1)}}}},
		},
	}
	store := NewIdentitySubjectStore(db)
	err := store.BootstrapLocalIdentity(context.Background(), completeBootstrapRecord())
	if !errors.Is(err, ErrLocalIdentityBootstrapCompleted) {
		t.Fatalf("BootstrapLocalIdentity() error = %v, want ErrLocalIdentityBootstrapCompleted", err)
	}
	if db.committed || !db.rolledBack {
		t.Fatalf("transaction committed=%t rolledBack=%t, want rollback only", db.committed, db.rolledBack)
	}
}

func TestLocalIdentityRoleUpsertAdvisoryLockKeyDeterministic(t *testing.T) {
	t.Parallel()

	first := localIdentityRoleUpsertAdvisoryLockKey("tenant_local", "member")
	if first != localIdentityRoleUpsertAdvisoryLockKey("tenant_local", "member") {
		t.Fatal("localIdentityRoleUpsertAdvisoryLockKey is not deterministic for the same (tenant, role)")
	}
	if first < 0 {
		t.Fatalf("localIdentityRoleUpsertAdvisoryLockKey = %d, want non-negative (masked to 2^63-1)", first)
	}
	if got := localIdentityRoleUpsertAdvisoryLockKey("  tenant_local  ", "  member  "); got != first {
		t.Fatalf("whitespace-padded key = %d, want %d (inputs must be trimmed before hashing)", got, first)
	}
	if got := localIdentityRoleUpsertAdvisoryLockKey("tenant_other", "member"); got == first {
		t.Fatal("different tenant converged on the same lock key; tenants must diverge")
	}
	if got := localIdentityRoleUpsertAdvisoryLockKey("tenant_local", "owner"); got == first {
		t.Fatal("different role converged on the same lock key; roles must diverge")
	}
	if got := localIdentityRoleUpsertAdvisoryLockKey("member", "tenant_local"); got == first {
		t.Fatal("swapped (tenant, role) converged on the same lock key; the separator must keep positions distinct")
	}
	if localIdentityRoleUpsertAdvisoryLockKey("a", "bc") == localIdentityRoleUpsertAdvisoryLockKey("ab", "c") {
		t.Fatal("boundary-shifted (tenant, role) pairs collided; the NUL delimiter must separate tenant and role")
	}
	if got := localIdentityMFAResetAdvisoryLockKey("tenant_local"); got == first {
		t.Fatal("role-upsert key collided with the MFA-reset key domain; prefixes must separate them")
	}
}

func TestLockLocalIdentityRoleUpsertWrapsExecError(t *testing.T) {
	t.Parallel()

	lockErr := errors.New("lock boom")
	db := &fakeExecQueryer{execErrors: []error{lockErr}}
	err := lockLocalIdentityRoleUpsert(context.Background(), db, "tenant_local", "member")
	if !errors.Is(err, lockErr) || !strings.Contains(err.Error(), "acquire local identity role upsert lock") {
		t.Fatalf("lockLocalIdentityRoleUpsert() error = %v, want wrapped %v", err, lockErr)
	}
	if len(db.execs) != 1 || !strings.Contains(db.execs[0].query, "pg_advisory_xact_lock") {
		t.Fatalf("lock exec = %#v, want one pg_advisory_xact_lock call", db.execs)
	}
}

func TestAssignLocalIdentityRoleAcquiresLockBeforeUpsert(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{}
	err := assignLocalIdentityRole(context.Background(), db, localIdentityRoleAssignment{
		TenantID:           "tenant_local",
		WorkspaceID:        "workspace_local",
		UserID:             "user_member",
		RoleID:             "member",
		Source:             "invitation",
		PolicyRevisionHash: "sha256:policy",
		AssignedAt:         now,
	})
	if err != nil {
		t.Fatalf("assignLocalIdentityRole() error = %v", err)
	}
	lockAt, upsertAt := -1, -1
	for i, exec := range db.execs {
		if strings.Contains(exec.query, "pg_advisory_xact_lock") && lockAt == -1 {
			lockAt = i
		}
		if strings.Contains(exec.query, "INSERT INTO identity_roles") && upsertAt == -1 {
			upsertAt = i
		}
	}
	if lockAt == -1 {
		t.Fatalf("assign execs missing pg_advisory_xact_lock: %#v", db.execs)
	}
	wantKey := localIdentityRoleUpsertAdvisoryLockKey("tenant_local", "member")
	if len(db.execs[lockAt].args) != 1 || db.execs[lockAt].args[0] != wantKey {
		t.Fatalf("lock args = %#v, want [%d]", db.execs[lockAt].args, wantKey)
	}
	if upsertAt == -1 {
		t.Fatalf("assign execs missing identity_roles upsert: %#v", db.execs)
	}
	if lockAt > upsertAt {
		t.Fatalf("advisory lock at exec[%d] runs after the identity_roles upsert at exec[%d]; want lock first", lockAt, upsertAt)
	}

	// Lock failure must short-circuit before running the role upsert.
	lockErr := errors.New("lock failed")
	failDB := &fakeExecQueryer{execErrors: []error{lockErr}}
	err = assignLocalIdentityRole(context.Background(), failDB, localIdentityRoleAssignment{
		TenantID:           "tenant_local",
		WorkspaceID:        "workspace_local",
		UserID:             "user_member",
		RoleID:             "member",
		Source:             "invitation",
		PolicyRevisionHash: "sha256:policy",
		AssignedAt:         now,
	})
	if !errors.Is(err, lockErr) {
		t.Fatalf("assignLocalIdentityRole() on lock error = %v, want wrapped %v", err, lockErr)
	}
	if len(failDB.execs) != 1 {
		t.Fatalf("exec count after lock error = %d, want 1 (must stop before role upsert)", len(failDB.execs))
	}
}

func TestBootstrapLocalIdentityCountsOnlyLocalCredentialUsers(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{{int64(0)}}}},
	}
	if _, err := countExistingLocalIdentityUsers(context.Background(), db); err != nil {
		t.Fatalf("countExistingLocalIdentityUsers() error = %v", err)
	}
	if got := db.queries[0].query; !strings.Contains(got, "JOIN identity_local_credentials") {
		t.Fatalf("bootstrap count query = %s, want local credential join", got)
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

func fakeExecsContainQuery(execs []fakeExecCall, want string) bool {
	for _, exec := range execs {
		if strings.Contains(exec.query, want) {
			return true
		}
	}
	return false
}

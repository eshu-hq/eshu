// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq
//
// Deterministic real-Postgres proofs for the local-identity role-upsert
// advisory lock, enrolled in the disposable_storage scheduled proof leg
// alongside identity_local_rotate_concurrency_live_test.go.
//
// assignLocalIdentityRole upserts the shared identity_roles row for
// (tenant_id, role_id) on every bootstrap and every invitation acceptance.
// Two such transactions for the SAME (tenant, role) must serialize on that
// upsert instead of racing it. The tests below prove:
//
//   - TestLocalIdentityRoleUpsertLockBlocksConcurrentAcceptForSameRole holds
//     the per-(tenant, role) advisory lock open on one connection and proves
//     a second AcceptLocalIdentityInvitation call assigning the SAME
//     (tenant, role) genuinely blocks — not "usually finishes second" —
//     until the first transaction releases the lock, with pg_locks
//     corroboration (reusing assertBackendWaitingOnAdvisoryLock). This is
//     the primary regression gate: it fails immediately if
//     lockLocalIdentityRoleUpsert is ever removed or narrowed.
//   - TestLocalIdentityConcurrentAcceptsForSameRoleBothSucceed proves two
//     genuinely concurrent AcceptLocalIdentityInvitation calls for distinct
//     invitations assigning the SAME (tenant, workspace, role) both succeed
//     and both users land active memberships and roles.
//   - TestLocalIdentityAcceptReactivatesTombstonedRole proves an acceptance
//     reactivates a tombstoned/inactive identity_roles row for its
//     (tenant, role) instead of conflicting with it.
package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func localIdentityRoleUpsertProofDSN() (string, string) {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")); dsn != "" {
		return dsn, strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	}
	return strings.TrimSpace(os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN")),
		strings.TrimSpace(os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DISPOSABLE"))
}

func openLocalIdentityRoleUpsertDB(t *testing.T, prefix, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	dsn, optIn := localIdentityRoleUpsertProofDSN()
	if dsn == "" {
		t.Skip(skipMessage)
	}
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 (or ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DISPOSABLE=1) to run this proof on a disposable PostgreSQL database")
	}
	database := openIsolatedBootstrapSchema(t, disposableAdminDSN(t, dsn), optIn, prefix)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

// TestLocalIdentityRoleUpsertLockBlocksConcurrentAcceptForSameRole is the
// primary regression gate for lockLocalIdentityRoleUpsert. It proves the
// per-(tenant, role) advisory lock genuinely serializes two invitation
// acceptances assigning the same role: the second blocks for as long as the
// first transaction holds the lock open, and proceeds only after that
// transaction releases it.
func TestLocalIdentityRoleUpsertLockBlocksConcurrentAcceptForSameRole(t *testing.T) {
	database, ctx := openLocalIdentityRoleUpsertDB(t, "local_identity_role_upsert_lock", "set ESHU_POSTGRES_DSN or ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN to run the local-identity role-upsert lock-contention gate")

	tenantID := "tenant-role-upsert-lock"
	workspaceID := "workspace-role-upsert-lock"
	roleID := "member"
	now := time.Now().UTC().Truncate(time.Millisecond)
	seedLocalIdentityRoleUpsertTenant(t, ctx, database, tenantID, workspaceID, now)
	seedLocalIdentityRoleUpsertInvitation(t, ctx, database, LocalIdentityInvitationRecord{
		InviteID:           "invite-role-upsert-lock",
		TenantID:           tenantID,
		WorkspaceID:        workspaceID,
		InviteCodeHash:     "sha256:invite-role-upsert-lock",
		RoleID:             roleID,
		Status:             "active",
		PolicyRevisionHash: "sha256:policy-role-upsert-lock",
		ExpiresAt:          now.Add(time.Hour),
		CreatedAt:          now,
		UpdatedAt:          now,
	})

	// Connection 1 acquires and holds the per-(tenant, role) advisory lock
	// inside an open (uncommitted) transaction, standing in for a first
	// acceptance that has reached lockLocalIdentityRoleUpsert but not yet
	// committed.
	holderTx, err := database.Begin()
	if err != nil {
		t.Fatalf("begin holder tx: %v", err)
	}
	holderReleased := false
	releaseHolder := func() {
		if holderReleased {
			return
		}
		holderReleased = true
		if err := holderTx.Rollback(); err != nil {
			t.Fatalf("rollback holder tx: %v", err)
		}
	}
	defer releaseHolder()
	if err := lockLocalIdentityRoleUpsert(ctx, SQLTx{Tx: holderTx}, tenantID, roleID); err != nil {
		t.Fatalf("holder acquire lock: %v", err)
	}

	waiterConn := openLocalIdentityRoleUpsertConn(t, ctx, database)
	var waiterPID int
	if err := waiterConn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&waiterPID); err != nil {
		t.Fatalf("read waiter backend pid: %v", err)
	}
	waiterStore := NewIdentitySubjectStore(SQLDB{DB: waiterConn})

	done := make(chan error, 1)
	go func() {
		done <- waiterStore.AcceptLocalIdentityInvitation(ctx, LocalIdentityInvitationAcceptance{
			InviteCodeHash:         "sha256:invite-role-upsert-lock",
			UserID:                 "user-role-upsert-lock-waiter",
			SubjectIDHash:          "sha256:subject-role-upsert-lock-waiter",
			PasswordHash:           "bcrypt:member-password-hash",
			PasswordAlgorithm:      "bcrypt",
			PasswordParametersHash: "sha256:bcrypt-cost",
			AcceptedAt:             time.Now().UTC(),
		})
	}()

	// Deterministic proof #1: the waiter has not completed while connection
	// 1 still holds the per-(tenant, role) advisory lock open. Without the
	// lock in assignLocalIdentityRole, the waiter has no reason to wait on
	// the holder's open transaction and would return almost immediately,
	// failing this select.
	select {
	case err := <-done:
		t.Fatalf("waiter AcceptLocalIdentityInvitation returned (err=%v) while the holder still held the per-(tenant, role) advisory lock; want it blocked", err)
	case <-time.After(1500 * time.Millisecond):
		// Still blocked, as required.
	}

	// Deterministic proof #2: pg_locks corroborates the waiter's own
	// backend is parked on an ungranted advisory lock, not merely slow for
	// an unrelated reason.
	assertBackendWaitingOnAdvisoryLock(t, ctx, database, waiterPID)

	// Release the holder's lock and prove the waiter now proceeds.
	releaseHolder()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("waiter AcceptLocalIdentityInvitation() error = %v after the holder released the lock", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("waiter AcceptLocalIdentityInvitation did not complete within 10s after the holder released the lock")
	}

	assertLocalIdentityRoleUpsertMembershipActive(t, ctx, database, tenantID, workspaceID, "user-role-upsert-lock-waiter", roleID)
}

// TestLocalIdentityConcurrentAcceptsForSameRoleBothSucceed proves two
// genuinely concurrent AcceptLocalIdentityInvitation calls for distinct
// invitations assigning the SAME (tenant, workspace, role) both succeed,
// and both users land active memberships and roles.
func TestLocalIdentityConcurrentAcceptsForSameRoleBothSucceed(t *testing.T) {
	database, ctx := openLocalIdentityRoleUpsertDB(t, "local_identity_role_upsert_conc", "set ESHU_POSTGRES_DSN or ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN to run the local-identity concurrent-accept gate")

	tenantID := "tenant-role-upsert-conc"
	workspaceID := "workspace-role-upsert-conc"
	roleID := "member"
	now := time.Now().UTC().Truncate(time.Millisecond)
	seedLocalIdentityRoleUpsertTenant(t, ctx, database, tenantID, workspaceID, now)
	for i := 0; i < 2; i++ {
		seedLocalIdentityRoleUpsertInvitation(t, ctx, database, LocalIdentityInvitationRecord{
			InviteID:           fmt.Sprintf("invite-role-upsert-conc-%d", i),
			TenantID:           tenantID,
			WorkspaceID:        workspaceID,
			InviteCodeHash:     fmt.Sprintf("sha256:invite-role-upsert-conc-%d", i),
			RoleID:             roleID,
			Status:             "active",
			PolicyRevisionHash: "sha256:policy-role-upsert-conc",
			ExpiresAt:          now.Add(time.Hour),
			CreatedAt:          now,
			UpdatedAt:          now,
		})
	}

	// Open both racer connections on the test goroutine before spawning
	// so child goroutines never call t.Fatalf or leave the start barrier
	// deadlocked on setup failure.
	conns := []*sql.DB{
		openLocalIdentityRoleUpsertConn(t, ctx, database),
		openLocalIdentityRoleUpsertConn(t, ctx, database),
	}

	// Barrier: both racers enter AcceptLocalIdentityInvitation together
	// so their role upserts genuinely overlap.
	var start sync.WaitGroup
	start.Add(2)
	done := make(chan struct{}, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		i := i
		conn := conns[i]
		go func() {
			defer func() { done <- struct{}{} }()
			store := NewIdentitySubjectStore(SQLDB{DB: conn})
			start.Done()
			start.Wait()
			if err := store.AcceptLocalIdentityInvitation(ctx, LocalIdentityInvitationAcceptance{
				InviteCodeHash:         fmt.Sprintf("sha256:invite-role-upsert-conc-%d", i),
				UserID:                 fmt.Sprintf("user-role-upsert-conc-%d", i),
				SubjectIDHash:          fmt.Sprintf("sha256:subject-role-upsert-conc-%d", i),
				PasswordHash:           "bcrypt:member-password-hash",
				PasswordAlgorithm:      "bcrypt",
				PasswordParametersHash: "sha256:bcrypt-cost",
				AcceptedAt:             time.Now().UTC(),
			}); err != nil {
				errs <- fmt.Errorf("racer[%d] accept: %w", i, err)
			}
		}()
	}

	// Both racers must finish, with or without an error: two completions
	// are required before asserting, so one stuck racer fails instead of
	// passing on the other's success alone.
	deadline := time.After(30 * time.Second)
	for finished := 0; finished < 2; {
		select {
		case err := <-errs:
			t.Error(err)
		case <-done:
			finished++
		case <-deadline:
			t.Fatal("concurrent accepts did not both finish within 30s")
		}
	}
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	for i := 0; i < 2; i++ {
		assertLocalIdentityRoleUpsertMembershipActive(t, ctx, database, tenantID, workspaceID, fmt.Sprintf("user-role-upsert-conc-%d", i), roleID)
	}
}

// TestLocalIdentityAcceptReactivatesTombstonedRole proves an invitation
// acceptance reactivates a tombstoned/inactive identity_roles row for its
// (tenant, role): the row comes back active with tombstoned_at cleared,
// built_in set, and the acceptance's policy revision hash.
func TestLocalIdentityAcceptReactivatesTombstonedRole(t *testing.T) {
	database, ctx := openLocalIdentityRoleUpsertDB(t, "local_identity_role_upsert_tomb", "set ESHU_POSTGRES_DSN or ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN to run the local-identity role-reactivation gate")

	tenantID := "tenant-role-upsert-tomb"
	workspaceID := "workspace-role-upsert-tomb"
	roleID := "member"
	now := time.Now().UTC().Truncate(time.Millisecond)
	seedLocalIdentityRoleUpsertTenant(t, ctx, database, tenantID, workspaceID, now)
	oldPolicyHash := "sha256:policy-old"
	newPolicyHash := "sha256:policy-new"
	if _, err := database.ExecContext(ctx, `
INSERT INTO identity_roles (tenant_id, role_id, role_key_hash, status, built_in, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ($1, $2, $3, 'inactive', false, $4, $5, $5, $5)
`, tenantID, roleID, localIdentityRoleKeyHash(roleID), oldPolicyHash, now.Add(-time.Hour)); err != nil {
		t.Fatalf("seed tombstoned role: %v", err)
	}
	seedLocalIdentityRoleUpsertInvitation(t, ctx, database, LocalIdentityInvitationRecord{
		InviteID:           "invite-role-upsert-tomb",
		TenantID:           tenantID,
		WorkspaceID:        workspaceID,
		InviteCodeHash:     "sha256:invite-role-upsert-tomb",
		RoleID:             roleID,
		Status:             "active",
		PolicyRevisionHash: newPolicyHash,
		ExpiresAt:          now.Add(time.Hour),
		CreatedAt:          now,
		UpdatedAt:          now,
	})

	store := NewIdentitySubjectStore(SQLDB{DB: database})
	if err := store.AcceptLocalIdentityInvitation(ctx, LocalIdentityInvitationAcceptance{
		InviteCodeHash:         "sha256:invite-role-upsert-tomb",
		UserID:                 "user-role-upsert-tomb",
		SubjectIDHash:          "sha256:subject-role-upsert-tomb",
		PasswordHash:           "bcrypt:member-password-hash",
		PasswordAlgorithm:      "bcrypt",
		PasswordParametersHash: "sha256:bcrypt-cost",
		AcceptedAt:             now,
	}); err != nil {
		t.Fatalf("AcceptLocalIdentityInvitation() error = %v", err)
	}

	var status, policyHash string
	var builtIn bool
	var tombstonedAt sql.NullTime
	row := database.QueryRowContext(ctx, `
SELECT status, built_in, policy_revision_hash, tombstoned_at
FROM identity_roles
WHERE tenant_id = $1 AND role_id = $2
`, tenantID, roleID)
	if err := row.Scan(&status, &builtIn, &policyHash, &tombstonedAt); err != nil {
		t.Fatalf("read reactivated role: %v", err)
	}
	if status != "active" {
		t.Fatalf("role status = %q, want active", status)
	}
	if tombstonedAt.Valid {
		t.Fatalf("role tombstoned_at = %v, want NULL after reactivation", tombstonedAt.Time)
	}
	if !builtIn {
		t.Fatalf("role built_in = false, want true after reactivation")
	}
	if policyHash != newPolicyHash {
		t.Fatalf("role policy_revision_hash = %q, want %q", policyHash, newPolicyHash)
	}
	assertLocalIdentityRoleUpsertMembershipActive(t, ctx, database, tenantID, workspaceID, "user-role-upsert-tomb", roleID)
}

// seedLocalIdentityRoleUpsertTenant seeds the tenant/workspace rows the
// invitation and membership foreign keys require.
func seedLocalIdentityRoleUpsertTenant(t *testing.T, ctx context.Context, database *sql.DB, tenantID, workspaceID string, now time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO tenants (tenant_id, status, display_handle_hash, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ($1, 'active', '', 'sha256:policy', $2, $2, NULL)
ON CONFLICT (tenant_id) DO NOTHING
`, tenantID, now); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO workspaces (tenant_id, workspace_id, status, display_handle_hash, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ($1, $2, 'active', '', 'sha256:policy', $3, $3, NULL)
ON CONFLICT (tenant_id, workspace_id) DO NOTHING
`, tenantID, workspaceID, now); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
}

// seedLocalIdentityRoleUpsertInvitation persists one live invitation through
// the production create path.
func seedLocalIdentityRoleUpsertInvitation(t *testing.T, ctx context.Context, database *sql.DB, record LocalIdentityInvitationRecord) {
	t.Helper()
	if err := NewIdentitySubjectStore(SQLDB{DB: database}).CreateLocalIdentityInvitation(ctx, record); err != nil {
		t.Fatalf("create invitation: %v", err)
	}
}

// openLocalIdentityRoleUpsertConn opens an independent single-connection
// handle on the same disposable database the fixture pool serves, so
// concurrent goroutines each hold their own live Postgres connection and
// their statements truly interleave at the database rather than serializing
// behind one pooled connection.
func openLocalIdentityRoleUpsertConn(t *testing.T, ctx context.Context, database *sql.DB) *sql.DB {
	t.Helper()
	var dbName string
	if err := database.QueryRowContext(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
		t.Fatalf("read disposable database name: %v", err)
	}
	baseDSN, _ := localIdentityRoleUpsertProofDSN()
	dsn, err := postgresproof.WithDatabase(baseDSN, dbName)
	if err != nil {
		t.Fatalf("derive disposable database DSN: %v", err)
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// assertLocalIdentityRoleUpsertMembershipActive proves one user holds an
// active membership and an active assignment for the role.
func assertLocalIdentityRoleUpsertMembershipActive(t *testing.T, ctx context.Context, database *sql.DB, tenantID, workspaceID, userID, roleID string) {
	t.Helper()
	var memberships int
	row := database.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM identity_tenant_memberships
WHERE tenant_id = $1 AND workspace_id = $2 AND user_id = $3 AND status = 'active' AND tombstoned_at IS NULL
`, tenantID, workspaceID, userID)
	if err := row.Scan(&memberships); err != nil {
		t.Fatalf("read membership count: %v", err)
	}
	if memberships != 1 {
		t.Fatalf("active memberships for user = %d, want exactly 1", memberships)
	}
	var roles int
	row = database.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM identity_membership_roles
WHERE tenant_id = $1 AND workspace_id = $2 AND user_id = $3 AND role_id = $4 AND status = 'active' AND tombstoned_at IS NULL
`, tenantID, workspaceID, userID, roleID)
	if err := row.Scan(&roles); err != nil {
		t.Fatalf("read membership role count: %v", err)
	}
	if roles != 1 {
		t.Fatalf("active membership roles for user = %d, want exactly 1", roles)
	}
}

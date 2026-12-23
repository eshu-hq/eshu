// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq
//
// Deterministic real-Postgres proofs for the local-identity role-upsert
// advisory lock, enrolled in disposable_storage. assignLocalIdentityRole and
// seedBuiltInAuthorizationCatalog lock per (tenant, role) before upserting /
// inserting identity_roles, so concurrent writers for the same (tenant, role)
// serialize instead of racing. Tests prove blocked accept, concurrent
// accepts, tombstone reactivation, blocked catalog seed, and seed-vs-accept.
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

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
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

// TestLocalIdentityRoleUpsertLockBlocksConcurrentAcceptForSameRole proves
// the per-(tenant, role) lock serializes invitation acceptances.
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

	// Holder acquires the per-(tenant, role) lock in an open transaction.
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

	// Proof 1: waiter must not complete while the holder holds the lock.
	select {
	case err := <-done:
		t.Fatalf("waiter AcceptLocalIdentityInvitation returned (err=%v) while the holder still held the per-(tenant, role) advisory lock; want it blocked", err)
	case <-time.After(1500 * time.Millisecond):
		// Still blocked, as required.
	}

	// Proof 2: pg_locks corroborates the waiter is parked on the lock.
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

	// Open racer connections before spawning (no t.Fatalf in goroutines).
	conns := []*sql.DB{
		openLocalIdentityRoleUpsertConn(t, ctx, database),
		openLocalIdentityRoleUpsertConn(t, ctx, database),
	}

	// Barrier: both racers enter together so role upserts overlap.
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

	// Both racers must finish; one stuck racer fails the test.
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

// TestSeedBuiltInAuthorizationCatalogBlocksOnRoleUpsertLockLive holds the
// auditor (first built-in role sorted ascending) lock and proves the catalog
// seeder blocks on that exact key, then succeeds after release.
func TestSeedBuiltInAuthorizationCatalogBlocksOnRoleUpsertLockLive(t *testing.T) {
	database, ctx := openLocalIdentityRoleUpsertDB(t, "seed_catalog_lock", "set ESHU_POSTGRES_DSN or ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN to run the catalog-seed lock gate")
	tenantID, workspaceID := "tenant-seed-catalog-lock", "workspace-seed-catalog-lock"
	now := time.Now().UTC().Truncate(time.Millisecond)
	seedLocalIdentityRoleUpsertTenant(t, ctx, database, tenantID, workspaceID, now)
	holderTx, err := database.Begin()
	if err != nil {
		t.Fatalf("begin holder tx: %v", err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			if err := holderTx.Rollback(); err != nil {
				t.Fatalf("rollback holder tx: %v", err)
			}
		}
	}
	defer release()
	if err := lockLocalIdentityRoleUpsert(ctx, SQLTx{Tx: holderTx}, tenantID, "auditor"); err != nil {
		t.Fatalf("holder acquire lock: %v", err)
	}
	waiterConn := openLocalIdentityRoleUpsertConn(t, ctx, database)
	var waiterPID int
	if err := waiterConn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&waiterPID); err != nil {
		t.Fatalf("read waiter pid: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- NewIdentitySubjectStore(SQLDB{DB: waiterConn}).SeedBuiltInAuthorizationCatalog(ctx, tenantID, "sha256:policy-seed-lock", now)
	}()
	select {
	case err := <-done:
		t.Fatalf("seeder returned (err=%v) while holder held auditor lock; want blocked", err)
	case <-time.After(1500 * time.Millisecond):
	}
	assertBackendWaitingOnAdvisoryLock(t, ctx, database, waiterPID)
	key := localIdentityRoleUpsertAdvisoryLockKey(tenantID, "auditor")
	var exact int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_locks WHERE pid=$1 AND locktype='advisory' AND NOT granted AND classid=$2::oid AND objid=$3::oid`, waiterPID, key>>32, key&0xffffffff).Scan(&exact); err != nil {
		t.Fatalf("read pg_locks exact key: %v", err)
	}
	if exact == 0 {
		t.Fatalf("pg_locks shows no ungranted advisory lock for pid %d on auditor key %d", waiterPID, key)
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("seeder error after release: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("seeder did not complete within 10s after release")
	}
	assertCatalogSeededLive(t, ctx, database, tenantID)
}

// TestSeedBuiltInAuthorizationCatalogAndAcceptInvitationConcurrentLive races
// catalog seeding against invitation acceptance for built-in developer.
func TestSeedBuiltInAuthorizationCatalogAndAcceptInvitationConcurrentLive(t *testing.T) {
	database, ctx := openLocalIdentityRoleUpsertDB(t, "seed_accept_conc", "set ESHU_POSTGRES_DSN or ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN to run the seed-vs-accept gate")
	tenantID, workspaceID := "tenant-seed-accept-conc", "workspace-seed-accept-conc"
	now := time.Now().UTC().Truncate(time.Millisecond)
	seedLocalIdentityRoleUpsertTenant(t, ctx, database, tenantID, workspaceID, now)
	seedLocalIdentityRoleUpsertInvitation(t, ctx, database, LocalIdentityInvitationRecord{
		InviteID: "invite-seed-accept", TenantID: tenantID, WorkspaceID: workspaceID,
		InviteCodeHash: "sha256:invite-seed-accept", RoleID: "developer", Status: "active",
		PolicyRevisionHash: "sha256:policy-seed-accept", ExpiresAt: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
	})
	conns := []*sql.DB{openLocalIdentityRoleUpsertConn(t, ctx, database), openLocalIdentityRoleUpsertConn(t, ctx, database)}
	var start sync.WaitGroup
	start.Add(2)
	errs := make(chan error, 2)
	go func() {
		start.Done()
		start.Wait()
		errs <- NewIdentitySubjectStore(SQLDB{DB: conns[0]}).SeedBuiltInAuthorizationCatalog(ctx, tenantID, "sha256:policy-seed-accept", now)
	}()
	go func() {
		start.Done()
		start.Wait()
		errs <- NewIdentitySubjectStore(SQLDB{DB: conns[1]}).AcceptLocalIdentityInvitation(ctx, LocalIdentityInvitationAcceptance{
			InviteCodeHash: "sha256:invite-seed-accept", UserID: "user-seed-accept", SubjectIDHash: "sha256:subject-seed-accept",
			PasswordHash: "bcrypt:member-password-hash", PasswordAlgorithm: "bcrypt", PasswordParametersHash: "sha256:bcrypt-cost", AcceptedAt: now,
		})
	}()
	for i := 0; i < 2; i++ {
		select {
		case err := <-errs:
			if err != nil {
				t.Fatalf("concurrent seed/accept error = %v, want nil (zero 23505)", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("concurrent seed/accept did not finish within 30s")
		}
	}
	assertLocalIdentityRoleUpsertMembershipActive(t, ctx, database, tenantID, workspaceID, "user-seed-accept", "developer")
	assertCatalogSeededLive(t, ctx, database, tenantID)
}

func assertCatalogSeededLive(t *testing.T, ctx context.Context, database *sql.DB, tenantID string) {
	t.Helper()
	catalog, err := capabilitycatalog.Load()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	var roles, grants int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM identity_roles WHERE tenant_id=$1 AND tombstoned_at IS NULL`, tenantID).Scan(&roles); err != nil {
		t.Fatalf("count roles: %v", err)
	}
	if roles != len(catalog.Authorization.Roles) {
		t.Fatalf("built-in roles = %d, want %d", roles, len(catalog.Authorization.Roles))
	}
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM identity_role_grants WHERE tenant_id=$1 AND tombstoned_at IS NULL`, tenantID).Scan(&grants); err != nil {
		t.Fatalf("count grants: %v", err)
	}
	if want := len(catalogAuthorizationGrants(catalog.Authorization)); grants != want {
		t.Fatalf("catalog grants = %d, want %d", grants, want)
	}
}

// seedLocalIdentityRoleUpsertTenant seeds tenant/workspace FK rows.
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

// seedLocalIdentityRoleUpsertInvitation persists one live invitation.
func seedLocalIdentityRoleUpsertInvitation(t *testing.T, ctx context.Context, database *sql.DB, record LocalIdentityInvitationRecord) {
	t.Helper()
	if err := NewIdentitySubjectStore(SQLDB{DB: database}).CreateLocalIdentityInvitation(ctx, record); err != nil {
		t.Fatalf("create invitation: %v", err)
	}
}

// openLocalIdentityRoleUpsertConn opens a single-connection handle on the
// same disposable database so goroutines truly interleave at Postgres.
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

// assertLocalIdentityRoleUpsertMembershipActive proves active membership+role.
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

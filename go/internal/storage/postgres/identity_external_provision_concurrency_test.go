// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// Real-Postgres gate for EnsureExternalIdentityUser (issue #12783).
//
// The fake-queryer tests in identity_external_provision_test.go prove control
// flow and statement order; they cannot exercise the advisory lock, the
// ON CONFLICT (subject_id_hash) convergence, or the conditional membership and
// role upserts. This gate drives genuinely concurrent connections provisioning
// the SAME subject and proves one user, one membership, one row per role, no
// unique-violation errors, no credential row, stale-role revocation, and that a
// disabled user is refused rather than reactivated.
//
// Skipped unless a DSN is provided, matching the package's other real-Postgres
// proofs (see identity_local_rotate_concurrency_test.go).
func TestEnsureExternalIdentityUserConcurrentProvisioningConverges(t *testing.T) {
	dsn := rotationConcurrencyProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_ROTATION_CONCURRENCY_PROOF_DSN or ESHU_POSTGRES_DSN to run the external identity provisioning gate")
	}
	ctx := context.Background()
	ownerDB, schemaName := openRotationConcurrencySchemaFixture(t, ctx, dsn)
	now := time.Now().UTC().Add(-time.Minute)
	seedExternalProvisionFixture(t, ctx, ownerDB, now)

	const workers = 8
	subject := "sha256:external-subject-1"
	userIDs := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn := openRotationConcurrencyConn(t, ctx, dsn, schemaName)
			store := NewIdentitySubjectStore(SQLDB{DB: conn})
			userIDs[i], errs[i] = store.EnsureExternalIdentityUser(ctx, ExternalIdentityProvision{
				NewUserID:          fmt.Sprintf("user-cand-%d", i),
				TenantID:           "tenant-ext",
				WorkspaceID:        "workspace-ext",
				SubjectIDHash:      subject,
				Source:             ExternalIdentitySourceGitHub,
				PolicyRevisionHash: "sha256:policy",
				RoleIDs:            []string{"developer", "reader", "not-a-durable-role"},
				ObservedAt:         time.Now().UTC(),
			})
		}()
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("worker %d error = %v, want nil", i, errs[i])
		}
		if userIDs[i] != userIDs[0] {
			t.Fatalf("worker %d user id = %q, want %q (one user for one subject)", i, userIDs[i], userIDs[0])
		}
	}
	assertExternalProvisionCount(t, ctx, ownerDB, "SELECT COUNT(*) FROM identity_users WHERE subject_id_hash = $1", 1, subject)
	assertExternalProvisionCount(t, ctx, ownerDB, "SELECT COUNT(*) FROM identity_tenant_memberships WHERE user_id = $1", 1, userIDs[0])
	assertExternalProvisionCount(t, ctx, ownerDB,
		"SELECT COUNT(*) FROM identity_membership_roles WHERE user_id = $1 AND status = 'active'", 2, userIDs[0])
	assertExternalProvisionCount(t, ctx, ownerDB, "SELECT COUNT(*) FROM identity_local_credentials WHERE user_id = $1", 0, userIDs[0])

	store := NewIdentitySubjectStore(SQLDB{DB: ownerDB})
	resync := func(roles ...string) (string, error) {
		return store.EnsureExternalIdentityUser(ctx, ExternalIdentityProvision{
			NewUserID: "user-unused", TenantID: "tenant-ext", WorkspaceID: "workspace-ext",
			SubjectIDHash: subject, Source: ExternalIdentitySourceGitHub,
			PolicyRevisionHash: "sha256:policy", RoleIDs: roles, ObservedAt: time.Now().UTC(),
		})
	}
	if _, err := resync("reader"); err != nil {
		t.Fatalf("narrowing sync error = %v", err)
	}
	assertExternalProvisionCount(t, ctx, ownerDB,
		"SELECT COUNT(*) FROM identity_membership_roles WHERE user_id = $1 AND status = 'active' AND role_id = 'developer'", 0, userIDs[0])
	assertExternalProvisionCount(t, ctx, ownerDB,
		"SELECT COUNT(*) FROM identity_membership_roles WHERE user_id = $1 AND status = 'active' AND role_id = 'reader'", 1, userIDs[0])

	if _, err := resync("not-a-durable-role"); !errors.Is(err, ErrExternalIdentityNoDurableRoles) {
		t.Fatalf("no-durable-role sync error = %v, want ErrExternalIdentityNoDurableRoles", err)
	}
	assertExternalProvisionCount(t, ctx, ownerDB,
		"SELECT COUNT(*) FROM identity_membership_roles WHERE user_id = $1 AND status = 'active'", 0, userIDs[0])

	if _, err := ownerDB.ExecContext(ctx, "UPDATE identity_users SET disabled_at = $2 WHERE user_id = $1", userIDs[0], now); err != nil {
		t.Fatalf("disable user: %v", err)
	}
	if _, err := resync("developer"); !errors.Is(err, ErrExternalIdentityInactive) {
		t.Fatalf("disabled user sync error = %v, want ErrExternalIdentityInactive", err)
	}
	assertExternalProvisionCount(t, ctx, ownerDB,
		"SELECT COUNT(*) FROM identity_users WHERE user_id = $1 AND disabled_at IS NOT NULL", 1, userIDs[0])
}

func seedExternalProvisionFixture(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()
	stmts := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO tenants (tenant_id, status, display_handle_hash, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ('tenant-ext', 'active', '', 'sha256:policy', $1, $1, NULL)`, []any{now}},
		{`INSERT INTO workspaces (tenant_id, workspace_id, status, display_handle_hash, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ('tenant-ext', 'workspace-ext', 'active', '', 'sha256:policy', $1, $1, NULL)`, []any{now}},
		{`INSERT INTO identity_roles (tenant_id, role_id, role_key_hash, status, built_in, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ('tenant-ext', 'developer', 'sha256:developer', 'active', true, 'sha256:policy', $1, $1, NULL),
       ('tenant-ext', 'reader', 'sha256:reader', 'active', true, 'sha256:policy', $1, $1, NULL)`, []any{now}},
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed external provision fixture: %v", err)
		}
	}
}

func assertExternalProvisionCount(t *testing.T, ctx context.Context, db *sql.DB, query string, want int, arg any) {
	t.Helper()
	var got int
	if err := db.QueryRowContext(ctx, query, arg).Scan(&got); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	if got != want {
		t.Fatalf("count %q = %d, want %d", query, got, want)
	}
}

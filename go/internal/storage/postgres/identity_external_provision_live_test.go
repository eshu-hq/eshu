// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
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
// proofs (see identity_local_rotate_concurrency_live_test.go).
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

// Real-Postgres gate for issue #12783 that connects the synced durable rows to
// the MCP-time token resolver. It proves a personal token minted for a
// provisioned SSO subject resolves (ResolveIdentityAPITokenHash, the call
// behind Authorization: Bearer on POST /mcp/message and GET /sse) to exactly the
// roles and permission features the subject holds, that a role the identity
// provider drops stops resolving after the next sync, that an operator's
// revocation is never revived by a later sync, and that a local account whose
// handle hashes to an SSO subject is never adopted.
//
// Skipped unless a DSN is provided, like the other real-Postgres proofs in this
// package.
func TestExternalIdentityTokenResolvesSyncedRolesAtMCPTime(t *testing.T) {
	dsn := rotationConcurrencyProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_ROTATION_CONCURRENCY_PROOF_DSN or ESHU_POSTGRES_DSN to run the external identity token resolution gate")
	}
	ctx := context.Background()
	ownerDB, _ := openRotationConcurrencySchemaFixture(t, ctx, dsn)
	// Token minting writes display_label (a later migration), and token
	// resolution reads the role scope/repository target tables that the OIDC
	// login migration owns; the shared fixture applies neither.
	for _, name := range []string{"identity_token_metadata_display_label", "identity_oidc_login"} {
		if _, err := ownerDB.ExecContext(ctx, MigrationSQL(name)); err != nil {
			t.Fatalf("apply %s migration: %v", name, err)
		}
	}
	now := time.Now().UTC().Add(-time.Minute)
	seedExternalProvisionFixture(t, ctx, ownerDB, now)
	if _, err := ownerDB.ExecContext(ctx, `
INSERT INTO identity_role_grants (tenant_id, role_id, grant_id, action, feature, data_class, scope_class, status, policy_revision_hash, effective_at, created_at, updated_at)
VALUES ('tenant-ext', 'developer', 'grant-tokens', 'allow', 'tokens', 'metadata', 'workspace', 'active', 'sha256:policy', $1, $1, $1)`, now); err != nil {
		t.Fatalf("seed role grant: %v", err)
	}

	store := NewIdentitySubjectStore(SQLDB{DB: ownerDB})
	resolver := NewScopedAPITokenStore(SQLDB{DB: ownerDB})
	subject := "sha256:external-subject-resolve"
	syncRoles := func(roles ...string) string {
		t.Helper()
		userID, err := store.EnsureExternalIdentityUser(ctx, ExternalIdentityProvision{
			NewUserID: "user-resolve", TenantID: "tenant-ext", WorkspaceID: "workspace-ext",
			SubjectIDHash: subject, Source: ExternalIdentitySourceOIDC,
			PolicyRevisionHash: "sha256:policy", RoleIDs: roles, ObservedAt: time.Now().UTC(),
		})
		if err != nil {
			t.Fatalf("sync %v: %v", roles, err)
		}
		return userID
	}
	userID := syncRoles("developer", "reader")
	if err := store.CreateLocalIdentityAPIToken(ctx, LocalIdentityAPITokenCreate{
		TokenID: "token-resolve", TokenHash: ScopedAPITokenHash("raw-sso-token"), TokenClass: "personal",
		TenantID: "tenant-ext", WorkspaceID: "workspace-ext", UserID: userID,
		PolicyRevisionHash: "sha256:policy", IssuedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create personal token for provisioned user: %v", err)
	}

	resolve := func() IdentityAPITokenResolution {
		t.Helper()
		got, ok, err := resolver.ResolveIdentityAPITokenHash(ctx, ScopedAPITokenHash("raw-sso-token"), time.Now().UTC())
		if err != nil || !ok {
			t.Fatalf("ResolveIdentityAPITokenHash() ok=%v err=%v, want a resolved token", ok, err)
		}
		return got
	}
	got := resolve()
	if !reflect.DeepEqual(got.RoleIDs, []string{"developer", "reader"}) ||
		!reflect.DeepEqual(got.AllowedPermissionFeatures, []string{"tokens"}) ||
		got.SubjectIDHash != subject || got.TenantID != "tenant-ext" || got.WorkspaceID != "workspace-ext" {
		t.Fatalf("resolution = %#v, want the synced roles, their grants, and the SSO subject", got)
	}

	syncRoles("reader") // the identity provider dropped the developer group.
	got = resolve()
	if !reflect.DeepEqual(got.RoleIDs, []string{"reader"}) || len(got.AllowedPermissionFeatures) != 0 {
		t.Fatalf("resolution after narrowing = %#v, want only reader and no developer grants", got)
	}

	syncRoles("developer", "reader") // the group came back: the sync-revoked role revives.
	if got = resolve(); !reflect.DeepEqual(got.RoleIDs, []string{"developer", "reader"}) {
		t.Fatalf("resolution after re-grant = %#v, want developer restored", got)
	}

	if _, err := ownerDB.ExecContext(ctx, `
UPDATE identity_membership_roles SET status = 'revoked', tombstoned_at = $2, updated_at = $2
WHERE user_id = $1 AND role_id = 'developer'`, userID, time.Now().UTC()); err != nil {
		t.Fatalf("operator revoke: %v", err)
	}
	syncRoles("developer", "reader") // the session still holds developer.
	if got = resolve(); !reflect.DeepEqual(got.RoleIDs, []string{"reader"}) {
		t.Fatalf("resolution after sync over an operator revoke = %#v, want developer to stay revoked", got)
	}
}

func TestEnsureExternalIdentityUserNeverAdoptsLocalAccount(t *testing.T) {
	dsn := rotationConcurrencyProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_ROTATION_CONCURRENCY_PROOF_DSN or ESHU_POSTGRES_DSN to run the external identity adoption gate")
	}
	ctx := context.Background()
	ownerDB, _ := openRotationConcurrencySchemaFixture(t, ctx, dsn)
	now := time.Now().UTC().Add(-time.Minute)
	seedExternalProvisionFixture(t, ctx, ownerDB, now)
	collidingHash := "sha256:colliding-local-handle"
	for _, stmt := range []string{
		`INSERT INTO identity_users (user_id, subject_id_hash, status, profile_handle_hash, created_at, updated_at, disabled_at, tombstoned_at)
VALUES ('user-local', '` + collidingHash + `', 'active', '', $1, $1, NULL, NULL)`,
		`INSERT INTO identity_local_credentials (credential_id, user_id, password_hash, password_algorithm, password_parameters_hash, status, created_at, rotated_at, expires_at, revoked_at, must_change_password)
VALUES ('cred-local', 'user-local', 'bcrypt:hash', 'bcrypt', 'sha256:cost', 'active', $1, $1, NULL, NULL, false)`,
	} {
		if _, err := ownerDB.ExecContext(ctx, stmt, now); err != nil {
			t.Fatalf("seed local account: %v", err)
		}
	}
	_, err := NewIdentitySubjectStore(SQLDB{DB: ownerDB}).EnsureExternalIdentityUser(ctx, ExternalIdentityProvision{
		NewUserID: "user-new", TenantID: "tenant-ext", WorkspaceID: "workspace-ext",
		SubjectIDHash: collidingHash, Source: ExternalIdentitySourceGitHub,
		PolicyRevisionHash: "sha256:policy", RoleIDs: []string{"developer"}, ObservedAt: time.Now().UTC(),
	})
	if !errors.Is(err, ErrExternalIdentityInactive) {
		t.Fatalf("error = %v, want ErrExternalIdentityInactive for a local account", err)
	}
	assertExternalProvisionCount(t, ctx, ownerDB,
		"SELECT COUNT(*) FROM identity_membership_roles WHERE user_id = $1", 0, "user-local")
}

// TestEnsureExternalIdentityUserRefusesFutureDatedAndExpiredMembership proves
// the membership upsert judges effective_at and expires_at the way token
// resolution does (#12783): an operator-scheduled membership that has not
// started, or one that has lapsed, is refused with ErrExternalIdentityInactive
// instead of being refreshed and then failing later at the bearer.
func TestEnsureExternalIdentityUserRefusesFutureDatedAndExpiredMembership(t *testing.T) {
	dsn := rotationConcurrencyProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_ROTATION_CONCURRENCY_PROOF_DSN or ESHU_POSTGRES_DSN to run the external identity membership window gate")
	}
	ctx := context.Background()
	ownerDB, _ := openRotationConcurrencySchemaFixture(t, ctx, dsn)
	now := time.Now().UTC().Add(-time.Minute)
	seedExternalProvisionFixture(t, ctx, ownerDB, now)

	store := NewIdentitySubjectStore(SQLDB{DB: ownerDB})
	subject := "sha256:external-subject-window"
	syncOnce := func() (string, error) {
		return store.EnsureExternalIdentityUser(ctx, ExternalIdentityProvision{
			NewUserID: "user-window", TenantID: "tenant-ext", WorkspaceID: "workspace-ext",
			SubjectIDHash: subject, Source: ExternalIdentitySourceOIDC,
			PolicyRevisionHash: "sha256:policy", RoleIDs: []string{"developer"}, ObservedAt: time.Now().UTC(),
		})
	}
	userID, err := syncOnce()
	if err != nil {
		t.Fatalf("initial sync error = %v, want nil", err)
	}

	setWindow := func(effectiveAt time.Time, expiresAt any) {
		t.Helper()
		if _, err := ownerDB.ExecContext(ctx,
			"UPDATE identity_tenant_memberships SET effective_at = $2, expires_at = $3 WHERE user_id = $1",
			userID, effectiveAt, expiresAt); err != nil {
			t.Fatalf("set membership window: %v", err)
		}
	}
	setWindow(time.Now().UTC().Add(time.Hour), nil)
	if _, err := syncOnce(); !errors.Is(err, ErrExternalIdentityInactive) {
		t.Fatalf("future-dated membership sync error = %v, want ErrExternalIdentityInactive", err)
	}
	setWindow(now.Add(-time.Hour), now)
	if _, err := syncOnce(); !errors.Is(err, ErrExternalIdentityInactive) {
		t.Fatalf("expired membership sync error = %v, want ErrExternalIdentityInactive", err)
	}
	setWindow(now, nil)
	if got, err := syncOnce(); err != nil || got != userID {
		t.Fatalf("effective membership sync = (%q, %v), want (%q, nil)", got, err, userID)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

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

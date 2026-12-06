// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func samlSingleConnProofEnv() (dsn, optIn string) {
	if v := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")); v != "" {
		return v, os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	}
	return strings.TrimSpace(os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN")),
		os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DISPOSABLE")
}

// TestResolveSAMLExternalSubjectSingleConnectionLive is the live PostgreSQL 18
// proof for issue #11863: ResolveSAMLExternalSubject must close the subject
// lookup rows before issuing role, permission-grant, or known-subject fallback
// queries so every path completes without deadlocking on a single-connection
// pool (SetMaxOpenConns(1)) built with pgx/v5/stdlib + boundederr + SQLDB.
func TestResolveSAMLExternalSubjectSingleConnectionLive(t *testing.T) {
	dsn, optIn := samlSingleConnProofEnv()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN (or ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN) to run the SAML single-connection #11863 proof")
	}
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 (or ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DISPOSABLE=1) to run this proof on a disposable PostgreSQL database")
	}
	database := openIsolatedBootstrapSchema(t, disposableAdminDSN(t, dsn), optIn, "saml_identity_single_conn")
	ctx, cancelBootstrap := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancelBootstrap)

	base := time.Now().UTC().Truncate(time.Millisecond)
	fixture := seedLiveSAMLSingleFixture(t, ctx, database, base)

	var dbName string
	if err := database.QueryRowContext(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
		t.Fatalf("read current_database(): %v", err)
	}
	targetDSN, err := postgresproof.WithDatabase(dsn, dbName)
	if err != nil {
		t.Fatalf("derive disposable database DSN: %v", err)
	}
	cfg, err := pgx.ParseConfig(targetDSN)
	if err != nil {
		t.Fatalf("pgx.ParseConfig(): %v", err)
	}

	// Production serving pool shape: pgx/v5/stdlib wrapped in boundederr and
	// capped to one open connection so any overlapping sql.Rows self-deadlocks.
	pool := sql.OpenDB(boundederr.NewConnector(stdlib.GetConnector(*cfg)))
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	if err := pool.PingContext(ctx); err != nil {
		t.Fatalf("ping single-connection boundederr pool: %v", err)
	}
	if got := pool.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("MaxOpenConnections = %d, want 1", got)
	}

	store := NewIdentitySubjectStore(SQLDB{DB: pool})
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	now := base.Add(time.Minute)

	// 1. Non-admin SAML subject with role + permission grants: 3 sequential
	// queries (subject row, active roles, permission grants) on 1 connection.
	memberResult, err := store.ResolveSAMLExternalSubject(callCtx, SAMLExternalSubjectResolutionRequest{
		ProviderConfigID:      fixture.providerConfigID,
		ExternalSubjectIDHash: fixture.memberExternalHash,
		GroupClaimsHash:       fixture.memberGroupsHash,
		Now:                   now,
	})
	if err != nil {
		t.Fatalf("ResolveSAMLExternalSubject(non-admin) error = %v", err)
	}
	if !memberResult.Resolved || !memberResult.KnownSubject {
		t.Fatalf("non-admin result = %+v, want resolved known subject", memberResult)
	}
	if memberResult.Auth.TenantID != fixture.tenantID ||
		memberResult.Auth.WorkspaceID != fixture.workspaceID ||
		memberResult.Auth.SubjectIDHash != fixture.memberSubjectHash ||
		memberResult.Auth.SubjectClass != samlExternalSubjectClass {
		t.Fatalf("non-admin auth identity = %+v, want tenant=%q workspace=%q subject=%q class=%q",
			memberResult.Auth, fixture.tenantID, fixture.workspaceID, fixture.memberSubjectHash, samlExternalSubjectClass)
	}
	if memberResult.Auth.AllScopes || !memberResult.Auth.PermissionCatalogEnforced {
		t.Fatalf("non-admin auth = %+v, want AllScopes=false PermissionCatalogEnforced=true", memberResult.Auth)
	}
	if got, want := memberResult.Auth.RoleIDs, []string{"role_reader"}; !equalStringSlices(got, want) {
		t.Fatalf("non-admin RoleIDs = %#v, want %#v", got, want)
	}
	if got, want := memberResult.Auth.AllowedPermissionFeatures, []string{"ask_search", "repository_content"}; !equalStringSlices(got, want) {
		t.Fatalf("non-admin AllowedPermissionFeatures = %#v, want %#v", got, want)
	}
	if got, want := memberResult.Auth.AllowedPermissionDataClasses, []string{"ask_reasoning", "source_content"}; !equalStringSlices(got, want) {
		t.Fatalf("non-admin AllowedPermissionDataClasses = %#v, want %#v", got, want)
	}

	// 2. Admin SAML subject (owner role): 1 query, fail-open all-scopes.
	adminResult, err := store.ResolveSAMLExternalSubject(callCtx, SAMLExternalSubjectResolutionRequest{
		ProviderConfigID:      fixture.providerConfigID,
		ExternalSubjectIDHash: fixture.adminExternalHash,
		GroupClaimsHash:       fixture.adminGroupsHash,
		Now:                   now,
	})
	if err != nil {
		t.Fatalf("ResolveSAMLExternalSubject(admin) error = %v", err)
	}
	if !adminResult.Resolved || !adminResult.KnownSubject {
		t.Fatalf("admin result = %+v, want resolved known subject", adminResult)
	}
	if adminResult.Auth.TenantID != fixture.tenantID ||
		adminResult.Auth.WorkspaceID != fixture.workspaceID ||
		adminResult.Auth.SubjectIDHash != fixture.adminSubjectHash ||
		adminResult.Auth.SubjectClass != samlExternalSubjectClass {
		t.Fatalf("admin auth identity = %+v, want tenant=%q workspace=%q subject=%q class=%q",
			adminResult.Auth, fixture.tenantID, fixture.workspaceID, fixture.adminSubjectHash, samlExternalSubjectClass)
	}
	if !adminResult.Auth.AllScopes || adminResult.Auth.PermissionCatalogEnforced {
		t.Fatalf("admin auth = %+v, want AllScopes=true PermissionCatalogEnforced=false", adminResult.Auth)
	}

	// 3. Known subject with drifted group claims hash: active lookup returns
	// ok=false, then selectKnownSAMLExternalSubject runs on the same connection.
	driftedResult, err := store.ResolveSAMLExternalSubject(callCtx, SAMLExternalSubjectResolutionRequest{
		ProviderConfigID:      fixture.providerConfigID,
		ExternalSubjectIDHash: fixture.memberExternalHash,
		GroupClaimsHash:       "sha256:groups-drifted-live-saml-single",
		Now:                   now,
	})
	if err != nil {
		t.Fatalf("ResolveSAMLExternalSubject(drifted groups) error = %v", err)
	}
	if driftedResult.Resolved || !driftedResult.KnownSubject {
		t.Fatalf("drifted groups result = %+v, want Resolved=false KnownSubject=true", driftedResult)
	}

	// 4. Unknown subject: active lookup returns ok=false, then
	// selectKnownSAMLExternalSubject returns false on the same connection.
	unknownResult, err := store.ResolveSAMLExternalSubject(callCtx, SAMLExternalSubjectResolutionRequest{
		ProviderConfigID:      fixture.providerConfigID,
		ExternalSubjectIDHash: "sha256:ext-unknown-live-saml-single",
		GroupClaimsHash:       fixture.memberGroupsHash,
		Now:                   now,
	})
	if err != nil {
		t.Fatalf("ResolveSAMLExternalSubject(unknown) error = %v", err)
	}
	if unknownResult.Resolved || unknownResult.KnownSubject {
		t.Fatalf("unknown result = %+v, want Resolved=false KnownSubject=false", unknownResult)
	}

	stats := pool.Stats()
	if stats.OpenConnections > 1 || stats.InUse != 0 {
		t.Fatalf("pool stats after resolutions = %+v, want OpenConnections<=1 and InUse=0", stats)
	}
}

type liveSAMLSingleFixture struct {
	tenantID           string
	workspaceID        string
	providerConfigID   string
	memberSubjectHash  string
	memberExternalHash string
	memberGroupsHash   string
	adminSubjectHash   string
	adminExternalHash  string
	adminGroupsHash    string
}

func seedLiveSAMLSingleFixture(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	base time.Time,
) liveSAMLSingleFixture {
	t.Helper()
	f := liveSAMLSingleFixture{
		tenantID:           "tenant-live-saml-single",
		workspaceID:        "workspace-live-saml-single",
		providerConfigID:   "provider-live-saml-single",
		memberSubjectHash:  "sha256:subject-live-saml-member",
		memberExternalHash: "sha256:ext-live-saml-member",
		memberGroupsHash:   "sha256:groups-live-saml-member",
		adminSubjectHash:   "sha256:subject-live-saml-admin",
		adminExternalHash:  "sha256:ext-live-saml-admin",
		adminGroupsHash:    "sha256:groups-live-saml-admin",
	}

	const (
		memberUserID = "user-live-saml-member"
		adminUserID  = "user-live-saml-admin"
	)

	if _, err := database.ExecContext(ctx, `
INSERT INTO tenants (tenant_id, status, display_handle_hash, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ($1, 'active', '', 'sha256:policy', $2, $2, NULL)
ON CONFLICT (tenant_id) DO NOTHING
`, f.tenantID, base); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO workspaces (tenant_id, workspace_id, status, display_handle_hash, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ($1, $2, 'active', '', 'sha256:policy', $3, $3, NULL)
ON CONFLICT (tenant_id, workspace_id) DO NOTHING
`, f.tenantID, f.workspaceID, base); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO identity_provider_configs (provider_config_id, tenant_id, provider_kind, provider_key_hash, status, created_at, updated_at, tombstoned_at)
VALUES ($1, $2, 'external_saml', 'sha256:provider-key-live-saml-single', 'active', $3, $3, NULL)
`, f.providerConfigID, f.tenantID, base); err != nil {
		t.Fatalf("seed saml provider config: %v", err)
	}

	for _, u := range []struct {
		userID       string
		subjectHash  string
		extID        string
		externalHash string
		groupsHash   string
		roleID       string
		builtIn      bool
	}{
		{
			userID:       memberUserID,
			subjectHash:  f.memberSubjectHash,
			extID:        "ext-id-live-saml-member",
			externalHash: f.memberExternalHash,
			groupsHash:   f.memberGroupsHash,
			roleID:       "role_reader",
			builtIn:      false,
		},
		{
			userID:       adminUserID,
			subjectHash:  f.adminSubjectHash,
			extID:        "ext-id-live-saml-admin",
			externalHash: f.adminExternalHash,
			groupsHash:   f.adminGroupsHash,
			roleID:       "owner",
			builtIn:      true,
		},
	} {
		if _, err := database.ExecContext(ctx, `
INSERT INTO identity_users (user_id, subject_id_hash, status, profile_handle_hash, created_at, updated_at, disabled_at, tombstoned_at)
VALUES ($1, $2, 'active', '', $3, $3, NULL, NULL)
`, u.userID, u.subjectHash, base); err != nil {
			t.Fatalf("seed identity user %s: %v", u.userID, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO identity_external_subjects (external_identity_id, user_id, provider_config_id, external_subject_id_hash, external_subject_kind, status, email_hash, group_claims_hash, first_seen_at, last_seen_at, disabled_at, tombstoned_at)
VALUES ($1, $2, $3, $4, 'external_saml', 'active', NULL, $5, $6, $6, NULL, NULL)
`, u.extID, u.userID, f.providerConfigID, u.externalHash, u.groupsHash, base); err != nil {
			t.Fatalf("seed external subject %s: %v", u.extID, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO identity_tenant_memberships (tenant_id, workspace_id, user_id, status, membership_source, policy_revision_hash, effective_at, expires_at, disabled_at, tombstoned_at, created_at, updated_at)
VALUES ($1, $2, $3, 'active', 'saml', 'sha256:policy', $4, NULL, NULL, NULL, $4, $4)
`, f.tenantID, f.workspaceID, u.userID, base); err != nil {
			t.Fatalf("seed tenant membership %s: %v", u.userID, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO identity_roles (tenant_id, role_id, role_key_hash, status, built_in, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ($1, $2, $3, 'active', $4, 'sha256:policy', $5, $5, NULL)
ON CONFLICT (tenant_id, role_id) DO NOTHING
`, f.tenantID, u.roleID, localIdentityRoleKeyHash(u.roleID), u.builtIn, base); err != nil {
			t.Fatalf("seed role %s: %v", u.roleID, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO identity_membership_roles (tenant_id, workspace_id, user_id, role_id, assignment_source, status, policy_revision_hash, effective_at, expires_at, tombstoned_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, 'saml', 'active', 'sha256:policy', $5, NULL, NULL, $5, $5)
`, f.tenantID, f.workspaceID, u.userID, u.roleID, base); err != nil {
			t.Fatalf("seed membership role %s/%s: %v", u.userID, u.roleID, err)
		}
	}

	for _, g := range []struct {
		grantID   string
		feature   string
		dataClass string
	}{
		{grantID: "grant-live-saml-ask", feature: "ask_search", dataClass: "ask_reasoning"},
		{grantID: "grant-live-saml-repo", feature: "repository_content", dataClass: "source_content"},
	} {
		if _, err := database.ExecContext(ctx, `
INSERT INTO identity_role_grants (tenant_id, role_id, grant_id, action, feature, data_class, scope_class, scope_id_hash, repository_id_hash, status, policy_revision_hash, effective_at, expires_at, tombstoned_at, created_at, updated_at)
VALUES ($1, 'role_reader', $2, 'read', $3, $4, 'workspace', NULL, NULL, 'active', 'sha256:policy', $5, NULL, NULL, $5, $5)
`, f.tenantID, g.grantID, g.feature, g.dataClass, base); err != nil {
			t.Fatalf("seed role grant %s: %v", g.grantID, err)
		}
	}

	return f
}

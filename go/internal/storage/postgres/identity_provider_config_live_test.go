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

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestConcurrentUpdateAndEnableSerializeAgainstRealPostgresRowLock is the
// real-Postgres counterpart to TestProviderConfigConcurrentUpdateDuringEnableRejectsStaleRevision
// (identity_provider_config_enable_test.go), which proves the same invariant
// against a mutex-serialized in-memory fake. Concurrency proofs against a
// fake can only show this package's Go-level logic is correct; they cannot
// prove Postgres's actual FOR UPDATE row-lock semantics hold. This test runs
// the identical Update-vs-Enable race with two independent live Postgres
// connections (one per goroutine, each capped at a single connection so they
// represent two genuinely separate backend sessions that can block on each
// other's row lock) against a real, freshly bootstrapped schema.
//
// Run with: ESHU_POSTGRES_DSN=postgresql://eshu:change-me@localhost:<port>/eshu
//
//	go test ./internal/storage/postgres -run 'ProviderConfig' -race -count=1
func TestProviderConfigConcurrentUpdateAndEnableAgainstRealPostgresRowLock(t *testing.T) {
	dsn := providerConfigLiveProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres provider-config concurrency proof")
	}

	ctx := context.Background()
	schemaDB, schemaName := openProviderConfigLiveSchema(t, ctx, dsn)
	seedProviderConfigLiveTenant(t, ctx, schemaDB, "tenant_live")

	keyring := testKeyring(t)
	primaryStore := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: schemaDB}))
	primaryStore.SetProviderSecretKeyring(keyring)

	if _, err := primaryStore.CreateProviderConfig(ctx, ProviderConfigCreate{
		ProviderConfigID: "pc_live_1", TenantID: "tenant_live", ProviderKind: "external_oidc",
		ProviderKeyHash: "hash_live_1", RevisionID: "rev_1", ConfigurationHash: "h1",
		PlaintextSecret: `{"client_secret":"s"}`, Now: time.Now(),
	}); err != nil {
		t.Fatalf("seed CreateProviderConfig: %v", err)
	}

	// Two independent single-connection handles bound to the same schema —
	// two real, separate Postgres backend sessions.
	updateConn := openProviderConfigLiveSchemaConn(t, ctx, dsn, schemaName)
	enableConn := openProviderConfigLiveSchemaConn(t, ctx, dsn, schemaName)
	updateStore := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: updateConn}))
	updateStore.SetProviderSecretKeyring(keyring)
	enableStore := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: enableConn}))
	enableStore.SetProviderSecretKeyring(keyring)

	var wg sync.WaitGroup
	var enableErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := updateStore.UpdateProviderConfig(ctx, ProviderConfigUpdate{
			ProviderConfigID: "pc_live_1", TenantID: "tenant_live", RevisionID: "rev_2",
			ConfigurationHash: "h2", PlaintextSecret: `{"client_secret":"s2"}`, Now: time.Now(),
		})
		if err != nil {
			t.Errorf("concurrent Update (real postgres) error = %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		_, enableErr = enableStore.EnableProviderConfig(ctx, ProviderConfigEnable{
			ProviderConfigID: "pc_live_1", TenantID: "tenant_live", ExpectedActiveRevisionID: "rev_1", Now: time.Now(),
		})
	}()
	wg.Wait()

	if enableErr != nil && enableErr != ErrProviderConfigRevisionChanged { //nolint:errorlint // exact sentinel, not wrapped, across a real DB round trip
		t.Fatalf("EnableProviderConfig() (real postgres) unexpected error = %v", enableErr)
	}

	// Read back the final state with a fresh, independently-verifying
	// connection and assert the same invariant the fake-backed test proves:
	// never active with the untested rev_2, and exactly one active revision.
	verifyConn := openProviderConfigLiveSchemaConn(t, ctx, dsn, schemaName)
	verifyStore := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: verifyConn}))
	detail, found, err := verifyStore.GetProviderConfigDetail(ctx, "pc_live_1", "tenant_live")
	if err != nil || !found {
		t.Fatalf("GetProviderConfigDetail() (real postgres) = %+v, %v, %v", detail, found, err)
	}
	if detail.Status == "active" && detail.ActiveRevisionID != "rev_1" {
		t.Fatalf("(real postgres) provider config is active with revision %q, which was never tested — TOCTOU not closed", detail.ActiveRevisionID)
	}
	if detail.ActiveRevisionID != "rev_2" {
		t.Fatalf("(real postgres) active_revision_id = %q after both operations completed, want rev_2 (Update always applies)", detail.ActiveRevisionID)
	}

	revisions, err := verifyStore.ListProviderConfigRevisions(ctx, "pc_live_1", "tenant_live")
	if err != nil {
		t.Fatalf("ListProviderConfigRevisions() (real postgres) error = %v", err)
	}
	activeCount := 0
	for _, rev := range revisions {
		if rev.Status == "active" {
			activeCount++
		}
	}
	if activeCount != 1 {
		t.Fatalf("(real postgres) active revision count = %d, want exactly 1", activeCount)
	}
}

// TestConcurrentUpdateAndRevertSerializeAgainstRealPostgresRowLock is the
// real-Postgres counterpart to TestProviderConfigConcurrentUpdateAndRevertSerializeToOneActiveRevision
// (identity_provider_config_writes_test.go).
func TestProviderConfigConcurrentUpdateAndRevertAgainstRealPostgresRowLock(t *testing.T) {
	dsn := providerConfigLiveProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres provider-config concurrency proof")
	}

	ctx := context.Background()
	schemaDB, schemaName := openProviderConfigLiveSchema(t, ctx, dsn)
	seedProviderConfigLiveTenant(t, ctx, schemaDB, "tenant_live2")

	keyring := testKeyring(t)
	primaryStore := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: schemaDB}))
	primaryStore.SetProviderSecretKeyring(keyring)
	if _, err := primaryStore.CreateProviderConfig(ctx, ProviderConfigCreate{
		ProviderConfigID: "pc_live_2", TenantID: "tenant_live2", ProviderKind: "external_oidc",
		ProviderKeyHash: "hash_live_2", RevisionID: "rev_0", ConfigurationHash: "h0",
		PlaintextSecret: `{"client_secret":"seed"}`, Now: time.Now(),
	}); err != nil {
		t.Fatalf("seed create: %v", err)
	}

	conn1 := openProviderConfigLiveSchemaConn(t, ctx, dsn, schemaName)
	conn2 := openProviderConfigLiveSchemaConn(t, ctx, dsn, schemaName)
	conn3 := openProviderConfigLiveSchemaConn(t, ctx, dsn, schemaName)
	store1 := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: conn1}))
	store1.SetProviderSecretKeyring(keyring)
	store2 := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: conn2}))
	store2.SetProviderSecretKeyring(keyring)
	store3 := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: conn3}))
	store3.SetProviderSecretKeyring(keyring)

	var wg sync.WaitGroup
	errs := make(chan error, 3)
	wg.Add(3)
	go func() {
		defer wg.Done()
		_, err := store1.UpdateProviderConfig(ctx, ProviderConfigUpdate{
			ProviderConfigID: "pc_live_2", TenantID: "tenant_live2", RevisionID: "rev_n",
			ConfigurationHash: "hn", PlaintextSecret: `{"client_secret":"n"}`, Now: time.Now(),
		})
		errs <- err
	}()
	go func() {
		defer wg.Done()
		_, err := store2.UpdateProviderConfig(ctx, ProviderConfigUpdate{
			ProviderConfigID: "pc_live_2", TenantID: "tenant_live2", RevisionID: "rev_n_plus_1",
			ConfigurationHash: "hn1", PlaintextSecret: `{"client_secret":"n+1"}`, Now: time.Now(),
		})
		errs <- err
	}()
	go func() {
		defer wg.Done()
		_, err := store3.RevertProviderConfig(ctx, ProviderConfigRevert{
			ProviderConfigID: "pc_live_2", TenantID: "tenant_live2", TargetRevisionID: "rev_0", Now: time.Now(),
		})
		errs <- err
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("(real postgres) concurrent write error = %v", err)
		}
	}

	verifyConn := openProviderConfigLiveSchemaConn(t, ctx, dsn, schemaName)
	verifyStore := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: verifyConn}))
	revisions, err := verifyStore.ListProviderConfigRevisions(ctx, "pc_live_2", "tenant_live2")
	if err != nil {
		t.Fatalf("ListProviderConfigRevisions() (real postgres) error = %v", err)
	}
	activeCount := 0
	for _, rev := range revisions {
		if rev.Status == "active" {
			activeCount++
		}
		if !rev.HasSecret {
			t.Fatalf("(real postgres) revision %q lost its sealed_secret", rev.RevisionID)
		}
	}
	if activeCount != 1 {
		t.Fatalf("(real postgres) active revision count after concurrent writes = %d, want exactly 1", activeCount)
	}

	detail, found, err := verifyStore.GetProviderConfigDetail(ctx, "pc_live_2", "tenant_live2")
	if err != nil || !found || detail.ActiveRevisionID == "" {
		t.Fatalf("(real postgres) GetProviderConfigDetail() = %+v, %v, %v, want a resolved active_revision_id", detail, found, err)
	}
}

func providerConfigLiveProofDSN() string {
	return os.Getenv("ESHU_POSTGRES_DSN")
}

// openProviderConfigLiveSchema creates an isolated throwaway schema and
// applies exactly the migrations identity_provider_configs and
// identity_provider_config_revisions depend on: ingestion_scopes (an FK
// target of tenant_workspace_grants), tenant_workspace_grants (tenants and
// workspaces), the identity subject tables, and this PR's sealed_secret
// /configuration columns — not the full bootstrap set, to keep the proof
// fast and focused.
func openProviderConfigLiveSchema(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	schemaName := fmt.Sprintf("provider_config_live_%d", time.Now().UnixNano())
	database := openProviderConfigLiveSchemaConn(t, ctx, dsn, schemaName)
	if _, err := database.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create provider config live schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	for _, defName := range []string{"ingestion_scopes", "tenant_workspace_grants", "identity_subjects", "provider_config_sealed_secret"} {
		if _, err := database.ExecContext(ctx, MigrationSQL(defName)); err != nil {
			t.Fatalf("apply migration %q: %v", defName, err)
		}
	}
	return database, schemaName
}

// openProviderConfigLiveSchemaConn opens a pgx handle capped at one
// connection, pinned to schemaName's search_path — the package's established
// live-Postgres concurrency-proof pattern. One connection per handle is what
// lets two handles represent two genuinely separate backend sessions whose
// FOR UPDATE locks can actually contend.
func openProviderConfigLiveSchemaConn(t *testing.T, ctx context.Context, dsn, schemaName string) *sql.DB {
	t.Helper()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	return database
}

func seedProviderConfigLiveTenant(t *testing.T, ctx context.Context, database *sql.DB, tenantID string) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := database.ExecContext(ctx, `
INSERT INTO tenants (tenant_id, status, policy_revision_hash, created_at, updated_at)
VALUES ($1, 'active', 'seed_policy_rev', $2, $2)
ON CONFLICT (tenant_id) DO NOTHING`, tenantID, now); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
}

// insertSeedConflictLiveRole pre-inserts one identity_roles row for the
// divergent-role regression proofs below. roleKey selects the
// role_key_hash, so the divergent case can claim the developer hash under
// a different role_id.
func insertSeedConflictLiveRole(t *testing.T, ctx context.Context, database *sql.DB, tenant, roleID, roleKey, status, policyRev string, builtIn, tombstoned bool) {
	t.Helper()
	now := time.Now().UTC()
	var tomb any
	if tombstoned {
		tomb = now
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO identity_roles (tenant_id, role_id, role_key_hash, status, built_in, policy_revision_hash, created_at, updated_at, tombstoned_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $8)`,
		tenant, roleID, localIdentityRoleKeyHash(roleKey), status, builtIn, policyRev, now, tomb); err != nil {
		t.Fatalf("pre-insert role %q: %v", roleID, err)
	}
}

// assertSeedConflictLiveRoleUntouched pins the divergent custom role row:
// exactly one row keeps the original role_id and policy revision.
func assertSeedConflictLiveRoleUntouched(t *testing.T, ctx context.Context, database *sql.DB, tenant, roleKey string) {
	t.Helper()
	hash := localIdentityRoleKeyHash(roleKey)
	var count int
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM identity_roles WHERE tenant_id = $1 AND role_key_hash = $2`,
		tenant, hash).Scan(&count); err != nil || count != 1 {
		t.Fatalf("(real postgres) rows with developer hash = %d, %v, want exactly 1", count, err)
	}
	var roleID, policyRev, status string
	var builtIn bool
	if err := database.QueryRowContext(ctx,
		`SELECT role_id, policy_revision_hash, status, built_in FROM identity_roles WHERE tenant_id = $1 AND role_key_hash = $2`,
		tenant, hash).Scan(&roleID, &policyRev, &status, &builtIn); err != nil {
		t.Fatalf("(real postgres) read back divergent role: %v", err)
	}
	if roleID != "custom_developer" || policyRev != "rev_conflict" || status != "active" || builtIn {
		t.Fatalf("(real postgres) divergent role = (%q, %q, %q, %v), want (custom_developer, rev_conflict, active, false)",
			roleID, policyRev, status, builtIn)
	}
}

// TestSeedBuiltInAuthorizationRoleDivergentRoleIDLive executes the raw
// role-seed statement against a tenant whose active developer hash is
// already claimed by role_id "custom_developer". The PK-only arbiter
// fails this with SQLSTATE 23505 on identity_roles_tenant_key_idx; the
// bare ON CONFLICT DO NOTHING skips and leaves the row untouched.
func TestSeedBuiltInAuthorizationRoleDivergentRoleIDLive(t *testing.T) {
	dsn := providerConfigLiveProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres role-seed conflict proof")
	}
	ctx := context.Background()
	schemaDB, _ := openProviderConfigLiveSchema(t, ctx, dsn)
	tenant := "tenant_role_conflict"
	seedProviderConfigLiveTenant(t, ctx, schemaDB, tenant)
	insertSeedConflictLiveRole(t, ctx, schemaDB, tenant, "custom_developer", "developer", "active", "rev_conflict", false, false)

	hash := localIdentityRoleKeyHash("developer")
	if _, err := schemaDB.ExecContext(ctx, seedBuiltInAuthorizationRoleQuery,
		tenant, "developer", hash, "rev_seed", time.Now().UTC()); err != nil {
		t.Fatalf("(real postgres) divergent role_id seed error = %v, want bare ON CONFLICT DO NOTHING to skip", err)
	}
	assertSeedConflictLiveRoleUntouched(t, ctx, schemaDB, tenant, "developer")
}

// TestSeedBuiltInAuthorizationCatalogDivergentSeedFailsLoudLive seeds the
// full catalog on a tenant with the divergent "custom_developer" row. The
// role inserts skip, but the developer grants have no "developer" role to
// reference, so seeding must fail loudly on the grant FK — never silently
// report success — and leave the custom row untouched.
func TestSeedBuiltInAuthorizationCatalogDivergentSeedFailsLoudLive(t *testing.T) {
	dsn := providerConfigLiveProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres divergent-seed proof")
	}
	ctx := context.Background()
	schemaDB, _ := openProviderConfigLiveSchema(t, ctx, dsn)
	tenant := "tenant_divergent_seed"
	seedProviderConfigLiveTenant(t, ctx, schemaDB, tenant)
	insertSeedConflictLiveRole(t, ctx, schemaDB, tenant, "custom_developer", "developer", "active", "rev_conflict", false, false)

	store := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: schemaDB}))
	err := store.SeedBuiltInAuthorizationCatalog(ctx, tenant, "rev_seed", time.Now().UTC())
	if err == nil {
		t.Fatal("(real postgres) SeedBuiltInAuthorizationCatalog() = nil with divergent developer hash, want loud grant FK error")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		t.Fatalf("(real postgres) divergent seed error = %v, want SQLSTATE 23503 grant FK failure (not 23505 role conflict)", err)
	}
	if !strings.Contains(err.Error(), "seed authorization catalog grant") || !strings.Contains(err.Error(), "developer") {
		t.Fatalf("(real postgres) divergent seed error = %v, want grant wrap naming developer", err)
	}
	assertSeedConflictLiveRoleUntouched(t, ctx, schemaDB, tenant, "developer")
	var totalRoles int
	if err := schemaDB.QueryRowContext(ctx,
		`SELECT count(*) FROM identity_roles WHERE tenant_id = $1`, tenant).Scan(&totalRoles); err != nil {
		t.Fatalf("(real postgres) count roles after divergent seed: %v", err)
	}
	if totalRoles != 1 {
		t.Fatalf("(real postgres) roles after rolled-back divergent seed = %d, want only pre-existing custom_developer (zero new built-in rows survive)", totalRoles)
	}
}

// TestSeedBuiltInAuthorizationCatalogTombstonedBuiltInPreservedLive seeds
// over a tombstoned built-in "developer" row (inactive, tombstoned_at set).
// The partial hash index excludes tombstoned rows, so only the PK
// conflicts; seeding must succeed without touching the tombstoned row.
func TestSeedBuiltInAuthorizationCatalogTombstonedBuiltInPreservedLive(t *testing.T) {
	dsn := providerConfigLiveProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres tombstoned-seed proof")
	}
	ctx := context.Background()
	schemaDB, _ := openProviderConfigLiveSchema(t, ctx, dsn)
	tenant := "tenant_tombstoned_seed"
	seedProviderConfigLiveTenant(t, ctx, schemaDB, tenant)
	insertSeedConflictLiveRole(t, ctx, schemaDB, tenant, "developer", "developer", "inactive", "rev_tomb", true, true)

	store := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: schemaDB}))
	if err := store.SeedBuiltInAuthorizationCatalog(ctx, tenant, "rev_seed", time.Now().UTC()); err != nil {
		t.Fatalf("(real postgres) SeedBuiltInAuthorizationCatalog() over tombstoned role = %v, want nil", err)
	}
	var status, policyRev string
	var builtIn, tombstoned bool
	if err := schemaDB.QueryRowContext(ctx,
		`SELECT status, policy_revision_hash, built_in, tombstoned_at IS NOT NULL FROM identity_roles WHERE tenant_id = $1 AND role_id = 'developer'`,
		tenant).Scan(&status, &policyRev, &builtIn, &tombstoned); err != nil {
		t.Fatalf("(real postgres) read back tombstoned role: %v", err)
	}
	if status != "inactive" || policyRev != "rev_tomb" || !builtIn || !tombstoned {
		t.Fatalf("(real postgres) tombstoned role = (%q, %q, built_in=%v, tombstoned=%v), want (inactive, rev_tomb, true, true)",
			status, policyRev, builtIn, tombstoned)
	}
}

// TestEnsureTenantCatalogConcurrentSeedingLive boots eight replicas at once
// on independent connections against a fresh tenant. Every statement is
// conflict-safe, so all eight must succeed and converge to exactly the
// seven built-in roles plus the full catalog grant set.
func TestEnsureTenantCatalogConcurrentSeedingLive(t *testing.T) {
	dsn := providerConfigLiveProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres concurrent-seeding proof")
	}
	ctx := context.Background()
	schemaDB, schemaName := openProviderConfigLiveSchema(t, ctx, dsn)
	tenant := "tenant_concurrent_seed"

	catalog, err := capabilitycatalog.Load()
	if err != nil {
		t.Fatalf("capabilitycatalog.Load() error = %v", err)
	}
	if len(catalog.Authorization.Roles) != 7 {
		t.Fatalf("built-in role count = %d, want exactly 7", len(catalog.Authorization.Roles))
	}
	wantGrants := len(catalogAuthorizationGrants(catalog.Authorization))

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		conn := openProviderConfigLiveSchemaConn(t, ctx, dsn, schemaName)
		store := NewIdentitySubjectStore(db.ExecQueryer(SQLDB{DB: conn}))
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- store.EnsureTenantCatalogForDeclarativeProviders(ctx, tenant, "ws_concurrent", "rev_concurrent", time.Now().UTC())
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("(real postgres) concurrent ensure error = %v", err)
		}
	}

	var roles int
	if err := schemaDB.QueryRowContext(ctx,
		`SELECT count(*) FROM identity_roles WHERE tenant_id = $1 AND tombstoned_at IS NULL`,
		tenant).Scan(&roles); err != nil || roles != 7 {
		t.Fatalf("(real postgres) built-in role count = %d, %v, want exactly 7", roles, err)
	}
	var grants int
	if err := schemaDB.QueryRowContext(ctx,
		`SELECT count(*) FROM identity_role_grants WHERE tenant_id = $1 AND tombstoned_at IS NULL`,
		tenant).Scan(&grants); err != nil || grants != wantGrants {
		t.Fatalf("(real postgres) catalog grant count = %d, %v, want %d", grants, err, wantGrants)
	}
}

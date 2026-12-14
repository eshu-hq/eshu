// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// liveDSN returns the gated live-Postgres DSN: ESHU_POSTGRES_DSN first,
// then the scheduled runtime-index fallback the disposable-storage lane
// exports.
func liveDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		dsn = os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN")
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the declarative reconcile live-Postgres proof")
	}
	return dsn
}

// openLiveSchema creates one isolated schema, applies the identity
// migrations the reconciler needs, and returns a handle pinned to it. No
// tenant is seeded: every test starts from the fresh-database state a
// sso-only/disabled bootstrap leaves behind.
func openLiveSchema(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	schemaName := fmt.Sprintf("declarative_live_%d", time.Now().UnixNano())
	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres admin: %v", err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
	})
	database := openLiveConn(t, ctx, dsn, schemaName)
	for _, defName := range []string{
		"ingestion_scopes",
		"tenant_workspace_grants",
		"governance_audit_events",
		"identity_subjects",
		"identity_oidc_login",
		"provider_config_sealed_secret",
		"identity_provider_configs_branding",
	} {
		if _, err := database.ExecContext(ctx, pgstatus.MigrationSQL(defName)); err != nil {
			t.Fatalf("apply migration %q: %v", defName, err)
		}
	}
	return database, schemaName
}

// openLiveConn opens a pgx handle pinned to schemaName on every pooled
// connection via the DSN search_path parameter (falling back to single-conn
// SET search_path for non-URI key=value DSNs).
func openLiveConn(t *testing.T, ctx context.Context, dsn, schemaName string) *sql.DB {
	t.Helper()
	connDSN := dsn
	pinnedInDSN := false
	if parsed, err := url.Parse(dsn); err == nil && (parsed.Scheme == "postgres" || parsed.Scheme == "postgresql") {
		q := parsed.Query()
		q.Set("search_path", schemaName)
		parsed.RawQuery = q.Encode()
		connDSN = parsed.String()
		pinnedInDSN = true
	} else if !strings.Contains(dsn, "search_path=") {
		connDSN = dsn + " search_path=" + schemaName
		pinnedInDSN = true
	}
	database, err := sql.Open("pgx", connDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	if pinnedInDSN {
		database.SetMaxOpenConns(4)
		database.SetMaxIdleConns(4)
	} else {
		database.SetMaxOpenConns(1)
		database.SetMaxIdleConns(1)
		if _, err := database.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
			t.Fatalf("set search_path: %v", err)
		}
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// liveReconciler builds a reconciler over the real Postgres store.
func liveReconciler(t *testing.T, database *sql.DB) (*Reconciler, *pgstatus.IdentitySubjectStore) {
	t.Helper()
	kr := testKeyring(t)
	store := pgstatus.NewIdentitySubjectStore(db.ExecQueryer(pgstatus.SQLDB{DB: database}))
	store.SetProviderSecretKeyring(kr)
	return &Reconciler{
		Store:   store,
		Keyring: kr,
		Logger:  slog.New(slog.DiscardHandler),
	}, store
}

// liveGitHubFile returns a declarative document with a GitHub and an Okta
// OIDC provider, both mapping one group to the admin catalog role.
func liveGitHubFile(secretPath, label string) string {
	return `{"providers": [
    {
      "provider_config_id": "pc_github_main",
      "provider_kind": "github",
      "display_label": ` + quoteJSON(label) + `,
      "brand_preset": "github",
      "client_id": "Iv1.example",
      "client_secret_file": ` + quoteJSON(secretPath) + `,
      "allowed_orgs": ["example-org"],
      "group_role_mappings": [{"external_group": "example-org/platform", "role_id": "owner"}]
    },
    {
      "provider_config_id": "pc_okta_oidc",
      "provider_kind": "oidc",
      "display_label": "Okta",
      "brand_preset": "okta",
      "issuer": "https://idp.example.com/oauth2/default",
      "client_id": "okta-client",
      "client_secret_file": ` + quoteJSON(secretPath) + `,
      "group_role_mappings": [{"external_group": "Eshu Admins", "role_id": "owner"}]
    }
  ]}`
}

// TestDeclarativeReconcileFreshDatabaseLive proves a fresh database with
// no default tenant (the sso-only/disabled bootstrap state) reconciles
// GitHub + OIDC providers and their mappings cleanly against real
// Postgres: the reconciler ensures the tenant slot and role catalog
// instead of failing on the tenants foreign key.
func TestDeclarativeReconcileFreshDatabaseLive(t *testing.T) {
	ctx := context.Background()
	database, _ := openLiveSchema(t, ctx, liveDSN(t))
	reconciler, store := liveReconciler(t, database)
	secretPath := writeTempFile(t, "secret", "live-secret")
	path := writeTempFile(t, "providers.json", liveGitHubFile(secretPath, "GitHub"))

	summary, err := reconciler.ReconcileFromEnv(ctx, envGet(map[string]string{FileEnv: path}))
	if err != nil {
		t.Fatalf("ReconcileFromEnv on fresh DB: %v", err)
	}
	if summary.Created != 2 || summary.MappingsCreated != 2 {
		t.Fatalf("summary = %+v, want 2 providers and 2 mappings created", summary)
	}
	for _, id := range []string{"pc_github_main", "pc_okta_oidc"} {
		detail, found, err := store.GetProviderConfigDetail(ctx, id, "default")
		if err != nil || !found || detail.Status != "active" {
			t.Fatalf("detail %s = %+v, %v, %v, want active", id, detail, found, err)
		}
	}
}

// TestDeclarativeReconcileUnchangedRestartNoOpLive proves a second
// identical reconcile writes nothing: mapping timestamps are untouched.
func TestDeclarativeReconcileUnchangedRestartNoOpLive(t *testing.T) {
	ctx := context.Background()
	database, _ := openLiveSchema(t, ctx, liveDSN(t))
	reconciler, _ := liveReconciler(t, database)
	secretPath := writeTempFile(t, "secret", "live-secret")
	path := writeTempFile(t, "providers.json", liveGitHubFile(secretPath, "GitHub"))
	getenv := envGet(map[string]string{FileEnv: path})

	if _, err := reconciler.ReconcileFromEnv(ctx, getenv); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	var effectiveBefore, updatedBefore time.Time
	if err := database.QueryRowContext(ctx,
		"SELECT effective_at, updated_at FROM identity_provider_group_role_mappings WHERE provider_config_id = 'pc_github_main'",
	).Scan(&effectiveBefore, &updatedBefore); err != nil {
		t.Fatalf("read mapping timestamps: %v", err)
	}

	summary, err := reconciler.ReconcileFromEnv(ctx, getenv)
	if err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if summary.Unchanged != 2 || summary.Created != 0 || summary.Updated != 0 ||
		summary.MappingsCreated != 0 || summary.MappingsDeleted != 0 {
		t.Fatalf("second summary = %+v, want a true no-op", summary)
	}
	var effectiveAfter, updatedAfter time.Time
	if err := database.QueryRowContext(ctx,
		"SELECT effective_at, updated_at FROM identity_provider_group_role_mappings WHERE provider_config_id = 'pc_github_main'",
	).Scan(&effectiveAfter, &updatedAfter); err != nil {
		t.Fatalf("re-read mapping timestamps: %v", err)
	}
	if !effectiveAfter.Equal(effectiveBefore) || !updatedAfter.Equal(updatedBefore) {
		t.Fatalf("mapping timestamps changed on no-op restart: %v/%v -> %v/%v",
			effectiveBefore, updatedBefore, effectiveAfter, updatedAfter)
	}
}

// TestDeclarativeReconcileRotationAndBrandingLive proves secret rotation
// activates a new revision and a branding A -> B -> A flip converges back
// to A against the real store (whose Revert never writes branding).
func TestDeclarativeReconcileRotationAndBrandingLive(t *testing.T) {
	ctx := context.Background()
	database, _ := openLiveSchema(t, ctx, liveDSN(t))
	reconciler, store := liveReconciler(t, database)
	secretPath := writeTempFile(t, "secret", "live-secret-v1")
	path := writeTempFile(t, "providers.json", liveGitHubFile(secretPath, "Label A"))
	getenv := envGet(map[string]string{FileEnv: path})

	if _, err := reconciler.ReconcileFromEnv(ctx, getenv); err != nil {
		t.Fatalf("v1 reconcile: %v", err)
	}
	detail, _, err := store.GetProviderConfigDetail(ctx, "pc_github_main", "default")
	if err != nil {
		t.Fatalf("detail v1: %v", err)
	}
	v1Revision := detail.ActiveRevisionID

	if err := os.WriteFile(secretPath, []byte("live-secret-v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := reconciler.ReconcileFromEnv(ctx, getenv); err != nil {
		t.Fatalf("rotation reconcile: %v", err)
	}
	detail, _, err = store.GetProviderConfigDetail(ctx, "pc_github_main", "default")
	if err != nil || detail.ActiveRevisionID == v1Revision || detail.Status != "active" {
		t.Fatalf("detail after rotation = %+v, %v, want new active revision", detail, err)
	}

	for _, label := range []string{"Label B", "Label A"} {
		if err := os.WriteFile(path, []byte(liveGitHubFile(secretPath, label)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := reconciler.ReconcileFromEnv(ctx, getenv); err != nil {
			t.Fatalf("branding %s reconcile: %v", label, err)
		}
		detail, _, err = store.GetProviderConfigDetail(ctx, "pc_github_main", "default")
		if err != nil || detail.DisplayLabel != label {
			t.Fatalf("label = %q, %v, want %q", detail.DisplayLabel, err, label)
		}
	}
}

// TestDeclarativeReconcileMappingLifecycleLive proves mapping add, stale
// tombstone, and re-add reactivation against real Postgres.
func TestDeclarativeReconcileMappingLifecycleLive(t *testing.T) {
	ctx := context.Background()
	database, _ := openLiveSchema(t, ctx, liveDSN(t))
	reconciler, _ := liveReconciler(t, database)
	secretPath := writeTempFile(t, "secret", "live-secret")
	path := writeTempFile(t, "providers.json", liveGitHubFile(secretPath, "GitHub"))
	getenv := envGet(map[string]string{FileEnv: path})
	countActive := func() int {
		t.Helper()
		var n int
		if err := database.QueryRowContext(ctx,
			"SELECT count(*) FROM identity_provider_group_role_mappings WHERE provider_config_id = 'pc_github_main' AND status = 'active' AND tombstoned_at IS NULL",
		).Scan(&n); err != nil {
			t.Fatalf("count mappings: %v", err)
		}
		return n
	}

	if _, err := reconciler.ReconcileFromEnv(ctx, getenv); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	if got := countActive(); got != 1 {
		t.Fatalf("active mappings = %d, want 1", got)
	}

	noMappings := `{"providers": [{
      "provider_config_id": "pc_github_main",
      "provider_kind": "github",
      "display_label": "GitHub",
      "brand_preset": "github",
      "client_id": "Iv1.example",
      "client_secret_file": ` + quoteJSON(secretPath) + `,
      "allowed_orgs": ["example-org"]
    }]}`
	if err := os.WriteFile(path, []byte(noMappings), 0o600); err != nil {
		t.Fatal(err)
	}
	summary, err := reconciler.ReconcileFromEnv(ctx, getenv)
	if err != nil {
		t.Fatalf("tombstone reconcile: %v", err)
	}
	if summary.MappingsDeleted != 1 || countActive() != 0 {
		t.Fatalf("summary=%+v active=%d, want tombstoned", summary, countActive())
	}

	if err := os.WriteFile(path, []byte(liveGitHubFile(secretPath, "GitHub")), 0o600); err != nil {
		t.Fatal(err)
	}
	summary, err = reconciler.ReconcileFromEnv(ctx, getenv)
	if err != nil {
		t.Fatalf("re-add reconcile: %v", err)
	}
	if summary.MappingsCreated != 1 || countActive() != 1 {
		t.Fatalf("summary=%+v active=%d, want reactivated", summary, countActive())
	}
}

// TestDeclarativeReconcileConcurrentReplicasLive proves two replicas
// booting at once on independent connections both succeed with zero
// errors (no raw 23505 on the provider_config_id primary key) and
// converge to identical state.
func TestDeclarativeReconcileConcurrentReplicasLive(t *testing.T) {
	ctx := context.Background()
	dsn := liveDSN(t)
	database, schemaName := openLiveSchema(t, ctx, dsn)
	secretPath := writeTempFile(t, "secret", "live-secret")
	path := writeTempFile(t, "providers.json", liveGitHubFile(secretPath, "GitHub"))
	getenv := envGet(map[string]string{FileEnv: path})

	replicaA, _ := liveReconciler(t, database)
	replicaB, storeB := liveReconciler(t, openLiveConn(t, ctx, dsn, schemaName))

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, replica := range []*Reconciler{replicaA, replicaB} {
		wg.Add(1)
		go func(r *Reconciler) {
			defer wg.Done()
			_, err := r.ReconcileFromEnv(ctx, getenv)
			errs <- err
		}(replica)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent reconcile error = %v", err)
		}
	}

	summary, err := replicaA.ReconcileFromEnv(ctx, getenv)
	if err != nil {
		t.Fatalf("post-race reconcile: %v", err)
	}
	if summary.Unchanged != 2 {
		t.Fatalf("post-race summary = %+v, want both providers converged unchanged", summary)
	}
	detail, found, err := storeB.GetProviderConfigDetail(ctx, "pc_github_main", "default")
	if err != nil || !found || detail.Status != "active" {
		t.Fatalf("detail = %+v, %v, %v, want active", detail, found, err)
	}
	var providers int
	if err := database.QueryRowContext(ctx,
		"SELECT count(*) FROM identity_provider_configs WHERE provider_config_id = 'pc_github_main'",
	).Scan(&providers); err != nil || providers != 1 {
		t.Fatalf("provider rows = %d, %v, want exactly 1", providers, err)
	}
}

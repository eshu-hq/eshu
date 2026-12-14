// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"context"
	"os"
	"testing"
	"time"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	auditstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
)

// liveDisableFile declares pc_github_main disabled with identity fields only
// (the incident kill-switch shape) next to the unchanged Okta OIDC provider.
func liveDisableFile(secretPath string) string {
	return `{"providers": [
    {"provider_config_id": "pc_github_main", "provider_kind": "github", "enabled": false},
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

// TestDeclarativeReconcileDisableLifecycleLive proves, against real
// Postgres, that an active provider flips to draft when its entry says
// enabled: false, writes one governance audit row, leaves a repeat boot
// silent, never touches a sibling, and comes back active (with its mappings
// intact) when the entry is enabled again.
func TestDeclarativeReconcileDisableLifecycleLive(t *testing.T) {
	ctx := context.Background()
	database, _ := openLiveSchema(t, ctx, liveDSN(t))
	reconciler, store := liveReconciler(t, database)
	reconciler.Audit = auditstore.NewGovernanceAuditStore(db.ExecQueryer(pgstatus.SQLDB{DB: database}))
	secretPath := writeTempFile(t, "secret", "live-secret")
	path := writeTempFile(t, "providers.json", liveGitHubFile(secretPath, "GitHub"))
	getenv := envGet(map[string]string{FileEnv: path})
	writeDoc := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	status := func(id string) string {
		t.Helper()
		var got string
		if err := database.QueryRowContext(ctx,
			"SELECT status FROM identity_provider_configs WHERE provider_config_id = $1", id,
		).Scan(&got); err != nil {
			t.Fatalf("read status %s: %v", id, err)
		}
		return got
	}
	disableAuditRows := func() int {
		t.Helper()
		var n int
		if err := database.QueryRowContext(ctx,
			"SELECT count(*) FROM governance_audit_events WHERE reason_code = $1 AND correlation_id = $2",
			ReasonProviderDisabled, "provider:pc_github_main",
		).Scan(&n); err != nil {
			t.Fatalf("count disable audit rows: %v", err)
		}
		return n
	}
	activeMappings := func() int {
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
		t.Fatalf("enabled boot: %v", err)
	}
	if status("pc_github_main") != "active" || disableAuditRows() != 0 {
		t.Fatal("enabled boot must leave pc_github_main active with no disable audit")
	}

	writeDoc(liveDisableFile(secretPath))
	summary, err := reconciler.ReconcileFromEnv(ctx, getenv)
	if err != nil {
		t.Fatalf("disable boot: %v", err)
	}
	if summary.Disabled != 1 || summary.Unchanged != 1 || summary.Created != 0 || summary.Updated != 0 || summary.Skipped != 0 {
		t.Fatalf("disable summary = %+v, want disabled=1 unchanged=1", summary)
	}
	if got := status("pc_github_main"); got != "draft" {
		t.Fatalf("pc_github_main status = %q, want draft", got)
	}
	if got := status("pc_okta_oidc"); got != "active" {
		t.Fatalf("sibling status = %q, want active", got)
	}
	if got := disableAuditRows(); got != 1 {
		t.Fatalf("disable audit rows = %d, want 1", got)
	}

	var updatedBefore time.Time
	if err := database.QueryRowContext(ctx,
		"SELECT updated_at FROM identity_provider_configs WHERE provider_config_id = 'pc_github_main'",
	).Scan(&updatedBefore); err != nil {
		t.Fatalf("read updated_at: %v", err)
	}
	summary, err = reconciler.ReconcileFromEnv(ctx, getenv)
	if err != nil {
		t.Fatalf("second disable boot: %v", err)
	}
	if summary.Disabled != 0 || summary.Skipped != 1 || summary.Unchanged != 1 {
		t.Fatalf("second disable summary = %+v, want skipped=1 unchanged=1", summary)
	}
	var updatedAfter time.Time
	if err := database.QueryRowContext(ctx,
		"SELECT updated_at FROM identity_provider_configs WHERE provider_config_id = 'pc_github_main'",
	).Scan(&updatedAfter); err != nil {
		t.Fatalf("re-read updated_at: %v", err)
	}
	if !updatedAfter.Equal(updatedBefore) {
		t.Fatalf("repeat disable boot rewrote the row: updated_at %v -> %v", updatedBefore, updatedAfter)
	}
	if got := disableAuditRows(); got != 1 {
		t.Fatalf("disable audit rows after repeat boot = %d, want still 1", got)
	}
	if got := activeMappings(); got != 1 {
		t.Fatalf("active mappings while disabled = %d, want 1 (disable never touches mappings)", got)
	}

	writeDoc(liveGitHubFile(secretPath, "GitHub"))
	summary, err = reconciler.ReconcileFromEnv(ctx, getenv)
	if err != nil {
		t.Fatalf("re-enable boot: %v", err)
	}
	if summary.Updated != 1 || summary.Unchanged != 1 || summary.Created != 0 || summary.Disabled != 0 || summary.MappingsCreated != 0 {
		t.Fatalf("re-enable summary = %+v, want updated=1 unchanged=1", summary)
	}
	detail, found, err := store.GetProviderConfigDetail(ctx, "pc_github_main", "default")
	if err != nil || !found || detail.Status != "active" {
		t.Fatalf("detail after re-enable = %+v, %v, %v, want active", detail, found, err)
	}
	if got := activeMappings(); got != 1 {
		t.Fatalf("active mappings after re-enable = %d, want 1", got)
	}
	if got := disableAuditRows(); got != 1 {
		t.Fatalf("disable audit rows after re-enable = %d, want still 1", got)
	}
}

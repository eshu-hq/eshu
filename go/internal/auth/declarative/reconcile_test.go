// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// githubFileBody returns a one-provider GitHub declarative document whose
// secret lives in secretPath.
func githubFileBody(secretPath string) string {
	return `{
  "providers": [
    {
      "provider_config_id": "pc_github_main",
      "provider_kind": "github",
      "display_label": "GitHub",
      "brand_preset": "github",
      "client_id": "Iv1.example",
      "client_secret_file": ` + quoteJSON(secretPath) + `,
      "allowed_orgs": ["example-org"],
      "group_role_mappings": [
        {"external_group": "example-org/platform", "role_id": "admin"}
      ]
    }
  ]
}`
}

// quoteJSON wraps a path in JSON double quotes (test paths carry no quotes).
func quoteJSON(s string) string { return "\"" + s + "\"" }

// TestReconcileFromEnvUnsetIsNoOp proves the local-user fallback: with the
// env var unset the reconciler touches nothing and needs no keyring.
func TestReconcileFromEnvUnsetIsNoOp(t *testing.T) {
	store := newFakeStore()
	r := testReconciler(store, nil, nil)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(nil))
	if err != nil {
		t.Fatalf("ReconcileFromEnv: %v", err)
	}
	if summary != (Summary{}) {
		t.Fatalf("summary = %+v, want zero", summary)
	}
	if store.creates != 0 || store.mapAdds != 0 {
		t.Fatalf("store writes happened on no-op: creates=%d mapAdds=%d", store.creates, store.mapAdds)
	}
}

// TestReconcileEmptyFileNeedsNoKeyring proves a configured file with zero
// enabled providers is a clean no-op that never requires a DEK.
func TestReconcileEmptyFileNeedsNoKeyring(t *testing.T) {
	path := writeTempFile(t, "providers.json", `{"providers": []}`)
	store := newFakeStore()
	r := testReconciler(store, nil, nil)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if err != nil {
		t.Fatalf("ReconcileFromEnv: %v", err)
	}
	if summary != (Summary{}) {
		t.Fatalf("summary = %+v, want zero", summary)
	}
}

// TestReconcileCreatesEnablesAndMaps is the happy path: a GitHub provider is
// created active with branding and one team mapping, audited once, and a
// second identical run is a no-op.
func TestReconcileCreatesEnablesAndMaps(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret\n")
	path := writeTempFile(t, "providers.json", githubFileBody(secretPath))
	store := newFakeStore()
	audit := &fakeAudit{}
	r := testReconciler(store, testKeyring(t), audit)
	getenv := envGet(map[string]string{FileEnv: path})

	summary, err := r.ReconcileFromEnv(context.Background(), getenv)
	if err != nil {
		t.Fatalf("ReconcileFromEnv: %v", err)
	}
	if summary.Created != 1 || summary.Updated != 0 || summary.Unchanged != 0 {
		t.Fatalf("summary = %+v, want one create", summary)
	}
	if summary.MappingsCreated != 1 {
		t.Fatalf("MappingsCreated = %d, want 1", summary.MappingsCreated)
	}
	detail := store.details[key("default", "pc_github_main")]
	if detail.Status != "active" || detail.ProviderKind != "external_github" {
		t.Fatalf("detail = %+v, want active external_github", detail)
	}
	if detail.DisplayLabel != "GitHub" || detail.BrandPreset != "github" {
		t.Fatalf("branding = %q/%q", detail.DisplayLabel, detail.BrandPreset)
	}
	if len(audit.events) != 2 || audit.events[0].Type != governanceaudit.EventTypeIDPConfigChange {
		t.Fatalf("audit events = %+v, want provider + mapping idp_config_change events", audit.events)
	}
	if audit.events[0].ReasonCode != ReasonProviderCreated {
		t.Fatalf("reason = %q, want %q", audit.events[0].ReasonCode, ReasonProviderCreated)
	}
	if audit.events[1].ReasonCode != ReasonMappingCreated {
		t.Fatalf("mapping reason = %q, want %q", audit.events[1].ReasonCode, ReasonMappingCreated)
	}

	summary, err = r.ReconcileFromEnv(context.Background(), getenv)
	if err != nil {
		t.Fatalf("second ReconcileFromEnv: %v", err)
	}
	if summary.Unchanged != 1 || summary.Created != 0 || summary.Updated != 0 {
		t.Fatalf("second summary = %+v, want one unchanged", summary)
	}
	if store.creates != 1 || store.updates != 0 || store.enables != 1 {
		t.Fatalf("second run wrote: creates=%d updates=%d enables=%d", store.creates, store.updates, store.enables)
	}
	if store.mapCreateCalls != 1 || store.mapDels != 0 || store.brandingWrites != 0 {
		t.Fatalf("second run must issue zero mapping/branding writes: mapCalls=%d mapDels=%d branding=%d",
			store.mapCreateCalls, store.mapDels, store.brandingWrites)
	}
	if len(audit.events) != 2 {
		t.Fatalf("unchanged run must not audit again: %d events", len(audit.events))
	}
}

// TestReconcileSecretRotationCreatesNewRevision proves rotating the secret
// file converges through update + enable with a fresh deterministic
// revision.
func TestReconcileSecretRotationCreatesNewRevision(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret-v1")
	path := writeTempFile(t, "providers.json", githubFileBody(secretPath))
	store := newFakeStore()
	r := testReconciler(store, testKeyring(t), nil)
	getenv := envGet(map[string]string{FileEnv: path})

	if _, err := r.ReconcileFromEnv(context.Background(), getenv); err != nil {
		t.Fatalf("first run: %v", err)
	}
	firstRevision := store.details[key("default", "pc_github_main")].ActiveRevisionID

	if err := os.WriteFile(secretPath, []byte("gh-secret-v2"), 0o600); err != nil {
		t.Fatalf("rotate secret: %v", err)
	}
	summary, err := r.ReconcileFromEnv(context.Background(), getenv)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if summary.Updated != 1 {
		t.Fatalf("summary = %+v, want one update", summary)
	}
	detail := store.details[key("default", "pc_github_main")]
	if detail.ActiveRevisionID == firstRevision {
		t.Fatal("secret rotation must activate a new revision")
	}
	if detail.Status != "active" {
		t.Fatalf("status = %q, want active after rotation", detail.Status)
	}
}

// TestReconcileRevertsToKnownRevision proves flipping the secret back
// reactivates the earlier deterministic revision instead of inserting a
// duplicate revision row.
func TestReconcileRevertsToKnownRevision(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret-v1")
	path := writeTempFile(t, "providers.json", githubFileBody(secretPath))
	store := newFakeStore()
	r := testReconciler(store, testKeyring(t), nil)
	getenv := envGet(map[string]string{FileEnv: path})

	if _, err := r.ReconcileFromEnv(context.Background(), getenv); err != nil {
		t.Fatalf("v1 run: %v", err)
	}
	v1Revision := store.details[key("default", "pc_github_main")].ActiveRevisionID
	if err := os.WriteFile(secretPath, []byte("gh-secret-v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReconcileFromEnv(context.Background(), getenv); err != nil {
		t.Fatalf("v2 run: %v", err)
	}
	if err := os.WriteFile(secretPath, []byte("gh-secret-v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	summary, err := r.ReconcileFromEnv(context.Background(), getenv)
	if err != nil {
		t.Fatalf("back-to-v1 run: %v", err)
	}
	if summary.Updated != 1 || store.reverts != 1 || store.updates != 1 {
		t.Fatalf("summary=%+v reverts=%d updates=%d, want revert path only", summary, store.reverts, store.updates)
	}
	if got := store.details[key("default", "pc_github_main")].ActiveRevisionID; got != v1Revision {
		t.Fatalf("active revision = %q, want original %q", got, v1Revision)
	}
}

// TestReconcileRequiresKeyringForEnabledProviders pins the fail-closed DEK
// gate and its wrapped sentinel.
func TestReconcileRequiresKeyringForEnabledProviders(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	path := writeTempFile(t, "providers.json", githubFileBody(secretPath))
	r := testReconciler(newFakeStore(), nil, nil)

	_, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if !errors.Is(err, ErrKeyringRequired) {
		t.Fatalf("error = %v, want ErrKeyringRequired", err)
	}
	if !errors.Is(err, secretcrypto.ErrKeyNotConfigured) {
		t.Fatalf("error = %v, want wrapped ErrKeyNotConfigured", err)
	}
}

// TestReconcileKindConflictFailsClosed proves an existing row of a
// different kind under the same id is never repurposed.
func TestReconcileKindConflictFailsClosed(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	path := writeTempFile(t, "providers.json", githubFileBody(secretPath))
	store := newFakeStore()
	store.details[key("default", "pc_github_main")] = pgstatus.ProviderConfigDetail{
		ProviderConfigID: "pc_github_main",
		TenantID:         "default",
		ProviderKind:     "external_oidc",
		Status:           "active",
		ActiveRevisionID: "rev_other",
	}
	r := testReconciler(store, testKeyring(t), nil)

	_, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if !errors.Is(err, ErrProviderKindConflict) {
		t.Fatalf("error = %v, want ErrProviderKindConflict", err)
	}
	if store.updates != 0 || store.creates != 0 {
		t.Fatal("kind conflict must not write")
	}
}

// TestReconcileUnknownRoleFailsClosed proves a mapping to a role the seeded
// catalog does not know fails startup with the role named.
func TestReconcileUnknownRoleFailsClosed(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	body := `{"providers": [{
      "provider_config_id": "pc_github_main",
      "provider_kind": "github",
      "client_id": "Iv1.example",
      "client_secret_file": ` + quoteJSON(secretPath) + `,
      "allowed_orgs": ["example-org"],
      "group_role_mappings": [{"external_group": "example-org/platform", "role_id": "nope"}]
    }]}`
	path := writeTempFile(t, "providers.json", body)
	r := testReconciler(newFakeStore(), testKeyring(t), nil)

	_, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if !errors.Is(err, ErrUnknownRole) {
		t.Fatalf("error = %v, want ErrUnknownRole", err)
	}
}

// TestReconcileDeletesStaleMappings proves mappings for a declared provider
// that leave the file are tombstoned, while another provider's mappings are
// untouched.
func TestReconcileDeletesStaleMappings(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	store := newFakeStore()
	staleRef := mappingRef("pc_github_main", "default", "default", "viewer", identityHash("example-org/old-team"))
	otherRef := mappingRef("pc_other", "default", "default", "viewer", identityHash("example-org/platform"))
	store.mappings = []pgstatus.AdminIdPGroupMappingListItem{
		{MappingRef: staleRef, ProviderConfigID: "pc_github_main", RoleID: "viewer", Status: "active", TenantID: "default", WorkspaceID: "default"},
		{MappingRef: otherRef, ProviderConfigID: "pc_other", RoleID: "viewer", Status: "active", TenantID: "default", WorkspaceID: "default"},
	}
	path := writeTempFile(t, "providers.json", githubFileBody(secretPath))
	r := testReconciler(store, testKeyring(t), nil)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if err != nil {
		t.Fatalf("ReconcileFromEnv: %v", err)
	}
	if summary.MappingsDeleted != 1 {
		t.Fatalf("MappingsDeleted = %d, want 1", summary.MappingsDeleted)
	}
	if len(store.mappings) != 2 {
		t.Fatalf("mappings left = %d, want desired + other provider", len(store.mappings))
	}
	for _, m := range store.mappings {
		if m.MappingRef == staleRef {
			t.Fatal("stale mapping survived")
		}
	}
}

// TestReconcileSkipsDisabledProvider proves enabled=false entries are
// counted as skipped and never written.
func TestReconcileSkipsDisabledProvider(t *testing.T) {
	body := `{"providers": [{
      "provider_config_id": "pc_off",
      "provider_kind": "github",
      "enabled": false,
      "client_id": "Iv1.example",
      "client_secret_file": "/run/secrets/unused",
      "allowed_orgs": ["example-org"]
    }]}`
	path := writeTempFile(t, "providers.json", body)
	store := newFakeStore()
	r := testReconciler(store, nil, nil)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if err != nil {
		t.Fatalf("ReconcileFromEnv: %v", err)
	}
	if summary.Skipped != 1 || store.creates != 0 {
		t.Fatalf("summary = %+v creates=%d, want skipped only", summary, store.creates)
	}
}

// TestReconcileActivatesDraftConvergedProvider proves a provider already at
// the desired revision but left in draft is enabled, not rewritten.
func TestReconcileActivatesDraftConvergedProvider(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	path := writeTempFile(t, "providers.json", githubFileBody(secretPath))
	store := newFakeStore()
	r := testReconciler(store, testKeyring(t), nil)
	getenv := envGet(map[string]string{FileEnv: path})

	if _, err := r.ReconcileFromEnv(context.Background(), getenv); err != nil {
		t.Fatalf("first run: %v", err)
	}
	k := key("default", "pc_github_main")
	d := store.details[k]
	d.Status = "draft"
	store.details[k] = d

	summary, err := r.ReconcileFromEnv(context.Background(), getenv)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if summary.Updated != 1 || store.updates != 0 {
		t.Fatalf("summary=%+v updates=%d, want enable-only update", summary, store.updates)
	}
	if store.details[k].Status != "active" {
		t.Fatal("provider must be active after draft convergence")
	}
}

// TestReconcileStoreErrorIsWrapped proves store failures propagate with %w
// so callers can classify them.
func TestReconcileStoreErrorIsWrapped(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	path := writeTempFile(t, "providers.json", githubFileBody(secretPath))
	store := newFakeStore()
	store.failNext = errBoom
	r := testReconciler(store, testKeyring(t), nil)

	_, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if !errors.Is(err, errBoom) {
		t.Fatalf("error = %v, want wrapped errBoom", err)
	}
}

// TestReconcileMissingDeclarativeFileFailsClosed proves a configured but
// missing file is an operator error, never a silent local-mode fallback.
func TestReconcileMissingDeclarativeFileFailsClosed(t *testing.T) {
	r := testReconciler(newFakeStore(), nil, nil)
	_, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{
		FileEnv: "/definitely/absent/providers.json",
	}))
	if !errors.Is(err, ErrFileUnreadable) {
		t.Fatalf("error = %v, want ErrFileUnreadable", err)
	}
}

// TestReconcileNilStoreFailsClosed proves a miswired reconciler errors
// instead of panicking.
func TestReconcileNilStoreFailsClosed(t *testing.T) {
	path := writeTempFile(t, "providers.json", `{"providers": []}`)
	r := testReconciler(nil, nil, nil)
	_, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if !errors.Is(err, ErrStoreRequired) {
		t.Fatalf("error = %v, want ErrStoreRequired", err)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"context"
	"errors"
	"os"
	"testing"
)

// githubFileBodyLabel is githubFileBody with a caller-chosen display label.
func githubFileBodyLabel(secretPath, label string) string {
	return `{
  "providers": [
    {
      "provider_config_id": "pc_github_main",
      "provider_kind": "github",
      "display_label": ` + quoteJSON(label) + `,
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

// TestReconcileBrandingFlipABAAndDriftConverge proves the branding A -> B
// -> A flip and an out-of-band Admin UI branding edit both converge back
// to the declared label, even though RevertProviderConfig never writes
// branding (the fake mirrors that store contract).
func TestReconcileBrandingFlipABAAndDriftConverge(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	path := writeTempFile(t, "providers.json", githubFileBodyLabel(secretPath, "Label A"))
	store := newFakeStore()
	r := testReconciler(store, testKeyring(t), nil)
	getenv := envGet(map[string]string{FileEnv: path})
	k := key("default", "pc_github_main")

	if _, err := r.ReconcileFromEnv(context.Background(), getenv); err != nil {
		t.Fatalf("A run: %v", err)
	}
	if got := store.details[k].DisplayLabel; got != "Label A" {
		t.Fatalf("label = %q, want Label A", got)
	}

	if err := os.WriteFile(path, []byte(githubFileBodyLabel(secretPath, "Label B")), 0o600); err != nil {
		t.Fatal(err)
	}
	summary, err := r.ReconcileFromEnv(context.Background(), getenv)
	if err != nil {
		t.Fatalf("B run: %v", err)
	}
	if summary.Updated != 1 || store.details[k].DisplayLabel != "Label B" {
		t.Fatalf("B summary=%+v label=%q, want updated to Label B", summary, store.details[k].DisplayLabel)
	}
	if store.updates != 0 || store.reverts != 0 {
		t.Fatalf("branding-only flip must not create/revert revisions: updates=%d reverts=%d", store.updates, store.reverts)
	}

	if err := os.WriteFile(path, []byte(githubFileBodyLabel(secretPath, "Label A")), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReconcileFromEnv(context.Background(), getenv); err != nil {
		t.Fatalf("back-to-A run: %v", err)
	}
	if got := store.details[k].DisplayLabel; got != "Label A" {
		t.Fatalf("label after A->B->A = %q, want Label A", got)
	}

	// Out-of-band Admin UI edit, then a restart with the same file.
	d := store.details[k]
	d.DisplayLabel = "Admin UI Label"
	store.details[k] = d
	summary, err = r.ReconcileFromEnv(context.Background(), getenv)
	if err != nil {
		t.Fatalf("drift run: %v", err)
	}
	if summary.Updated != 1 || store.details[k].DisplayLabel != "Label A" {
		t.Fatalf("drift summary=%+v label=%q, want converged back to Label A", summary, store.details[k].DisplayLabel)
	}
	if store.ensures == 0 {
		t.Fatal("reconciler must ensure the tenant slot before provider writes")
	}
}

// TestReconcileMappingOnlyChangeAuditsMappings proves a mappings-only file
// edit against an unchanged provider revision still emits mapping audit
// events and issues no provider writes.
func TestReconcileMappingOnlyChangeAuditsMappings(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	path := writeTempFile(t, "providers.json", githubFileBody(secretPath))
	store := newFakeStore()
	audit := &fakeAudit{}
	r := testReconciler(store, testKeyring(t), audit)
	getenv := envGet(map[string]string{FileEnv: path})

	if _, err := r.ReconcileFromEnv(context.Background(), getenv); err != nil {
		t.Fatalf("first run: %v", err)
	}
	audit.events = nil

	body := `{"providers": [{
      "provider_config_id": "pc_github_main",
      "provider_kind": "github",
      "display_label": "GitHub",
      "brand_preset": "github",
      "client_id": "Iv1.example",
      "client_secret_file": ` + quoteJSON(secretPath) + `,
      "allowed_orgs": ["example-org"],
      "group_role_mappings": [{"external_group": "example-org/viewers", "role_id": "viewer"}]
    }]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	summary, err := r.ReconcileFromEnv(context.Background(), getenv)
	if err != nil {
		t.Fatalf("mapping-change run: %v", err)
	}
	if summary.Unchanged != 1 || summary.MappingsCreated != 1 || summary.MappingsDeleted != 1 {
		t.Fatalf("summary = %+v, want unchanged provider, 1 mapping created, 1 deleted", summary)
	}
	reasons := map[string]bool{}
	for _, e := range audit.events {
		reasons[e.ReasonCode] = true
	}
	if !reasons[ReasonMappingCreated] || !reasons[ReasonMappingRevoked] {
		t.Fatalf("audit reasons = %v, want mapping created + revoked", reasons)
	}
	if reasons[ReasonProviderCreated] || reasons[ReasonProviderUpdated] {
		t.Fatalf("provider was unchanged; no provider audit event expected: %v", reasons)
	}
}

// TestReconcileValidatesAllEntriesBeforeWriting proves an invalid later
// entry leaves zero providers written.
func TestReconcileValidatesAllEntriesBeforeWriting(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	body := `{"providers": [
    {
      "provider_config_id": "pc_good",
      "provider_kind": "github",
      "client_id": "Iv1.example",
      "client_secret_file": ` + quoteJSON(secretPath) + `,
      "allowed_orgs": ["example-org"]
    },
    {
      "provider_config_id": "pc_bad",
      "provider_kind": "github",
      "client_id": "Iv1.other",
      "client_secret_file": ` + quoteJSON(secretPath) + `,
      "allowed_orgs": ["example-org"],
      "group_role_mappings": [{"external_group": "not-a-handle", "role_id": "admin"}]
    }
  ]}`
	path := writeTempFile(t, "providers.json", body)
	store := newFakeStore()
	r := testReconciler(store, testKeyring(t), nil)

	_, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if !errors.Is(err, ErrInvalidProvider) {
		t.Fatalf("error = %v, want ErrInvalidProvider", err)
	}
	if store.creates != 0 || store.ensures != 0 {
		t.Fatalf("invalid file must write nothing: creates=%d ensures=%d", store.creates, store.ensures)
	}
}

// TestReconcileRevertPathRepairsBranding proves a combined flip
// (secret v1, Label A) -> (secret v2, Label B) -> (secret v1, Label A)
// reverts to the v1 revision AND repairs stored branding back to Label A.
func TestReconcileRevertPathRepairsBranding(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret-v1")
	path := writeTempFile(t, "providers.json", githubFileBodyLabel(secretPath, "Label A"))
	store := newFakeStore()
	audit := &fakeAudit{}
	r := testReconciler(store, testKeyring(t), audit)
	getenv := envGet(map[string]string{FileEnv: path})
	k := key("default", "pc_github_main")

	if _, err := r.ReconcileFromEnv(context.Background(), getenv); err != nil {
		t.Fatalf("step 1 reconcile: %v", err)
	}
	if err := os.WriteFile(secretPath, []byte("gh-secret-v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(githubFileBodyLabel(secretPath, "Label B")), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReconcileFromEnv(context.Background(), getenv); err != nil {
		t.Fatalf("step 2 reconcile: %v", err)
	}
	if err := os.WriteFile(secretPath, []byte("gh-secret-v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(githubFileBodyLabel(secretPath, "Label A")), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReconcileFromEnv(context.Background(), getenv); err != nil {
		t.Fatalf("step 3 revert reconcile: %v", err)
	}
	if store.reverts != 1 {
		t.Fatalf("reverts = %d, want 1", store.reverts)
	}
	if got := store.details[k].DisplayLabel; got != "Label A" {
		t.Fatalf("branding after revert = %q, want Label A", got)
	}
}

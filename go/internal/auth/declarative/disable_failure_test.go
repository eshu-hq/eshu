// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"context"
	"errors"
	"strings"
	"testing"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestReconcileDisableErrorsAreWrapped proves store failures on either the
// read or the write surface fail startup with the cause kept for errors.Is
// and never count or audit a disable that did not happen.
func TestReconcileDisableErrorsAreWrapped(t *testing.T) {
	tests := []struct {
		name   string
		inject func(*fakeStore)
	}{
		{"read", func(s *fakeStore) { s.failNext = errBoom }},
		{"write", func(s *fakeStore) { s.failDisable = errBoom }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newFakeStore()
			audit := &fakeAudit{}
			store.details[key("default", "pc_github_main")] = pgstatus.ProviderConfigDetail{
				ProviderConfigID: "pc_github_main", TenantID: "default",
				ProviderKind: kindGitHub, Status: "active", ActiveRevisionID: "rev_live",
			}
			tt.inject(store)
			path := writeTempFile(t, "disabled.json", disabledGitHubBody)
			r := testReconciler(store, nil, audit)

			summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
			if !errors.Is(err, errBoom) {
				t.Fatalf("err = %v, want it to wrap errBoom", err)
			}
			if !strings.Contains(err.Error(), `provider "pc_github_main"`) {
				t.Fatalf("err = %q, want the provider named", err)
			}
			if summary.Disabled != 0 || summary.Skipped != 0 {
				t.Fatalf("summary = %+v, a failed disable must not be counted", summary)
			}
			if len(audit.events) != 0 {
				t.Fatalf("a failed disable emitted audit events: %v", reasonCodes(audit))
			}
		})
	}
}

// TestReconcileDisableVanishedRowIsSkipped proves a row tombstoned between
// the read and the write counts as skipped: the desired end state holds.
func TestReconcileDisableVanishedRowIsSkipped(t *testing.T) {
	store := newFakeStore()
	store.details[key("default", "pc_github_main")] = pgstatus.ProviderConfigDetail{
		ProviderConfigID: "pc_github_main", TenantID: "default",
		ProviderKind: kindGitHub, Status: "active", ActiveRevisionID: "rev_live",
	}
	store.disableVanishes = true
	audit := &fakeAudit{}
	path := writeTempFile(t, "disabled.json", disabledGitHubBody)
	r, buf := capturingReconciler(store, audit)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if err != nil {
		t.Fatalf("ReconcileFromEnv: %v", err)
	}
	if summary != (Summary{Skipped: 1}) {
		t.Fatalf("summary = %+v, want skipped only", summary)
	}
	if len(audit.events) != 0 {
		t.Fatalf("vanished row emitted audit events: %v", reasonCodes(audit))
	}
	skips := logsWithEvent(t, buf, "auth.declarative.disable_skipped")
	if len(skips) != 1 || skips[0]["reason"] != "not_found" {
		t.Fatalf("disable_skipped logs = %v, want one not_found", skips)
	}
}

// TestReconcileDisableAuditFailureDoesNotFailStartup proves the kill switch
// has already taken effect when the audit append fails, so startup goes on
// and the failure is logged.
func TestReconcileDisableAuditFailureDoesNotFailStartup(t *testing.T) {
	store := newFakeStore()
	seedActiveGitHub(t, store, &fakeAudit{})
	audit := &fakeAudit{err: errBoom}
	path := writeTempFile(t, "disabled.json", disabledGitHubBody)
	r, buf := capturingReconciler(store, audit)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if err != nil || summary.Disabled != 1 {
		t.Fatalf("summary = %+v, err = %v, want one disabled and no error", summary, err)
	}
	if len(logsWithEvent(t, buf, "auth.declarative.audit_failed")) != 1 {
		t.Fatal("audit failure must be logged once")
	}
}

// TestReconcileDisableRunsBeforeEnabledEntries proves a disable lands even
// when an enabled sibling later fails closed (bad secret file, missing DEK):
// a broken entry must not keep a compromised provider active.
func TestReconcileDisableRunsBeforeEnabledEntries(t *testing.T) {
	enabledBroken := `{"provider_config_id": "pc_other", "provider_kind": "github", "client_id": "Iv1.other",
		"client_secret_file": "/nonexistent/secret", "allowed_orgs": ["example-org"]}`
	disabled := `{"provider_config_id": "pc_github_main", "provider_kind": "github", "enabled": false}`

	tests := []struct {
		name    string
		body    string
		keyring bool
		wantErr error
	}{
		{"unreadable secret file", `{"providers": [` + enabledBroken + `,` + disabled + `]}`, true, ErrSecretFileUnreadable},
		{"no keyring with enabled sibling", `{"providers": [` + enabledBroken + `,` + disabled + `]}`, false, ErrKeyringRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newFakeStore()
			store.details[key("default", "pc_github_main")] = pgstatus.ProviderConfigDetail{
				ProviderConfigID: "pc_github_main", TenantID: "default",
				ProviderKind: kindGitHub, Status: "active", ActiveRevisionID: "rev_live",
			}
			path := writeTempFile(t, "mixed.json", tt.body)
			r := testReconciler(store, nil, nil)
			if tt.keyring {
				r.Keyring = testKeyring(t)
			}

			summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if summary.Disabled != 1 {
				t.Fatalf("summary = %+v, want the disable counted before the failure", summary)
			}
			if got := store.details[key("default", "pc_github_main")].Status; got != "draft" {
				t.Fatalf("status = %q, want draft despite the sibling failure", got)
			}
			if store.creates != 0 {
				t.Fatalf("the broken enabled entry wrote %d rows", store.creates)
			}
		})
	}
}

// TestReconcileMixedFileCountsAndLogs proves one file with an enabled and a
// disabled entry reports both in the summary and the completion log line.
func TestReconcileMixedFileCountsAndLogs(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	store := newFakeStore()
	store.details[key("default", "pc_old")] = pgstatus.ProviderConfigDetail{
		ProviderConfigID: "pc_old", TenantID: "default",
		ProviderKind: kindOIDC, Status: "active", ActiveRevisionID: "rev_live",
	}
	body := `{"providers": [
      {"provider_config_id": "pc_old", "provider_kind": "oidc", "enabled": false},
      {"provider_config_id": "pc_missing", "provider_kind": "saml", "enabled": false},
      {"provider_config_id": "pc_github_main", "provider_kind": "github", "client_id": "Iv1.example",
       "client_secret_file": ` + quoteJSON(secretPath) + `, "allowed_orgs": ["example-org"]}
    ]}`
	path := writeTempFile(t, "mixed.json", body)
	r, buf := capturingReconciler(store, nil)
	r.Keyring = testKeyring(t)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if err != nil {
		t.Fatalf("ReconcileFromEnv: %v", err)
	}
	if summary != (Summary{Created: 1, Disabled: 1, Skipped: 1}) {
		t.Fatalf("summary = %+v, want created=1 disabled=1 skipped=1", summary)
	}
	done := logsWithEvent(t, buf, "auth.declarative.complete")
	if len(done) != 1 {
		t.Fatalf("complete logs = %d, want 1", len(done))
	}
	for field, want := range map[string]float64{"created": 1, "disabled": 1, "skipped": 1, "updated": 0, "unchanged": 0} {
		if done[0][field] != want {
			t.Fatalf("complete log %s = %v, want %v (%v)", field, done[0][field], want, done[0])
		}
	}
}

// TestReconcileAllDisabledLogsDisabledCount proves the no-enabled-providers
// early return reports the disabled and skipped counts too.
func TestReconcileAllDisabledLogsDisabledCount(t *testing.T) {
	store := newFakeStore()
	store.details[key("default", "pc_github_main")] = pgstatus.ProviderConfigDetail{
		ProviderConfigID: "pc_github_main", TenantID: "default",
		ProviderKind: kindGitHub, Status: "active", ActiveRevisionID: "rev_live",
	}
	body := `{"providers": [
      {"provider_config_id": "pc_github_main", "provider_kind": "github", "enabled": false},
      {"provider_config_id": "pc_none", "provider_kind": "oidc", "enabled": false}
    ]}`
	path := writeTempFile(t, "disabled.json", body)
	r, buf := capturingReconciler(store, nil)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if err != nil || summary != (Summary{Disabled: 1, Skipped: 1}) {
		t.Fatalf("summary = %+v, err = %v, want disabled=1 skipped=1", summary, err)
	}
	logs := logsWithEvent(t, buf, "auth.declarative.skipped")
	if len(logs) != 1 || logs[0]["disabled"] != float64(1) || logs[0]["skipped"] != float64(1) {
		t.Fatalf("skipped logs = %v, want one with disabled=1 skipped=1", logs)
	}
}

// TestFileDisabledProvidersKeepsFileOrder pins the partition helper: it is
// the exact complement of EnabledProviders, in file order.
func TestFileDisabledProvidersKeepsFileOrder(t *testing.T) {
	off := false
	on := true
	file := File{Providers: []Provider{
		{ProviderConfigID: "a", Enabled: &off},
		{ProviderConfigID: "b"},
		{ProviderConfigID: "c", Enabled: &on},
		{ProviderConfigID: "d", Enabled: &off},
	}}
	disabled := file.DisabledProviders()
	if len(disabled) != 2 || disabled[0].ProviderConfigID != "a" || disabled[1].ProviderConfigID != "d" {
		t.Fatalf("DisabledProviders = %+v, want a then d", disabled)
	}
	if enabled := file.EnabledProviders(); len(enabled) != 2 || enabled[0].ProviderConfigID != "b" || enabled[1].ProviderConfigID != "c" {
		t.Fatalf("EnabledProviders = %+v, want b then c", enabled)
	}
}

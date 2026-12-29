// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// fixedNow is the clock testReconciler stamps on every write.
var fixedNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// disabledGitHubBody is the incident kill-switch shape: the entry names only
// identity and enabled=false, with no client_id, secret file, or orgs.
const disabledGitHubBody = `{"providers": [{"provider_config_id": "pc_github_main", "provider_kind": "github", "enabled": false}]}`

// capturingReconciler returns a testReconciler whose structured logs land in
// the returned buffer as JSON lines.
func capturingReconciler(store Store, audit AuditAppender) (*Reconciler, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	r := testReconciler(store, nil, audit)
	r.Logger = slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return r, buf
}

// logLines decodes every JSON log line the buffer holds.
func logLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

// logsWithEvent returns the log lines whose "event" attribute equals event.
func logsWithEvent(t *testing.T, buf *bytes.Buffer, event string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, rec := range logLines(t, buf) {
		if rec["event"] == event {
			out = append(out, rec)
		}
	}
	return out
}

// reasonCodes lists the audit reason codes in append order.
func reasonCodes(a *fakeAudit) []string {
	codes := make([]string, 0, len(a.events))
	for _, ev := range a.events {
		codes = append(codes, ev.ReasonCode)
	}
	return codes
}

// seedActiveGitHub reconciles the enabled GitHub document so the store holds
// an active pc_github_main row, then clears the audit record and call
// counters' influence by returning the post-seed baseline.
func seedActiveGitHub(t *testing.T, store *fakeStore, audit *fakeAudit) string {
	t.Helper()
	secretPath := writeTempFile(t, "github_secret", "gh-secret")
	path := writeTempFile(t, "enabled.json", githubFileBody(secretPath))
	r := testReconciler(store, testKeyring(t), audit)
	if _, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path})); err != nil {
		t.Fatalf("seed reconcile: %v", err)
	}
	if got := store.details[key("default", "pc_github_main")].Status; got != "active" {
		t.Fatalf("seed status = %q, want active", got)
	}
	return secretPath
}

// TestReconcileDisablesActiveProvider proves enabled=false turns an active
// row off, counts it, audits it once, and logs it with ids only.
func TestReconcileDisablesActiveProvider(t *testing.T) {
	store := newFakeStore()
	audit := &fakeAudit{}
	seedActiveGitHub(t, store, audit)
	seedEvents := len(audit.events)
	path := writeTempFile(t, "disabled.json", disabledGitHubBody)
	r, buf := capturingReconciler(store, audit)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if err != nil {
		t.Fatalf("ReconcileFromEnv: %v", err)
	}
	if summary != (Summary{Disabled: 1}) {
		t.Fatalf("summary = %+v, want exactly one disabled", summary)
	}
	if got := store.details[key("default", "pc_github_main")].Status; got != "draft" {
		t.Fatalf("status = %q, want draft after disable", got)
	}
	if store.disables != 1 || len(store.disableReqs) != 1 {
		t.Fatalf("disables = %d reqs = %d, want exactly one write", store.disables, len(store.disableReqs))
	}
	want := pgstatus.ProviderConfigDisable{ProviderConfigID: "pc_github_main", TenantID: "default", Now: fixedNow}
	if store.disableReqs[0] != want {
		t.Fatalf("disable request = %+v, want %+v", store.disableReqs[0], want)
	}
	if store.creates != 1 || store.updates != 0 || store.enables != 1 {
		t.Fatalf("disable must not write revisions: creates=%d updates=%d enables=%d", store.creates, store.updates, store.enables)
	}

	added := audit.events[seedEvents:]
	if len(added) != 1 {
		t.Fatalf("disable audit events = %d, want 1: %v", len(added), reasonCodes(audit))
	}
	ev := added[0]
	if ev.ReasonCode != ReasonProviderDisabled ||
		ev.Type != governanceaudit.EventTypeIDPConfigChange ||
		ev.ActorClass != governanceaudit.ActorClassSystem ||
		ev.ScopeClass != governanceaudit.ScopeClassAdmin ||
		ev.Decision != governanceaudit.DecisionAllowed ||
		ev.CorrelationID != "provider:pc_github_main" ||
		ev.TenantID != "default" || ev.WorkspaceID != "default" ||
		!ev.OccurredAt.Equal(fixedNow) {
		t.Fatalf("disable audit event = %+v", ev)
	}

	disabledLogs := logsWithEvent(t, buf, "auth.declarative.provider_disabled")
	if len(disabledLogs) != 1 {
		t.Fatalf("provider_disabled logs = %d, want 1", len(disabledLogs))
	}
	if disabledLogs[0]["provider_config_id"] != "pc_github_main" || disabledLogs[0]["tenant_id"] != "default" {
		t.Fatalf("provider_disabled log = %v", disabledLogs[0])
	}
	if len(logsWithEvent(t, buf, "auth.declarative.disable_skipped")) != 0 {
		t.Fatal("an applied disable must not also log a skip")
	}
}

// TestReconcileDisableNoOps proves a missing row and a row that is already
// not active both leave the store and the audit trail untouched, and say why.
func TestReconcileDisableNoOps(t *testing.T) {
	tests := []struct {
		name       string
		seed       func(*fakeStore)
		wantReason string
	}{
		{
			name:       "missing row",
			seed:       func(*fakeStore) {},
			wantReason: "not_found",
		},
		{
			name: "already draft",
			seed: func(s *fakeStore) {
				s.details[key("default", "pc_github_main")] = pgstatus.ProviderConfigDetail{
					ProviderConfigID: "pc_github_main", TenantID: "default",
					ProviderKind: kindGitHub, Status: "draft", ActiveRevisionID: "rev_x",
				}
			},
			wantReason: "already_inactive",
		},
		{
			name: "unknown status is not active",
			seed: func(s *fakeStore) {
				s.details[key("default", "pc_github_main")] = pgstatus.ProviderConfigDetail{
					ProviderConfigID: "pc_github_main", TenantID: "default",
					ProviderKind: kindGitHub, Status: "retired", ActiveRevisionID: "rev_x",
				}
			},
			wantReason: "already_inactive",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newFakeStore()
			tt.seed(store)
			audit := &fakeAudit{}
			path := writeTempFile(t, "disabled.json", disabledGitHubBody)
			r, buf := capturingReconciler(store, audit)

			summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
			if err != nil {
				t.Fatalf("ReconcileFromEnv: %v", err)
			}
			if summary != (Summary{Skipped: 1}) {
				t.Fatalf("summary = %+v, want exactly one skipped", summary)
			}
			if len(store.disableReqs) != 0 || store.disables != 0 {
				t.Fatalf("no-op wrote: reqs=%d disables=%d", len(store.disableReqs), store.disables)
			}
			if len(audit.events) != 0 {
				t.Fatalf("no-op emitted audit events: %v", reasonCodes(audit))
			}
			skips := logsWithEvent(t, buf, "auth.declarative.disable_skipped")
			if len(skips) != 1 || skips[0]["reason"] != tt.wantReason || skips[0]["provider_config_id"] != "pc_github_main" {
				t.Fatalf("disable_skipped logs = %v, want one with reason %q", skips, tt.wantReason)
			}
			if len(logsWithEvent(t, buf, "auth.declarative.provider_disabled")) != 0 {
				t.Fatal("a no-op must not log provider_disabled")
			}
		})
	}
}

// TestReconcileDisableIsIdempotentAcrossBoots proves a second boot with the
// same enabled=false entry writes and audits nothing more.
func TestReconcileDisableIsIdempotentAcrossBoots(t *testing.T) {
	store := newFakeStore()
	audit := &fakeAudit{}
	seedActiveGitHub(t, store, audit)
	path := writeTempFile(t, "disabled.json", disabledGitHubBody)
	r := testReconciler(store, nil, audit)
	getenv := envGet(map[string]string{FileEnv: path})

	first, err := r.ReconcileFromEnv(context.Background(), getenv)
	if err != nil || first.Disabled != 1 {
		t.Fatalf("first boot = %+v, %v, want one disabled", first, err)
	}
	eventsAfterFirst := len(audit.events)

	second, err := r.ReconcileFromEnv(context.Background(), getenv)
	if err != nil {
		t.Fatalf("second boot: %v", err)
	}
	if second != (Summary{Skipped: 1}) {
		t.Fatalf("second summary = %+v, want skipped only", second)
	}
	if store.disables != 1 || len(store.disableReqs) != 1 {
		t.Fatalf("second boot wrote: disables=%d reqs=%d", store.disables, len(store.disableReqs))
	}
	if len(audit.events) != eventsAfterFirst {
		t.Fatalf("second boot audited: %v", reasonCodes(audit))
	}
}

// TestReconcileDisableThenEnableReactivates proves flipping back to enabled
// re-enables the same revision and re-applies branding and mappings from the
// file.
func TestReconcileDisableThenEnableReactivates(t *testing.T) {
	store := newFakeStore()
	audit := &fakeAudit{}
	secretPath := seedActiveGitHub(t, store, audit)
	disabledPath := writeTempFile(t, "disabled.json", disabledGitHubBody)
	if _, err := testReconciler(store, nil, audit).ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: disabledPath})); err != nil {
		t.Fatalf("disable boot: %v", err)
	}

	reenabled := `{"providers": [{
      "provider_config_id": "pc_github_main",
      "provider_kind": "github",
      "display_label": "GitHub SSO",
      "brand_preset": "github",
      "client_id": "Iv1.example",
      "client_secret_file": ` + quoteJSON(secretPath) + `,
      "allowed_orgs": ["example-org"],
      "group_role_mappings": [
        {"external_group": "example-org/platform", "role_id": "admin"},
        {"external_group": "example-org/sre", "role_id": "viewer"}
      ]
    }]}`
	enabledPath := writeTempFile(t, "reenabled.json", reenabled)
	r := testReconciler(store, testKeyring(t), audit)
	creates, updates := store.creates, store.updates

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: enabledPath}))
	if err != nil {
		t.Fatalf("re-enable boot: %v", err)
	}
	if summary.Updated != 1 || summary.Created != 0 || summary.Disabled != 0 || summary.MappingsCreated != 1 {
		t.Fatalf("summary = %+v, want one enable-only update and one new mapping", summary)
	}
	if store.creates != creates || store.updates != updates {
		t.Fatalf("re-enable rewrote the revision: creates %d->%d updates %d->%d", creates, store.creates, updates, store.updates)
	}
	row := store.details[key("default", "pc_github_main")]
	if row.Status != "active" || row.DisplayLabel != "GitHub SSO" {
		t.Fatalf("row = %+v, want active with the declared label", row)
	}
	active := 0
	for _, m := range store.mappings {
		if m.ProviderConfigID == "pc_github_main" && m.Status == "active" {
			active++
		}
	}
	if active != 2 {
		t.Fatalf("active mappings = %d, want 2", active)
	}
	codes := reasonCodes(audit)
	if got := codes[len(codes)-2:]; got[0] != ReasonProviderUpdated || got[1] != ReasonMappingCreated {
		t.Fatalf("re-enable audit tail = %v, want provider_updated then mapping_created", got)
	}
}

// TestReconcileDisableNeedsNoSecretsOrEndpoint proves the incident kill
// switch works for every kind with no *_file, endpoint, or client fields,
// with secret paths that do not exist, and with no keyring configured.
func TestReconcileDisableNeedsNoSecretsOrEndpoint(t *testing.T) {
	tests := []struct {
		name string
		kind string
		body string
	}{
		{"github", kindGitHub, `{"provider_config_id": "pc_off", "provider_kind": "github", "enabled": false}`},
		{"oidc", kindOIDC, `{"provider_config_id": "pc_off", "provider_kind": "oidc", "enabled": false}`},
		{"saml", kindSAML, `{"provider_config_id": "pc_off", "provider_kind": "saml", "enabled": false}`},
		{"unmounted secret path", kindOIDC, `{"provider_config_id": "pc_off", "provider_kind": "oidc", "enabled": false,
			"client_secret_file": "/run/secrets/removed-after-compromise", "issuer": "http://not-https.example"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newFakeStore()
			store.details[key("default", "pc_off")] = pgstatus.ProviderConfigDetail{
				ProviderConfigID: "pc_off", TenantID: "default",
				ProviderKind: tt.kind, Status: "active", ActiveRevisionID: "rev_live",
			}
			path := writeTempFile(t, "disabled.json", `{"providers": [`+tt.body+`]}`)
			r := testReconciler(store, nil, nil)

			summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
			if err != nil {
				t.Fatalf("ReconcileFromEnv: %v", err)
			}
			if summary != (Summary{Disabled: 1}) {
				t.Fatalf("summary = %+v, want one disabled", summary)
			}
			if got := store.details[key("default", "pc_off")].Status; got != "draft" {
				t.Fatalf("status = %q, want draft", got)
			}
			if store.ensures != 0 {
				t.Fatalf("disable must not create tenant slots, ensures = %d", store.ensures)
			}
		})
	}
}

// TestReconcileDisableIgnoresDeclaredKind proves the kill switch is keyed on
// (tenant, provider_config_id): a stale or mistyped provider_kind must not
// leave an active row standing during an incident.
func TestReconcileDisableIgnoresDeclaredKind(t *testing.T) {
	store := newFakeStore()
	store.details[key("default", "pc_github_main")] = pgstatus.ProviderConfigDetail{
		ProviderConfigID: "pc_github_main", TenantID: "default",
		ProviderKind: kindOIDC, Status: "active", ActiveRevisionID: "rev_live",
	}
	path := writeTempFile(t, "disabled.json", disabledGitHubBody)
	r := testReconciler(store, nil, nil)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if err != nil || summary.Disabled != 1 {
		t.Fatalf("summary = %+v, err = %v, want one disabled", summary, err)
	}
}

// TestReconcileDisableIsTenantScoped proves the lookup and the write use the
// entry's own tenant, never another tenant's row of the same id.
func TestReconcileDisableIsTenantScoped(t *testing.T) {
	store := newFakeStore()
	for _, tenant := range []string{"default", "tenant_b"} {
		store.details[key(tenant, "pc_github_main")] = pgstatus.ProviderConfigDetail{
			ProviderConfigID: "pc_github_main", TenantID: tenant,
			ProviderKind: kindGitHub, Status: "active", ActiveRevisionID: "rev_live",
		}
	}
	body := `{"providers": [{"provider_config_id": "pc_github_main", "provider_kind": "github", "enabled": false, "tenant_id": "tenant_b", "workspace_id": "ws_b"}]}`
	audit := &fakeAudit{}
	path := writeTempFile(t, "disabled.json", body)
	r := testReconciler(store, nil, audit)

	summary, err := r.ReconcileFromEnv(context.Background(), envGet(map[string]string{FileEnv: path}))
	if err != nil || summary.Disabled != 1 {
		t.Fatalf("summary = %+v, err = %v, want one disabled", summary, err)
	}
	if got := store.details[key("tenant_b", "pc_github_main")].Status; got != "draft" {
		t.Fatalf("tenant_b status = %q, want draft", got)
	}
	if got := store.details[key("default", "pc_github_main")].Status; got != "active" {
		t.Fatalf("default status = %q, must stay active", got)
	}
	if len(audit.events) != 1 || audit.events[0].TenantID != "tenant_b" || audit.events[0].WorkspaceID != "ws_b" {
		t.Fatalf("audit events = %+v, want one scoped to tenant_b/ws_b", audit.events)
	}
}

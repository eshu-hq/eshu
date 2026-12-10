// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestSanitizeMetadataSummaryDropsSecretsAndStripsURLCredentials(t *testing.T) {
	t.Parallel()

	raw := map[string]any{
		"group_name":  "checkout",
		"expression":  "rate(http_5xx[5m]) > 0.05",
		"raw_payload": "should-never-appear",
		"routing_key": "rk_live_secret_123",
		"annotations": map[string]any{
			"summary":        "High 5xx rate — see https://alice:s3cr3t@runbooks.example.com/ops?token=inline_tok#sec",
			"description":    "Check [runbook](https://u:pw1@runbooks.example.com/md?access_token=md_tok#s) and (https://u:pw2@runbooks.example.com/paren?token=paren_tok) db postgres://svc:CANARY_PG@db.example.com:5432/app ftp://u:CANARY_FTP@files.example.com/a //u:CANARY_SL@s.example.com/p",
			"message":        `runbook:https://bob:pw3@runbooks.example.com/pre?sig=pre_tok url="https://runbooks.example.com/q?key=quoted_tok" hook https://alerts.corp.example/hook/CANARY_GENERIC slack https://hooks.slack.com/services/T1/B2/CANARY_SLACK_PROSE`,
			"runbook_url":    "https://user:pass@runbooks.example.com/checkout/5xx?token=tok_leak_456#frag",
			"dashboard_url":  "https://hooks.slack.com/services/T1/B2/CANARY_SLACK",
			"panel_url":      "https://alerts.corp.example/hook/CANARY_HOOK_FIELD",
			"callback_url":   "https://hooks.slack.com/services/T1/B2/CANARY_CALLBACK",
			"runbook-url":    "javascript:CANARY_JS",
			"key":            "CANARY_PLAINKEY",
			"master_key":     "CANARY_MASTERKEY",
			"encryption_key": "CANARY_ENCKEY",
			"x-api-key":      "CANARY_XAPI",
			"routing-key":    "CANARY_ROUTING",
			"auth":           "Basic CANARY_BASIC",
			"webhook_secret": "whsec_leak_789",
			"api_token":      "tok_secret_000",
			"custom_uri":     "javascript:alert(1)",
		},
	}

	got := SanitizeMetadataSummary(raw)
	if got["group_name"] != "checkout" {
		t.Fatalf("group_name = %v, want checkout", got["group_name"])
	}
	if _, leaked := got["raw_payload"]; leaked {
		t.Fatalf("unlisted key raw_payload leaked into sanitized metadata_summary")
	}
	if _, leaked := got["routing_key"]; leaked {
		t.Fatalf("unlisted key routing_key leaked into sanitized metadata_summary")
	}
	ann, ok := got["annotations"].(map[string]string)
	if !ok {
		t.Fatalf("annotations type = %T, want map[string]string", got["annotations"])
	}
	if ann["runbook_url"] != "https://runbooks.example.com/checkout/5xx" {
		t.Fatalf("runbook_url = %q, want scheme+host+path only", ann["runbook_url"])
	}
	if !strings.Contains(ann["summary"], "https://runbooks.example.com/ops") {
		t.Fatalf("summary = %q, want sanitized inline URL", ann["summary"])
	}
	if !strings.Contains(ann["description"], "[runbook](https://runbooks.example.com/md)") ||
		!strings.Contains(ann["description"], "(https://runbooks.example.com/paren)") {
		t.Fatalf("description = %q, want cleaned markdown & parenthesized URLs", ann["description"])
	}
	if !strings.Contains(ann["message"], "runbook:https://runbooks.example.com/pre") ||
		!strings.Contains(ann["message"], `url="https://runbooks.example.com/q"`) {
		t.Fatalf("message = %q, want cleaned prefixed & quoted URLs", ann["message"])
	}
	for _, droppedKey := range []string{"dashboard_url", "panel_url", "callback_url", "runbook-url", "key", "master_key", "encryption_key", "x-api-key", "routing-key", "auth", "custom_uri"} {
		if val, ok := ann[droppedKey]; ok {
			t.Fatalf("key %q should be dropped, got %q", droppedKey, val)
		}
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal sanitized: %v", err)
	}
	text := string(encoded)
	for _, forbidden := range []string{
		"user:pass", "alice:s3cr3t", "u:pw1", "u:pw2", "bob:pw3",
		"tok_leak_456", "inline_tok", "md_tok", "paren_tok", "pre_tok", "quoted_tok",
		"CANARY_PG", "CANARY_FTP", "CANARY_SL", "CANARY_GENERIC", "CANARY_HOOK_FIELD",
		"CANARY_SLACK", "CANARY_SLACK_PROSE", "CANARY_CALLBACK", "CANARY_JS",
		"CANARY_PLAINKEY", "CANARY_MASTERKEY", "CANARY_ENCKEY",
		"CANARY_XAPI", "CANARY_ROUTING", "CANARY_BASIC",
		"whsec_leak_789", "tok_secret_000", "rk_live_secret_123", "should-never-appear", "#frag", "#sec",
	} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("forbidden canary %q leaked in %s", forbidden, text)
		}
	}
}

func TestHandlerSanitizesMetadataSummaryOnHTTPResponse(t *testing.T) {
	t.Parallel()

	row := sampleRow(AssetKindAlertRule, "mimir", "ops", "High5xx", "r-1", "scope-1")
	row.MetadataSummary = map[string]any{
		"group_name": "checkout",
		"annotations": map[string]any{
			"runbook_url": "https://user:supersecret@runbooks.example.com/5xx?token=abc123",
			"api_key":     "key_leak_999",
		},
	}
	handler := &Handler{
		Assets:  &fakeAssetStore{rows: []AssetRow{row}},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/observability/rules", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, forbidden := range []string{"supersecret", "abc123", "key_leak_999"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("canary %q leaked in HTTP response: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, "https://runbooks.example.com/5xx") {
		t.Fatalf("sanitized runbook_url missing from HTTP response: %s", body)
	}
}

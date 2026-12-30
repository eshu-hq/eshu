// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
)

func TestSanitizeAnnotationsAllowsAndScrubsExpectedShapes(t *testing.T) {
	t.Parallel()

	if got := SanitizeAnnotations(nil); got != nil {
		t.Fatalf("nil input: got %v, want nil", got)
	}
	if got := SanitizeAnnotations(map[string]string{}); got != nil {
		t.Fatalf("empty input: got %v, want nil", got)
	}
	if got := SanitizeAnnotations(map[string]string{
		"api_key":      "secret",
		"callback_url": "https://example.com/cb",
		"runbook_url":  "   ",
	}); got != nil {
		t.Fatalf("only dropped entries: got %v, want nil", got)
	}

	got := SanitizeAnnotations(map[string]string{
		"runbook_url":       "https://user:pass@runbooks.example.com/api/5xx?token=abc#sec",
		"dashboard_url":     "http://grafana.example.com/d/abc/checkout?orgId=1",
		"panel_url":         "https://hooks.slack.com/services/T1/B2/SECRET",
		"playbook_url":      "https://alerts.example.com/webhooks/SECRET",
		"documentation_url": "https://docs.example.com/ops with spaces",
		"summary":           "See [runbook](https://u:p@rb.example.com/p?k=1#f) and https://hooks.slack.com/services/T/B/X.",
		"description":       "Drop postgres://svc:pw@db.example.com:5432/app, //u:p@host.example/x, and keep http://wiki.example.com/ops!",
		"message":           "Webhook paths: https://a.example/webhook/s1 https://b.example/webhooks/s2 https://c.example/hook/s3 https://d.example/hooks/s4;",
		"title":             "   ",
		"impact":            "High latency",
		"action":            "Page on-call",
		"x-api-key":         "SHOULD_NOT_APPEAR",
		"routing_key":       "SHOULD_NOT_APPEAR",
	})
	if got == nil {
		t.Fatal("expected sanitized map, got nil")
	}
	want := map[string]string{
		"runbook_url":   "https://runbooks.example.com/api/5xx",
		"dashboard_url": "http://grafana.example.com/d/abc/checkout",
		"summary":       "See [runbook](https://rb.example.com/p) and https://hooks.slack.com.",
		"description":   "Drop ,  and keep http://wiki.example.com/ops!",
		"message":       "Webhook paths: https://a.example https://b.example https://c.example https://d.example;",
		"impact":        "High latency",
		"action":        "Page on-call",
	}
	if len(got) != len(want) {
		t.Fatalf("got keys %#v, want %#v", got, want)
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("key %q = %q, want %q", k, got[k], w)
		}
	}
}

func TestSanitizeAnnotationURLFieldEdgeCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "whitespace", in: " \t\n ", want: ""},
		{name: "embedded space", in: "https://example.com/a b", want: ""},
		{name: "missing host", in: "https:///only-path", want: ""},
		{name: "parse error", in: "http://[::1", want: ""},
		{name: "non-http scheme", in: "ftp://example.com/file", want: ""},
		{name: "javascript scheme", in: "javascript:alert(1)", want: ""},
		{name: "webhook host", in: "https://hooks.zapier.com/hooks/catch/1/2", want: ""},
		{name: "webhook path", in: "https://ops.example.com/webhook/tok", want: ""},
		{name: "webhooks path", in: "https://ops.example.com/webhooks/tok", want: ""},
		{name: "hook path", in: "https://ops.example.com/hook/tok", want: ""},
		{name: "hooks path", in: "https://ops.example.com/hooks/tok", want: ""},
		{name: "valid https", in: "  HTTPS://user:pw@ops.example.com/rb?a=1#h  ", want: "https://ops.example.com/rb"},
		{name: "valid http", in: "http://ops.example.com/rb", want: "http://ops.example.com/rb"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := sanitizeAnnotationURLField(tc.in); got != tc.want {
				t.Fatalf("sanitizeAnnotationURLField(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestProjectorSanitizesRuleAndActiveAlertAnnotations(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{result: pgobs.WriteResult{PruneStatus: pgobs.PruneStatusApplied}}
	projector := NewProjector(writer, nil)

	_, err := projector.Project(context.Background(), Request{
		ScopeID:      "obs:mimir:prod",
		GenerationID: "gen-san",
		Envelopes: []facts.Envelope{
			{
				FactID: "f-rule-clean", FactKind: facts.ObservabilityObservedRuleFactKind,
				SchemaVersion: "1.0.0", FencingToken: 1, ObservedAt: now,
				Payload: map[string]any{
					"source_instance_id":  "mimir-1",
					"provider_object_uid": "rule-with-ann",
					"rule_name":           "High5xx",
					"annotations": map[string]any{
						"runbook_url": "https://u:p@rb.example.com/5xx?token=tok",
						"secret_key":  "drop-me",
					},
				},
			},
			{
				FactID: "f-rule-empty", FactKind: facts.ObservabilityObservedRuleFactKind,
				SchemaVersion: "1.0.0", FencingToken: 1, ObservedAt: now,
				Payload: map[string]any{
					"source_instance_id":  "mimir-1",
					"provider_object_uid": "rule-no-ann",
					"rule_name":           "LowTraffic",
					"annotations": map[string]any{
						"secret_key": "drop-me",
					},
				},
			},
			{
				FactID: "f-alert-clean", FactKind: facts.ObservabilityActiveAlertFactKind,
				SchemaVersion: "1.0.0", FencingToken: 1, ObservedAt: now,
				Payload: map[string]any{
					"source_instance_id": "mimir-1",
					"alert_uid":          "alert-with-ann",
					"rule_name":          "High5xx",
					"state":              "firing",
					"annotations": map[string]any{
						"summary":    "See https://u:p@rb.example.com/a?k=1",
						"api_secret": "drop-me",
					},
				},
			},
			{
				FactID: "f-alert-empty", FactKind: facts.ObservabilityActiveAlertFactKind,
				SchemaVersion: "1.0.0", FencingToken: 1, ObservedAt: now,
				Payload: map[string]any{
					"source_instance_id": "mimir-1",
					"alert_uid":          "alert-no-ann",
					"rule_name":          "LowTraffic",
					"state":              "firing",
					"annotations": map[string]any{
						"api_secret": "drop-me",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if len(writer.writes) != 1 || len(writer.writes[0].Assets) != 4 {
		t.Fatalf("expected 4 projected assets, got %#v", writer.writes)
	}

	byUID := make(map[string]pgobs.Asset, 4)
	for _, a := range writer.writes[0].Assets {
		byUID[a.ProviderObjectUID] = a
	}

	ruleAnn, ok := byUID["rule-with-ann"].MetadataSummary["annotations"].(map[string]string)
	if !ok || len(ruleAnn) != 1 || ruleAnn["runbook_url"] != "https://rb.example.com/5xx" {
		t.Fatalf("rule-with-ann annotations = %#v", byUID["rule-with-ann"].MetadataSummary["annotations"])
	}
	if _, exists := byUID["rule-no-ann"].MetadataSummary["annotations"]; exists {
		t.Fatalf("rule-no-ann should omit annotations key, got %#v", byUID["rule-no-ann"].MetadataSummary["annotations"])
	}

	alertAnn, ok := byUID["alert-with-ann"].MetadataSummary["annotations"].(map[string]string)
	if !ok || len(alertAnn) != 1 || alertAnn["summary"] != "See https://rb.example.com/a" {
		t.Fatalf("alert-with-ann annotations = %#v", byUID["alert-with-ann"].MetadataSummary["annotations"])
	}
	if _, exists := byUID["alert-no-ann"].MetadataSummary["annotations"]; exists {
		t.Fatalf("alert-no-ann should omit annotations key, got %#v", byUID["alert-no-ann"].MetadataSummary["annotations"])
	}
}

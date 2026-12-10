// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// ruleEnvelopeWithLabels builds one observed_rule envelope for the #12236
// review-fix regressions.
func ruleEnvelopeWithLabels(id string, labels map[string]any, annotations map[string]any) facts.Envelope {
	payload := map[string]any{
		"source_instance_id":  "graf-1",
		"provider_object_uid": "rule-1",
		"provider":            "grafana",
		"rule_name":           "CheckoutHigh5xx",
		"title":               "CheckoutHigh5xx",
		"labels":              labels,
	}
	if annotations != nil {
		payload["annotations"] = annotations
	}
	return topologyEnvelope(id, facts.ObservabilityObservedRuleFactKind, payload)
}

// TestExtractTopologyConflictingBridgeKeysFailClosed is the adversarial P1
// regression: two facts naming the same rule UID with different service
// labels must drop the node and every bridge, not merge first-wins and
// bridge to both workloads.
func TestExtractTopologyConflictingBridgeKeysFailClosed(t *testing.T) {
	t.Parallel()

	first := ruleEnvelopeWithLabels("f-rule-a",
		map[string]any{"service": "checkout", "namespace": "payments", "cluster": "prod-1"}, nil)
	second := ruleEnvelopeWithLabels("f-rule-b",
		map[string]any{"service": "billing", "namespace": "payments", "cluster": "prod-1"}, nil)
	nodes, edges, tally, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{first, second})
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if got := findNodes(nodes, "AlertRule"); len(got) != 0 {
		t.Fatalf("conflicting service labels under one UID must drop the node, got %v", got)
	}
	if got := findEdges(edges, "MONITORS_WORKLOAD"); len(got) != 0 {
		t.Fatalf("conflicting service labels must emit no bridges, got %v", got)
	}
	if tally.ambiguous == 0 {
		t.Fatal("conflicting bridge keys must be counted ambiguous")
	}
}

// TestExtractTopologyAliasConflictFailsClosed is the adversarial P2
// regression: alias label names carrying different values (service=checkout,
// app=billing) are one ambiguous key, not first-alias-wins.
func TestExtractTopologyAliasConflictFailsClosed(t *testing.T) {
	t.Parallel()

	env := dashboardEnvelope()
	env.Payload["referenced_labels"] = []any{
		map[string]any{"name": "cluster", "values": []any{"prod-1"}},
		map[string]any{"name": "namespace", "values": []any{"payments"}},
		map[string]any{"name": "service", "values": []any{"checkout"}},
		map[string]any{"name": "app", "values": []any{"billing"}},
	}
	_, edges, _, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{env})
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if got := findEdges(edges, "OBSERVES_WORKLOAD"); len(got) != 0 {
		t.Fatalf("conflicting alias values must emit no workload bridge, got %v", got)
	}
}

// TestExtractTopologyBlankDatasourceIdentitySkipped is the adversarial P1
// regression: a whitespace-only datasource identity must not fabricate an
// ObservabilitySource node keyed on the empty string.
func TestExtractTopologyBlankDatasourceIdentitySkipped(t *testing.T) {
	t.Parallel()

	env := topologyEnvelope("f-ds-blank", facts.ObservabilityObservedDashboardFactKind, map[string]any{
		"source_instance_id":  "graf-1",
		"provider_object_uid": "   ",
		"provider":            "grafana",
		"resource_class":      "datasource",
		"datasource_type":     "prometheus",
		"title":               "Mimir",
	})
	nodes, _, tally, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{env})
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if got := findNodes(nodes, "ObservabilitySource"); len(got) != 0 {
		t.Fatalf("blank datasource identity must not fabricate a node, got %v", got)
	}
	if tally.skipped == 0 {
		t.Fatal("blank datasource identity must be counted skipped")
	}
}

// TestExtractTopologyRunbookURLSanitizedAndCanonical covers the adversarial
// P1 redaction leak (credentials in the raw runbook_url must never reach a
// node property) and the deep-review blocking P2 (DOCUMENTED_IN must key on
// the canonical repository URL exactly as Repository.remote_url is stored).
func TestExtractTopologyRunbookURLSanitizedAndCanonical(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		runbook    string
		wantTarget string
	}{
		{"mixed case github", "https://GitHub.COM/Acme/Checkout/blob/main/runbooks/5xx.md", "https://github.com/acme/checkout"},
		{"http scheme", "http://github.com/acme/checkout/blob/main/runbooks/5xx.md", "https://github.com/acme/checkout"},
		{"explicit port", "https://github.com:8443/acme/checkout/blob/main/runbooks/5xx.md", "https://github.com/acme/checkout"},
		{"gitlab subgroup", "https://gitlab.com/acme/platform/checkout/-/blob/main/runbooks/5xx.md", "https://gitlab.com/acme/platform/checkout"},
		{"credentials and token", "https://u:GNUPASSWORD@github.com/acme/checkout/blob/main/runbooks/5xx.md?token=TOPSECRET", "https://github.com/acme/checkout"},
		{"deep path no marker", "https://github.com/acme/checkout/wiki/runbooks/5xx", ""},
		{"non http scheme", "ftp://github.com/acme/checkout/blob/main/x.md", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := ruleEnvelopeWithLabels("f-rule-runbook",
				map[string]any{"service": "checkout"},
				map[string]any{"runbook_url": tc.runbook})
			nodes, edges, _, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{env})
			if err != nil {
				t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
			}
			rules := findNodes(nodes, "AlertRule")
			if len(rules) != 1 {
				t.Fatalf("AlertRule nodes = %v", rules)
			}
			stored, _ := rules[0]["runbook_url"].(string)
			for _, leaked := range []string{"GNUPASSWORD", "TOPSECRET", "token=", "u:"} {
				if strings.Contains(stored, leaked) {
					t.Fatalf("stored runbook_url leaks %q: %q", leaked, stored)
				}
			}
			doc := findEdges(edges, "DOCUMENTED_IN")
			if tc.wantTarget == "" {
				if len(doc) != 0 {
					t.Fatalf("runbook %q must fail closed, got DOCUMENTED_IN %v", tc.runbook, doc)
				}
				return
			}
			if len(doc) != 1 || doc[0]["target_key"] != tc.wantTarget {
				t.Fatalf("runbook %q: DOCUMENTED_IN = %v, want target %q", tc.runbook, doc, tc.wantTarget)
			}
		})
	}
}

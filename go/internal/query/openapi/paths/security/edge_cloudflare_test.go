// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestEdgeCloudflareOpenAPIDocumentsWAFRulesetDetail pins #12491: the
// edge/cloudflare OpenAPI fragment documents the WAF ruleset zone/phase/rule
// fields the handler serves, and stays valid JSON inside Routes.
func TestEdgeCloudflareOpenAPIDocumentsWAFRulesetDetail(t *testing.T) {
	t.Parallel()

	raw := "{" + strings.TrimRight(strings.TrimSpace(Routes), ",") + "}"
	var parsed map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal security Routes fragment: %v", err)
	}
	op, ok := parsed["/api/v0/security/edge/cloudflare"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/edge/cloudflare operation")
	}
	if op["operationId"] != "listCloudflareEdgePosture" {
		t.Fatalf("operationId = %v, want listCloudflareEdgePosture", op["operationId"])
	}
	for _, want := range []string{
		`"zone_name"`, `"zone_id"`, `"phase"`, `"kind"`, `"rule_count"`,
		`"enabled_rule_count"`, `"action_counts"`, `"managed_ruleset_refs"`,
		`"rule_summaries"`, `"expression_fingerprint"`, `"source_fact_id"`,
	} {
		if !strings.Contains(edgeCloudflareRoutes, want) {
			t.Fatalf("edge/cloudflare OpenAPI fragment missing %s", want)
		}
	}
}

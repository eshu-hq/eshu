// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestCloudflareEdgeServesWAFRulesetDetail pins #12491: the edge/cloudflare
// inventory surfaces zone/phase/kind/rule counts plus hydrated
// action_counts, managed_ruleset_refs, and rule_summaries for WAF rulesets.
func TestCloudflareEdgeServesWAFRulesetDetail(t *testing.T) {
	t.Parallel()

	fg := &fakeCVEGraph{
		handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "AS total_dns_records"):
				return []map[string]any{{
					"total_dns_records": int64(0), "proxied_records": int64(0),
					"origin_bypass_risks": int64(0), "protected_records": int64(0),
				}}, nil
			case strings.Contains(cypher, "resource_type: 'cloudflare_dns_record'"):
				return []map[string]any{}, nil
			case strings.Contains(cypher, "r.resource_type = $resource_type"):
				if params["resource_type"] == "cloudflare_waf_ruleset" {
					return []map[string]any{{
						"uid": "cf:waf:1", "resource_id": "ruleset-1",
						"resource_type": "cloudflare_waf_ruleset", "name": "default",
						"account_id": "cf-acct-1", "state": "enabled",
						"zone_id": "zone-1", "zone_name": "example.com",
						"phase": "http_request_firewall_managed", "kind": "zone",
						"rule_count": int64(2), "enabled_rule_count": int64(1),
						"source_fact_id":       "fact-waf-1",
						"action_counts_json":   `{"block":1,"log":1}`,
						"managed_ruleset_refs": []any{"managed-owasp-core"},
						"rule_summaries_json":  `[{"rule_id":"rule-1","action":"block","enabled":true,"ref":"block-bad-bots","description":"Block known bad bots","category":"managed","expression_fingerprint":"sha256:abc123"},{"rule_id":"rule-2","action":"log","enabled":false}]`,
					}}, nil
				}
				return []map[string]any{}, nil
			default:
				return []map[string]any{}, nil
			}
		},
	}
	h := &Handler{Neo4j: fg, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/edge/cloudflare", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data CloudflareEdgeResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(env.Data.WAFRulesets) != 1 {
		t.Fatalf("waf_rulesets = %+v, want 1 ruleset", env.Data.WAFRulesets)
	}
	waf := env.Data.WAFRulesets[0]
	if waf.ZoneID != "zone-1" || waf.ZoneName != "example.com" || waf.Phase != "http_request_firewall_managed" || waf.Kind != "zone" {
		t.Fatalf("waf zone/phase/kind = %+v", waf)
	}
	if waf.RuleCount == nil || *waf.RuleCount != 2 || waf.EnabledRuleCount == nil || *waf.EnabledRuleCount != 1 {
		t.Fatalf("waf rule counts = %+v, want 2 total / 1 enabled", waf)
	}
	if waf.ActionCounts["block"] != 1 || waf.ActionCounts["log"] != 1 {
		t.Fatalf("waf action_counts = %v", waf.ActionCounts)
	}
	if len(waf.ManagedRulesetRefs) != 1 || waf.ManagedRulesetRefs[0] != "managed-owasp-core" {
		t.Fatalf("waf managed_ruleset_refs = %v", waf.ManagedRulesetRefs)
	}
	if len(waf.RuleSummaries) != 2 {
		t.Fatalf("waf rule_summaries = %+v, want 2", waf.RuleSummaries)
	}
	first := waf.RuleSummaries[0]
	if first.RuleID != "rule-1" || first.Action != "block" || !first.Enabled || first.Description != "Block known bad bots" || first.Ref != "block-bad-bots" || first.Category != "managed" || first.ExpressionFingerprint != "sha256:abc123" {
		t.Fatalf("first rule summary = %+v", first)
	}
	if waf.SourceFactID != "fact-waf-1" {
		t.Fatalf("waf source_fact_id = %q, want fact-waf-1", waf.SourceFactID)
	}
}

// TestCloudflareEdgeInventoryQueryStaysScopeBound pins that WAF detail is
// only ever read from CloudResource nodes admitted by the caller's scope
// grant, so rule_summaries can never leak across scopes.
func TestCloudflareEdgeInventoryQueryStaysScopeBound(t *testing.T) {
	t.Parallel()

	scoped := querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{"cloudflare:acct-allowed"}}
	cypher, params := buildCloudflareEdgeInventoryTypeQuery(scoped, "", "cloudflare_waf_ruleset")
	if !strings.Contains(cypher, "r.scope_id IN $allowed_scope_ids") {
		t.Fatalf("scoped inventory query missing scope predicate:\n%s", cypher)
	}
	ids, ok := params["allowed_scope_ids"].([]string)
	if !ok || len(ids) != 1 || ids[0] != "cloudflare:acct-allowed" {
		t.Fatalf("allowed_scope_ids = %#v, want [cloudflare:acct-allowed]", params["allowed_scope_ids"])
	}
	for _, want := range []string{"zone_name", "phase", "rule_count", "rule_summaries_json", "action_counts_json", "managed_ruleset_refs", "source_fact_id"} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("inventory query missing %q projection:\n%s", want, cypher)
		}
	}
}

// TestDecodeWAFRuleSummariesRejectsMalformedJSON pins fail-closed decoding:
// malformed stored JSON yields no summaries rather than partial rules.
func TestDecodeWAFRuleSummariesRejectsMalformedJSON(t *testing.T) {
	t.Parallel()

	if got := decodeWAFRuleSummariesJSON("{not json"); len(got) != 0 {
		t.Fatalf("decodeWAFRuleSummariesJSON(malformed) = %+v, want empty", got)
	}
	if got := decodeWAFActionCountsJSON("{not json"); len(got) != 0 {
		t.Fatalf("decodeWAFActionCountsJSON(malformed) = %+v, want empty", got)
	}
	if got := decodeWAFRuleSummariesJSON(""); got != nil {
		t.Fatalf("decodeWAFRuleSummariesJSON(empty) = %+v, want nil", got)
	}
}

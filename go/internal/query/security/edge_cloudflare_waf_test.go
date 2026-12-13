// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"fmt"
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
	cypher, params := buildCloudflareEdgeInventoryTypeQuery(scoped, "", "cloudflare_waf_ruleset", 0, maxCloudflareInventoryItems)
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
// malformed stored JSON returns explicit errors instead of silent fallbacks.
func TestDecodeWAFRuleSummariesRejectsMalformedJSON(t *testing.T) {
	t.Parallel()

	if got, trunc, err := decodeWAFRuleSummariesJSON("{not json"); err == nil || len(got) != 0 || trunc {
		t.Fatalf("decodeWAFRuleSummariesJSON(malformed) = (%+v, %v, %v), want nil, false, error", got, trunc, err)
	}
	if got, err := decodeWAFActionCountsJSON("{not json"); err == nil || len(got) != 0 {
		t.Fatalf("decodeWAFActionCountsJSON(malformed) = (%+v, %v), want nil, error", got, err)
	}
	if got, trunc, err := decodeWAFRuleSummariesJSON(""); err != nil || got != nil || trunc {
		t.Fatalf("decodeWAFRuleSummariesJSON(empty) = (%+v, %v, %v), want nil, false, nil", got, trunc, err)
	}
}

// TestCloudflareEdgeSurfacesMalformedAndTruncatedWAFOmissions pins #12491:
// malformed stored WAF JSON and oversize rule_summaries (>64) both emit
// explicit TruthOmissions instead of failing silently or returning unbounded lists.
func TestCloudflareEdgeSurfacesMalformedAndTruncatedWAFOmissions(t *testing.T) {
	t.Parallel()

	if maxReturnedWAFRuleSummaries != 64 {
		t.Fatalf("maxReturnedWAFRuleSummaries = %d, want published contract cap 64", maxReturnedWAFRuleSummaries)
	}
	oversize := make([]CloudflareWAFRuleSummary, 0, 69)
	for i := 0; i < 69; i++ {
		oversize = append(oversize, CloudflareWAFRuleSummary{RuleID: "r", Action: "block", Enabled: true})
	}
	oversizeJSON, err := json.Marshal(oversize)
	if err != nil {
		t.Fatalf("marshal oversize: %v", err)
	}

	fg := &fakeCVEGraph{
		handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "AS total_dns_records"):
				return []map[string]any{{
					"total_dns_records": int64(0), "proxied_records": int64(0),
					"origin_bypass_risks": int64(0), "protected_records": int64(0),
				}}, nil
			case strings.Contains(cypher, "r.resource_type = $resource_type") && params["resource_type"] == "cloudflare_waf_ruleset":
				return []map[string]any{
					{
						"uid": "cf:waf:corrupt", "resource_id": "ruleset-corrupt",
						"resource_type": "cloudflare_waf_ruleset", "name": "corrupt",
						"action_counts_json":  "{bad",
						"rule_summaries_json": "{bad",
					},
					{
						"uid": "cf:waf:oversize", "resource_id": "ruleset-oversize",
						"resource_type": "cloudflare_waf_ruleset", "name": "oversize",
						"rule_summaries_json": string(oversizeJSON),
					},
				}, nil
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
		Data  CloudflareEdgeResponse      `json:"data"`
		Truth querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(env.Data.WAFRulesets) != 2 {
		t.Fatalf("waf_rulesets = %d, want 2", len(env.Data.WAFRulesets))
	}
	over := env.Data.WAFRulesets[1]
	if len(over.RuleSummaries) != 64 || !over.RuleSummariesTruncated {
		t.Fatalf("oversize ruleset = len %d truncated=%v, want 64 true", len(over.RuleSummaries), over.RuleSummariesTruncated)
	}
	var sawMalformed, sawTruncated bool
	for _, om := range env.Truth.Omissions {
		if om.Section == "cloudflare_waf_rulesets" && strings.Contains(om.Detail, "malformed") {
			sawMalformed = true
		}
		if om.Section == "cloudflare_waf_rulesets" && strings.Contains(om.Detail, "capped at 64") {
			sawTruncated = true
		}
	}
	if !sawMalformed || !sawTruncated {
		t.Fatalf("truth omissions = %+v, want both malformed and capped omissions", env.Truth.Omissions)
	}
}

func makeScaledWAFRulesetRows(rulesets, rulesPerRuleset int) []map[string]any {
	summaries := make([]CloudflareWAFRuleSummary, rulesPerRuleset)
	for i := range summaries {
		summaries[i] = CloudflareWAFRuleSummary{
			RuleID:                fmt.Sprintf("rule-%04d", i),
			Action:                "block",
			Enabled:               i%2 == 0,
			Ref:                   fmt.Sprintf("ref-%04d", i),
			Description:           fmt.Sprintf("Block matching rule %04d on edge path", i),
			Category:              "managed",
			ExpressionFingerprint: "sha256:0123456789abcdef",
		}
	}
	rawSummaries, _ := json.Marshal(summaries)
	rows := make([]map[string]any, rulesets)
	for i := 0; i < rulesets; i++ {
		rows[i] = map[string]any{
			"uid":                      fmt.Sprintf("cloudflare:acct-1:global:cloudflare_waf_ruleset:rs-%03d", i),
			"resource_id":              fmt.Sprintf("rs-%03d", i),
			"resource_type":            "cloudflare_waf_ruleset",
			"name":                     fmt.Sprintf("ruleset-%03d", i),
			"account_id":               "acct-1",
			"state":                    "enabled",
			"source_fact_id":           fmt.Sprintf("fact-rs-%03d", i),
			"zone_id":                  "z-1",
			"zone_name":                "example.com",
			"zone_uid":                 "cloudflare:acct-1:global:cloudflare_zone:z-1",
			"phase":                    "http_request_firewall_managed",
			"kind":                     "zone",
			"rule_count":               int64(rulesPerRuleset),
			"enabled_rule_count":       int64(rulesPerRuleset / 2),
			"action_counts_json":       `{"block":64,"log":32}`,
			"managed_ruleset_refs":     []any{"managed-owasp-core"},
			"rule_summaries_json":      string(rawSummaries),
			"rule_summaries_truncated": rulesPerRuleset > maxReturnedWAFRuleSummaries,
		}
	}
	return rows
}

// TestCloudflareWAFRulesets100x64PayloadBudget pins the scaled cardinality
// bound: 100 rulesets each storing 500 rules are capped at 64 summaries per
// ruleset (6,400 total vs 50,000 unbounded) with explicit truncation truth.
func TestCloudflareWAFRulesets100x64PayloadBudget(t *testing.T) {
	t.Parallel()

	unboundedRows := makeScaledWAFRulesetRows(100, 500)
	unboundedBytes, err := json.Marshal(unboundedRows)
	if err != nil {
		t.Fatalf("marshal unbounded rows: %v", err)
	}

	refs := make([]CloudflareResourceRef, 0, len(unboundedRows))
	truncatedCount := 0
	for _, row := range unboundedRows {
		ref, errs := decodeCloudflareResourceRefRow(row)
		if len(errs) > 0 {
			t.Fatalf("unexpected malformed decode: %v", errs)
		}
		if len(ref.RuleSummaries) != 64 {
			t.Fatalf("decoded rule_summaries = %d, want literal contract cap 64", len(ref.RuleSummaries))
		}
		if ref.RuleSummariesTruncated {
			truncatedCount++
		}
		refs = append(refs, ref)
	}
	boundedBytes, err := json.Marshal(refs)
	if err != nil {
		t.Fatalf("marshal bounded refs: %v", err)
	}
	if len(refs) != 100 || truncatedCount != 100 {
		t.Fatalf("refs=%d truncated=%d, want 100/100", len(refs), truncatedCount)
	}
	if len(boundedBytes) >= len(unboundedBytes)/4 {
		t.Fatalf("bounded payload %d bytes did not shrink sharply vs unbounded %d bytes", len(boundedBytes), len(unboundedBytes))
	}
	t.Logf("100 rulesets payload: unbounded(500 rules)=%d bytes, bounded(64 rules)=%d bytes", len(unboundedBytes), len(boundedBytes))
}

func BenchmarkDecodeCloudflareWAFRulesets100x64(b *testing.B) {
	rows := makeScaledWAFRulesetRows(100, maxReturnedWAFRuleSummaries)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		refs := make([]CloudflareResourceRef, 0, len(rows))
		for _, row := range rows {
			ref, errs := decodeCloudflareResourceRefRow(row)
			if len(errs) > 0 {
				b.Fatalf("decode error: %v", errs)
			}
			refs = append(refs, ref)
		}
		if _, err := json.Marshal(refs); err != nil {
			b.Fatalf("marshal error: %v", err)
		}
	}
}

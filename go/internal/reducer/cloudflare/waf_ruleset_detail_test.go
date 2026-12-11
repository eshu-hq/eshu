// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"encoding/json"
	"strings"
	"testing"

	cloudflarev1 "github.com/eshu-hq/eshu-sdk/factschema/cloudflare/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	pgcloudflare "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
)

func wafDetailFixture() cloudflarev1.WAFRuleset {
	zoneID := "zone-1"
	zoneName := "example.com"
	ruleCount := int32(2)
	enabledRuleCount := int32(1)
	ref := "block-bad-bots"
	desc := "Block known bad bots"
	cat := "managed"
	fp := "sha256:abc123"
	return cloudflarev1.WAFRuleset{
		AccountID:          "acct-1",
		RulesetID:          "ruleset-1",
		Name:               "default",
		Kind:               "zone",
		Phase:              "http_request_firewall_managed",
		ZoneID:             &zoneID,
		ZoneName:           &zoneName,
		RuleCount:          &ruleCount,
		EnabledRuleCount:   &enabledRuleCount,
		ActionCounts:       map[string]int32{"block": 1, "log": 1},
		ManagedRulesetRefs: []string{"managed-owasp-core"},
		RuleSummaries: []cloudflarev1.WAFRuleSummary{
			{RuleID: "rule-1", Action: "block", Enabled: true, Ref: &ref, Description: &desc, Category: &cat, ExpressionFingerprint: &fp},
			{RuleID: "rule-2", Action: "log", Enabled: false},
		},
	}
}

// TestWAFRulesetNodeRowProjectsZonePhaseAndRuleMetadata pins #12491: the
// WAF ruleset node row carries zone/phase/kind/rule-count metadata plus the
// bounded rule summaries from the collector fact, instead of only name/state.
func TestWAFRulesetNodeRowProjectsZonePhaseAndRuleMetadata(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{FactID: "cf-waf-fact", ScopeID: "cloudflare:acct-1", GenerationID: "gen-1"}
	row, uid := wafRulesetNodeRow(env, wafDetailFixture())
	if uid == "" || row == nil {
		t.Fatalf("wafRulesetNodeRow returned no row (uid=%q)", uid)
	}
	for key, want := range map[string]any{
		"zone_id":      "zone-1",
		"zone_name":    "example.com",
		"phase":        "http_request_firewall_managed",
		"ruleset_kind": "zone",
	} {
		if got := row[key]; got != want {
			t.Fatalf("row[%q] = %#v, want %#v", key, got, want)
		}
	}
	if got := row["rule_count"]; got != int64(2) {
		t.Fatalf("row rule_count = %#v, want int64(2)", got)
	}
	if got := row["enabled_rule_count"]; got != int64(1) {
		t.Fatalf("row enabled_rule_count = %#v, want int64(1)", got)
	}
	zoneUID := cloudflareUID("acct-1", cloud.CloudflareZoneFactKind, "zone-1")
	if got := row["zone_uid"]; got != zoneUID {
		t.Fatalf("row zone_uid = %#v, want %q", got, zoneUID)
	}
	refs, ok := row["managed_ruleset_refs"].([]string)
	if !ok || len(refs) != 1 || refs[0] != "managed-owasp-core" {
		t.Fatalf("row managed_ruleset_refs = %#v, want [managed-owasp-core]", row["managed_ruleset_refs"])
	}
	var summaries []cloudflarev1.WAFRuleSummary
	rawSummaries, ok := row["rule_summaries_json"].(string)
	if !ok || rawSummaries == "" {
		t.Fatalf("row rule_summaries_json = %#v, want non-empty JSON string", row["rule_summaries_json"])
	}
	if err := json.Unmarshal([]byte(rawSummaries), &summaries); err != nil {
		t.Fatalf("unmarshal rule_summaries_json: %v", err)
	}
	if len(summaries) != 2 || summaries[0].RuleID != "rule-1" || summaries[0].Action != "block" || !summaries[0].Enabled {
		t.Fatalf("rule summaries = %+v, want 2 summaries headed by enabled block rule-1", summaries)
	}
	var actionCounts map[string]int32
	if err := json.Unmarshal([]byte(row["action_counts_json"].(string)), &actionCounts); err != nil {
		t.Fatalf("unmarshal action_counts_json: %v", err)
	}
	if actionCounts["block"] != 1 || actionCounts["log"] != 1 {
		t.Fatalf("action counts = %v, want block=1 log=1", actionCounts)
	}
}

// TestWAFRulesetNodeRowClearsAbsentMetadata pins superseding-generation
// hygiene: a ruleset fact without zone/count detail yields empty/nil row
// values so the property writer clears stale graph properties.
func TestWAFRulesetNodeRowClearsAbsentMetadata(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{FactID: "cf-waf-fact-2", ScopeID: "cloudflare:acct-1", GenerationID: "gen-2"}
	row, uid := wafRulesetNodeRow(env, cloudflarev1.WAFRuleset{
		AccountID: "acct-1", RulesetID: "ruleset-2", Name: "default", Kind: "root", Phase: "http_ratelimit",
	})
	if uid == "" || row == nil {
		t.Fatalf("wafRulesetNodeRow returned no row (uid=%q)", uid)
	}
	for _, key := range []string{"zone_id", "zone_name", "zone_uid", "rule_summaries_json", "action_counts_json"} {
		v, present := row[key]
		if !present {
			t.Fatalf("row missing key %q (absent keys cannot clear stale graph properties)", key)
		}
		if v != nil && v != "" {
			t.Fatalf("row[%q] = %#v, want nil or empty", key, v)
		}
	}
	if got := row["rule_count"]; got != nil {
		t.Fatalf("row rule_count = %#v, want nil so the writer clears the property", got)
	}
	if got := row["enabled_rule_count"]; got != nil {
		t.Fatalf("row enabled_rule_count = %#v, want nil", got)
	}
	if got := row["phase"]; got != "http_ratelimit" {
		t.Fatalf("row phase = %#v, want http_ratelimit", got)
	}
}

// TestBuildCloudflareGraphRowsEmitsWAFPropsAndZoneEdge pins that the graph
// property row for a WAF ruleset carries the detail keys and that a
// zone-scoped ruleset links IN_ZONE to its parent zone CloudResource.
func TestBuildCloudflareGraphRowsEmitsWAFPropsAndZoneEdge(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{FactID: "cf-waf-fact", ScopeID: "cloudflare:acct-1", GenerationID: "gen-1"}
	wafRow, wafUID := wafRulesetNodeRow(env, wafDetailFixture())
	zoneRow, zoneUID := zoneNodeRow(env, cloudflarev1.Zone{AccountID: "acct-1", ZoneID: "zone-1", ZoneName: "example.com", Status: "active"})
	if wafUID == "" || zoneUID == "" {
		t.Fatalf("fixture uids empty: waf=%q zone=%q", wafUID, zoneUID)
	}
	idx, err := buildOriginIndex(pgcloudflare.OriginCandidateFacts{})
	if err != nil {
		t.Fatalf("buildOriginIndex: %v", err)
	}
	propRows, edgeRows, _ := buildCloudflareGraphRows(cloudflareExtraction{
		NodeRows: []map[string]any{wafRow, zoneRow},
	}, idx)

	var wafProps map[string]any
	for _, pr := range propRows {
		if pr["uid"] == wafUID {
			wafProps = pr
		}
	}
	if wafProps == nil {
		t.Fatalf("no property row for WAF uid %q in %+v", wafUID, propRows)
	}
	if got := wafProps["zone_name"]; got != "example.com" {
		t.Fatalf("waf prop zone_name = %#v, want example.com", got)
	}
	if got := wafProps["phase"]; got != "http_request_firewall_managed" {
		t.Fatalf("waf prop phase = %#v", got)
	}
	if got, _ := wafProps["rule_summaries_json"].(string); !strings.Contains(got, `"rule_id":"rule-1"`) {
		t.Fatalf("waf prop rule_summaries_json = %#v, want JSON containing rule-1", wafProps["rule_summaries_json"])
	}

	var zoneEdge map[string]any
	for _, e := range edgeRows {
		if e["source_uid"] == wafUID && e["target_uid"] == zoneUID && e["relationship_type"] == string(edgetype.InZone) {
			zoneEdge = e
		}
	}
	if zoneEdge == nil {
		t.Fatalf("no IN_ZONE edge from WAF ruleset %q to zone %q in %+v", wafUID, zoneUID, edgeRows)
	}
	// The zone link is structural, not an origin-bypass finding: it must
	// never carry bypass-risk posture onto the zone edge.
	for key, want := range map[string]any{
		"provider":             "cloudflare",
		"account_id":           "acct-1",
		"resolution_mode":      "zone_id",
		"origin_bypass_state":  "",
		"origin_bypass_risk":   false,
		"origin_bypass_reason": "",
	} {
		if got := zoneEdge[key]; got != want {
			t.Fatalf("IN_ZONE edge[%q] = %#v, want %#v", key, got, want)
		}
	}
}

// TestWAFRulesetNodeRowBoundsOversizeRuleSummaries pins #12491: oversized
// managed rulesets are capped at MaxProjectedWAFRuleSummaries with an explicit
// rule_summaries_truncated flag so graph properties stay bounded.
func TestWAFRulesetNodeRowBoundsOversizeRuleSummaries(t *testing.T) {
	t.Parallel()

	if MaxProjectedWAFRuleSummaries != 64 {
		t.Fatalf("MaxProjectedWAFRuleSummaries = %d, want published contract cap 64", MaxProjectedWAFRuleSummaries)
	}
	waf := wafDetailFixture()
	const total = 74
	waf.RuleSummaries = make([]cloudflarev1.WAFRuleSummary, 0, total)
	for i := 0; i < total; i++ {
		waf.RuleSummaries = append(waf.RuleSummaries, cloudflarev1.WAFRuleSummary{
			RuleID:  "rule-" + strings.Repeat("x", 1),
			Action:  "block",
			Enabled: true,
		})
	}
	rc := int32(total)
	waf.RuleCount = &rc

	env := facts.Envelope{FactID: "cf-waf-oversize", ScopeID: "cloudflare:acct-1", GenerationID: "gen-1"}
	row, _ := wafRulesetNodeRow(env, waf)
	if got, _ := row["rule_summaries_truncated"].(bool); !got {
		t.Fatalf("row[rule_summaries_truncated] = %#v, want true", row["rule_summaries_truncated"])
	}
	var summaries []cloudflarev1.WAFRuleSummary
	if err := json.Unmarshal([]byte(row["rule_summaries_json"].(string)), &summaries); err != nil {
		t.Fatalf("unmarshal bounded rule_summaries_json: %v", err)
	}
	if len(summaries) != 64 {
		t.Fatalf("len(rule_summaries) = %d, want 64", len(summaries))
	}
}

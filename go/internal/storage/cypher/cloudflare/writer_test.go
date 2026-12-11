// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"context"
	"strings"
	"sync"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type recordingExecutor struct {
	mu         sync.Mutex
	statements []sourcecypher.Statement
	err        error
}

func (e *recordingExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err != nil {
		return e.err
	}
	e.statements = append(e.statements, stmt)
	return nil
}

func TestCloudflareRelationshipTypesClosedVocabulary(t *testing.T) {
	t.Parallel()

	relTypes := CloudflareRelationshipTypes()
	if len(relTypes) != 3 {
		t.Fatalf("len(CloudflareRelationshipTypes()) = %d, want 3: %v", len(relTypes), relTypes)
	}
	if _, ok := relTypes["FRONTED_BY"]; !ok {
		t.Fatal("missing FRONTED_BY")
	}
	if _, ok := relTypes["ROUTES_TO"]; !ok {
		t.Fatal("missing ROUTES_TO")
	}
	if _, ok := relTypes["IN_ZONE"]; !ok {
		t.Fatal("missing IN_ZONE")
	}
}

func TestWriteCloudflareEdgesValidatesVocabularyAndBatches(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	w := NewCloudflareGraphWriter(exec, 2)

	err := w.WriteCloudflareEdges(context.Background(), []map[string]any{
		{
			"source_uid":           "aws:123:us-east-1:aws_elbv2_load_balancer:alb-1",
			"target_uid":           "cloudflare:cf1:global:cloudflare_dns_record:z1/r1",
			"relationship_type":    "FRONTED_BY",
			"resolution_mode":      ResolutionModeHostnameExact,
			"account_id":           "cf1",
			"origin_bypass_state":  "bypass_risk",
			"origin_bypass_risk":   true,
			"origin_bypass_reason": "internet_sg_without_edge_header",
		},
		{
			"source_uid":           "cloudflare:cf1:global:cloudflare_dns_record:z1/r1",
			"target_uid":           "aws:123:us-east-1:aws_elbv2_load_balancer:alb-1",
			"relationship_type":    "ROUTES_TO",
			"resolution_mode":      ResolutionModeHostnameExact,
			"account_id":           "cf1",
			"origin_bypass_state":  "bypass_risk",
			"origin_bypass_risk":   true,
			"origin_bypass_reason": "internet_sg_without_edge_header",
		},
	}, "cf:cf1:global:cloudflare", "gen-1", EvidenceSource)
	if err != nil {
		t.Fatalf("WriteCloudflareEdges() error = %v", err)
	}
	if len(exec.statements) != 2 {
		t.Fatalf("got %d statements (1 per rel type), want 2", len(exec.statements))
	}
	for _, stmt := range exec.statements {
		if !strings.Contains(stmt.Cypher, "MATCH (source:CloudResource {uid: row.source_uid})") {
			t.Fatalf("missing source CloudResource anchor:\n%s", stmt.Cypher)
		}
		if !strings.Contains(stmt.Cypher, "MATCH (target:CloudResource {uid: row.target_uid})") {
			t.Fatalf("missing target CloudResource anchor:\n%s", stmt.Cypher)
		}
		if !strings.Contains(stmt.Cypher, "{scope_id: row.scope_id}]->(target)") {
			t.Fatalf("edge MERGE must key on scope_id so identical edges across sibling scopes never collapse:\n%s", stmt.Cypher)
		}
		rows := stmt.Parameters["rows"].([]map[string]any)
		if len(rows) != 1 || rows[0]["evidence_source"] != EvidenceSource {
			t.Fatalf("unexpected rows: %#v", rows)
		}
	}
}

func TestWriteCloudflareEdgesRejectsUnknownRelationshipType(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	w := NewCloudflareGraphWriter(exec, 10)
	err := w.WriteCloudflareEdges(context.Background(), []map[string]any{
		{
			"source_uid":        "a",
			"target_uid":        "b",
			"relationship_type": "ARBITRARY_EDGE",
		},
	}, "scope-1", "gen-1", EvidenceSource)
	if err == nil {
		t.Fatal("expected error for unsupported relationship_type")
	}
}

func TestWriteCloudflareEdgesRejectsEmptyScopeID(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	w := NewCloudflareGraphWriter(exec, 10)
	err := w.WriteCloudflareEdges(context.Background(), []map[string]any{
		{
			"source_uid":        "aws:123:us-east-1:aws_elbv2_load_balancer:alb-1",
			"target_uid":        "cloudflare:cf1:global:cloudflare_dns_record:z1/r1",
			"relationship_type": "FRONTED_BY",
		},
	}, "   ", "gen-1", EvidenceSource)
	if err == nil {
		t.Fatal("expected error for empty scope_id")
	}
}

func TestWriteCloudflareNodePropertiesAndRetracts(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	w := NewCloudflareGraphWriter(exec, 10)

	err := w.WriteCloudflareNodeProperties(context.Background(), []map[string]any{
		{
			"uid":                  "cloudflare:cf1:global:cloudflare_dns_record:z1/r1",
			"provider":             "cloudflare",
			"proxied":              true,
			"origin_bypass_state":  "protected",
			"origin_bypass_risk":   false,
			"origin_bypass_reason": "restricted_to_cloudflare_cidrs",
			"matched_origin_uid":   "aws:123:us-east-1:aws_elbv2_load_balancer:alb-1",
		},
		{
			"uid":                  "cloudflare:cf1:global:cloudflare_waf_ruleset:rs1",
			"provider":             "cloudflare",
			"zone_id":              "zone-1",
			"zone_name":            "example.com",
			"zone_uid":             "cloudflare:cf1:global:cloudflare_zone:zone-1",
			"phase":                "http_request_firewall_managed",
			"ruleset_kind":         "zone",
			"rule_count":           int64(2),
			"enabled_rule_count":   int64(1),
			"managed_ruleset_refs": []string{"managed-owasp-core"},
			"action_counts_json":   `{"block":1}`,
			"rule_summaries_json":  `[{"rule_id":"rule-1","action":"block","enabled":true}]`,
		},
	}, "cf:cf1:global:cloudflare", "gen-1", EvidenceSource)
	if err != nil {
		t.Fatalf("WriteCloudflareNodeProperties() error = %v", err)
	}
	if len(exec.statements) != 1 {
		t.Fatalf("len(statements) = %d, want 1: %#v", len(exec.statements), exec.statements)
	}
	propCypher := exec.statements[0].Cypher
	if !strings.Contains(propCypher, "MATCH (r:CloudResource {uid: row.uid})") {
		t.Fatalf("node property write must use MATCH (never MERGE) to avoid fabricating stub nodes:\n%s", propCypher)
	}
	if strings.Contains(propCypher, "MERGE (r:CloudResource") {
		t.Fatalf("node property write must not MERGE CloudResource:\n%s", propCypher)
	}
	if strings.Contains(propCypher, "cloudflare_scope_id") {
		t.Fatalf("node property write must not mutate r.cloudflare_scope_id scalar:\n%s", propCypher)
	}
	// #12491: WAF detail properties ride the same MATCH-SET so every row in a
	// batch carries every key (heterogeneous-batch safety).
	for _, want := range []string{
		"r.zone_id = row.zone_id", "r.zone_name = row.zone_name", "r.zone_uid = row.zone_uid",
		"r.phase = row.phase", "r.ruleset_kind = row.ruleset_kind", "r.rule_count = row.rule_count",
		"r.enabled_rule_count = row.enabled_rule_count",
		"r.managed_ruleset_refs = row.managed_ruleset_refs",
		"r.action_counts_json = row.action_counts_json",
		"r.rule_summaries_json = row.rule_summaries_json",
	} {
		if !strings.Contains(propCypher, want) {
			t.Fatalf("node property write missing %q:\n%s", want, propCypher)
		}
	}
	propRows := exec.statements[0].Parameters["rows"].([]map[string]any)
	if len(propRows) != 2 {
		t.Fatalf("prop rows = %d, want 2", len(propRows))
	}
	for _, pr := range propRows {
		for _, key := range []string{"zone_id", "zone_name", "phase", "ruleset_kind", "rule_count", "rule_summaries_json"} {
			if _, present := pr[key]; !present {
				t.Fatalf("prop row for %v missing key %q (heterogeneous batch hazard)", pr["uid"], key)
			}
		}
	}
	if propRows[1]["zone_name"] != "example.com" || propRows[1]["rule_count"] != int64(2) {
		t.Fatalf("WAF prop row = %#v, want zone_name example.com rule_count 2", propRows[1])
	}

	if err := w.RetractCloudflareEdges(context.Background(), []string{"cf:cf1:global:cloudflare"}, "gen-1", EvidenceSource); err != nil {
		t.Fatalf("RetractCloudflareEdges() error = %v", err)
	}
	if err := w.RetractStaleCloudflareEdges(context.Background(), "cf:cf1:global:cloudflare", "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleCloudflareEdges() error = %v", err)
	}
	if len(exec.statements) != 3 {
		t.Fatalf("len(statements) = %d, want 3", len(exec.statements))
	}
	for _, stmt := range exec.statements[1:] {
		if strings.Contains(stmt.Cypher, "cloudflare_scope_id") {
			t.Fatalf("retract must not gate on node scalar cf.cloudflare_scope_id (breaks shared-UID multi-scope isolation):\n%s", stmt.Cypher)
		}
		if !strings.Contains(stmt.Cypher, "MATCH (:CloudResource)-[rel:FRONTED_BY|ROUTES_TO|IN_ZONE]->(:CloudResource)") {
			t.Fatalf("retract must match directed FRONTED_BY|ROUTES_TO|IN_ZONE edges between CloudResource nodes:\n%s", stmt.Cypher)
		}
		if !strings.Contains(stmt.Cypher, "rel.scope_id") {
			t.Fatalf("retract missing edge rel.scope_id guard:\n%s", stmt.Cypher)
		}
		if !strings.Contains(stmt.Cypher, "rel.evidence_source = $evidence_source") {
			t.Fatalf("retract missing evidence_source guard:\n%s", stmt.Cypher)
		}
	}
}

// TestWriteAndRetractCloudflareWAFRulesetConcurrentDelivery exercises concurrent
// duplicate deliveries of WAF node properties, IN_ZONE edge writes, and stale
// retracts under -race to verify there is no shared-map mutation or ordering
// drift across parallel reducer workers (#12491).
func TestWriteAndRetractCloudflareWAFRulesetConcurrentDelivery(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	w := NewCloudflareGraphWriter(exec, 4)

	nodes := []map[string]any{{
		"uid":                      "cloudflare:cf1:global:cloudflare_waf_ruleset:rs1",
		"provider":                 "cloudflare",
		"zone_id":                  "z1",
		"zone_name":                "example.com",
		"zone_uid":                 "cloudflare:cf1:global:cloudflare_zone:z1",
		"phase":                    "http_request_firewall_managed",
		"ruleset_kind":             "zone",
		"rule_count":               int64(2),
		"enabled_rule_count":       int64(1),
		"managed_ruleset_refs":     []string{"managed-owasp"},
		"action_counts_json":       `{"block":1}`,
		"rule_summaries_json":      `[{"rule_id":"r1","action":"block","enabled":true}]`,
		"rule_summaries_truncated": false,
	}}
	edges := []map[string]any{{
		"relationship_type": "IN_ZONE",
		"source_uid":        "cloudflare:cf1:global:cloudflare_waf_ruleset:rs1",
		"target_uid":        "cloudflare:cf1:global:cloudflare_zone:z1",
		"account_id":        "cf1",
		"resolution_mode":   "zone_id",
	}}

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers*3)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.WriteCloudflareNodeProperties(context.Background(), nodes, "cf:cf1:global:cloudflare", "gen-1", EvidenceSource); err != nil {
				errs <- err
				return
			}
			if err := w.WriteCloudflareEdges(context.Background(), edges, "cf:cf1:global:cloudflare", "gen-1", EvidenceSource); err != nil {
				errs <- err
				return
			}
			if err := w.RetractStaleCloudflareEdges(context.Background(), "cf:cf1:global:cloudflare", "gen-1", EvidenceSource); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent delivery error: %v", err)
	}
	if len(exec.statements) != workers*3 {
		t.Fatalf("recorded %d statements, want %d", len(exec.statements), workers*3)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployment

import (
	"context"
	"strings"
	"testing"
)

type candidateRowsGraph struct {
	rows   []map[string]any
	cypher string
	params map[string]any
}

func (g *candidateRowsGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.cypher, g.params = cypher, params
	return g.rows, nil
}

func (g *candidateRowsGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

// The scoped candidate statement keeps ORDER BY and LIMIT on the RETURN clause
// (a WITH ... ORDER BY form drops the ORDER BY on the pinned NornicDB build),
// binds its cap, and the unscoped single-row statement is still LIMIT 1.
// Decoded candidates are sorted by (id, label) and deduplicated by physical
// node identity.
func TestResolveImpactAnchorCandidatesShapeAndOrder(t *testing.T) {
	t.Parallel()
	g := &candidateRowsGraph{rows: []map[string]any{
		{"label": "Function", "id": "b", "labels": []any{"Function"}, "repo_id": "repo-b"},
		{"label": "Workload", "id": "a", "labels": []any{"Function", "Workload"}},
		{"label": "Function", "id": "a", "labels": []any{"Function", "Workload"}},
		{"label": "", "id": "c"},
	}}
	got, err := ResolveImpactAnchorCandidates(context.Background(), g, "start_id", "shared")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "a" || got[0].Label != "Function" || got[1].ID != "b" || got[1].RepoID != "repo-b" {
		t.Fatalf("candidates = %+v, want [a/Function b]", got)
	}
	if !strings.HasSuffix(g.cypher, "\nRETURN label, id, name, labels, uid, repo_id\nORDER BY id, label\nLIMIT $candidate_limit") ||
		strings.Contains(g.cypher, "WITH ") {
		t.Fatalf("candidate cypher tail = %q", g.cypher[max(0, len(g.cypher)-120):])
	}
	if g.params["candidate_limit"] != ImpactAnchorCandidateLimit || g.params["start_id"] != "shared" {
		t.Fatalf("params = %v", g.params)
	}
	if single := impactAnchorResolveCypher("start_id"); !strings.HasSuffix(single, "\nLIMIT 1") || strings.Contains(single, "ORDER BY") {
		t.Fatalf("unscoped resolve changed: %q", single[max(0, len(single)-80):])
	}
	g.rows = nil
	if got, err := ResolveImpactAnchorCandidates(context.Background(), g, "start_id", "none"); err != nil || got != nil {
		t.Fatalf("no rows = %+v, %v; want nil", got, err)
	}
}

func TestResolveImpactAnchorIncludesDNSRecordAndNormalizedMatch(t *testing.T) {
	t.Parallel()
	if strings.Contains(impactAnchorLabelDisjunction, "DNSRecord") {
		t.Fatalf("impactAnchorLabelDisjunction unexpectedly contains DNSRecord: %q", impactAnchorLabelDisjunction)
	}
	g := &candidateRowsGraph{rows: []map[string]any{
		{
			"label":   "DNSRecord",
			"id":      "dns-1",
			"name":    "api.example.com",
			"uid":     "dns-1",
			"repo_id": "repo-infra",
		},
	}}
	got, err := ResolveImpactAnchorCandidates(context.Background(), g, "start_id", " API.Example.COM. ")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Label != "DNSRecord" || got[0].RepoID != "repo-infra" || got[0].ID != "dns-1" {
		t.Fatalf("candidates = %+v, want single DNSRecord with repo_id repo-infra", got)
	}
	if g.params["start_id_normalized"] != "api.example.com" {
		t.Fatalf("start_id_normalized = %#v, want %q", g.params["start_id_normalized"], "api.example.com")
	}
	if !strings.Contains(g.cypher, "MATCH (n:DNSRecord {uid: $start_id})") {
		t.Fatalf("candidate cypher missing uid DNSRecord match:\n%s", g.cypher)
	}
	if !strings.Contains(g.cypher, "MATCH (n:DNSRecord {record_name: $start_id})") {
		t.Fatalf("candidate cypher missing record_name DNSRecord match:\n%s", g.cypher)
	}
	if !strings.Contains(g.cypher, "MATCH (n:DNSRecord {normalized_record_name: $start_id_normalized})") {
		t.Fatalf("candidate cypher missing normalized DNSRecord match:\n%s", g.cypher)
	}
	if strings.Contains(g.cypher, "MATCH (n:DNSRecord {id:") || strings.Contains(g.cypher, "MATCH (n:DNSRecord {name:") {
		t.Fatalf("candidate cypher must not seek unindexed DNSRecord id/name:\n%s", g.cypher)
	}
	if !strings.Contains(g.cypher, "coalesce(n.repo_id, n.owning_repo_id, '') AS repo_id") {
		t.Fatalf("candidate cypher missing owning_repo_id fallback:\n%s", g.cypher)
	}
	single := impactAnchorResolveCypher("start_id")
	if !strings.Contains(single, "MATCH (n:DNSRecord {uid: $start_id})") ||
		!strings.Contains(single, "MATCH (n:DNSRecord {record_name: $start_id})") ||
		!strings.Contains(single, "MATCH (n:DNSRecord {normalized_record_name: $start_id_normalized})") {
		t.Fatalf("single-row anchor resolve cypher missing indexed DNSRecord branches:\n%s", single)
	}
	if strings.Contains(single, "MATCH (n:DNSRecord {id:") || strings.Contains(single, "MATCH (n:DNSRecord {name:") {
		t.Fatalf("single-row anchor resolve cypher must not seek unindexed DNSRecord id/name:\n%s", single)
	}
	dnsAnchor := ResolvedImpactAnchor{ID: "dns-1", UID: "dns-1", Label: "DNSRecord"}
	if gotPattern := dnsAnchor.Pattern("start", "start_id"); gotPattern != "(start:DNSRecord {uid: $start_id})" {
		t.Fatalf("DNSRecord Pattern() = %q, want (start:DNSRecord {uid: $start_id})", gotPattern)
	}
}

func TestResolveImpactAnchorCandidatesPreservesDistinctLabelNodesSharingID(t *testing.T) {
	t.Parallel()
	g := &candidateRowsGraph{rows: []map[string]any{
		{
			"label":   "CloudResource",
			"id":      "payments",
			"uid":     "cr:payments",
			"name":    "payments",
			"labels":  []any{"CloudResource"},
			"repo_id": "repo-foreign",
		},
		{
			"label":   "Workload",
			"id":      "payments",
			"name":    "payments",
			"labels":  []any{"Workload"},
			"repo_id": "repo-granted",
		},
	}}
	got, err := ResolveImpactAnchorCandidates(context.Background(), g, "start_id", "payments")
	if err != nil {
		t.Fatalf("ResolveImpactAnchorCandidates: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("candidates = %+v (len %d), want 2 distinct-label nodes sharing ID %q", got, len(got), "payments")
	}
	if got[0].Label != "CloudResource" || got[0].ID != "payments" || got[0].RepoID != "repo-foreign" {
		t.Fatalf("got[0] = %+v, want CloudResource/payments/repo-foreign", got[0])
	}
	if got[1].Label != "Workload" || got[1].ID != "payments" || got[1].RepoID != "repo-granted" {
		t.Fatalf("got[1] = %+v, want Workload/payments/repo-granted", got[1])
	}
}

func TestResolveImpactAnchorCandidatesCollapsesMultiLabelNodeAcrossBranches(t *testing.T) {
	t.Parallel()
	g := &candidateRowsGraph{rows: []map[string]any{
		{
			"label":   "Workload",
			"id":      "payments",
			"uid":     "cr:payments",
			"name":    "payments",
			"labels":  []any{"CloudResource", "Workload"},
			"repo_id": "repo-a",
		},
		{
			"label":   "CloudResource",
			"id":      "payments",
			"uid":     "cr:payments",
			"name":    "payments",
			"labels":  []any{"CloudResource", "Workload"},
			"repo_id": "repo-a",
		},
	}}
	got, err := ResolveImpactAnchorCandidates(context.Background(), g, "start_id", "payments")
	if err != nil {
		t.Fatalf("ResolveImpactAnchorCandidates: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("candidates = %+v (len %d), want 1 collapsed multi-label candidate", got, len(got))
	}
	if got[0].Label != "CloudResource" || got[0].ID != "payments" || got[0].UID != "cr:payments" {
		t.Fatalf("got[0] = %+v, want CloudResource/payments/cr:payments", got[0])
	}
}

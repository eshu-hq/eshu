// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toolcatalog

import "testing"

func TestReadOnlyTools(t *testing.T) {
	t.Parallel()
	if got, want := len(ReadOnlyTools()), 219; got != want {
		t.Fatalf("len(ReadOnlyTools()) = %d, want %d", got, want)
	}
}

func TestReadOnlyToolsSnapshotNonEmpty(t *testing.T) {
	t.Parallel()
	tools := ReadOnlyTools()
	if len(tools) == 0 {
		t.Fatal("ReadOnlyTools() returned 0 tools")
	}
	seen := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if tool.Name == "" || tool.Description == "" || tool.InputSchema == nil {
			t.Fatalf("ReadOnlyTools() contains incomplete tool %+v", tool)
		}
		if seen[tool.Name] {
			t.Fatalf("ReadOnlyTools() contains duplicate tool %q", tool.Name)
		}
		seen[tool.Name] = true
	}
}

func TestResolveEvidenceContinuityTools(t *testing.T) {
	t.Parallel()
	if _, err := entries(); err != nil {
		t.Fatalf("entries() error = %v", err)
	}
	cases := map[string]string{
		"trace_deployment_chain":                   "POST /api/v0/impact/trace-deployment-chain",
		"list_supply_chain_impact_findings":        "GET /api/v0/supply-chain/impact/findings",
		"explain_supply_chain_impact":              "GET /api/v0/supply-chain/impact/explain",
		"list_secrets_iam_identity_trust_chains":   "GET /api/v0/secrets-iam/identity-trust-chains",
		"plan_developer_change":                    "POST /api/v0/impact/developer-change-plan",
		"compose_replatforming_plan":               "POST /api/v0/replatforming/plans",
		"list_observability_coverage_correlations": "GET /api/v0/observability/coverage/correlations",
		"get_documentation_evidence_packet":        "GET /api/v0/documentation/findings/{finding_id}/evidence-packet",
		"get_capability_catalog":                   "GET /api/v0/capabilities",
		"build_evidence_citation_packet":           "POST /api/v0/evidence/citations",
	}
	for tool, want := range cases {
		entry, ok := byName[tool]
		if !ok {
			t.Fatalf("tool %q missing from embedded toolcatalog snapshot", tool)
		}
		if got := entry.Method + " " + entry.Path; got != want {
			t.Errorf("tool %s route = %q, want %q", tool, got, want)
		}
	}
}

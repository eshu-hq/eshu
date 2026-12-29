// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"slices"
	"testing"
)

const (
	crossplanePackagesHTTPContextKey = "GET /api/v0/repositories/crossplane-platform-packages/context"
	crossplaneDeploysFromHTTPKey     = "POST /api/v0/relationships/edges?assert=crossplane-deploys-from"
	crossplanePackagesMCPContextKey  = "get_repo_context?assert=crossplane_packages"
)

// TestGoldenSnapshotCrossplanePackageCorrelationPinsGraphAndQueryTruth guards
// the B-12 snapshot contract for issues #12641 and #12665:
//   - rc-179 isolates Repository-[:DEPLOYS_FROM]->Repository carrying
//     CROSSPLANE_PACKAGE_INSTALL and source_tool=crossplane;
//   - rc-180 isolates Repository-[:DEPENDS_ON]->Repository carrying
//     CROSSPLANE_PACKAGE_DEPENDENCY and source_tool=crossplane;
//   - rn-crossplane-package-install-evidence-artifact and
//     rn-crossplane-package-dependency-evidence-artifact pin EvidenceArtifact
//     nodes carrying exact evidence_kind and non-empty matched_value;
//   - HTTP and MCP query shapes verify both edges, source_tool_breakdown, and
//     non-empty matched_value evidence artifacts appear in query output.
func TestGoldenSnapshotCrossplanePackageCorrelationPinsGraphAndQueryTruth(t *testing.T) {
	t.Parallel()

	snapshot, err := LoadSnapshot(goldenSnapshotPath())
	if err != nil {
		t.Fatalf("LoadSnapshot() error = %v", err)
	}

	assertCrossplaneCorrelation(t, snapshot, "rc-179", "DEPLOYS_FROM", "CROSSPLANE_PACKAGE_INSTALL")
	assertCrossplaneCorrelation(t, snapshot, "rc-180", "DEPENDS_ON", "CROSSPLANE_PACKAGE_DEPENDENCY")

	assertCrossplaneArtifactNode(
		t, snapshot,
		"rn-crossplane-package-install-evidence-artifact",
		"CROSSPLANE_PACKAGE_INSTALL",
		"acme/crossplane-config-base",
	)
	assertCrossplaneArtifactNode(
		t, snapshot,
		"rn-crossplane-package-dependency-evidence-artifact",
		"CROSSPLANE_PACKAGE_DEPENDENCY",
		"acme/crossplane-config-network",
	)

	httpCtx, ok := snapshot.QueryShapes.HTTP[crossplanePackagesHTTPContextKey]
	if !ok {
		t.Fatalf("query_shapes.http missing %q", crossplanePackagesHTTPContextKey)
	}
	mcpCtx, ok := snapshot.QueryShapes.MCP[crossplanePackagesMCPContextKey]
	if !ok {
		t.Fatalf("query_shapes.mcp missing %q", crossplanePackagesMCPContextKey)
	}
	if got := mcpToolName(crossplanePackagesMCPContextKey); got != "get_repo_context" {
		t.Fatalf("mcpToolName(%q) = %q, want get_repo_context", crossplanePackagesMCPContextKey, got)
	}
	if got := mcpCtx.Arguments["repo_id"]; got != "crossplane-platform-packages" {
		t.Fatalf("mcp repo_id = %#v, want crossplane-platform-packages", got)
	}
	if got := mcpCtx.Arguments["evidence_detail"]; got != "full" {
		t.Fatalf("mcp evidence_detail = %#v, want full (handles strips matched_value)", got)
	}

	for name, shape := range map[string]QueryShape{"http": httpCtx, "mcp": mcpCtx} {
		assertCrossplaneContextQueryShape(t, name, shape)
	}

	httpEdges, ok := snapshot.QueryShapes.HTTP[crossplaneDeploysFromHTTPKey]
	if !ok {
		t.Fatalf("query_shapes.http missing %q", crossplaneDeploysFromHTTPKey)
	}
	if got := httpEdges.RequestBody["verb"]; got != "DEPLOYS_FROM" {
		t.Errorf("http edges verb = %#v, want DEPLOYS_FROM", got)
	}
	if got := httpEdges.RequestBody["source_tool"]; got != "crossplane" {
		t.Errorf("http edges source_tool = %#v, want crossplane", got)
	}
	const goodEdges = `{"verb":"DEPLOYS_FROM","limit":10,"truncated":false,"edges":[{"source_name":"crossplane-platform-packages","target_name":"crossplane-config-base","source_tool":"crossplane"}]}`
	if finding := EvaluateQueryShape(crossplaneDeploysFromHTTPKey, httpEdges, []byte(goodEdges)); !finding.OK {
		t.Fatalf("valid crossplane DEPLOYS_FROM edges response failed: %s", finding.Detail)
	}
	const wrongToolEdges = `{"verb":"DEPLOYS_FROM","limit":10,"truncated":false,"edges":[{"source_name":"crossplane-platform-packages","target_name":"crossplane-config-base","source_tool":"argocd"}]}`
	if finding := EvaluateQueryShape(crossplaneDeploysFromHTTPKey, httpEdges, []byte(wrongToolEdges)); finding.OK {
		t.Fatalf("wrong source_tool edges response unexpectedly passed: %s", finding.Detail)
	}
}

func assertCrossplaneCorrelation(t *testing.T, snapshot Snapshot, id, relationship, evidenceKind string) {
	t.Helper()
	for _, rc := range snapshot.Graph.RequiredCorrelations {
		if rc.ID != id {
			continue
		}
		if rc.Relationship != relationship || rc.FromLabel != "Repository" || rc.ToLabel != "Repository" {
			t.Fatalf("%s = %s-[:%s]->%s, want Repository-[:%s]->Repository", id, rc.FromLabel, rc.Relationship, rc.ToLabel, relationship)
		}
		if rc.MinimumCount < 1 {
			t.Fatalf("%s minimum_count = %d, want >= 1", id, rc.MinimumCount)
		}
		if !slices.Contains(rc.EvidenceKinds, evidenceKind) {
			t.Fatalf("%s evidence_kinds = %v, want %q", id, rc.EvidenceKinds, evidenceKind)
		}
		if !slices.Contains(rc.RequiredEdgeProperties, "source_tool") {
			t.Fatalf("%s required_edge_properties = %v, want source_tool", id, rc.RequiredEdgeProperties)
		}
		if !slices.Contains(rc.AllowedEdgePropertyValues["source_tool"], "crossplane") {
			t.Fatalf("%s allowed source_tool = %v, want crossplane", id, rc.AllowedEdgePropertyValues["source_tool"])
		}
		return
	}
	t.Fatalf("snapshot required_correlations missing %s", id)
}

func assertCrossplaneArtifactNode(t *testing.T, snapshot Snapshot, id, evidenceKind, matchedValue string) {
	t.Helper()
	for _, rn := range snapshot.Graph.RequiredNodes {
		if rn.ID != id {
			continue
		}
		if rn.Label != "EvidenceArtifact" || rn.MinimumCount != 1 {
			t.Fatalf("%s = (%s, min=%d), want (EvidenceArtifact, min=1)", id, rn.Label, rn.MinimumCount)
		}
		for _, prop := range []string{"evidence_kind", "matched_value"} {
			if !slices.Contains(rn.RequiredNodeProperties, prop) {
				t.Fatalf("%s required_node_properties = %v, missing %q", id, rn.RequiredNodeProperties, prop)
			}
			if got := rn.MaximumNodePropertyCount[prop]; got != 1 {
				t.Fatalf("%s maximum_node_property_count[%q] = %d, want 1", id, prop, got)
			}
		}
		if !slices.Equal(rn.AllowedNodePropertyValues["evidence_kind"], []string{evidenceKind}) {
			t.Fatalf("%s allowed evidence_kind = %v, want [%s]", id, rn.AllowedNodePropertyValues["evidence_kind"], evidenceKind)
		}
		if !slices.Equal(rn.AllowedNodePropertyValues["matched_value"], []string{matchedValue}) {
			t.Fatalf("%s allowed matched_value = %v, want [%s]", id, rn.AllowedNodePropertyValues["matched_value"], matchedValue)
		}
		if finding := EvaluateNodeProperty(rn, "matched_value", []string{""}, rn.AllowedNodePropertyValues["matched_value"]); finding.OK {
			t.Fatalf("%s accepted empty matched_value", id)
		}
		if finding := EvaluateNodeProperty(rn, "matched_value", []string{matchedValue}, rn.AllowedNodePropertyValues["matched_value"]); !finding.OK {
			t.Fatalf("%s rejected valid matched_value %q: %s", id, matchedValue, finding.Detail)
		}
		return
	}
	t.Fatalf("snapshot required_nodes missing %s", id)
}

func assertCrossplaneContextQueryShape(t *testing.T, name string, shape QueryShape) {
	t.Helper()

	const validBody = `{
		"repository":{"id":"repository:r_cp","name":"crossplane-platform-packages"},
		"consumers":[],
		"dependency_count":2,
		"entry_points":[],
		"file_count":3,
		"infrastructure":[],
		"languages":[],
		"partial_reasons":[],
		"platform_count":0,
		"workload_count":0,
		"relationship_overview":{"outgoing":2},
		"source_tool_breakdown":{"crossplane":2},
		"relationships":[
			{"type":"DEPLOYS_FROM","target_name":"crossplane-config-base"},
			{"type":"DEPENDS_ON","target_name":"crossplane-config-network"}
		],
		"deployment_evidence":{
			"artifact_count":2,
			"artifacts":[
				{
					"evidence_kind":"CROSSPLANE_PACKAGE_INSTALL",
					"relationship_type":"DEPLOYS_FROM",
					"extractor":"crossplane",
					"path":"packages/configuration-install.yaml",
					"matched_value":"acme/crossplane-config-base",
					"target_repo_name":"crossplane-config-base"
				},
				{
					"evidence_kind":"CROSSPLANE_PACKAGE_DEPENDENCY",
					"relationship_type":"DEPENDS_ON",
					"extractor":"crossplane",
					"path":"crossplane.yaml",
					"matched_value":"acme/crossplane-config-network",
					"target_repo_name":"crossplane-config-network"
				}
			]
		}
	}`
	if finding := EvaluateQueryShape(name, shape, []byte(validBody)); !finding.OK {
		t.Fatalf("%s valid response failed: %s", name, finding.Detail)
	}

	const missingMatchedValueBody = `{
		"repository":{"id":"repository:r_cp","name":"crossplane-platform-packages"},
		"consumers":[],
		"dependency_count":2,
		"entry_points":[],
		"file_count":3,
		"infrastructure":[],
		"languages":[],
		"partial_reasons":[],
		"platform_count":0,
		"workload_count":0,
		"relationship_overview":{"outgoing":2},
		"source_tool_breakdown":{"crossplane":2},
		"relationships":[
			{"type":"DEPLOYS_FROM","target_name":"crossplane-config-base"},
			{"type":"DEPENDS_ON","target_name":"crossplane-config-network"}
		],
		"deployment_evidence":{
			"artifact_count":2,
			"artifacts":[
				{
					"evidence_kind":"CROSSPLANE_PACKAGE_INSTALL",
					"relationship_type":"DEPLOYS_FROM",
					"extractor":"crossplane",
					"path":"packages/configuration-install.yaml",
					"matched_value":"",
					"target_repo_name":"crossplane-config-base"
				},
				{
					"evidence_kind":"CROSSPLANE_PACKAGE_DEPENDENCY",
					"relationship_type":"DEPENDS_ON",
					"extractor":"crossplane",
					"path":"crossplane.yaml",
					"matched_value":"acme/crossplane-config-network",
					"target_repo_name":"crossplane-config-network"
				}
			]
		}
	}`
	if finding := EvaluateQueryShape(name, shape, []byte(missingMatchedValueBody)); finding.OK {
		t.Fatalf("%s accepted empty matched_value on CROSSPLANE_PACKAGE_INSTALL artifact", name)
	}

	const missingDependsOnBody = `{
		"repository":{"id":"repository:r_cp","name":"crossplane-platform-packages"},
		"consumers":[],
		"dependency_count":1,
		"entry_points":[],
		"file_count":3,
		"infrastructure":[],
		"languages":[],
		"partial_reasons":[],
		"platform_count":0,
		"workload_count":0,
		"relationship_overview":{"outgoing":1},
		"source_tool_breakdown":{"crossplane":1},
		"relationships":[
			{"type":"DEPLOYS_FROM","target_name":"crossplane-config-base"}
		],
		"deployment_evidence":{
			"artifact_count":1,
			"artifacts":[
				{
					"evidence_kind":"CROSSPLANE_PACKAGE_INSTALL",
					"relationship_type":"DEPLOYS_FROM",
					"extractor":"crossplane",
					"path":"packages/configuration-install.yaml",
					"matched_value":"acme/crossplane-config-base",
					"target_repo_name":"crossplane-config-base"
				}
			]
		}
	}`
	if finding := EvaluateQueryShape(name, shape, []byte(missingDependsOnBody)); finding.OK {
		t.Fatalf("%s accepted response missing DEPENDS_ON / CROSSPLANE_PACKAGE_DEPENDENCY", name)
	}
}

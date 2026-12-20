// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToxicCombinationsOpenAPIFragmentIsValidAndScoped(t *testing.T) {
	t.Parallel()

	raw := "{" + strings.TrimRight(strings.TrimSpace(Routes), ",") + "}"
	var parsed map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal security Routes fragment: %v", err)
	}
	op, ok := parsed["/api/v0/security/toxic-combinations"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/toxic-combinations operation")
	}
	if op["operationId"] != "listToxicCombinations" {
		t.Fatalf("operationId = %v, want listToxicCombinations", op["operationId"])
	}
	if scoped, ok := op["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("x-scoped-token-support = %v, want true", op["x-scoped-token-support"])
	}

	findingsOp, ok := parsed["/api/v0/security/findings"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/findings operation")
	}
	if findingsOp["operationId"] != "listCloudSecurityFindings" {
		t.Fatalf("operationId = %v, want listCloudSecurityFindings", findingsOp["operationId"])
	}
	if scoped, ok := findingsOp["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("findings x-scoped-token-support = %v, want true", findingsOp["x-scoped-token-support"])
	}
	// Pin #12857 paged filter and required response fields on GET /api/v0/security/findings.
	if !strings.Contains(Routes, `"name": "paged"`) {
		t.Fatal("findings OpenAPI must declare paged query parameter")
	}
	itemSchema := findingsOp["responses"].(map[string]any)["200"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)["findings"].(map[string]any)["items"].(map[string]any)
	reqFields := map[string]bool{}
	for _, r := range itemSchema["required"].([]any) {
		reqFields[r.(string)] = true
	}
	for _, wantReq := range []string{"paged", "incident_count"} {
		if !reqFields[wantReq] {
			t.Fatalf("findings item required missing %q: %v", wantReq, itemSchema["required"])
		}
	}
	for _, want := range []string{`"/api/v0/security/toxic-combinations"`, `"/api/v0/security/findings"`} {
		if !strings.Contains(Routes, want) || !strings.Contains(Routes, `"#/components/schemas/PaginationMetadata"`) {
			t.Fatalf("security Routes missing %s PaginationMetadata $ref", want)
		}
	}
	if !strings.Contains(Routes, "GET /api/v0/security/findings/summary") {
		t.Fatal("findings OpenAPI description must point count_security_findings rollup hint to GET /api/v0/security/findings/summary")
	}

	summaryOp, ok := parsed["/api/v0/security/findings/summary"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/findings/summary operation")
	}
	if summaryOp["operationId"] != "summarizeCloudSecurityFindings" {
		t.Fatalf("operationId = %v, want summarizeCloudSecurityFindings", summaryOp["operationId"])
	}
	if scoped, ok := summaryOp["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("findings/summary x-scoped-token-support = %v, want true", summaryOp["x-scoped-token-support"])
	}
	wantNewParams := []string{
		"until", "first_seen_since", "first_seen_until",
		"remote_ip", "principal_arn", "access_key_id", "role_session_name",
		"include_samples",
	}
	for _, tc := range []struct {
		name string
		op   map[string]any
	}{
		{"findings", findingsOp},
		{"findings/summary", summaryOp},
	} {
		rawParams, _ := tc.op["parameters"].([]any)
		seen := make(map[string]bool, len(rawParams))
		for _, p := range rawParams {
			if m, ok := p.(map[string]any); ok {
				if name, ok := m["name"].(string); ok {
					seen[name] = true
				}
			}
		}
		for _, want := range wantNewParams {
			if !seen[want] {
				t.Fatalf("%s OpenAPI parameters missing %q", tc.name, want)
			}
		}
	}
	if !strings.Contains(securityFindingsRoutes, `"is_sample"`) {
		t.Fatal("findings OpenAPI item schema missing is_sample property")
	}

	coverageOp, ok := parsed["/api/v0/security/findings/coverage"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/findings/coverage operation")
	}
	if coverageOp["operationId"] != "getCloudSecurityFindingsCoverage" {
		t.Fatalf("operationId = %v, want getCloudSecurityFindingsCoverage", coverageOp["operationId"])
	}
	if scoped, ok := coverageOp["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("findings/coverage x-scoped-token-support = %v, want true", coverageOp["x-scoped-token-support"])
	}

	cveOp, ok := parsed["/api/v0/security/cve/{cve_id}/correlation"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/cve/{cve_id}/correlation operation")
	}
	if cveOp["operationId"] != "correlateSecurityCVE" {
		t.Fatalf("operationId = %v, want correlateSecurityCVE", cveOp["operationId"])
	}
	if scoped, ok := cveOp["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("cve correlation x-scoped-token-support = %v, want true", cveOp["x-scoped-token-support"])
	}

	postureOp, ok := parsed["/api/v0/security/posture"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/posture operation")
	}
	if postureOp["operationId"] != "getSecurityPosture" {
		t.Fatalf("operationId = %v, want getSecurityPosture", postureOp["operationId"])
	}
	if scoped, ok := postureOp["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("posture x-scoped-token-support = %v, want true", postureOp["x-scoped-token-support"])
	}
	for _, want := range []string{
		"ESHU_QUERY_SECURITY_POSTURE_TIMEOUT",
		"sbom_attached_distinct_digests",
		"cloud_resources_tag_correlated",
		"cloud_resources_derived_owned",
		"k8s_workloads_live_bound",
		"k8s_workloads_gitops_synced",
	} {
		if !strings.Contains(Routes, want) {
			t.Fatalf("posture OpenAPI missing #12852 documentation token %q", want)
		}
	}

	remOp, ok := parsed["/api/v0/security/remediation/top-actions"]["get"]
	if !ok {
		t.Fatal("missing GET /api/v0/security/remediation/top-actions operation")
	}
	if remOp["operationId"] != "getTopSecurityRemediationActions" {
		t.Fatalf("operationId = %v, want getTopSecurityRemediationActions", remOp["operationId"])
	}
	if scoped, ok := remOp["x-scoped-token-support"].(bool); !ok || !scoped {
		t.Fatalf("remediation x-scoped-token-support = %v, want true", remOp["x-scoped-token-support"])
	}

	for _, tc := range []struct {
		path   string
		wantID string
	}{
		{"/api/v0/security/remediation/resources", "listSecurityRemediationResources"},
		{"/api/v0/security/network/security-groups", "listSecurityGroupsPosture"},
		{"/api/v0/cloud/security-groups/rules", "listSecurityGroupRules"},
		{"/api/v0/security/edge/cloudflare", "listCloudflareEdgePosture"},
	} {
		wave2Op, ok := parsed[tc.path]["get"]
		if !ok {
			t.Fatalf("missing GET %s operation", tc.path)
		}
		if wave2Op["operationId"] != tc.wantID {
			t.Fatalf("%s operationId = %v, want %s", tc.path, wave2Op["operationId"], tc.wantID)
		}
		if scoped, ok := wave2Op["x-scoped-token-support"].(bool); !ok || !scoped {
			t.Fatalf("%s x-scoped-token-support = %v, want true", tc.path, wave2Op["x-scoped-token-support"])
		}
	}

	for _, path := range []string{
		"/api/v0/security/compute-posture/summary",
		"/api/v0/security/compute-posture",
		"/api/v0/security/remediation/progress",
		"/api/v0/security/trusted-advisor/checks/summary",
		"/api/v0/security/trusted-advisor/checks",
		"/api/v0/security/trusted-advisor/resources",
	} {
		op, ok := parsed[path]["get"]
		if !ok {
			t.Fatalf("missing GET %s operation", path)
		}
		if scoped, ok := op["x-scoped-token-support"].(bool); !ok || !scoped {
			t.Fatalf("%s x-scoped-token-support = %v, want true", path, op["x-scoped-token-support"])
		}
	}
}

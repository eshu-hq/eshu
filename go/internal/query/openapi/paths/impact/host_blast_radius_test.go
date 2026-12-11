// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHostBlastRadiusOpenAPISchemaIncludesOwnershipEnrichment(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(HostBlastRadius), ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("HostBlastRadius fragment is not valid JSON: %v", err)
	}

	route, ok := doc["/api/v0/impact/host-blast-radius"].(map[string]any)
	if !ok {
		t.Fatal("missing /api/v0/impact/host-blast-radius path")
	}
	post := route["post"].(map[string]any)
	responses := post["responses"].(map[string]any)
	okResp := responses["200"].(map[string]any)
	content := okResp["content"].(map[string]any)
	appJSON := content["application/json"].(map[string]any)
	schema := appJSON["schema"].(map[string]any)
	props := schema["properties"].(map[string]any)

	ownership, ok := props["code_and_iac_ownership"].(map[string]any)
	if !ok {
		t.Fatal("missing code_and_iac_ownership schema")
	}
	ownershipProps, ok := ownership["properties"].(map[string]any)
	if !ok {
		t.Fatal("code_and_iac_ownership missing properties object")
	}

	for _, key := range []string{
		"status",
		"authoritative",
		"heuristic_tag_candidates",
		"owning_repo",
		"effective_owner",
		"terraform_hcl_handles",
		"deployment_pipelines",
	} {
		if _, exists := ownershipProps[key]; !exists {
			t.Errorf("code_and_iac_ownership missing property %q", key)
		}
	}

	statusProp, _ := ownershipProps["status"].(map[string]any)
	if desc, _ := statusProp["description"].(string); !strings.Contains(desc, "observed") {
		t.Errorf("code_and_iac_ownership.status description = %q, want mention of observed", desc)
	}
}

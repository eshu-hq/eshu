// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIaCResourcesOpenAPIContractKindsAndModuleFields(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(Resources), ",")
	var paths map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &paths); err != nil {
		t.Fatalf("Resources fragment is not valid JSON: %v", err)
	}

	getOp := paths["/api/v0/iac/resources"].(map[string]any)["get"].(map[string]any)
	params := getOp["parameters"].([]any)
	var gotKinds []string
	for _, raw := range params {
		param := raw.(map[string]any)
		if param["name"] == "kind" {
			for _, v := range param["schema"].(map[string]any)["enum"].([]any) {
				gotKinds = append(gotKinds, v.(string))
			}
		}
	}
	for _, want := range []string{"resource", "module", "data-source", "state-resource", "backend"} {
		found := false
		for _, got := range gotKinds {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("kind enum %v missing %q", gotKinds, want)
		}
	}

	itemProps := getOp["responses"].(map[string]any)["200"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)["resources"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	for _, key := range []string{"source", "version"} {
		if _, ok := itemProps[key]; !ok {
			t.Errorf("IaC resource item schema missing %q", key)
		}
	}
	if !strings.Contains(Routes, `"#/components/schemas/PaginationMetadata"`) {
		t.Fatal("iac Routes fragment missing PaginationMetadata $ref")
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCloudResourceAndSummaryOpenAPIContract(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(Routes), ",")
	var paths map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &paths); err != nil {
		t.Fatalf("Routes fragment is not valid JSON: %v", err)
	}

	for _, path := range []string{"/api/v0/cloud/resources", "/api/v0/cloud/resources/summary"} {
		entry, ok := paths[path].(map[string]any)
		if !ok {
			t.Fatalf("Routes missing path %q", path)
		}
		getOp, ok := entry["get"].(map[string]any)
		if !ok {
			t.Fatalf("%s missing get operation", path)
		}
		if scoped, _ := getOp["x-scoped-token-support"].(bool); !scoped {
			t.Errorf("%s missing x-scoped-token-support: true", path)
		}
	}

	summaryGet := paths["/api/v0/cloud/resources/summary"].(map[string]any)["get"].(map[string]any)
	params := summaryGet["parameters"].([]any)
	foundGroupBy := false
	for _, raw := range params {
		param := raw.(map[string]any)
		if param["name"] == "group_by" {
			foundGroupBy = true
			enum := param["schema"].(map[string]any)["enum"].([]any)
			if len(enum) != 4 {
				t.Fatalf("group_by enum len = %d, want 4 (%v)", len(enum), enum)
			}
		}
	}
	if !foundGroupBy {
		t.Fatal("/api/v0/cloud/resources/summary missing group_by parameter")
	}
}

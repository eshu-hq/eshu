// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapi

import (
	"encoding/json"
	"testing"
)

func TestSpecExposesTerraformCatalogRoutes(t *testing.T) {
	t.Parallel()

	var doc struct {
		Paths map[string]any `json:"paths"`
	}
	if err := json.Unmarshal([]byte(Spec()), &doc); err != nil {
		t.Fatalf("json.Unmarshal(Spec()) error = %v", err)
	}
	for _, route := range []string{"/api/v0/terraform/providers", "/api/v0/terraform/modules"} {
		if _, ok := doc.Paths[route]; !ok {
			t.Fatalf("OpenAPI Spec() missing %q", route)
		}
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTerraformCatalogOpenAPIFragmentParsesBothRoutes(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimRight(strings.TrimSpace(TerraformCatalog), ",")
	var paths map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &paths); err != nil {
		t.Fatalf("json.Unmarshal(TerraformCatalog) error = %v", err)
	}
	for _, route := range []string{"/api/v0/terraform/providers", "/api/v0/terraform/modules"} {
		if _, ok := paths[route]; !ok {
			t.Fatalf("TerraformCatalog fragment missing %q", route)
		}
	}
}

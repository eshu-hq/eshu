// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import "testing"

func TestTerraformProvidersAndModulesAskCatalogAnnotations(t *testing.T) {
	t.Parallel()

	routes := askRouteAnnotations()
	for _, route := range []string{"GET /api/v0/terraform/providers", "GET /api/v0/terraform/modules"} {
		ann, ok := routes[route]
		if !ok {
			t.Fatalf("route annotation missing for %q", route)
		}
		if ann.Backend != BackendPostgres {
			t.Fatalf("route %q backend = %q, want %q", route, ann.Backend, BackendPostgres)
		}
	}
	tools := askToolAnnotations()
	for _, tool := range []string{"list_terraform_providers", "list_terraform_modules"} {
		if _, ok := tools[tool]; !ok {
			t.Fatalf("tool annotation missing for %q", tool)
		}
	}
}

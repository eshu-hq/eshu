// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "testing"

func TestApplyMappedDeltaFixturesCoversTerraformCatalogSurfaces(t *testing.T) {
	t.Parallel()

	registry := []graphReadProbe{
		{identity: "api:GET /api/v0/terraform/providers"},
		{identity: "api:GET /api/v0/terraform/modules"},
		{identity: "mcp:list_terraform_providers"},
		{identity: "mcp:list_terraform_modules"},
	}
	applyMappedDeltaFixtures(registry)

	if registry[0].query["limit"] != 1 || registry[1].query["limit"] != 1 {
		t.Fatalf("API terraform catalog probes missing limit=1 query fixture: %+v", registry[:2])
	}
	if registry[2].arguments["limit"] != 1 || registry[3].arguments["limit"] != 1 {
		t.Fatalf("MCP terraform catalog probes missing limit=1 argument fixture: %+v", registry[2:])
	}
}

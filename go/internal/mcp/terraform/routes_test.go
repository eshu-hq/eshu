// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformtools

import (
	"testing"

	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteProvidersAndModules(t *testing.T) {
	t.Parallel()

	req, ok := Route(ProvidersToolName, routecontract.Arguments{
		"provider_source": "hashicorp/aws",
		"major_below":     5,
		"limit":           25,
	})
	if !ok {
		t.Fatal("Route(list_terraform_providers) handled = false, want true")
	}
	if req.Method != "GET" || req.Path != "/api/v0/terraform/providers" {
		t.Fatalf("providers route = %+v", req)
	}
	if req.Query["provider_source"] != "hashicorp/aws" || req.Query["major_below"] != "5" || req.Query["limit"] != "25" {
		t.Fatalf("providers query = %+v", req.Query)
	}

	modReq, ok := Route(ModulesToolName, routecontract.Arguments{
		"source":      "terraform-aws-modules/vpc/aws",
		"source_kind": "registry",
		"group_by":    "source",
	})
	if !ok {
		t.Fatal("Route(list_terraform_modules) handled = false, want true")
	}
	if modReq.Method != "GET" || modReq.Path != "/api/v0/terraform/modules" {
		t.Fatalf("modules route = %+v", modReq)
	}
	if modReq.Query["source"] != "terraform-aws-modules/vpc/aws" || modReq.Query["source_kind"] != "registry" || modReq.Query["group_by"] != "source" {
		t.Fatalf("modules query = %+v", modReq.Query)
	}

	if _, ok := Route("list_terraform_provider", routecontract.Arguments{}); ok {
		t.Fatal("unexpected route match for non-member tool name")
	}
}

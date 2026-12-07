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

func TestRouteForwardsWrongTypedAndNonIntegralArgsVerbatim(t *testing.T) {
	t.Parallel()

	req, ok := Route(ProvidersToolName, routecontract.Arguments{
		"provider_source": 123,
		"source_kind":     true,
		"major_below":     5.5,
		"limit":           "not-an-int",
		"group_by":        42,
	})
	if !ok {
		t.Fatal("Route(list_terraform_providers) handled = false, want true")
	}
	if req.Query["provider_source"] != "123" {
		t.Fatalf("provider_source = %q, want %q", req.Query["provider_source"], "123")
	}
	if req.Query["source_kind"] != "true" {
		t.Fatalf("source_kind = %q, want %q", req.Query["source_kind"], "true")
	}
	if req.Query["major_below"] != "5.5" {
		t.Fatalf("major_below = %q, want %q", req.Query["major_below"], "5.5")
	}
	if req.Query["limit"] != "not-an-int" {
		t.Fatalf("limit = %q, want %q", req.Query["limit"], "not-an-int")
	}
	if req.Query["group_by"] != "42" {
		t.Fatalf("group_by = %q, want %q", req.Query["group_by"], "42")
	}

	modReq, ok := Route(ModulesToolName, routecontract.Arguments{
		"source_kind": 99,
		"limit":       2.5,
		"group_by":    false,
	})
	if !ok {
		t.Fatal("Route(list_terraform_modules) handled = false, want true")
	}
	if modReq.Query["source_kind"] != "99" || modReq.Query["limit"] != "2.5" || modReq.Query["group_by"] != "false" {
		t.Fatalf("modules wrong-typed query = %+v, want all forwarded verbatim", modReq.Query)
	}
}

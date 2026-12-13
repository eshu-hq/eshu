// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownershiptools

import (
	"slices"
	"testing"

	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteDispatchesResolveResourceOwners(t *testing.T) {
	t.Parallel()

	req, handled := Route("resolve_resource_owners", routecontract.Arguments{
		"resources": []any{"arn:aws:ecr:us-east-1:123456789012:repository/orders", "acme/orders"},
		"ignored":   "extra",
	})
	if !handled {
		t.Fatal("Route(resolve_resource_owners) handled = false, want true")
	}
	if req.Method != "POST" || req.Path != "/api/v0/ownership/resolve" {
		t.Fatalf("route = %s %s, want POST /api/v0/ownership/resolve", req.Method, req.Path)
	}
	body, ok := req.Body.(map[string]any)
	if !ok {
		t.Fatalf("Body = %T, want map[string]any", req.Body)
	}
	raw, _ := body["resources"].([]any)
	got := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			got = append(got, s)
		}
	}
	want := []string{"arn:aws:ecr:us-east-1:123456789012:repository/orders", "acme/orders"}
	if !slices.Equal(got, want) {
		t.Fatalf("body.resources = %v, want %v", got, want)
	}
	if _, hasExtra := body["ignored"]; hasExtra {
		t.Fatalf("unexpected extra key forwarded in body: %#v", body)
	}

	emptyReq, handled := Route("resolve_resource_owners", routecontract.Arguments{})
	if !handled {
		t.Fatal("Route(resolve_resource_owners) with empty args handled = false, want true")
	}
	emptyBody, _ := emptyReq.Body.(map[string]any)
	if res, ok := emptyBody["resources"].([]any); !ok || len(res) != 0 {
		t.Fatalf("empty body.resources = %#v, want empty []any", emptyBody["resources"])
	}

	if _, handled := Route("list_codeowners_ownership", routecontract.Arguments{}); handled {
		t.Fatal("Route(list_codeowners_ownership) handled = true, want false")
	}
}

func TestRouteForwardsPageWindowOnlyWhenSupplied(t *testing.T) {
	t.Parallel()

	req, _ := Route("resolve_resource_owners", routecontract.Arguments{
		"resources": []any{"a", "b", "c"},
		"limit":     float64(2),
		"offset":    float64(4),
	})
	body, _ := req.Body.(map[string]any)
	if body["limit"] != 2 || body["offset"] != 4 {
		t.Fatalf("body = %#v, want limit=2 offset=4", body)
	}

	// An explicit zero is forwarded so the handler can reject it with 400.
	zero, _ := Route("resolve_resource_owners", routecontract.Arguments{
		"resources": []any{"a"},
		"limit":     float64(0),
	})
	zeroBody, _ := zero.Body.(map[string]any)
	if v, ok := zeroBody["limit"]; !ok || v != 0 {
		t.Fatalf("body = %#v, want explicit limit=0 forwarded", zeroBody)
	}

	bare, _ := Route("resolve_resource_owners", routecontract.Arguments{"resources": []any{"a"}})
	bareBody, _ := bare.Body.(map[string]any)
	if _, ok := bareBody["limit"]; ok {
		t.Fatalf("body = %#v, want no limit when omitted", bareBody)
	}
	if _, ok := bareBody["offset"]; ok {
		t.Fatalf("body = %#v, want no offset when omitted", bareBody)
	}
}

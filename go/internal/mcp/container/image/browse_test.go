// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimagetools

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteListContainerImagesContract(t *testing.T) {
	t.Parallel()

	args := routecontract.Arguments{
		"digest":        "sha256:abcdef0123456789",
		"repository_id": "oci-registry://ghcr.io/eshu-hq/api",
		"tag":           "v1.2.3",
		"limit":         float64(25),
		"offset":        float64(10),
		"ignored_extra": "drop-me",
	}
	got, handled := Route("list_container_images", args)
	if !handled {
		t.Fatal("Route(list_container_images) handled = false, want true")
	}
	want := routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/images",
		Query: map[string]string{
			"digest":        "sha256:abcdef0123456789",
			"limit":         "25",
			"offset":        "10",
			"repository_id": "oci-registry://ghcr.io/eshu-hq/api",
			"tag":           "v1.2.3",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Route(list_container_images) = %#v, want %#v", got, want)
	}

	defaults, handled := Route("list_container_images", routecontract.Arguments{})
	if !handled {
		t.Fatal("Route(list_container_images, empty) handled = false, want true")
	}
	if defaults.Path != "/api/v0/images" {
		t.Fatalf("path = %q, want /api/v0/images", defaults.Path)
	}
	if defaults.Query["limit"] != "50" || defaults.Query["offset"] != "0" {
		t.Fatalf("defaults = %#v, want limit=50 offset=0", defaults.Query)
	}
}

func TestBrowseToolsDefinition(t *testing.T) {
	t.Parallel()

	tools := BrowseTools()
	if len(tools) != 1 || tools[0].Name != "list_container_images" {
		t.Fatalf("BrowseTools() = %#v, want single list_container_images definition", tools)
	}
	schema, ok := tools[0].InputSchema.(map[string]any)
	if !ok || schema["type"] != "object" {
		t.Fatalf("schema = %#v, want object", tools[0].InputSchema)
	}
	props, _ := schema["properties"].(map[string]any)
	for _, key := range []string{"digest", "repository_id", "tag", "limit", "offset"} {
		if _, ok := props[key]; !ok {
			t.Errorf("list_container_images schema missing property %q", key)
		}
	}
}

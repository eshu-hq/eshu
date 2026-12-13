// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/annotation"
	"github.com/eshu-hq/eshu/go/internal/mcp/paging"
	"github.com/eshu-hq/eshu/go/internal/mcp/router"
)

// TestToolsListFullSurfaceIsPaged proves the full surface is never one frame:
// it spans several pages, each within the count and byte ceilings.
func TestToolsListFullSurfaceIsPaged(t *testing.T) {
	t.Parallel()
	pages := toolsListPages(t, testServer())
	if len(pages) < 2 || pages[0].NextCursor == "" {
		t.Fatalf("full surface served %d page(s), want pagination", len(pages))
	}
	for i, page := range pages {
		raw, err := json.Marshal(page)
		if err != nil {
			t.Fatalf("marshal page %d: %v", i, err)
		}
		if len(raw) > paging.MaxBytes || len(page.Tools) > paging.MaxTools || len(page.Tools) == 0 {
			t.Fatalf("page %d = %d tools, %d bytes", i, len(page.Tools), len(raw))
		}
	}
}

// TestToolsListSmallSurfacesAreOnePage keeps router and core_router clients
// that never send a cursor on a complete list.
func TestToolsListSmallSurfacesAreOnePage(t *testing.T) {
	t.Parallel()
	for _, surface := range []router.Surface{router.SurfaceRouter, router.SurfaceCoreRouter} {
		pages := toolsListPages(t, NewServer(testServer().handler, nil, WithToolSurface(surface)))
		if len(pages) != 1 || pages[0].NextCursor != "" {
			t.Errorf("surface %q = %d pages, want one without nextCursor", surface, len(pages))
		}
	}
}

// TestToolsListRejectsInvalidCursor proves a bad cursor is JSON-RPC invalid
// params and never a silent first page.
func TestToolsListRejectsInvalidCursor(t *testing.T) {
	t.Parallel()
	for _, params := range []string{`{"cursor":"nope!"}`, `{"cursor":""}`, `{"cursor":7}`, `[]`, `{"cursor":"eyJ2IjoxLCJvZmZzZXQiOjk5OTl9"}`} {
		resp := testServer().handleMessage(context.Background(),
			&jsonrpcRequest{JSONRPC: "2.0", ID: 1, Method: "tools/list", Params: json.RawMessage(params)}, "")
		if resp == nil || resp.Error == nil || resp.Error.Code != -32602 || resp.Result != nil {
			t.Errorf("tools/list params %s response = %+v, want error -32602", params, resp)
		}
	}
}

// TestToolsListAnnotatesEveryToolOnEverySurface covers the 212 registry tools
// and the two router tools.
func TestToolsListAnnotatesEveryToolOnEverySurface(t *testing.T) {
	t.Parallel()
	wantHints := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false}
	for _, surface := range []router.Surface{router.SurfaceFull, router.SurfaceRouter, router.SurfaceCoreRouter} {
		_, tools := toolsListResult(t, NewServer(testServer().handler, nil, WithToolSurface(surface)))
		if surface == router.SurfaceFull {
			tools = append(tools, router.Tools()...)
			if len(tools) != censusToolCount+2 {
				t.Fatalf("annotated population = %d, want %d", len(tools), censusToolCount+2)
			}
		}
		for _, tool := range tools {
			raw, err := json.Marshal(tool)
			if err != nil {
				t.Fatalf("marshal %q: %v", tool.Name, err)
			}
			var wire struct {
				Annotations map[string]any `json:"annotations"`
			}
			if err := json.Unmarshal(raw, &wire); err != nil {
				t.Fatalf("decode %q: %v", tool.Name, err)
			}
			want := map[string]any{"title": annotation.Title(tool.Name)}
			for k, v := range wantHints {
				want[k] = v
			}
			if !reflect.DeepEqual(wire.Annotations, want) {
				t.Errorf("surface %q tool %q annotations = %v, want %v", surface, tool.Name, wire.Annotations, want)
			}
		}
	}
}

// TestNoToolAdvertisesOutputSchema holds outputSchema off the wire. MCP clients
// reject a successful result without structuredContent when the tool declares
// an outputSchema, and the dual result shape omits structuredContent when its
// two copies exceed the response budget (dispatch_budget.go). Declaring a
// schema needs that fallback changed first.
func TestNoToolAdvertisesOutputSchema(t *testing.T) {
	t.Parallel()
	for _, tool := range append(ReadOnlyTools(), router.Tools()...) {
		if tool.OutputSchema != nil {
			t.Errorf("tool %q declares outputSchema", tool.Name)
		}
	}
}

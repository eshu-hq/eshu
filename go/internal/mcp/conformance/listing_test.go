// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp"
	"github.com/eshu-hq/eshu/go/internal/mcp/paging"
	"github.com/eshu-hq/eshu/go/internal/mcp/router"
)

// listPage is one decoded tools/list result and its serialized size.
type listPage struct {
	names      []string
	nextCursor string
	bytes      int
}

// listTools requests one tools/list page and fails on a JSON-RPC error.
func listTools(t *testing.T, h *harness, params map[string]any) listPage {
	t.Helper()
	_, decoded := h.rpc(t, "tools/list", params)
	if decoded["error"] != nil {
		t.Fatalf("tools/list %v error = %v", params, decoded["error"])
	}
	raw, err := json.Marshal(decoded["result"])
	if err != nil {
		t.Fatalf("re-encode tools/list result: %v", err)
	}
	var result struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
		NextCursor string `json:"nextCursor"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode tools/list result: %v", err)
	}
	page := listPage{nextCursor: result.NextCursor, bytes: len(raw)}
	for _, tool := range result.Tools {
		page.names = append(page.names, tool.Name)
	}
	return page
}

// walkTools follows nextCursor from the first page to the last, checking each
// page's bounds, and returns every listed name in order.
func walkTools(t *testing.T, h *harness) ([]string, int) {
	t.Helper()
	var names []string
	params := map[string]any{}
	pages := 0
	for {
		page := listTools(t, h, params)
		pages++
		if len(page.names) == 0 || len(page.names) > paging.MaxTools {
			t.Fatalf("page %d holds %d tools, want 1..%d", pages, len(page.names), paging.MaxTools)
		}
		if page.bytes > paging.MaxBytes && len(page.names) > 1 {
			t.Fatalf("page %d is %d bytes over %d tools, want <= %d", pages, page.bytes, len(page.names), paging.MaxBytes)
		}
		names = append(names, page.names...)
		if page.nextCursor == "" {
			return names, pages
		}
		if pages > 1000 {
			t.Fatal("tools/list never ended")
		}
		params = map[string]any{"cursor": page.nextCursor}
	}
}

// TestFullSurfaceToolsListPagesReproduceRegistry walks the full surface and
// requires a bounded first page with nextCursor and the exact ReadOnlyTools
// order across pages.
func TestFullSurfaceToolsListPagesReproduceRegistry(t *testing.T) {
	t.Parallel()

	h := newHarness(t, mcp.WithToolSurface(router.SurfaceFull))
	first := listTools(t, h, nil)
	if first.nextCursor == "" {
		t.Fatalf("first full-surface page lists %d tools with no nextCursor; the registry outgrew one page, so a cursor is required", len(first.names))
	}
	got, pages := walkTools(t, h)
	want := make([]string, 0, len(mcp.ReadOnlyTools()))
	for _, tool := range mcp.ReadOnlyTools() {
		want = append(want, tool.Name)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("walked %d names over %d pages, want ReadOnlyTools() order (%d names)", len(got), pages, len(want))
	}
}

// TestEverySurfaceToolsListPagesStayBounded walks each surface.
func TestEverySurfaceToolsListPagesStayBounded(t *testing.T) {
	t.Parallel()

	for _, surface := range []router.Surface{router.SurfaceFull, router.SurfaceRouter, router.SurfaceCoreRouter} {
		t.Run(string(surface), func(t *testing.T) {
			t.Parallel()

			names, _ := walkTools(t, newHarness(t, mcp.WithToolSurface(surface)))
			seen := map[string]bool{}
			for _, name := range names {
				if seen[name] {
					t.Fatalf("%s listed twice", name)
				}
				seen[name] = true
			}
		})
	}
}

// TestToolsListRejectsMalformedCursors requires JSON-RPC -32602, never a
// silent first page, for any cursor the server did not issue.
func TestToolsListRejectsMalformedCursors(t *testing.T) {
	t.Parallel()

	encode := func(payload string) string { return base64.RawURLEncoding.EncodeToString([]byte(payload)) }
	h := newHarness(t)
	for name, params := range map[string]any{
		"not base64":         map[string]any{"cursor": "%%%"},
		"not json":           map[string]any{"cursor": encode("offset")},
		"wrong version":      map[string]any{"cursor": encode(`{"v":2,"offset":1}`)},
		"offset zero":        map[string]any{"cursor": encode(`{"v":1,"offset":0}`)},
		"offset out of list": map[string]any{"cursor": encode(`{"v":1,"offset":100000}`)},
		"non-string cursor":  map[string]any{"cursor": 7},
	} {
		_, decoded := h.rpc(t, "tools/list", params)
		rpcErr, _ := decoded["error"].(map[string]any)
		if code, _ := rpcErr["code"].(float64); code != -32602 || decoded["result"] != nil {
			t.Errorf("%s: response = %v, want error -32602 and no result", name, decoded)
		}
	}
}

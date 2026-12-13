// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package paging_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
	"github.com/eshu-hq/eshu/go/internal/mcp/paging"
)

func catalog(n, descriptionBytes int) []toolcontract.ToolDefinition {
	tools := make([]toolcontract.ToolDefinition, n)
	for i := range tools {
		tools[i] = toolcontract.ToolDefinition{
			Name:        fmt.Sprintf("tool_%03d", i),
			Description: strings.Repeat("d", descriptionBytes),
			InputSchema: map[string]any{"type": "object"},
		}
	}
	return tools
}

func cursorParams(t *testing.T, cursor string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"cursor": cursor})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return raw
}

// walk follows next cursors from the first page and returns every page.
func walk(t *testing.T, tools []toolcontract.ToolDefinition) []paging.Page {
	t.Helper()
	var pages []paging.Page
	var params json.RawMessage
	for {
		page, err := paging.List(tools, params)
		if err != nil {
			t.Fatalf("List(page %d) error = %v", len(pages), err)
		}
		pages = append(pages, page)
		if page.NextCursor == "" {
			return pages
		}
		if len(pages) > len(tools) {
			t.Fatal("cursor walk does not make progress")
		}
		params = cursorParams(t, page.NextCursor)
	}
}

func requireCompleteWalk(t *testing.T, tools []toolcontract.ToolDefinition, pages []paging.Page) {
	t.Helper()
	i := 0
	for _, page := range pages {
		if page.Offset != i {
			t.Fatalf("page offset = %d, want %d", page.Offset, i)
		}
		for _, tool := range page.Tools {
			if i >= len(tools) || tool.Name != tools[i].Name {
				t.Fatalf("walk position %d = %q, out of order", i, tool.Name)
			}
			i++
		}
	}
	if i != len(tools) {
		t.Fatalf("walk returned %d tools, want %d", i, len(tools))
	}
}

func TestListSmallCatalogsHaveNoNextCursor(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 2, paging.MaxTools} {
		page, err := paging.List(catalog(n, 10), nil)
		if err != nil {
			t.Fatalf("List(%d) error = %v", n, err)
		}
		if len(page.Tools) != n || page.NextCursor != "" {
			t.Fatalf("List(%d) = %d tools, next %q", n, len(page.Tools), page.NextCursor)
		}
	}
}

func TestListBoundsPageByToolCount(t *testing.T) {
	t.Parallel()
	tools := catalog(2*paging.MaxTools+1, 10)
	pages := walk(t, tools)
	if len(pages) != 3 || len(pages[0].Tools) != paging.MaxTools || len(pages[2].Tools) != 1 {
		t.Fatalf("pages = %d, first %d", len(pages), len(pages[0].Tools))
	}
	requireCompleteWalk(t, tools, pages)
}

func TestListBoundsPageByBytes(t *testing.T) {
	t.Parallel()
	tools := catalog(40, 5000)
	pages := walk(t, tools)
	if len(pages) < 4 {
		t.Fatalf("pages = %d, want the byte ceiling to split 200 KB", len(pages))
	}
	for i, page := range pages {
		raw, err := json.Marshal(struct {
			Tools      []toolcontract.ToolDefinition `json:"tools"`
			NextCursor string                        `json:"nextCursor,omitempty"`
		}{page.Tools, page.NextCursor})
		if err != nil {
			t.Fatalf("marshal page %d: %v", i, err)
		}
		if len(raw) > paging.MaxBytes {
			t.Fatalf("page %d is %d bytes, over %d", i, len(raw), paging.MaxBytes)
		}
	}
	requireCompleteWalk(t, tools, pages)
}

func TestListAlwaysReturnsAnOversizedToolAlone(t *testing.T) {
	t.Parallel()
	tools := catalog(3, paging.MaxBytes+1)
	pages := walk(t, tools)
	if len(pages) != 3 {
		t.Fatalf("pages = %d, want one oversized tool each", len(pages))
	}
	requireCompleteWalk(t, tools, pages)
}

func TestListAcceptsParamsWithoutCursor(t *testing.T) {
	t.Parallel()
	for _, params := range []string{``, `null`, `{}`, `{"cursor":null}`, `{"_meta":{"progressToken":1}}`} {
		page, err := paging.List(catalog(2, 1), json.RawMessage(params))
		if err != nil || len(page.Tools) != 2 {
			t.Fatalf("List(params=%q) = %d tools, err %v", params, len(page.Tools), err)
		}
	}
}

func TestListRejectsInvalidCursor(t *testing.T) {
	t.Parallel()
	encode := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	cursor := func(s string) string { return `{"cursor":"` + s + `"}` }
	tests := map[string]string{
		"params not an object": `"abc"`,
		"params array":         `[]`,
		"cursor not a string":  `{"cursor":5}`,
		"empty cursor":         cursor(""),
		"not base64":           cursor("!!!"),
		"not json":             cursor(encode("hello")),
		"wrong version":        cursor(encode(`{"v":2,"offset":1}`)),
		"negative offset":      cursor(encode(`{"v":1,"offset":-1}`)),
		"zero offset":          cursor(encode(`{"v":1,"offset":0}`)),
		"offset at end":        cursor(encode(`{"v":1,"offset":3}`)),
		"offset past end":      cursor(encode(`{"v":1,"offset":99}`)),
		"extra field":          cursor(encode(`{"v":1,"offset":1,"x":1}`)),
	}
	for name, params := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := paging.List(catalog(3, 1), json.RawMessage(params))
			if !errors.Is(err, paging.ErrInvalidCursor) {
				t.Fatalf("List(%s) error = %v, want ErrInvalidCursor", params, err)
			}
		})
	}
}

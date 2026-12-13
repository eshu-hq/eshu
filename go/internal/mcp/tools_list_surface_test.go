// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/router"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func toolNames(tools []ToolDefinition) []string {
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		out = append(out, tool.Name)
	}
	return out
}

// wantSurface builds the expected tools/list names for surface over registry.
func wantSurface(registry []ToolDefinition, surface router.Surface) []string {
	switch surface {
	case router.SurfaceRouter:
		return []string{router.FindToolName, router.CallToolName}
	case router.SurfaceCoreRouter:
		core := map[string]bool{}
		for _, n := range router.CoreToolNames() {
			core[n] = true
		}
		var out []string
		for _, tool := range registry {
			if core[tool.Name] {
				out = append(out, tool.Name)
			}
		}
		return append(out, router.FindToolName, router.CallToolName)
	default:
		return toolNames(registry)
	}
}

// TestToolsListSurfaceModes covers every surface, with and without the
// production query profile, in both option orders. Hidden tools stay hidden
// in every mode because the surface applies to the profile-filtered list.
func TestToolsListSurfaceModes(t *testing.T) {
	production := filterToolsForProfile(ReadOnlyTools(), querycontract.ProfileProduction)
	tests := []struct {
		name     string
		surface  router.Surface
		profile  querycontract.QueryProfile
		surfaceB bool // apply WithToolSurface before WithQueryProfile
		registry []ToolDefinition
	}{
		{name: "full local", surface: router.SurfaceFull, registry: ReadOnlyTools()},
		{name: "router local", surface: router.SurfaceRouter, registry: ReadOnlyTools()},
		{name: "core_router local", surface: router.SurfaceCoreRouter, registry: ReadOnlyTools()},
		{name: "full production", surface: router.SurfaceFull, profile: querycontract.ProfileProduction, registry: production},
		{name: "router production", surface: router.SurfaceRouter, profile: querycontract.ProfileProduction, registry: production},
		{name: "core_router production", surface: router.SurfaceCoreRouter, profile: querycontract.ProfileProduction, registry: production},
		{name: "full production surface first", surface: router.SurfaceFull, profile: querycontract.ProfileProduction, surfaceB: true, registry: production},
		{name: "router production surface first", surface: router.SurfaceRouter, profile: querycontract.ProfileProduction, surfaceB: true, registry: production},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := []ServerOption{WithQueryProfile(tt.profile), WithToolSurface(tt.surface)}
			if tt.surfaceB {
				opts = []ServerOption{WithToolSurface(tt.surface), WithQueryProfile(tt.profile)}
			}
			s := NewServer(testServer().handler, nil, opts...)
			_, got := toolsListResult(t, s)
			if want := wantSurface(tt.registry, tt.surface); !reflect.DeepEqual(toolNames(got), want) {
				t.Fatalf("tools/list = %d tools %v, want %d tools %v", len(got), toolNames(got), len(want), want)
			}
		})
	}
}

// TestToolsListFullWithSurfaceOptionIsByteIdenticalToDefault proves the
// explicit full surface changes no byte of tools/list.
func TestToolsListFullWithSurfaceOptionIsByteIdenticalToDefault(t *testing.T) {
	defaultRaw, _ := toolsListResult(t, testServer())
	fullRaw, _ := toolsListResult(t, NewServer(testServer().handler, nil, WithToolSurface(router.SurfaceFull)))
	if string(defaultRaw) != string(fullRaw) {
		t.Fatal("explicit full surface changed tools/list bytes")
	}
}

// TestDirectToolCallStillDispatchesWhenUnlisted proves the surface changes
// advertisement only: an unlisted registered tool still dispatches.
func TestDirectToolCallStillDispatchesWhenUnlisted(t *testing.T) {
	s := NewServer(testServer().handler, nil, WithToolSurface(router.SurfaceRouter))
	_, listed := toolsListResult(t, s)
	for _, tool := range listed {
		if tool.Name == "list_indexed_repositories" {
			t.Fatal("list_indexed_repositories must be unlisted under router")
		}
	}
	params, _ := json.Marshal(mcpToolCallParams{Name: "list_indexed_repositories", Arguments: map[string]any{}})
	resp := s.handleMessage(context.Background(), &jsonrpcRequest{JSONRPC: "2.0", ID: 1, Method: "tools/call", Params: params}, "")
	if resp == nil || resp.Error != nil {
		t.Fatalf("tools/call response = %+v, want result", resp)
	}
	result, ok := resp.Result.(mcpToolResult)
	if !ok {
		t.Fatalf("result is %T, want mcpToolResult", resp.Result)
	}
	if result.IsError {
		t.Fatalf("unlisted tool call returned error result: %+v", result)
	}
}

func postToolsList(t *testing.T, s *Server, query string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp/message"+query,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	rec := httptest.NewRecorder()
	s.handleHTTPMessage(rec, req)
	body, _ := io.ReadAll(rec.Body)
	return rec.Code, string(body)
}

// walkListedNames follows nextCursor over POST /mcp/message with query and
// returns every advertised name.
func walkListedNames(t *testing.T, s *Server, query string) []string {
	t.Helper()
	var names []string
	params := ""
	for pages := 0; ; pages++ {
		req := httptest.NewRequest(http.MethodPost, "/mcp/message"+query,
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"`+params+`}`))
		rec := httptest.NewRecorder()
		s.handleHTTPMessage(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("tools/list status = %d, body %s", rec.Code, rec.Body.String())
		}
		names = append(names, listedNames(t, rec.Body.String())...)
		cursor := nextCursor(t, rec.Body.String())
		if cursor == "" {
			return names
		}
		if pages > 1000 {
			t.Fatal("tools/list walk does not terminate")
		}
		params = `,"params":` + string(toolsListCursorParams(t, cursor))
	}
}

func nextCursor(t *testing.T, body string) string {
	t.Helper()
	var decoded struct {
		Result struct {
			NextCursor string `json:"nextCursor"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return decoded.Result.NextCursor
}

func listedNames(t *testing.T, body string) []string {
	t.Helper()
	var decoded struct {
		Result struct {
			Tools []ToolDefinition `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return toolNames(decoded.Result.Tools)
}

// TestSurfaceQueryParamOverridesPerConnection proves the surface query
// parameter overrides the process setting for that request only.
func TestSurfaceQueryParamOverridesPerConnection(t *testing.T) {
	s := NewServer(testServer().handler, nil, WithToolSurface(router.SurfaceFull))
	registry := ReadOnlyTools()

	code, body := postToolsList(t, s, "?surface=router")
	if code != http.StatusOK {
		t.Fatalf("surface=router status = %d, body %s", code, body)
	}
	if got, want := listedNames(t, body), wantSurface(registry, router.SurfaceRouter); !reflect.DeepEqual(got, want) {
		t.Fatalf("override = %v, want %v", got, want)
	}

	if got, want := walkListedNames(t, s, ""), toolNames(registry); !reflect.DeepEqual(got, want) {
		t.Fatalf("override leaked into the next connection: got %d tools, want %d", len(got), len(want))
	}

	// An override beats a non-default process setting too.
	router1 := NewServer(testServer().handler, nil, WithToolSurface(router.SurfaceRouter))
	if got, want := walkListedNames(t, router1, "?surface=full"), toolNames(registry); !reflect.DeepEqual(got, want) {
		t.Fatalf("surface=full over router = %d tools, want %d", len(got), len(want))
	}
}

// TestSurfaceQueryParamRejectsUnknownValue proves an unknown surface gets a
// 400 that names the allowed values.
func TestSurfaceQueryParamRejectsUnknownValue(t *testing.T) {
	s := testServer()
	code, body := postToolsList(t, s, "?surface=everything")
	if code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", code, body)
	}
	for _, want := range []string{"full", "router", "core_router"} {
		if !strings.Contains(body, want) {
			t.Fatalf("400 body %q does not list %q", body, want)
		}
	}
}

// TestSurfaceOverrideKeepsProductionHiddenToolsHidden proves an override
// composes with the production profile.
func TestSurfaceOverrideKeepsProductionHiddenToolsHidden(t *testing.T) {
	s := NewServer(testServer().handler, nil, WithQueryProfile(querycontract.ProfileProduction))
	want := toolNames(filterToolsForProfile(ReadOnlyTools(), querycontract.ProfileProduction))
	if got := walkListedNames(t, s, "?surface=full"); !reflect.DeepEqual(got, want) {
		t.Fatalf("override under production = %d tools, want %d", len(got), len(want))
	}
}

// TestToolSurfaceSummary reports the surface, advertised count, and byte size
// the startup log carries.
func TestToolSurfaceSummary(t *testing.T) {
	s := NewServer(testServer().handler, nil, WithToolSurface(router.SurfaceRouter))
	surface, count, size := s.ToolSurfaceSummary()
	raw, _ := toolsListResult(t, s)
	if surface != router.SurfaceRouter || count != 2 || size != len(raw) {
		t.Fatalf("summary = (%q, %d, %d), want (router, 2, %d)", surface, count, size, len(raw))
	}
}

// TestSurfaceQueryParamTrimsWhitespaceLikeTheEnvSetting proves the query
// parameter agrees with ESHU_MCP_TOOL_SURFACE, which cmd/mcp-server trims:
// a padded or mixed-case value is accepted and canonicalized, a value that is
// only whitespace means "absent" so the process surface applies, and an
// unknown value is still a 400.
func TestSurfaceQueryParamTrimsWhitespaceLikeTheEnvSetting(t *testing.T) {
	registry := ReadOnlyTools()
	tests := []struct {
		name     string
		query    string
		process  router.Surface
		wantCode int
		want     []string
	}{
		{name: "padded router", query: "?surface=%20router%20", process: router.SurfaceFull, wantCode: http.StatusOK, want: wantSurface(registry, router.SurfaceRouter)},
		{name: "padded mixed case", query: "?surface=%20Core_Router", process: router.SurfaceFull, wantCode: http.StatusOK, want: wantSurface(registry, router.SurfaceCoreRouter)},
		{name: "whitespace only keeps full process surface", query: "?surface=%20%20", process: router.SurfaceFull, wantCode: http.StatusOK, want: toolNames(registry)},
		{name: "whitespace only keeps router process surface", query: "?surface=%20%20", process: router.SurfaceRouter, wantCode: http.StatusOK, want: wantSurface(registry, router.SurfaceRouter)},
		{name: "padded unknown value", query: "?surface=%20bogus%20", process: router.SurfaceFull, wantCode: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewServer(testServer().handler, nil, WithToolSurface(tt.process))
			code, body := postToolsList(t, s, tt.query)
			if code != tt.wantCode {
				t.Fatalf("status = %d, want %d; body %s", code, tt.wantCode, body)
			}
			if tt.wantCode != http.StatusOK {
				return
			}
			if got := walkListedNames(t, s, tt.query); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("listed %d tools, want %d", len(got), len(tt.want))
			}
		})
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp"
	"github.com/eshu-hq/eshu/go/internal/query/openapi"
)

// routeTemplates returns every "METHOD /path/{param}" operation in the
// served OpenAPI spec.
func routeTemplates(t *testing.T) []string {
	t.Helper()
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal([]byte(openapi.Spec()), &spec); err != nil {
		t.Fatalf("unmarshal openapi.Spec(): %v", err)
	}
	var out []string
	for path, item := range spec.Paths {
		for method := range item {
			if method == "parameters" {
				continue
			}
			out = append(out, strings.ToUpper(method)+" "+path)
		}
	}
	sort.Strings(out)
	return out
}

// matchTemplate maps a concrete request to the spec operation it hits. A
// literal segment beats a {param} segment, as the router resolves them.
func matchTemplate(templates []string, method, path string) string {
	best, bestLiterals := "", -1
	want := strings.Split(path, "/")
	for _, template := range templates {
		tMethod, tPath, _ := strings.Cut(template, " ")
		if tMethod != method {
			continue
		}
		segments := strings.Split(tPath, "/")
		if len(segments) != len(want) {
			continue
		}
		literals, ok := 0, true
		for i, segment := range segments {
			switch {
			case strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}"):
			case segment == want[i]:
				literals++
			default:
				ok = false
			}
			if !ok {
				break
			}
		}
		if ok && literals > bestLiterals {
			best, bestLiterals = template, literals
		}
	}
	return best
}

// measureBackingRoutes calls every read-only tool once through the real
// transport and returns tool -> sorted distinct spec operations it hit.
func measureBackingRoutes(t *testing.T, tools []mcp.ToolDefinition) map[string][]string {
	t.Helper()
	templates := routeTemplates(t)
	h := newHarness(t)
	out := map[string][]string{}
	for _, tool := range tools {
		_, _ = h.callTool(t, tool.Name, toolArgs(tool.Name, jsonSchema(t, tool)))
		seen := map[string]bool{}
		for _, call := range h.backend.drain() {
			route := matchTemplate(templates, call.Method, call.Path)
			if route == "" {
				route = call.Method + " " + call.Path + " (no OpenAPI operation)"
			}
			seen[route] = true
		}
		routes := make([]string, 0, len(seen))
		for route := range seen {
			routes = append(routes, route)
		}
		sort.Strings(routes)
		out[tool.Name] = routes
	}
	return out
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp"
)

// TestReadOnlyToolsDeclareListPagination is the universal tool gate: every
// mcp.ReadOnlyTools() tool is list-pagination compliant, a scalar tool backed
// by an HTTP scalar route, or on the shrink-only pending ledger.
func TestReadOnlyToolsDeclareListPagination(t *testing.T) {
	t.Parallel()

	tools := mcp.ReadOnlyTools()
	routes := measureBackingRoutes(t, tools)
	surfaces := make([]toolSurface, 0, len(tools))
	for _, tool := range tools {
		props, _ := jsonSchema(t, tool)["properties"].(map[string]any)
		surfaces = append(surfaces, toolSurface{name: tool.Name, props: props, routes: routes[tool.Name]})
		if len(routes[tool.Name]) == 0 {
			t.Errorf("%s: tools/call with its required arguments reached no query route; add a selector seed", tool.Name)
		}
	}
	r := classifyTools(surfaces, loadToolLedgers(t))
	for _, violation := range r.violations {
		t.Error(violation)
	}
	t.Logf("read-only tools: %d compliant, %d scalar, %d pending", len(r.compliant), len(r.scalar), len(r.pending))
	if len(r.compliant) == 0 {
		t.Fatal("no compliant tools; the registry did not load")
	}
}

// TestSelectorSeedsNameRegisteredTools keeps selectorSeeds free of stale
// tool names.
func TestSelectorSeedsNameRegisteredTools(t *testing.T) {
	t.Parallel()

	registered := map[string]bool{}
	for _, tool := range mcp.ReadOnlyTools() {
		registered[tool.Name] = true
	}
	for name := range selectorSeeds {
		if !registered[name] {
			t.Errorf("selectorSeeds names %s, which is not a read-only tool", name)
		}
	}
}

func fixtureTools() []toolSurface {
	bounded := map[string]any{"type": "integer", "minimum": float64(1), "maximum": float64(100)}
	window := map[string]any{
		"max_bytes":   bounded,
		"byte_offset": map[string]any{"type": "integer", "minimum": float64(0)},
		"label":       map[string]any{"type": "string"},
	}
	return []toolSurface{
		{name: "read_window", props: window, routes: []string{"POST /window"}},
		{name: "read_window_b", props: window, routes: []string{"POST /window2"}},
		{name: "list_rows", props: map[string]any{"limit": bounded, "offset": map[string]any{"type": "integer"}}, routes: []string{"GET /rows"}},
		{name: "list_loose", props: map[string]any{"limit": map[string]any{"type": "integer"}, "cursor": map[string]any{"type": "string"}}, routes: []string{"GET /loose"}},
		{name: "get_item", props: map[string]any{"id": map[string]any{"type": "string"}}, routes: []string{"GET /item/{id}"}},
		{name: "get_story", props: map[string]any{"id": map[string]any{"type": "string"}}, routes: []string{"GET /story/{id}"}},
	}
}

func fixtureToolLedgers() toolLedgers {
	return toolLedgers{
		scalar: map[string]scalarTool{"get_item": {BackingRoute: "GET /item/{id}", Reason: "one item"}},
		pending: map[string][]string{
			"list_loose":    {facetLimitMaximumAbsent, facetLimitMinimumAbsent},
			"get_story":     {facetBackingRouteNotScalar},
			"read_window_b": {facetBackingRouteNotScalar},
		},
		aliases:       map[string]limitAlias{"read_window": {Param: "max_bytes", Reason: "byte window size"}},
		continuations: map[string]continuationAlias{"read_window": {Param: "byte_offset", Reason: "byte window resume offset"}},
		httpScalar:    map[string]bool{"GET /item/{id}": true},
	}
}

func TestClassifyToolsAcceptsCleanFixture(t *testing.T) {
	t.Parallel()

	r := classifyTools(fixtureTools(), fixtureToolLedgers())
	if len(r.violations) != 0 || len(r.compliant) != 2 || len(r.scalar) != 1 || len(r.pending) != 3 {
		t.Fatalf("report = %+v, want 2 compliant, 1 scalar, 3 pending, no violations", r)
	}
}

func TestClassifyToolsRejectsMisclassification(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		mutate func(tools []toolSurface, l *toolLedgers)
		want   string
	}{
		"new non-compliant list tool": {
			mutate: func(_ []toolSurface, l *toolLedgers) { delete(l.pending, "list_loose") },
			want:   "list_loose: read-only tool is not list-pagination compliant",
		},
		"pending facet drift": {
			mutate: func(_ []toolSurface, l *toolLedgers) { l.pending["list_loose"] = []string{facetLimitMinimumAbsent} },
			want:   "list_loose: pending row records",
		},
		"stale pending row": {
			mutate: func(_ []toolSurface, l *toolLedgers) { l.pending["gone"] = []string{facetContinuationAbsent} },
			want:   "gone: stale pending ledger row",
		},
		"scalar row on list tool": {
			mutate: func(_ []toolSurface, l *toolLedgers) {
				delete(l.pending, "list_loose")
				l.scalar["list_loose"] = scalarTool{BackingRoute: "GET /loose", Reason: "r"}
			},
			want: "list_loose: scalar allowlist row declares list arguments",
		},
		"scalar tool backed by non-scalar route": {
			mutate: func(_ []toolSurface, l *toolLedgers) {
				delete(l.pending, "get_story")
				l.scalar["get_story"] = scalarTool{BackingRoute: "GET /story/{id}", Reason: "r"}
			},
			want: `get_story: backing route "GET /story/{id}" is not on the HTTP scalar allowlist`,
		},
		"scalar row names the wrong route": {
			mutate: func(tools []toolSurface, _ *toolLedgers) {
				for i := range tools {
					if tools[i].name == "get_item" {
						tools[i].routes = []string{"GET /other"}
					}
				}
			},
			want: `get_item: scalar row names backing route "GET /item/{id}" but the tool calls [GET /other]`,
		},
		"unclassified scalar-backed tool": {
			mutate: func(_ []toolSurface, l *toolLedgers) { delete(l.scalar, "get_item") },
			want:   "get_item: declares no list arguments and calls scalar route",
		},
		"alias naming an undeclared argument": {
			mutate: func(_ []toolSurface, l *toolLedgers) {
				l.aliases["list_rows"] = limitAlias{Param: "max_rows", Reason: "r"}
			},
			want: `list_rows: limit alias names "max_rows"`,
		},
		"continuation alias naming an undeclared argument": {
			mutate: func(_ []toolSurface, l *toolLedgers) {
				l.continuations["read_window"] = continuationAlias{Param: "byte_cursor", Reason: "r"}
			},
			want: `read_window: continuation alias names "byte_cursor", which the tool does not declare`,
		},
		"continuation alias without reason": {
			mutate: func(_ []toolSurface, l *toolLedgers) {
				l.continuations["read_window"] = continuationAlias{Param: "byte_offset", Reason: ""}
			},
			want: "read_window: continuation alias needs a param and a reason",
		},
		"stale continuation alias": {
			mutate: func(_ []toolSurface, l *toolLedgers) {
				l.continuations["gone"] = continuationAlias{Param: "byte_offset", Reason: "r"}
			},
			want: "gone: stale continuation alias",
		},
		"continuation alias on non-integer argument": {
			mutate: func(_ []toolSurface, l *toolLedgers) {
				l.continuations["read_window"] = continuationAlias{Param: "label", Reason: "r"}
			},
			want: `read_window: continuation alias "label" must be an integer argument with minimum >= 0`,
		},
		"continuation alias on canonical name": {
			mutate: func(_ []toolSurface, l *toolLedgers) {
				l.continuations["list_rows"] = continuationAlias{Param: "offset", Reason: "r"}
			},
			want: `list_rows: continuation alias names "offset", which already counts`,
		},
		"continuation alias on limit argument": {
			mutate: func(_ []toolSurface, l *toolLedgers) {
				l.continuations["read_window"] = continuationAlias{Param: "max_bytes", Reason: "r"}
			},
			want: `read_window: continuation alias names "max_bytes", which is the tool's limit argument`,
		},
		"continuation alias does not cover another tool": {
			mutate: func(_ []toolSurface, l *toolLedgers) { delete(l.pending, "read_window_b") },
			want:   "read_window_b: read-only tool is not list-pagination compliant (missing backing_route_not_scalar)",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tools := fixtureTools()
			l := fixtureToolLedgers()
			tc.mutate(tools, &l)
			r := classifyTools(tools, l)
			for _, violation := range r.violations {
				if len(violation) >= len(tc.want) && violation[:len(tc.want)] == tc.want {
					return
				}
			}
			t.Fatalf("violations = %v, want one starting %q", r.violations, tc.want)
		})
	}
}

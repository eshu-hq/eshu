// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/mcp"
	"github.com/eshu-hq/eshu/go/internal/mcp/router"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// partialHandlerCapabilities names the capabilities whose handler probes run
// for the honesty audit but do not count as coverage, so the capability stays
// in testdata/probe-waivers.txt. Each has a route the probes cannot drive
// honestly; the reason names it. An entry whose every route is probed is stale
// and fails TestHandlerProbesCoverEveryCapabilityRoute.
var partialHandlerCapabilities = map[string]string{
	"platform_impact.context_overview": "its repository list, context, story, stats, tree, branches and coverage " +
		"routes, its service and workload context, story and investigation routes, the graph entity inventory, " +
		"the code bundle route and the service intelligence report read content, resolved relationships, " +
		"repository refs and retirements, and the story routes issue fact_records reads whose kind is a " +
		"function argument or a LIKE pattern, which the classifier reports as unresolved",
	"code_search.exact_symbol": "POST /api/v0/entities/resolve with a repository selector reads a VALUES CTE " +
		"with a column list (WITH keys(...) AS), which the classifier misreads as read_table:keys",
	"code_search.fuzzy_symbol": "POST /api/v0/entities/resolve and GET /api/v0/entities/{entity_id}/context read " +
		"a VALUES CTE with a column list (WITH keys(...) AS), which the classifier misreads as read_table:keys",
	"relationship_evidence.drilldown": "its get_repo_context tool dispatches GET /api/v0/repositories/{repo_id}/context, " +
		"which reads content and the ManifestDependencies port; that port's constructor takes a *sql.DB the Recorder " +
		"cannot stand in for, so the route cannot be probed as production wires it",
	"platform_impact.change_surface":        topicShapeReason("POST /api/v0/impact/change-surface/investigate"),
	"platform_impact.pre_change":            topicShapeReason("POST /api/v0/impact/pre-change"),
	"platform_impact.developer_change_plan": topicShapeReason("POST /api/v0/impact/developer-change-plan"),
}

// topicShapeReason is the partial reason for an impact route whose topic and
// intent request shapes read the code-topic statement: it opens with a VALUES
// CTE with a column list (WITH terms(term) AS), which the classifier misreads
// as read_table:terms and then reports content_pool as unresolved (#11805).
func topicShapeReason(route string) string {
	return route + " with a topic or developer intent reads WITH terms(term) AS (VALUES ...) " +
		"(query/content_reader_code_topic.go), which the classifier misreads as read_table:terms plus an " +
		"unresolved content_pool read until #11805 is fixed"
}

// routeCoverageExemptions lists, per capability, a route its probes may leave
// undriven with the reason: one that answers before any read for every request
// shape. A probe of such a route issues no read, so it cannot stand in for one.
var routeCoverageExemptions = map[string]map[string]string{}

// TestHandlerProbesCoverEveryCapabilityRoute is the route half of the handler
// audit: a capability's probes count as coverage only when they drive every
// route that serves it. A route serves a capability when the query source
// attributes it (loadSourceRoutes: the handler reaches a constant equal to the
// capability id) or when one of the capability's matrix tools dispatches to it
// through the MCP router and no capability the source credits with the route
// drives it with probes that count (a waived or partial capability's probes do
// not). A probed route the source does not attribute to the capability fails
// too, so a probe cannot be filed under the wrong capability.
func TestHandlerProbesCoverEveryCapabilityRoute(t *testing.T) {
	probed := probedCapabilityRoutes(handlerProbes())
	required, toolProblems := requiredCapabilityRoutes(t, countedRoutes(probed, partialHandlerCapabilities))
	for _, problem := range toolProblems {
		t.Error(problem)
	}
	blocked := shapeBlockedCapabilities(t, declaredStores(t))
	for _, problem := range routeCoverageProblems(required, probed, partialHandlerCapabilities, routeCoverageExemptions, blocked) {
		t.Error(problem)
	}
}

// countedRoutes keeps the probed routes of the capabilities whose probes count
// as coverage: every probed capability not named in partial.
func countedRoutes(probed map[string]map[string]bool, partial map[string]string) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for capability, routes := range probed {
		if _, isPartial := partial[capability]; !isPartial {
			out[capability] = routes
		}
	}
	return out
}

// requiredCapabilityRoutes returns, for every matrix capability, the route
// patterns that serve it, and a problem for each tool request that lands on no
// route the source registers. counted holds the routes driven by probes that
// count as coverage (countedRoutes): a tool route the source credits to
// another capability is required of the tool's own capability unless one of
// the credited capabilities drives it there, so a route credited only to a
// waived or partial capability is never left unchecked.
func requiredCapabilityRoutes(t *testing.T, counted map[string]map[string]bool) (map[string]map[string]bool, []string) {
	t.Helper()
	matrix, err := capabilitycatalog.LoadMatrix(filepath.Join(repoRoot(t), "specs"))
	if err != nil {
		t.Fatalf("LoadMatrix: %v", err)
	}
	ids := map[string]bool{}
	for _, capability := range matrix.Capabilities {
		ids[capability.Capability] = true
	}
	src := loadSourceRoutes(t, ids)
	credited := map[string][]string{}
	required := map[string]map[string]bool{}
	for capability, routes := range src.byCapability {
		required[capability] = map[string]bool{}
		for route := range routes {
			required[capability][route] = true
			credited[route] = append(credited[route], capability)
		}
	}
	drivenByCredited := func(pattern string) bool {
		return slices.ContainsFunc(credited[pattern], func(capability string) bool { return counted[capability][pattern] })
	}
	mux := http.NewServeMux()
	for _, pattern := range src.patterns {
		mux.HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {})
	}
	schemas := map[string]any{}
	for _, tool := range mcp.ReadOnlyTools() {
		schemas[tool.Name] = tool.InputSchema
	}
	var problems []string
	for _, capability := range matrix.Capabilities {
		for _, tool := range capability.Tools {
			schema, ok := schemas[tool]
			if !ok {
				continue // an API surface name, not a registered MCP tool
			}
			for _, req := range toolRequests(tool, schema) {
				if strings.HasSuffix(req.URL.Path, "/") || strings.Contains(req.URL.Path, "//") {
					continue // an empty path id; dispatch refuses it before the route runs
				}
				_, pattern := mux.Handler(req)
				switch {
				case pattern == "":
					problems = append(problems, fmt.Sprintf("tool %s of %s dispatches %s %s, which no Mount in the loaded source registers: add its package to routeSourcePackages",
						tool, capability.Capability, req.Method, req.URL.Path))
				case !required[capability.Capability][pattern] && !drivenByCredited(pattern):
					if required[capability.Capability] == nil {
						required[capability.Capability] = map[string]bool{}
					}
					required[capability.Capability][pattern] = true
				}
			}
		}
	}
	return required, problems
}

// toolRequests dispatches one MCP tool through the production router with each
// of the argument maps the router itself probes with, against a handler that
// answers every request with an empty object, and returns every HTTP request
// the dispatch sent.
func toolRequests(tool string, schema any) []*http.Request {
	var requests []*http.Request
	capture := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	logger := slog.New(slog.DiscardHandler)
	for _, args := range router.RouteProbeArguments(schema) {
		_, _, _, _ = mcp.RunReadOnlyTool(context.Background(), capture, tool, args, "", logger)
	}
	return requests
}

// probedCapabilityRoutes returns, per capability, the route patterns its
// handler probes drive, read from the mux each probe mounts (serve).
func probedCapabilityRoutes(probes []handlerProbe) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, p := range probes {
		var routes []string
		ctx := context.WithValue(context.Background(), routeRecorderKey{}, &routes)
		p.run(ctx, &audit.Recorder{}, &audit.GraphRecorder{})
		if out[p.capability] == nil {
			out[p.capability] = map[string]bool{}
		}
		for _, route := range routes {
			out[p.capability][route] = true
		}
	}
	return out
}

// routeCoverageProblems is the route coverage rule as a pure function, so the
// seeded test can plant each failure. For every probed capability it reports a
// required route no probe drives (unless exempted), a probed route the
// capability does not require, a stale or misplaced exemption, and a partial
// capability with no undriven route left whose tool replay is clean too
// (shapeBlocked names the partial capabilities whose replayed tool requests
// still fail, so a request shape, not a route, can be the reason). A partial
// capability's undriven routes are its reason, not a failure.
func routeCoverageProblems(required, probed map[string]map[string]bool, partial map[string]string, exempt map[string]map[string]string, shapeBlocked map[string]bool) []string {
	var problems []string
	for _, capability := range sortedKeys(probed) {
		var missing []string
		for _, route := range sortedKeys(required[capability]) {
			if !probed[capability][route] && exempt[capability][route] == "" {
				missing = append(missing, route)
			}
		}
		for _, route := range sortedKeys(probed[capability]) {
			if !required[capability][route] {
				problems = append(problems, fmt.Sprintf("%s: a probe drives %s, which the source does not attribute to it", capability, route))
			}
		}
		_, isPartial := partial[capability]
		switch {
		case isPartial && len(missing) == 0 && !shapeBlocked[capability]:
			problems = append(problems, fmt.Sprintf("%s: every route is probed; drop its partialHandlerCapabilities entry and its waiver", capability))
		case !isPartial:
			for _, route := range missing {
				problems = append(problems, fmt.Sprintf("%s: no probe drives %s; probe it or waive the capability (partialHandlerCapabilities)", capability, route))
			}
		}
	}
	for _, capability := range sortedKeys(exempt) {
		for _, route := range sortedKeys(exempt[capability]) {
			if !required[capability][route] || probed[capability][route] {
				problems = append(problems, fmt.Sprintf("%s: exemption for %s is stale: the route is probed or does not serve it", capability, route))
			}
		}
	}
	for _, capability := range sortedKeys(partial) {
		if len(probed[capability]) == 0 {
			problems = append(problems, fmt.Sprintf("%s: partialHandlerCapabilities names a capability no handler probe drives", capability))
		}
	}
	return problems
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

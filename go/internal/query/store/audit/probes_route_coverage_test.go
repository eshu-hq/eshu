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
	"relationship_evidence.drilldown": "its get_repo_context tool dispatches GET /api/v0/repositories/{repo_id}/context, " +
		"which reads content and the ManifestDependencies port (wired through recordingDB) and which no probe of this " +
		"capability drives yet",
	"platform_impact.change_surface":        topicShapeReason("POST /api/v0/impact/change-surface/investigate"),
	"platform_impact.pre_change":            topicShapeReason("POST /api/v0/impact/pre-change"),
	"platform_impact.developer_change_plan": topicShapeReason("POST /api/v0/impact/developer-change-plan"),
}

// topicShapeReason is the partial reason for an impact route whose topic and
// intent request shapes read the code-topic statement. The statement now
// classifies cleanly: its column-list CTE (WITH terms(term) AS) is a local
// binding since #11805, and its content_pool CTE is one since the shadow rule
// matches exact content table names (#11212 lane 0c). The entry stays until
// the capability's waiver line is deleted with it (#11212 lane L5).
func topicShapeReason(route string) string {
	return route + " with a topic or developer intent reads the code-topic statement " +
		"(query/content_reader_code_topic.go); it classifies cleanly since #11212 lane 0c, and the " +
		"entry goes with the capability's waiver line in lane L5"
}

// routeCoverageExemptions lists, per capability, a route its probes may leave
// undriven with the reason: one that answers before any read for every request
// shape. A probe of such a route issues no read, so it cannot stand in for one.
// TestExemptRoutesReadNothing drives each exempt route through its wired
// handler and fails when it reads a store.
var routeCoverageExemptions = map[string]map[string]string{
	"supply_chain.impact_findings.list":                     scannerContractExemption,
	"supply_chain.impact_findings.aggregate":                scannerContractExemption,
	"supply_chain.impact_explanation.read":                  scannerContractExemption,
	"supply_chain.security_alert_reconciliations.list":      scannerContractExemption,
	"supply_chain.security_alert_reconciliations.aggregate": scannerContractExemption,
}

// scannerContractRoute serves the static vulnerability scanner read contract:
// a fixed document that names each scanner read's TruthCapability, so the
// source walk credits the route to those capabilities, but it reads no store.
const scannerContractRoute = "GET /api/v0/supply-chain/vulnerability-scanner/contract"

var scannerContractExemption = map[string]string{
	scannerContractRoute: "a static contract document (supply/chain/scanner_contract.go) that names this capability " +
		"as a TruthCapability field and answers from constants for every request shape; it reads no store",
}

// TestHandlerProbesCoverEveryCapabilityRoute is the route half of the handler
// audit: a capability's probes count as coverage only when they drive every
// route that serves it. A route serves a capability when the query source
// attributes it (loadSourceRoutes: the handler reaches a constant equal to the
// capability id) or when one of the capability's matrix tools dispatches to it
// through the MCP router and no capability the source credits with the route
// drives it with probes that count (a waived or partial capability's probes do
// not). A probed route that is neither required of the capability nor
// dispatched to by one of its own matrix tools (toolServedRoutes) fails, so a
// probe cannot be filed under the wrong capability. A probe on such a
// tool-served route that the source credits to other capabilities must also
// read within the declaration of every credited capability whose probes count
// (crossDeclarationProblems).
func TestHandlerProbesCoverEveryCapabilityRoute(t *testing.T) {
	probes := handlerProbes()
	probed := probedCapabilityRoutes(probes)
	counted := countedRoutes(probed, partialHandlerCapabilities)
	required, toolProblems := requiredCapabilityRoutes(t, counted)
	for _, problem := range toolProblems {
		t.Error(problem)
	}
	declared := declaredStores(t)
	served := toolServedRoutes(t)
	blocked := shapeBlockedCapabilities(t, declared)
	for _, problem := range routeCoverageProblems(required, served, probed, partialHandlerCapabilities, routeCoverageAllowances(), blocked) {
		t.Error(problem)
	}
	credits := sourceRoutesForMatrix(t).byCapability
	for _, problem := range crossDeclarationProblems(declared, credits, counted, served, toolRouteReads(probes, credits, served)) {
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
	var problems []string
	for _, d := range capabilityToolDispatches(matrix, src) {
		switch {
		case d.pattern == "":
			problems = append(problems, fmt.Sprintf("tool %s of %s dispatches %s %s, which no Mount in the loaded source registers: add its package to routeSourcePackages",
				d.tool, d.capability, d.method, d.path))
		case !required[d.capability][d.pattern] && !drivenByCredited(d.pattern):
			if required[d.capability] == nil {
				required[d.capability] = map[string]bool{}
			}
			required[d.capability][d.pattern] = true
		}
	}
	return required, problems
}

// toolDispatch is one HTTP request a capability's matrix MCP tool sends
// through the production router, and the source route pattern it lands on
// (empty when no loaded Mount registers it).
type toolDispatch struct {
	capability, tool, method, path, pattern string
}

// capabilityToolDispatches dispatches every registered MCP tool of every
// matrix capability with the router's own probe arguments (toolRequests) and
// resolves each request against the routes the source registers. Requests
// with an empty path id are dropped: dispatch refuses them before any route
// runs.
func capabilityToolDispatches(matrix capabilitycatalog.Matrix, src sourceRoutes) []toolDispatch {
	mux := http.NewServeMux()
	for _, pattern := range src.patterns {
		mux.HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {})
	}
	schemas := map[string]any{}
	for _, tool := range mcp.ReadOnlyTools() {
		schemas[tool.Name] = tool.InputSchema
	}
	var out []toolDispatch
	for _, capability := range matrix.Capabilities {
		for _, tool := range capability.Tools {
			schema, ok := schemas[tool]
			if !ok {
				continue // an API surface name, not a registered MCP tool
			}
			for _, req := range toolRequests(tool, schema) {
				if strings.HasSuffix(req.URL.Path, "/") || strings.Contains(req.URL.Path, "//") {
					continue
				}
				_, pattern := mux.Handler(req)
				out = append(out, toolDispatch{capability.Capability, tool, req.Method, req.URL.Path, pattern})
			}
		}
	}
	return out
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
// required route no probe drives (unless exempted), a probe request that
// matched no registered route, a probed route the capability neither requires
// nor reaches through one of its own matrix tools (toolServed, an explicit
// input: capability to the route patterns its tools dispatch to), a stale or
// misplaced exemption, and a partial
// capability with no undriven route left whose tool replay is clean too
// (shapeBlocked names the partial capabilities whose replayed tool requests
// still fail, so a request shape, not a route, can be the reason). A partial
// capability's undriven routes are its reason, not a failure.
func routeCoverageProblems(required, toolServed, probed map[string]map[string]bool, partial map[string]string, exempt map[string]map[string]string, shapeBlocked map[string]bool) []string {
	var problems []string
	for _, capability := range sortedKeys(probed) {
		var missing []string
		for _, route := range sortedKeys(required[capability]) {
			if !probed[capability][route] && exempt[capability][route] == "" {
				missing = append(missing, route)
			}
		}
		for _, route := range sortedKeys(probed[capability]) {
			switch {
			case route == "":
				problems = append(problems, fmt.Sprintf("%s: a probe request matched no registered route", capability))
			case !required[capability][route] && !toolServed[capability][route]:
				problems = append(problems, fmt.Sprintf("%s: a probe drives %s, which the source does not attribute to it "+
					"and none of its matrix tools dispatches to", capability, route))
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

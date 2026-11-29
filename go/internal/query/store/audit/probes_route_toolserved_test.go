// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// toolServedRoutes returns, per matrix capability, the route patterns its own
// registered MCP tools dispatch to through the production router: the same
// request set the requirement leg of requiredCapabilityRoutes reads. A request
// that lands on no registered route is left out, so no capability holds the
// empty pattern. A probe filed under a capability on one of these routes is not
// misfiled even when the source credits the route to another capability (the
// symbol graph capabilities reach the language query route only through
// execute_language_query).
func toolServedRoutes(t *testing.T) map[string]map[string]bool {
	t.Helper()
	matrix, err := capabilitycatalog.LoadMatrix(filepath.Join(repoRoot(t), "specs"))
	if err != nil {
		t.Fatalf("LoadMatrix: %v", err)
	}
	return toolServedFrom(capabilityToolDispatches(matrix, sourceRoutesForMatrix(t)))
}

// toolServedFrom folds tool dispatches into capability to route patterns,
// dropping a dispatch that matched no route.
func toolServedFrom(dispatches []toolDispatch) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, d := range dispatches {
		if d.pattern == "" {
			continue
		}
		if out[d.capability] == nil {
			out[d.capability] = map[string]bool{}
		}
		out[d.capability][d.pattern] = true
	}
	return out
}

// probeRead is what one handler probe drove and read: the route patterns its
// requests matched and the classified union of its SQL and graph reads.
type probeRead struct {
	capability, variant string
	routes              []string
	used                audit.Used
}

// toolRouteReads runs the probes whose capability has a tool-served route the
// source does not credit to it, the only probes crossDeclarationProblems
// checks, and returns what each drove and read.
func toolRouteReads(probes []handlerProbe, sourceCredits, toolServed map[string]map[string]bool) []probeRead {
	candidate := map[string]bool{}
	for capability, patterns := range toolServed {
		for pattern := range patterns {
			if !sourceCredits[capability][pattern] {
				candidate[capability] = true
			}
		}
	}
	var out []probeRead
	for _, p := range probes {
		if !candidate[p.capability] {
			continue
		}
		sql, graph := &audit.Recorder{}, &audit.GraphRecorder{}
		var matched []string
		p.run(context.WithValue(context.Background(), routeRecorderKey{}, &matched), sql, graph)
		out = append(out, probeRead{
			capability: p.capability, variant: p.variant, routes: matched,
			used: audit.Union(audit.Classify(sql.Statements()...), audit.ClassifyGraph(graph.Reads()...)),
		})
	}
	return out
}

// crossDeclarationProblems is the cross-declaration rule as a pure function. A
// probe of capability X on a route one of X's own tools dispatches to
// (toolServed) that the source does not credit to X (sourceCredits:
// capability to the routes the source credits it with) must read within the
// declaration of every capability the source credits with that route whose
// probes count (counted, from countedRoutes). Each credited capability is
// checked on its own, never against a union, so a read one of them omits
// fails. A failure on a route credited to several capabilities is fixed by
// resolving which capability answers the route, never by weakening the check.
func crossDeclarationProblems(declared map[string][]string, sourceCredits, counted, toolServed map[string]map[string]bool, reads []probeRead) []string {
	creditedBy := map[string][]string{}
	for capability, patterns := range sourceCredits {
		for pattern := range patterns {
			creditedBy[pattern] = append(creditedBy[pattern], capability)
		}
	}
	var problems []string
	for _, r := range reads {
		for _, route := range r.routes {
			if route == "" || !toolServed[r.capability][route] || sourceCredits[r.capability][route] {
				continue
			}
			credited := append([]string(nil), creditedBy[route]...)
			sort.Strings(credited)
			for _, other := range credited {
				if _, counts := counted[other]; !counts || other == r.capability {
					continue
				}
				for _, violation := range audit.Undeclared(declared[other], r.used) {
					problems = append(problems, fmt.Sprintf("%s / %s drives %s, which the source credits to %s: it reads %s, "+
						"which %s does not declare (%v); resolve which capability answers the route",
						r.capability, r.variant, route, other, violation, other, declared[other]))
				}
			}
		}
	}
	sort.Strings(problems)
	return problems
}

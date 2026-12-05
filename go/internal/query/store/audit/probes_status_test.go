// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
)

// probe500 is why a route still answers 500 in some probe or replay state
// after the Recorder answers as an empty database (G3), and the state it
// answers 500 in: "<graph>, <source>", where graph is "graph empty", "graph
// hit" (the generic hitRow) or "graph empty and hit", and source is "probe",
// "replay" or "probe and replay". The guard derives the state from the runs,
// so an entry whose 500s move to another state fails.
type probe500 struct {
	state string
	cause string
}

// probe500Routes lists, by route pattern, every route a registered handler
// probe or a tool replay answers with 500. It may only shrink: the ceiling
// pins its length, and a 500 on a route outside it fails, so no new probe
// may add one. The graph-hit entries are generic hitRow misfits (the README
// limit "a row no probe supplies"); every other entry must reach zero for
// #10880 acceptance criterion 1.
var probe500Routes = map[string]probe500{
	"GET /api/v0/graph/entities": {
		"graph empty and hit, probe",
		"graph one-row count: the per-kind count Cypher always returns one row, but the GraphRecorder answers no row " +
			"(\"returned 0 rows, want 1\") or hitRow (\"unknown key\")",
	},
	"GET /api/v0/index-status": {
		"graph empty, probe",
		"graph one-row count: the repository count RunSingle answers no row on the GraphRecorder",
	},
	"GET /api/v0/status/index": {
		"graph empty, probe",
		"graph one-row count: the repository count RunSingle answers no row on the GraphRecorder",
	},
	"GET /api/v0/repositories": {
		"graph empty, probe",
		"graph one-row count: the repository total RunSingle answers no row on the GraphRecorder",
	},
	"POST /api/v0/ecosystem/graph-summary": {
		"graph empty, probe and replay",
		"graph one-row count: the degree read's count row is absent on the GraphRecorder",
	},
	"POST /api/v0/admin/reindex": {
		"graph empty and hit, probe",
		"write returning a row: recordingDB answers the watermark INSERT ... RETURNING with no row " +
			"(README \"reads behind a successful write\")",
	},
	"POST /api/v0/admin/repository-retirements": {
		"graph empty and hit, probe",
		"write returning a row: the retirement INSERT ... RETURNING answers no row, which the mark reads as a conflict, " +
			"and its open-row read answers none either (README \"reads behind a successful write\")",
	},
	"POST /api/v0/impact/change-surface": {
		"graph hit, probe and replay",
		"hitRow misfit: the generic hit row's Function label is not a change surface traversal anchor",
	},
	"POST /api/v0/impact/change-surface/investigate": {
		"graph hit, probe and replay",
		"hitRow misfit: the generic hit row's Function label is not a change surface traversal anchor",
	},
	"POST /api/v0/impact/developer-change-plan": {
		"graph hit, probe and replay",
		"hitRow misfit: the generic hit row's Function label is not a change surface traversal anchor",
	},
	"POST /api/v0/impact/pre-change": {
		"graph hit, probe and replay",
		"hitRow misfit: the generic hit row's Function label is not a change surface traversal anchor",
	},
	"POST /api/v0/impact/entity-map": {
		"graph hit, probe",
		"hitRow misfit: the resolved hit row carries no typed traversal anchor",
	},
	"POST /api/v0/impact/resource-investigation": {
		"graph hit, probe and replay",
		"hitRow misfit: the resolved hit row has no supported infrastructure label",
	},
}

// probe500Ceiling pins the length of probe500Routes. Lower it with every
// entry a fix retires; never raise it.
const probe500Ceiling = 13

// served500 is one 500 a run recorded: its route, the graph state, whether a
// replay (not a handler probe) served it, and the run that did.
type served500 struct {
	pattern, label string
	hit, replay    bool
	body           string
}

// registered500s returns every 500 the registered handler probes and the tool
// replay recorded.
func registered500s(t *testing.T) []served500 {
	t.Helper()
	var out []served500
	for _, r := range registeredProbeRuns() {
		for _, s := range r.statuses {
			if s.code == http.StatusInternalServerError {
				out = append(out, served500{s.pattern, r.probe.capability + " / " + r.probe.variant, s.hit, false, s.body})
			}
		}
	}
	covered, _ := replayedCapabilities()
	for _, r := range toolReplays(t, covered) {
		for _, s := range r.statuses {
			if s.code == http.StatusInternalServerError {
				out = append(out, served500{s.pattern, r.capability + " " + r.tool + " " + r.method + " " + r.target, s.hit, true, s.body})
			}
		}
	}
	return out
}

// probe500Problems is G3 as a pure function: a 500 on a route the list does
// not name, an entry whose derived state differs from its tag, an entry with
// no cause, a stale entry, and a list longer than its ceiling.
func probe500Problems(served []served500, routes map[string]probe500, ceiling int) []string {
	type seen struct{ empty, hit, probe, replay bool }
	byRoute := map[string]*seen{}
	var problems []string
	reported := map[string]bool{}
	for _, s := range served {
		if _, ok := routes[s.pattern]; !ok {
			if !reported[s.pattern] {
				reported[s.pattern] = true
				problems = append(problems, fmt.Sprintf("G3: %s answers 500 (%s, %s); fix the probe or the read, "+
					"probe500Routes may only shrink", s.pattern, s.label, s.body))
			}
			continue
		}
		state := byRoute[s.pattern]
		if state == nil {
			state = &seen{}
			byRoute[s.pattern] = state
		}
		state.hit, state.empty = state.hit || s.hit, state.empty || !s.hit
		state.replay, state.probe = state.replay || s.replay, state.probe || !s.replay
	}
	for _, pattern := range sortedKeys(routes) {
		entry := routes[pattern]
		if strings.TrimSpace(entry.cause) == "" {
			problems = append(problems, fmt.Sprintf("G3: probe500Routes entry %s has no cause", pattern))
		}
		state := byRoute[pattern]
		if state == nil {
			problems = append(problems, fmt.Sprintf("G3: probe500Routes entry %s is stale: no run answers 500; "+
				"delete it and lower probe500Ceiling", pattern))
			continue
		}
		graph := map[[2]bool]string{{true, false}: "graph empty", {false, true}: "graph hit", {true, true}: "graph empty and hit"}[[2]bool{state.empty, state.hit}]
		source := map[[2]bool]string{{true, false}: "probe", {false, true}: "replay", {true, true}: "probe and replay"}[[2]bool{state.probe, state.replay}]
		if got := graph + ", " + source; got != entry.state {
			problems = append(problems, fmt.Sprintf("G3: probe500Routes entry %s is tagged %q but answers 500 in %q", pattern, entry.state, got))
		}
	}
	switch {
	case len(routes) > ceiling:
		problems = append(problems, fmt.Sprintf("G3: probe500Routes has %d entries, over its ceiling %d; it may only shrink", len(routes), ceiling))
	case len(routes) < ceiling:
		problems = append(problems, fmt.Sprintf("G3: probe500Routes has %d entries, below its ceiling %d; lower probe500Ceiling to %d so the shrink holds",
			len(routes), ceiling, len(routes)))
	}
	sort.Strings(problems)
	return problems
}

// TestNoProbeAnswers500OutsideItsListedState runs G3 over every registered
// handler probe and tool replay.
func TestNoProbeAnswers500OutsideItsListedState(t *testing.T) {
	for _, problem := range probe500Problems(registered500s(t), probe500Routes, probe500Ceiling) {
		t.Error(problem)
	}
}

// TestProbe500GuardCatchesEachPlantedFailure is the seeded RED/GREEN pair for
// G3. GREEN: the real runs pass the real list. RED: a 500 on an unlisted
// route, a 500 outside an entry's tagged state, a stale entry, an entry with
// no cause, and a list over or below its ceiling each fail.
func TestProbe500GuardCatchesEachPlantedFailure(t *testing.T) {
	served := registered500s(t)
	if got := probe500Problems(served, probe500Routes, probe500Ceiling); len(got) != 0 {
		t.Fatalf("GREEN: the real runs fail G3: %v", got)
	}
	const route = "GET /api/v0/planted"
	planted := append(slices.Clone(served), served500{pattern: route, label: "planted", hit: true})
	wantProblem := func(name string, problems []string, fragment string) {
		t.Helper()
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, fragment) }) {
			t.Errorf("RED %s: want a problem containing %q, got %v", name, fragment, problems)
		}
	}
	wantProblem("unlisted 500", probe500Problems(planted, probe500Routes, probe500Ceiling), route+" answers 500")

	routes := map[string]probe500{}
	for pattern, entry := range probe500Routes {
		routes[pattern] = entry
	}
	routes[route] = probe500{"graph empty, probe", "planted"}
	wantProblem("state mismatch", probe500Problems(planted, routes, probe500Ceiling+1), `is tagged "graph empty, probe" but answers 500 in "graph hit, probe"`)
	wantProblem("over the ceiling", probe500Problems(planted, routes, probe500Ceiling), "over its ceiling")
	wantProblem("below the ceiling", probe500Problems(served, probe500Routes, probe500Ceiling+1),
		fmt.Sprintf("lower probe500Ceiling to %d", len(probe500Routes)))
	routes[route] = probe500{"graph hit, probe", " "}
	wantProblem("no cause", probe500Problems(planted, routes, probe500Ceiling+1), route+" has no cause")
	wantProblem("stale entry", probe500Problems(served, routes, probe500Ceiling+1), route+" is stale")
}

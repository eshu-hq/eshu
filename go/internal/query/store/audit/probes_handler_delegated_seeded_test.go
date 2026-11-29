// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/ask"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// seedDelegated is the capability id the delegated seeded pairs plant under.
const seedDelegated = "ask.natural_language_answer"

// hasProblem reports whether any problem contains fragment.
func hasProblem(problems []string, fragment string) bool {
	return slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, fragment) })
}

// askAnswerProbe is the real JSON answer probe.
func askAnswerProbe(t *testing.T) delegatedProbe {
	t.Helper()
	for _, p := range askDelegatedProbes() {
		if p.variant == "JSON answer" {
			return p
		}
	}
	t.Fatal("askDelegatedProbes has no JSON answer probe")
	return delegatedProbe{}
}

// sourcePatterns returns every registered route pattern of the real tree.
func sourcePatterns(t *testing.T) []string {
	t.Helper()
	capabilities := map[string]bool{}
	for capability := range declaredStores(t) {
		capabilities[capability] = true
	}
	return loadSourceRoutes(t, capabilities).patterns
}

// TestDelegatedRuleNeedsAnInnerDispatch is the seeded pair for "zero inner
// requests means status_fixed". RED: BuildAskHandler on a provider that
// answers at once dispatches nothing and fails. GREEN: the real answer probe
// dispatches exactly the requests the production router builds for its two
// scripted calls, in both the JSON and the SSE variant.
func TestDelegatedRuleNeedsAnInnerDispatch(t *testing.T) {
	patterns := sourcePatterns(t)
	silent := delegatedProbe{
		capability: seedDelegated, variant: "answers without tools", body: askAnswerProbe(t).body,
		build: func(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
			return askHandler(scriptedProvider(nil), true)
		},
	}
	if got := delegatedProbeProblems([]delegatedProbe{silent}, patterns); !hasProblem(got, "dispatched no inner request") {
		t.Errorf("RED: a delegated probe with zero inner dispatches passes: %v", got)
	}
	for _, p := range askDelegatedProbes() {
		if got := delegatedProbeProblems([]delegatedProbe{p}, patterns); len(got) != 0 {
			t.Errorf("GREEN: %s fails: %v", p.variant, got)
		}
		if p.refusal {
			continue
		}
		_, inner := driveDelegated(p, false)
		var want []innerRequest
		for _, call := range p.calls {
			want = append(want, routerRequests(call)...)
		}
		if len(inner) != len(want) || len(inner) < 2 {
			t.Errorf("GREEN: %s dispatched %v, want the router's %v", p.variant, inner, want)
		}
	}
}

// TestDelegatedRuleCatchesAnUnregisteredInnerRoute plants a route table
// without the code search route the scripted find_code call lands on. GREEN:
// the real route table registers every inner request.
func TestDelegatedRuleCatchesAnUnregisteredInnerRoute(t *testing.T) {
	patterns := sourcePatterns(t)
	var missing []string
	for _, pattern := range patterns {
		if !strings.Contains(pattern, "/api/v0/code/search") {
			missing = append(missing, pattern)
		}
	}
	if len(missing) == len(patterns) {
		t.Fatal("the route table has no code search route to remove")
	}
	probe := askAnswerProbe(t)
	if got := delegatedProbeProblems([]delegatedProbe{probe}, missing); !hasProblem(got, "which no registered route serves") {
		t.Errorf("RED: an inner request to an unregistered route passes: %v", got)
	}
	if got := delegatedProbeProblems([]delegatedProbe{probe}, patterns); len(got) != 0 {
		t.Errorf("GREEN: the real route table fails: %v", got)
	}
}

// TestDelegatedRuleComparesWithTheRouter plants a probe that claims a
// find_code call with a different limit than the provider issues: the inner
// request is not the router's request for the claimed call, and the claimed
// request is never sent.
func TestDelegatedRuleComparesWithTheRouter(t *testing.T) {
	probe := askAnswerProbe(t)
	claimed := slices.Clone(probe.calls)
	claimed[0] = scriptedCall{tool: "find_code", args: map[string]any{"query": "handler", "repo_id": canonicalProbeRepo, "limit": 7}}
	probe.calls = claimed
	got := delegatedProbeProblems([]delegatedProbe{probe}, sourcePatterns(t))
	if !hasProblem(got, "does not build for any scripted call") || !hasProblem(got, "never dispatched scripted request") {
		t.Errorf("RED: an inner request that differs from the router's passes: %v", got)
	}
}

// readingAsker is a planted ask.Asker that reads the SQL recorder, only under
// a scoped grant when scopedOnly is set, so the pair proves every no-read
// variant runs.
type readingAsker struct {
	sql        *audit.Recorder
	scopedOnly bool
}

func (a readingAsker) read(r *http.Request) {
	if _, scoped := auth.AuthContextFromContext(r.Context()); scoped || !a.scopedOnly {
		_, _ = a.sql.QueryContext(r.Context(), "SELECT scope_id FROM ingestion_scopes")
	}
}

func (a readingAsker) Ask(r *http.Request, _ string) (ask.AskAnswer, error) {
	a.read(r)
	return ask.AskAnswer{Prose: "planted"}, nil
}

func (a readingAsker) AskStream(r *http.Request, _ string, _ func(ask.AskStreamEvent)) (ask.AskAnswer, error) {
	a.read(r)
	return ask.AskAnswer{Prose: "planted"}, nil
}

// TestDelegatedRuleCatchesAPlantedAskerRead plants an Asker that reads a
// structural table (classified to no store), unscoped and only under a scoped
// grant. RED: the delegated rule and the no-store handler rule both report the
// read. GREEN: the real answer probe reads nothing in any variant.
func TestDelegatedRuleCatchesAPlantedAskerRead(t *testing.T) {
	declared := map[string][]string{seedDelegated: {delegatedToken}}
	noStore := map[string]bool{seedDelegated: true}
	for _, scopedOnly := range []bool{false, true} {
		planted := delegatedProbe{
			capability: seedDelegated, variant: "planted read", body: askAnswerProbe(t).body, refusal: true,
			build: func(sql *audit.Recorder, _ *audit.GraphRecorder, _ bool) mounter {
				return &ask.Handler{Asker: readingAsker{sql: sql, scopedOnly: scopedOnly}}
			},
		}
		planted.status = http.StatusOK
		if got := delegatedProbeProblems([]delegatedProbe{planted}, nil); !hasProblem(got, "a delegated handler reads no store itself") {
			t.Errorf("RED (scoped only %v): a planted Asker read passes the delegated rule: %v", scopedOnly, got)
		}
		got := handlerProbeProblems(declared, noStore, noReadVariants(planted.noStore()))
		if !hasProblem(got, "but declares only delegated") {
			t.Errorf("RED (scoped only %v): a planted Asker read passes the no-store rule: %v", scopedOnly, got)
		}
	}
	answer := askAnswerProbe(t)
	if got := handlerProbeProblems(declared, noStore, noReadVariants(answer.noStore())); len(got) != 0 {
		t.Errorf("GREEN: the real answer probe fails the no-store rule: %v", got)
	}
}

// TestDelegatedKindMustMatchTheDeclaration is the probe-kind pair.
func TestDelegatedKindMustMatchTheDeclaration(t *testing.T) {
	delegated := map[string][]string{seedDelegated: {delegatedToken}}
	if got := delegatedKindProblems(delegated, map[string]bool{seedDelegated: true}, nil); !hasProblem(got, "a plain no-store probe drives it") {
		t.Errorf("RED: a [delegated] capability under a plain no-store probe passes: %v", got)
	}
	fixed := map[string][]string{seedDelegated: {statusFixed}}
	both := map[string]bool{seedDelegated: true}
	if got := delegatedKindProblems(fixed, both, both); !hasProblem(got, "a delegated probe drives it but it declares") {
		t.Errorf("RED: a delegated probe under [status_fixed] passes: %v", got)
	}
	if got := delegatedKindProblems(delegated, both, both); len(got) != 0 {
		t.Errorf("GREEN: a delegated probe under [delegated] fails: %v", got)
	}
}

// TestDelegatedAllowListGuard is the allow-list pair: an unlisted delegated
// row, a stale entry (wrong declaration, not waived; or missing from the
// matrix), an entry with no answer probe and a second entry each fail; the
// listed, probed entry passes whether flipped or still waived.
func TestDelegatedAllowListGuard(t *testing.T) {
	allow := map[string]string{seedDelegated: "reason"}
	answered := map[string]bool{seedDelegated: true}
	flipped := map[string][]string{seedDelegated: {delegatedToken}}
	cases := []struct {
		name     string
		declared map[string][]string
		allow    map[string]string
		answered map[string]bool
		waived   []string
		want     string
	}{
		{"unlisted", map[string][]string{seedDelegated: {delegatedToken}, "other.cap": {delegatedToken}}, allow, answered, nil, "other.cap declares delegated but is not in"},
		{"stale declaration", map[string][]string{seedDelegated: {"graph"}}, allow, answered, nil, "is stale: it declares [graph]"},
		{"stale id", map[string][]string{}, allow, answered, nil, "the matrix has no such capability"},
		{"no probe", flipped, allow, nil, nil, "has no delegated answer probe"},
		{
			"second entry",
			map[string][]string{seedDelegated: {delegatedToken}, "other.cap": {delegatedToken}},
			map[string]string{seedDelegated: "reason", "other.cap": "reason"},
			map[string]bool{seedDelegated: true, "other.cap": true},
			nil, "needs a new arbiter ruling",
		},
		{"no reason", flipped, map[string]string{seedDelegated: " "}, answered, nil, "states no reason"},
	}
	for _, c := range cases {
		if got := delegatedAllowListProblems(c.declared, c.allow, c.answered, c.waived); !hasProblem(got, c.want) {
			t.Errorf("RED %s: want a problem naming %q, got %v", c.name, c.want, got)
		}
	}
	if got := delegatedAllowListProblems(flipped, allow, answered, nil); len(got) != 0 {
		t.Errorf("GREEN: a flipped, listed, probed entry fails: %v", got)
	}
	waived := map[string][]string{seedDelegated: {statusFixed}}
	if got := delegatedAllowListProblems(waived, allow, answered, []string{seedDelegated}); len(got) != 0 {
		t.Errorf("GREEN: a listed entry still waived before its flip fails: %v", got)
	}
}

// TestDelegatedPortPinCatchesAnExtraField plants a handler with a store port.
func TestDelegatedPortPinCatchesAnExtraField(t *testing.T) {
	type plantedHandler struct {
		Asker  ask.Asker
		Logger any
		Store  *audit.Recorder
	}
	if got := structFieldProblems(reflect.TypeFor[plantedHandler](), askHandlerFields); !hasProblem(got, "has exported field Store") {
		t.Errorf("RED: an extra Handler field passes: %v", got)
	}
	if got := structFieldProblems(reflect.TypeFor[ask.Handler](), askHandlerFields); len(got) != 0 {
		t.Errorf("GREEN: ask.Handler fails its pin: %v", got)
	}
}

// TestDelegatedPortPinCatchesASecondLiteral plants an aliased ask.Handler
// literal and a new() outside askwiring, and an unqualified literal inside the
// ask package.
func TestDelegatedPortPinCatchesASecondLiteral(t *testing.T) {
	builder := "package askwiring\nimport \"" + askImportPath + "\"\nfunc b() *ask.Handler { return &ask.Handler{} }\n"
	sources := map[string][]byte{"go/internal/askwiring/askwiring.go": []byte(builder)}
	if got := literalSiteProblems(handlerLiteralSites(sources)); len(got) != 0 {
		t.Errorf("GREEN: the one askwiring literal fails: %v", got)
	}
	planted := map[string]string{
		"go/cmd/other/main.go":              "package main\nimport q \"" + askImportPath + "\"\nvar h = q.Handler{}\n",
		"go/cmd/other/new.go":               "package main\nimport \"" + askImportPath + "\"\nvar h = new(ask.Handler)\n",
		"go/internal/query/ask/override.go": "package ask\nvar h = &Handler{}\n",
	}
	for path, src := range planted {
		withPlant := map[string][]byte{"go/internal/askwiring/askwiring.go": []byte(builder), path: []byte(src)}
		if got := literalSiteProblems(handlerLiteralSites(withPlant)); len(got) == 0 {
			t.Errorf("RED: a second ask.Handler site in %s passes", path)
		}
	}
}

// TestDelegatedReachPinCatchesAnOrphanAndAStaleEntry is the reach pair.
func TestDelegatedReachPinCatchesAnOrphanAndAStaleEntry(t *testing.T) {
	tools := []string{"ask", "owned_tool", "orphan_tool"}
	owned := map[string]bool{"owned_tool": true}
	if got := reachProblems(tools, owned, nil); !hasProblem(got, "orphan_tool has no owning matrix capability") || len(got) != 1 {
		t.Errorf("RED: an unlisted orphan tool passes (or ask is not exempt): %v", got)
	}
	if got := reachProblems(tools, owned, []string{"orphan_tool", "owned_tool", "gone_tool"}); len(got) != 2 {
		t.Errorf("RED: stale entries (an owned tool, a removed tool) pass: %v", got)
	}
	if got := reachProblems(tools, owned, []string{"orphan_tool"}); len(got) != 0 {
		t.Errorf("GREEN: the exact orphan list fails: %v", got)
	}
}

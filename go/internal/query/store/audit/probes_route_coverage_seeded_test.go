// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// seededRouteSource is a handler package with one route per attribution rule
// deriveSourceRoutes applies: a gate on a named constant, a gate reached
// through a wrapper and a helper, a capability mentioned only behind an
// interface call (not attributed), and a constant that is not a capability.
const seededRouteSource = `package seeded

import "net/http"

const gatedCapability = "cap.gated"

type store interface{ Read() string }

type impl struct{}

func (impl) Read() string { return "cap.store" }

type H struct{ s store }

func (h *H) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /a", h.a)
	mux.HandleFunc("GET /b", wrap(h.b))
	mux.HandleFunc("GET /c", func(http.ResponseWriter, *http.Request) { _ = h.s.Read() })
	mux.HandleFunc("GET /d", h.d)
}

func wrap(f http.HandlerFunc) http.HandlerFunc { return f }

func (h *H) a(http.ResponseWriter, *http.Request) { _ = gate(gatedCapability) }

func (h *H) b(http.ResponseWriter, *http.Request) { helper() }

func helper() { _ = gate("cap.helper") }

func gate(string) bool { return false }

func (h *H) d(http.ResponseWriter, *http.Request) { _ = "not.a.capability" }
`

// TestSourceRouteDerivationAttributesSeededGates is the seeded pair for
// deriveSourceRoutes: it loads seededRouteSource as its own module and requires
// the exact attribution, so a derivation that stops following helpers or
// function values (RED: cap.helper loses GET /b) or follows interface calls
// into a store (RED: cap.store gains GET /c) fails here.
func TestSourceRouteDerivationAttributesSeededGates(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module seeded\n\ngo 1.24\n")
	write("seeded.go", seededRouteSource)
	pkgs, err := loadRoutePackages(dir, "./...")
	if err != nil {
		t.Fatalf("load seeded module: %v", err)
	}
	got := deriveSourceRoutes(pkgs, map[string]bool{"cap.gated": true, "cap.helper": true, "cap.store": true})
	if want := []string{"GET /a", "GET /b", "GET /c", "GET /d"}; !slices.Equal(got.patterns, want) {
		t.Fatalf("patterns = %v, want %v", got.patterns, want)
	}
	want := map[string][]string{"cap.gated": {"GET /a"}, "cap.helper": {"GET /b"}}
	if len(got.byCapability) != len(want) {
		t.Fatalf("attributed capabilities = %v, want %v", got.byCapability, want)
	}
	for capability, routes := range want {
		if have := slices.Sorted(maps.Keys(got.byCapability[capability])); !slices.Equal(have, routes) {
			t.Errorf("%s routes = %v, want %v", capability, have, routes)
		}
	}
	// The holders behind each attribution (sectionRoutes pins them): a method
	// renders as package.Type.Method and a function as package.Function.
	wantHolders := map[string]map[string][]string{"GET /a": {"cap.gated": {"seeded.H.a"}}, "GET /b": {"cap.helper": {"seeded.helper"}}}
	for route, byCapability := range wantHolders {
		for capability, holders := range byCapability {
			if have := slices.Sorted(maps.Keys(got.holders[route][capability])); !slices.Equal(have, holders) {
				t.Errorf("%s %s holders = %v, want %v", route, capability, have, holders)
			}
		}
	}
}

// TestRouteCoverageGuardCatchesAnUnprobedRoute is the seeded pair for
// routeCoverageProblems on the real tree: GREEN on the probes as they are, and
// RED for each planted violation (a dropped probe of a required route, a probe
// filed under the wrong capability, a stale exemption, a partial entry whose
// routes are all probed, and a partial entry with no probe).
func TestRouteCoverageGuardCatchesAnUnprobedRoute(t *testing.T) {
	probed := probedCapabilityRoutes(registeredProbeRuns())
	required, _ := requiredCapabilityRoutes(t, countedRoutes(probed, partialHandlerCapabilities))
	blocked := shapeBlockedCapabilities(t, declaredStores(t))
	if got := routeCoverageProblems(required, toolServedRoutes(t), probed, partialHandlerCapabilities, routeCoverageAllowances(), blocked); len(got) != 0 {
		t.Fatalf("GREEN: the guard fails on the probes as they are: %v", got)
	}
	const deadCode, crossRepo = "code_quality.dead_code", "POST /api/v0/code/dead-code/cross-repo"
	const catalog = "platform_impact.catalog"
	clone := func() map[string]map[string]bool {
		out := map[string]map[string]bool{}
		for capability, routes := range probed {
			out[capability] = maps.Clone(routes)
		}
		return out
	}
	cases := map[string]struct {
		probed  map[string]map[string]bool
		partial map[string]string
		exempt  map[string]map[string]string
		want    string
	}{
		"dropped probe": {
			probed: func() map[string]map[string]bool { p := clone(); delete(p[deadCode], crossRepo); return p }(),
			want:   deadCode + ": no probe drives " + crossRepo,
		},
		"probe under the wrong capability": {
			probed: func() map[string]map[string]bool { p := clone(); p[catalog][crossRepo] = true; return p }(),
			want:   catalog + ": a probe drives " + crossRepo + ", which the source does not attribute to it",
		},
		"stale exemption": {
			exempt: map[string]map[string]string{deadCode: {crossRepo: "planted"}},
			want:   deadCode + ": exemption for " + crossRepo + " is stale",
		},
		"partial entry with every route probed": {
			partial: map[string]string{deadCode: "planted"},
			want:    deadCode + ": every route is probed",
		},
		"partial entry with no probe": {
			partial: map[string]string{"code_search.not_probed": "planted"},
			want:    "code_search.not_probed: partialHandlerCapabilities names a capability no handler probe drives",
		},
	}
	for name, tc := range cases {
		p, partial, exempt := tc.probed, tc.partial, tc.exempt
		if p == nil {
			p = probed
		}
		if partial == nil {
			partial = partialHandlerCapabilities
		}
		if exempt == nil {
			exempt = routeCoverageAllowances()
		}
		problems := routeCoverageProblems(required, toolServedRoutes(t), p, partial, exempt, blocked)
		if !slices.ContainsFunc(problems, func(problem string) bool { return strings.HasPrefix(problem, tc.want) }) {
			t.Errorf("RED %s: want a problem starting %q, got %v", name, tc.want, problems)
		}
	}
}

// TestAuditCatchesTheRouteCoverageDeclarations is the seeded RED/GREEN pair for
// the declarations the route coverage guard forced: the cross-repository dead
// code route reads the resolved relationship tables, and the repository content
// route resolves its repository selector in the graph. Each fails under the
// declaration without the added stores and passes under the matrix.
func TestAuditCatchesTheRouteCoverageDeclarations(t *testing.T) {
	declared := declaredStores(t)
	cases := map[string][]string{
		"code_quality.dead_code":     {audit.ReadTablePrefix + "resolved_relationships", audit.ReadTablePrefix + "relationship_generations"},
		"code_search.content_search": {audit.StoreGraph},
	}
	for capability, added := range cases {
		used := usedByHandlerCapability(t, capability)
		var old []string
		for _, store := range declared[capability] {
			if !slices.Contains(added, store) {
				old = append(old, store)
			}
		}
		red := map[string]bool{}
		for _, violation := range audit.UndeclaredFor(capability, old, used) {
			red[violation.Store] = true
		}
		for _, store := range added {
			if !red[store] {
				t.Errorf("RED: %s under the declaration without %s did not fail on it; got %v", capability, store, red)
			}
		}
		if got := audit.UndeclaredFor(capability, declared[capability], used); len(got) != 0 {
			t.Errorf("GREEN: %s still fails under the matrix declaration %v: %v", capability, declared[capability], got)
		}
	}
}

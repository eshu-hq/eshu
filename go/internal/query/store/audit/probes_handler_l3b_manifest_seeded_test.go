// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// kindKeyBacks pins fact_records aliases whose kind predicate is one arm of
// an OR whose other arm re-reads rows by stable_fact_key. The canary accepts
// the alias only in the statement its fragment names. Each reason says where
// the keys come from and why they stay inside a declared kind.
var kindKeyBacks = []kindJoinBack{
	{
		"WHERE fact.fact_kind IN ('repository', 'repositoryFact') OR fact.stable_fact_key = ANY($3::text[])", "fact",
		"the delta overlay inputs read (deltaOverlayInputsQuery): its OR arm re-reads the delta's rows by the stable keys " +
			"of the base candidates the same read selected under its own kind predicate (the manifest base page filters " +
			"fact_kind = 'content_entity'); a stable key carries its kind as a prefix (content_entity:...), so a key-back " +
			"row has the candidate's kind, and the other arm names the repository kinds",
	},
}

// manifestCorrection is the declaration manifest.dependencies.list carried
// before its handler probes (#11212) and the one they prove. The handler has
// no graph port and the capability no MCP tool, so [graph] named a store the
// route never reads. The read serves git content_entity collector facts
// through the delta overlay, whose inputs read names the repository collector
// kinds; a superseded base runs the retention prune probe on
// generation_retention_events, whose answer decides whether the base is
// refused.
var manifestCorrection = struct{ before, after []string }{
	before: []string{"graph"},
	after:  []string{"fact_records_collector", "read_table:generation_retention_events"},
}

// TestManifestProbeReachesEveryRead pins that the seeded manifest probes walk
// every statement of the read and that the seed is what reaches them: with the
// seeded delta answer the route issues the active page, the delta targets, the
// base page, the base lookup, the freshness lookup and the overlay inputs (and
// the prune probe for a superseded base), and answers 200; on an empty
// database only the active page, targets and freshness run.
func TestManifestProbeReachesEveryRead(t *testing.T) {
	f := manifestSQLFragments
	target := "/api/v0/repository/manifest-dependencies?repository_id=" + canonicalProbeRepo
	for _, tc := range []struct {
		name   string
		answer sqlAnswer
		want   []string
		absent []string
	}{
		{
			"empty database", nil,
			[]string{f.activePage, f.targets, f.freshness},
			[]string{f.basePage, f.baseLookup, f.pruneProbe, f.overlayInputs},
		},
		{
			"active base", manifestDeltaAnswer("active"),
			[]string{f.activePage, f.targets, f.basePage, f.baseLookup, f.freshness, f.overlayInputs},
			[]string{f.pruneProbe},
		},
		{
			"superseded base", manifestDeltaAnswer("superseded"),
			[]string{f.activePage, f.targets, f.basePage, f.baseLookup, f.pruneProbe, f.freshness, f.overlayInputs},
			nil,
		},
	} {
		rec := &audit.Recorder{}
		mux := http.NewServeMux()
		wiredManifestDependenciesHandlerAnswering(rec, tc.answer).Mount(mux)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil))
		if response.Code != http.StatusOK {
			t.Errorf("%s: status %d, want 200: %s", tc.name, response.Code, response.Body.String())
		}
		if tc.answer != nil && !strings.Contains(response.Body.String(), "left-pad") {
			t.Errorf("%s: the overlaid base dependency is missing from the page: %s", tc.name, response.Body.String())
		}
		var sent []string
		for _, statement := range rec.Statements() {
			sent = append(sent, statement.SQL)
		}
		issued := func(fragment string) bool {
			return slices.ContainsFunc(sent, func(sql string) bool { return strings.Contains(sql, fragment) })
		}
		for _, fragment := range tc.want {
			if !issued(fragment) {
				t.Errorf("%s: no statement carries %q", tc.name, fragment)
			}
		}
		for _, fragment := range tc.absent {
			if issued(fragment) {
				t.Errorf("%s: a statement carries %q, which this state must not reach", tc.name, fragment)
			}
		}
	}
}

// TestAuditCatchesTheManifestDeclaration is the seeded RED/GREEN pair for the
// manifest.dependencies.list correction. RED: the old [graph] declaration
// fails on every store the probes read. GREEN: the matrix names exactly the
// corrected set and the probes read nothing outside it, with no unresolved
// read; and the probes read every store the correction names, so neither
// token is declared without a probe that needs it.
func TestAuditCatchesTheManifestDeclaration(t *testing.T) {
	var used audit.Used
	for _, p := range handlerProbes() {
		if p.capability == manifestCapability {
			probeUsed, _ := handlerUsed(p)
			used = audit.Union(used, probeUsed)
		}
	}
	if len(used.Unresolved) != 0 {
		t.Errorf("unresolved manifest reads: %v", used.Unresolved)
	}
	for _, store := range manifestCorrection.after {
		if _, ok := used.Stores[store]; !ok {
			t.Errorf("no manifest probe reads %s", store)
		}
		if !slices.ContainsFunc(audit.Undeclared(manifestCorrection.before, used), func(v audit.Violation) bool {
			return v.Store == store
		}) {
			t.Errorf("RED: the old declaration %v does not fail on %s", manifestCorrection.before, store)
		}
	}
	if violations := audit.Undeclared(manifestCorrection.after, used); len(violations) != 0 {
		t.Errorf("GREEN: the corrected declaration fails: %v", violations)
	}
	got := slices.Sorted(slices.Values(declaredStores(t)[manifestCapability]))
	if want := slices.Sorted(slices.Values(manifestCorrection.after)); !slices.Equal(got, want) {
		t.Errorf("the matrix declares %v for %s, want %v", got, manifestCapability, want)
	}
}

// TestKindCanaryAcceptsOnlyThePinnedKeyBack is the seeded RED/GREEN pair for
// the kindKeyBacks pin. RED: the overlay inputs statement the seeded manifest
// probe records fails the canary with no pin, and with the pin moved to
// another alias. GREEN: the pin accepts it, and only that alias.
func TestKindCanaryAcceptsOnlyThePinnedKeyBack(t *testing.T) {
	rec := &audit.Recorder{}
	serve(context.Background(), wiredManifestDependenciesHandlerAnswering(rec, manifestDeltaAnswer("active")),
		"/api/v0/repository/manifest-dependencies?repository_id="+canonicalProbeRepo, "")
	var overlay []canaryStatement
	for _, statement := range rec.Statements() {
		if strings.Contains(statement.SQL, manifestSQLFragments.overlayInputs) {
			overlay = append(overlay, canaryStatement{"manifest overlay inputs", statement.SQL, statement.Args})
		}
	}
	if len(overlay) != 1 {
		t.Fatalf("recorded %d overlay inputs statements, want 1", len(overlay))
	}
	if problems := kindCanaryProblems(overlay, nil, nil); len(problems) == 0 {
		t.Error("RED: the canary accepts the overlay key-back with no pin")
	}
	moved := []kindJoinBack{{kindKeyBacks[0].statement, "other", kindKeyBacks[0].reason}}
	if problems := kindCanaryProblems(overlay, moved, nil); !slices.ContainsFunc(problems, func(p string) bool {
		return strings.Contains(p, `alias "fact"`)
	}) {
		t.Errorf("RED: a pin on another alias accepts alias fact: %v", problems)
	}
	if problems := kindCanaryProblems(overlay, kindKeyBacks, nil); len(problems) != 0 {
		t.Errorf("GREEN: the pinned key-back fails the canary: %v", problems)
	}
}

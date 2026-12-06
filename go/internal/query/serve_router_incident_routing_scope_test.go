// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query_test

import (
	"database/sql/driver"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// TestCoreRouterIncidentContextScopedAppliedAndObservedRoutingStayInScope is
// the #11848 review F6 and #11852 regression: applied routing matches Terraform
// state facts in every state scope and observed routing matches PagerDuty
// service facts in every account scope. A scoped caller gets no applied routing
// and binds its anchor scope ($4) and declared grants ($3/$4) before LIMIT so
// only the observation from the incident's own PagerDuty scope returns.
func TestCoreRouterIncidentContextScopedAppliedAndObservedRoutingStayInScope(t *testing.T) {
	t.Parallel()

	repo := testutil.IncidentRuntimeRepositoryID
	rec, recorder := coreIncidentRoute(t,
		scopedIncidentAnswers(repo, testutil.IncidentRuntimeOptions{}),
		scopedIncidentContext([]string{repo}, nil),
		scopedIncidentQuery,
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	requireBodyOmits(t, rec.Body.String(),
		testutil.IncidentAppliedRoutingStateAddress, testutil.IncidentAppliedRoutingScopeID,
		testutil.IncidentObservedForeignSourceURL, testutil.IncidentObservedForeignScopeID,
	)
	response := decodeIncidentEnvelope(t, rec)
	requireIncidentEdgeMissing(t, response, model.IncidentSlotAppliedRouting)
	requireIncidentEdgePresent(t, response, model.IncidentSlotLiveRouting)
	if !strings.Contains(rec.Body.String(), testutil.IncidentObservedOwnSourceURL) {
		t.Fatalf("scoped body missing the incident's own observation %q: %s",
			testutil.IncidentObservedOwnSourceURL, rec.Body.String())
	}
	requireGrantBound(t, recorder, "declared routing",
		queryContains(testutil.IncidentDeclaredRoutingQueryFragment),
		testutil.IncidentDeclaredRoutingGrantArgIndex, repo)
	requireEmptyGrantArrayAt(t, recorder, "declared routing scope grant",
		queryContains(testutil.IncidentDeclaredRoutingQueryFragment),
		testutil.IncidentDeclaredRoutingScopeGrantArgIndex)
	requireObservedScopeBound(t, recorder, testutil.IncidentAnchorScopeID)
}

// TestCoreRouterIncidentContextScopedDeclaredRoutingBindsScopeGrant proves
// declared routing also binds AllowedScopeIDs ($4) before LIMIT when a scoped
// caller holds the declaration repository via its scope grant.
func TestCoreRouterIncidentContextScopedDeclaredRoutingBindsScopeGrant(t *testing.T) {
	t.Parallel()

	repo := testutil.IncidentRuntimeRepositoryID
	rec, recorder := coreIncidentRoute(t,
		scopedIncidentAnswers(repo, testutil.IncidentRuntimeOptions{}),
		scopedIncidentContext([]string{repo}, []string{testutil.IncidentDeclaredRoutingRepositoryID}),
		scopedIncidentQuery,
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	testutil.AssertIncidentEdge(t, decodeIncidentEnvelope(t, rec).EvidencePath,
		model.IncidentSlotIntendedRouting, model.IncidentTruthExact)
	requireGrantBound(t, recorder, "declared routing repo grant",
		queryContains(testutil.IncidentDeclaredRoutingQueryFragment),
		testutil.IncidentDeclaredRoutingGrantArgIndex, repo)
	requireGrantBound(t, recorder, "declared routing scope grant",
		queryContains(testutil.IncidentDeclaredRoutingQueryFragment),
		testutil.IncidentDeclaredRoutingScopeGrantArgIndex, testutil.IncidentDeclaredRoutingRepositoryID)
	requireObservedScopeBound(t, recorder, testutil.IncidentAnchorScopeID)
}

// TestCoreRouterIncidentContextUnscopedRoutingSeesEveryScope keeps the
// unscoped answer whole: declared and observed reads bind empty grant/scope
// arguments, and the applied state address and the other account's observation
// both arrive.
func TestCoreRouterIncidentContextUnscopedRoutingSeesEveryScope(t *testing.T) {
	t.Parallel()

	rec, recorder := coreIncidentRoute(t, testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeOptions{}), nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{
		testutil.IncidentAppliedRoutingStateAddress, testutil.IncidentObservedForeignSourceURL,
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("unscoped body missing %q: %s", want, rec.Body.String())
		}
	}
	requireIncidentEdgePresent(t, decodeIncidentEnvelope(t, rec), model.IncidentSlotAppliedRouting)
	requireEmptyGrantArrayAt(t, recorder, "unscoped declared routing repo grant",
		queryContains(testutil.IncidentDeclaredRoutingQueryFragment),
		testutil.IncidentDeclaredRoutingGrantArgIndex)
	requireEmptyGrantArrayAt(t, recorder, "unscoped declared routing scope grant",
		queryContains(testutil.IncidentDeclaredRoutingQueryFragment),
		testutil.IncidentDeclaredRoutingScopeGrantArgIndex)
	requireObservedScopeBound(t, recorder, "")
}

func requireEmptyGrantArrayAt(
	t *testing.T,
	recorder *testutil.ScopeQueryerRecorder,
	name string,
	match func(query string, args []driver.Value) bool,
	argIndex int,
) {
	t.Helper()
	queries := recorder.Queries()
	seen := 0
	for i, args := range recorder.Args() {
		if !match(queries[i], args) {
			continue
		}
		seen++
		if len(args) <= argIndex {
			t.Fatalf("%s read has %d args, want arg at index %d", name, len(args), argIndex)
		}
		if _, empty := testutil.GrantArrayContains(args[argIndex], ""); !empty {
			t.Fatalf("%s arg = %v, want empty grant array", name, args[argIndex])
		}
	}
	if seen == 0 {
		t.Fatalf("%s read was not issued", name)
	}
}

func requireObservedScopeBound(t *testing.T, recorder *testutil.ScopeQueryerRecorder, wantScope string) {
	t.Helper()
	queries := recorder.Queries()
	seen := 0
	for i, args := range recorder.Args() {
		if !strings.Contains(queries[i], testutil.IncidentObservedRoutingQueryFragment) {
			continue
		}
		seen++
		if len(args) <= testutil.IncidentObservedRoutingScopeArgIndex {
			t.Fatalf("observed routing read has %d args, want scope at index %d",
				len(args), testutil.IncidentObservedRoutingScopeArgIndex)
		}
		got, ok := args[testutil.IncidentObservedRoutingScopeArgIndex].(string)
		if !ok || got != wantScope {
			t.Fatalf("observed routing scope arg = %#v, want %q", args[testutil.IncidentObservedRoutingScopeArgIndex], wantScope)
		}
	}
	if seen == 0 {
		t.Fatalf("observed routing read was not issued")
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// TestCoreRouterIncidentContextScopedAppliedAndObservedRoutingStayInScope is
// the #11848 review F6 regression: applied routing matches Terraform state
// facts in every state scope and observed routing matches PagerDuty service
// facts in every account scope. A scoped caller gets no applied routing and
// only the observation from the incident's own PagerDuty scope.
func TestCoreRouterIncidentContextScopedAppliedAndObservedRoutingStayInScope(t *testing.T) {
	t.Parallel()

	repo := testutil.IncidentRuntimeRepositoryID
	rec, _ := coreIncidentRoute(t,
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
}

// TestCoreRouterIncidentContextUnscopedRoutingSeesEveryScope keeps the
// unscoped answer whole: the applied state address and the other account's
// observation both arrive.
func TestCoreRouterIncidentContextUnscopedRoutingSeesEveryScope(t *testing.T) {
	t.Parallel()

	rec, _ := coreIncidentRoute(t, testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeOptions{}), nil, "")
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
}

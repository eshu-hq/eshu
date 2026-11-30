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

// TestCoreRouterIncidentContextScopedReviewReadsNothing is the #11848
// review F2 regression: the pull-request and work-item reads bind the grant
// before the limit (#11871), so a scoped caller granted only the incident's
// owning repository reads neither out-of-grant row and both slots report
// missing.
func TestCoreRouterIncidentContextScopedReviewReadsNothing(t *testing.T) {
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
		testutil.IncidentReviewPullRequestRepository, testutil.IncidentReviewWorkItemSummary)
	response := decodeIncidentEnvelope(t, rec)
	requireIncidentEdgePresent(t, response, model.IncidentSlotCommit)
	requireIncidentEdgeMissing(t, response, model.IncidentSlotPullRequest)
	requireIncidentEdgeMissing(t, response, model.IncidentSlotWorkItem)
	// The reads must still run (grants are enforced in SQL, not by skipping
	// the read) and must not take the unscoped path: both grant arrays empty
	// reads every row, so a scoped call must bind at least one.
	seen := false
	for i, q := range recorder.Queries() {
		if !strings.Contains(q, testutil.IncidentPullRequestQueryFragment) {
			continue
		}
		seen = true
		args := recorder.Args()[i]
		if len(args) <= 3 {
			t.Fatalf("pull-request read has %d args, want grant arrays at 2 and 3", len(args))
		}
		_, reposEmpty := testutil.GrantArrayContains(args[2], "")
		_, scopesEmpty := testutil.GrantArrayContains(args[3], "")
		if reposEmpty && scopesEmpty {
			t.Fatalf("pull-request read bound empty grants for a scoped caller")
		}
	}
	if !seen {
		t.Fatalf("pull-request read was not issued")
	}
}

// TestCoreRouterIncidentContextUnscopedReviewAndRoutingUnchanged keeps the
// unscoped answer whole: review and declared routing evidence still arrive.
func TestCoreRouterIncidentContextUnscopedReviewAndRoutingUnchanged(t *testing.T) {
	t.Parallel()

	rec, _ := coreIncidentRoute(t, testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeOptions{}), nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	response := decodeIncidentEnvelope(t, rec)
	requireIncidentEdgePresent(t, response, model.IncidentSlotPullRequest)
	requireIncidentEdgePresent(t, response, model.IncidentSlotWorkItem)
	routing := testutil.AssertIncidentEdge(t, response.EvidencePath, model.IncidentSlotIntendedRouting, model.IncidentTruthExact)
	if got := routing.Value["repo_id"]; got != testutil.IncidentDeclaredRoutingRepositoryID {
		t.Fatalf("intended_routing repo_id = %q, want %q", got, testutil.IncidentDeclaredRoutingRepositoryID)
	}
	for _, want := range []string{testutil.IncidentReviewPullRequestRepository, testutil.IncidentReviewWorkItemSummary} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("unscoped body missing %q", want)
		}
	}
}

// TestCoreRouterIncidentContextScopedDeclaredRoutingFollowsGrant is the
// #11848 review F3 regression: a Terraform PagerDuty declaration in an
// ungranted repository stays out of a scoped answer; a granted one stays in.
func TestCoreRouterIncidentContextScopedDeclaredRoutingFollowsGrant(t *testing.T) {
	t.Parallel()

	repo := testutil.IncidentRuntimeRepositoryID
	for _, tc := range []struct {
		name    string
		grant   []string
		present bool
	}{
		{name: "declaration repository not granted", grant: []string{repo}},
		{name: "declaration repository granted", grant: []string{repo, testutil.IncidentDeclaredRoutingRepositoryID}, present: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec, _ := coreIncidentRoute(t,
				scopedIncidentAnswers(repo, testutil.IncidentRuntimeOptions{}),
				scopedIncidentContext(tc.grant, nil),
				scopedIncidentQuery,
			)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
			response := decodeIncidentEnvelope(t, rec)
			if tc.present {
				testutil.AssertIncidentEdge(t, response.EvidencePath, model.IncidentSlotIntendedRouting, model.IncidentTruthExact)
				return
			}
			requireIncidentEdgeMissing(t, response, model.IncidentSlotIntendedRouting)
			requireBodyOmits(t, rec.Body.String(),
				testutil.IncidentDeclaredRoutingRepositoryID, testutil.IncidentDeclaredRoutingPath)
		})
	}
}

// TestCoreRouterIncidentContextScopedAmbiguousLinkHidesCandidates covers
// review F5: the ambiguous-link edge names catalog entities no grant check
// covers, so a scoped caller gets the ambiguity without the candidates.
func TestCoreRouterIncidentContextScopedAmbiguousLinkHidesCandidates(t *testing.T) {
	t.Parallel()

	repo := testutil.IncidentRuntimeRepositoryID
	answers := append(scopedIncidentAnswers(repo, testutil.IncidentRuntimeOptions{})[:1],
		testutil.IncidentRuntimeAnswers(2, testutil.IncidentRuntimeOptions{})...)
	for _, tc := range []struct {
		name       string
		scoped     bool
		candidates int
	}{
		{name: "scoped", scoped: true, candidates: 0},
		{name: "unscoped", candidates: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, rawQuery := scopedIncidentContext([]string{repo}, nil), scopedIncidentQuery
			if !tc.scoped {
				ctx, rawQuery = nil, ""
			}
			rec, _ := coreIncidentRoute(t, answers, ctx, rawQuery)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
			edge := testutil.AssertIncidentEdge(t, decodeIncidentEnvelope(t, rec).EvidencePath,
				model.IncidentSlotDeployable, model.IncidentTruthAmbiguous)
			if got := len(edge.Candidates); got != tc.candidates {
				t.Fatalf("ambiguous candidates = %d, want %d", got, tc.candidates)
			}
			if tc.scoped {
				requireBodyOmits(t, rec.Body.String(), "component:default/checkout-api-0")
			}
		})
	}
}

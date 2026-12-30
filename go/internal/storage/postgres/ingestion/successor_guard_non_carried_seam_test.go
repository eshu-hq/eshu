// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"testing"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/carry"
)

// TestSuccessorObserverForScopeTracksNonCarriedOnlyForFullAWS pins that loader
// failures are observed only for a full AWS successor (#12590).
func TestSuccessorObserverForScopeTracksNonCarriedOnlyForFullAWS(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		collector scope.CollectorKind
		isDelta   bool
		want      bool
	}{
		"aws full":      {collector: scope.CollectorAWS, want: true},
		"aws delta":     {collector: scope.CollectorAWS, isDelta: true},
		"non-aws full":  {collector: scope.CollectorGit},
		"non-aws delta": {collector: scope.CollectorGit, isDelta: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scopeValue, generation := guardAWSFixture()
			scopeValue.CollectorKind = tc.collector
			generation.IsDelta = tc.isDelta
			obs := newSuccessorObserverForScope(scopeValue, generation)
			if got := obs.nonCarried != nil; got != tc.want {
				t.Fatalf("observes non-carried failures = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestEvaluateNonCarriedGuardSideSelection pins which other prior side is
// probed after the deciding side passes: only a sized generation with its own
// distinct id.
func TestEvaluateNonCarriedGuardSideSelection(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		otherID    string
		otherSized bool
		wantProbes int
		wantRefuse bool
	}{
		"unsized other side":     {otherID: "gen-active", wantProbes: 1},
		"other side without id":  {otherSized: true, wantProbes: 1},
		"other side is deciding": {otherID: "gen-pending", otherSized: true, wantProbes: 1},
		"distinct sized other":   {otherID: "gen-active", otherSized: true, wantProbes: 2, wantRefuse: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scopeValue, generation := guardAWSFixture()
			obs := newSuccessorObserverForScope(scopeValue, generation)
			obs.Observe(guardAWSLoaderFailedWarning(t, generation, "ssm_host_inventory", awsCarryRegion, awsv1.ErrorClassThrottled, "loader-failed"))
			database := newGuardRoutingDB(t, 0, 0, 0)
			database.nonCarriedCounts = map[string][]any{
				"gen-pending": {900, 0},
				"gen-active":  {0, 0},
			}
			tx, err := database.Begin(context.Background())
			if err != nil {
				t.Fatalf("Begin() error = %v", err)
			}
			prior := successorPrior{
				found:         true,
				sizingID:      "gen-pending",
				counts:        guardFactCounts{Collector: 1000},
				candidateSide: guardPriorSide{id: "gen-pending", sized: true, counts: guardFactCounts{Collector: 1000}},
				activeSide:    guardPriorSide{id: tc.otherID, sized: tc.otherSized, counts: guardFactCounts{Collector: 500}},
			}

			outcome, err := NewIngestionStore(nil).evaluateNonCarriedGuard(context.Background(), tx, scopeValue.ScopeID, prior, 101, obs)
			if err != nil {
				t.Fatalf("evaluateNonCarriedGuard() error = %v", err)
			}
			if got := database.countQueries(carry.CountNonCarriedPriorFactsQuery); got != tc.wantProbes {
				t.Fatalf("non-carried probes = %d, want %d", got, tc.wantProbes)
			}
			if outcome.Refuse != tc.wantRefuse {
				t.Fatalf("outcome = %+v, want Refuse=%v", outcome, tc.wantRefuse)
			}
		})
	}
}

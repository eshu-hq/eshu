// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"

	"github.com/jackc/pgx/v5"
)

// TestCrossplaneReaderTextsDeriveDeltaOverlayBase pins that both Crossplane
// SATISFIED_BY reader texts derive their base-candidate text through the
// #10003 overlay helper, each with one base-generation filter at its own
// placeholder, and that the claim text stays anchored on the intent scope
// at $1.
func TestCrossplaneReaderTextsDeriveDeltaOverlayBase(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		active string
		param  int
		want   string
	}{
		{"xrd", activefacts.ListActiveCrossplaneXRDFactsQuery, activefacts.CrossplaneXRDDeltaOverlayScopeParam, "AND fact.generation_id = ANY($4::text[])"},
		{"claim", listActiveCrossplaneClaimCandidateFactsQuery, crossplaneClaimDeltaOverlayScopeParam, "AND fact.generation_id = ANY($5::text[])"},
		{"composition", listActiveCrossplaneCompositionCandidateFactsQuery, crossplaneCompositionDeltaOverlayScopeParam, "AND fact.generation_id = ANY($5::text[])"},
	} {
		derived, err := factoverlay.DeriveBaseQuery(tc.active, tc.param)
		if err != nil {
			t.Fatalf("%s: derive: %v", tc.name, err)
		}
		if got := strings.Count(derived, tc.want); got != 1 {
			t.Fatalf("%s: derived carries %q %d times, want 1:\n%s", tc.name, tc.want, got, derived)
		}
		if strings.Contains(derived, deltaOverlayActiveScopeJoin) || strings.Contains(derived, deltaOverlayActiveGeneration) {
			t.Fatalf("%s: derived keeps an active-generation fragment:\n%s", tc.name, derived)
		}
	}
	if !strings.Contains(listActiveCrossplaneClaimCandidateFactsQuery, "WHERE fact.scope_id = $1") {
		t.Fatal("claim text is not anchored on the intent scope at $1")
	}
	if strings.Contains(listActiveCrossplaneClaimCandidateFactsQuery, "CrossplaneComposition") {
		t.Fatal("claim text must stay strictly K8sResource-only to preserve partial index fact_records_active_k8s_claim_redrive_idx")
	}
	if !strings.Contains(listActiveCrossplaneCompositionCandidateFactsQuery, "WHERE fact.scope_id = $1") {
		t.Fatal("composition text is not anchored on the intent scope at $1")
	}
}

// TestListActiveCrossplaneSatisfiedByFactsStatements pins the statements one
// materialization load issues, on one snapshot with one target lookup: with
// no delta-active scope only the three active reads and the lookup run; a base
// read runs only for a leg that can reach a delta-active scope with a
// baseline, and the claim and composition legs only for the intent scope itself.
func TestListActiveCrossplaneSatisfiedByFactsStatements(t *testing.T) {
	t.Parallel()

	claimBase, err := factoverlay.DeriveBaseQuery(listActiveCrossplaneClaimCandidateFactsQuery, crossplaneClaimDeltaOverlayScopeParam)
	if err != nil {
		t.Fatal(err)
	}
	compBase, err := factoverlay.DeriveBaseQuery(listActiveCrossplaneCompositionCandidateFactsQuery, crossplaneCompositionDeltaOverlayScopeParam)
	if err != nil {
		t.Fatal(err)
	}
	xrdBase, err := factoverlay.DeriveBaseQuery(activefacts.ListActiveCrossplaneXRDFactsQuery, activefacts.CrossplaneXRDDeltaOverlayScopeParam)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		targets [][]any
		want    []string
	}{
		{
			name: "no delta-active scope",
			want: []string{
				listActiveCrossplaneClaimCandidateFactsQuery,
				deltaOverlayTargetsQuery,
				listActiveCrossplaneCompositionCandidateFactsQuery,
				activefacts.ListActiveCrossplaneXRDFactsQuery,
			},
		},
		{
			name:    "another scope is delta-active",
			targets: [][]any{{"platform", "platform-delta", "c0", "", `[]`}},
			want: []string{
				listActiveCrossplaneClaimCandidateFactsQuery,
				deltaOverlayTargetsQuery,
				listActiveCrossplaneCompositionCandidateFactsQuery,
				activefacts.ListActiveCrossplaneXRDFactsQuery,
				xrdBase,
			},
		},
		{
			name:    "the intent scope is delta-active",
			targets: [][]any{{"app", "app-delta", "c0", "", `["base-1"]`}},
			want: []string{
				listActiveCrossplaneClaimCandidateFactsQuery,
				deltaOverlayTargetsQuery,
				claimBase,
				listActiveCrossplaneCompositionCandidateFactsQuery,
				compBase,
				activefacts.ListActiveCrossplaneXRDFactsQuery,
				xrdBase,
			},
		},
		{
			name:    "a legacy delta has no baseline",
			targets: [][]any{{"app", "app-delta", "", "", `[]`}},
			want: []string{
				listActiveCrossplaneClaimCandidateFactsQuery,
				deltaOverlayTargetsQuery,
				listActiveCrossplaneCompositionCandidateFactsQuery,
				activefacts.ListActiveCrossplaneXRDFactsQuery,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			responses := []queueFakeRows{{}, {rows: tc.targets}}
			for range len(tc.want) - 2 {
				responses = append(responses, queueFakeRows{})
			}
			db := &fakeExecQueryer{queryResponses: responses}
			loaded, err := NewFactStore(db).ListActiveCrossplaneSatisfiedByFacts(context.Background(), "app")
			if err != nil {
				t.Fatalf("ListActiveCrossplaneSatisfiedByFacts() error = %v", err)
			}
			if len(loaded) != 0 {
				t.Fatalf("loaded = %d rows, want 0 from empty pages", len(loaded))
			}
			got := make([]string, 0, len(db.queries))
			for _, call := range db.queries {
				got = append(got, call.query)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("statements = %d %q, want %d", len(got), got, len(tc.want))
			}
			if db.beginReadOnlyRepeatableReadCalls != 1 {
				t.Fatalf("BEGIN = %d, want one snapshot for both legs", db.beginReadOnlyRepeatableReadCalls)
			}
			// The claim and composition texts run custom plans (#10005,
			// #13461): under the pool's cached statements PostgreSQL switched
			// the claim base text to a generic plan from its sixth execution,
			// 275 ms against 16 ms on the shim's 50k-file scope, and the
			// composition texts share that scope-anchored shape and its
			// generic-plan drift risk. The XRD texts keep their generic
			// plan, which stays on the migration 280 index.
			for i, call := range db.queries {
				isCustom := call.query == listActiveCrossplaneClaimCandidateFactsQuery || call.query == claimBase ||
					call.query == listActiveCrossplaneCompositionCandidateFactsQuery || call.query == compBase
				custom := call.hasExecMode && call.execMode == pgx.QueryExecModeCacheDescribe
				if isCustom != custom {
					t.Fatalf("statement %d exec mode = %v (set %v); want QueryExecModeCacheDescribe on the claim and composition texts only", i+1, call.execMode, call.hasExecMode)
				}
			}
			if tc.name == "the intent scope is delta-active" {
				if generations, _ := db.queries[2].args[4].([]string); !slices.Equal(generations, []string{"base-1"}) {
					t.Fatalf("claim base generation ids = %v, want [base-1]", db.queries[2].args[4])
				}
			}
		})
	}
}

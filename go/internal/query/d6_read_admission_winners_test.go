// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

// TestSupplyChainReadAdmissionRoutesExplanationsThroughWinnersReadModel proves
// the #11535 explain miss and #12095 advisory-evidence miss at the D6 admission
// seam: the findings port served the maintained winners table while the
// explanation and evidence ports stayed on the legacy fact read, which the C2
// write stop leaves unmaintained (empty on new generations, stale until
// retention removes pre-write-stop rows). The admission must carry the winners
// read-model flag to findings, explanations, and advisory evidence identically.
func TestSupplyChainReadAdmissionRoutesExplanationsThroughWinnersReadModel(t *testing.T) {
	t.Parallel()

	for _, want := range []bool{true, false} {
		admission := NewSupplyChainReadAdmissionWithReadStore(errSupplyWireShapeStore{err: errSupplyWireShapeProbe}, want, true, nil, nil)
		if admission == nil {
			t.Fatalf("NewSupplyChainReadAdmissionWithReadStore(winners=%v) = nil", want)
		}
		impl, ok := admission.(*supplyChainReadAdmission)
		if !ok {
			t.Fatalf("admission = %T, want *supplyChainReadAdmission", admission)
		}
		findings, ok := impl.FindingStore.(impact.PostgresFindingStore)
		if !ok {
			t.Fatalf("FindingStore = %T, want impact.PostgresFindingStore", impl.FindingStore)
		}
		if findings.ReadFromWinners != want {
			t.Fatalf("FindingStore.ReadFromWinners = %v, want %v", findings.ReadFromWinners, want)
		}
		explanations, ok := impl.ExplanationStore.(impact.PostgresFindingStore)
		if !ok {
			t.Fatalf("ExplanationStore = %T, want impact.PostgresFindingStore", impl.ExplanationStore)
		}
		if explanations.ReadFromWinners != want {
			t.Fatalf("ExplanationStore.ReadFromWinners = %v, want %v", explanations.ReadFromWinners, want)
		}
		evidence, ok := impl.EvidenceStore.(advisory.PostgresEvidenceStore)
		if !ok {
			t.Fatalf("EvidenceStore = %T, want advisory.PostgresEvidenceStore", impl.EvidenceStore)
		}
		if evidence.ReadFromWinners != want {
			t.Fatalf("EvidenceStore.ReadFromWinners = %v, want %v", evidence.ReadFromWinners, want)
		}
	}
}

// TestBuildCoreRouterDefaultEnvEnablesWinnersReadModel proves #12095 default
// routing on the core router: unset ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ
// enables the maintained winners/supports read model across all five supply
// chain stores, while explicit "false" disables it across all five.
func TestBuildCoreRouterDefaultEnvEnablesWinnersReadModel(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		env  string
		want bool
	}{
		{name: "default unset", env: "", want: true},
		{name: "explicit true", env: "true", want: true},
		{name: "explicit false", env: "false", want: false},
		{name: "invalid non-empty", env: "bogus", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			router, err := BuildCoreRouter(CoreServeDeps{
				Profile: ProfileProduction,
				Getenv: func(key string) string {
					if key == SupplyChainImpactWinnersReadEnv {
						return tc.env
					}
					return ""
				},
			})
			if err != nil {
				t.Fatalf("BuildCoreRouter(%s) error = %v", tc.name, err)
			}
			sc := router.SupplyChain
			if sc == nil {
				t.Fatal("router.SupplyChain = nil")
			}
			if got := sc.ImpactFindings.(impact.PostgresFindingStore).ReadFromWinners; got != tc.want {
				t.Fatalf("ImpactFindings.ReadFromWinners = %v, want %v", got, tc.want)
			}
			if got := sc.ImpactAggregates.(impact.PostgresAggregateStore).ReadFromWinners; got != tc.want {
				t.Fatalf("ImpactAggregates.ReadFromWinners = %v, want %v", got, tc.want)
			}
			if got := sc.ImpactExplanations.(impact.PostgresFindingStore).ReadFromWinners; got != tc.want {
				t.Fatalf("ImpactExplanations.ReadFromWinners = %v, want %v", got, tc.want)
			}
			if got := sc.ImpactGroupedInventory.(impact.PostgresGroupedInventoryStore).ReadFromWinners; got != tc.want {
				t.Fatalf("ImpactGroupedInventory.ReadFromWinners = %v, want %v", got, tc.want)
			}
			if got := sc.AdvisoryEvidence.(advisory.PostgresEvidenceStore).ReadFromWinners; got != tc.want {
				t.Fatalf("AdvisoryEvidence.ReadFromWinners = %v, want %v", got, tc.want)
			}
		})
	}
}

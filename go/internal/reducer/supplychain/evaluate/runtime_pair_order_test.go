// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
)

func TestUniqueServiceWorkloadPairsCanonicalizesPermutationAndDecisionReason(t *testing.T) {
	t.Parallel()

	first := []finding.SupplyChainServiceWorkloadPair{
		{ServiceID: " service-b ", WorkloadID: "workload-b"},
		{ServiceID: "service-a", WorkloadID: "workload-c"},
		{ServiceID: "service-a", WorkloadID: "workload-a"},
		{ServiceID: "service-a", WorkloadID: "workload-a"},
	}
	second := []finding.SupplyChainServiceWorkloadPair{
		{ServiceID: "service-a", WorkloadID: "workload-a"},
		{ServiceID: "service-a", WorkloadID: "workload-c"},
		{ServiceID: "service-b", WorkloadID: "workload-b"},
	}
	want := []finding.SupplyChainServiceWorkloadPair{
		{ServiceID: "service-a", WorkloadID: "workload-a"},
		{ServiceID: "service-a", WorkloadID: "workload-c"},
		{ServiceID: "service-b", WorkloadID: "workload-b"},
	}

	gotFirst := uniqueServiceWorkloadPairs(first)
	gotSecond := uniqueServiceWorkloadPairs(second)
	if !slices.Equal(gotFirst, want) {
		t.Fatalf("first permutation = %#v, want canonical %#v", gotFirst, want)
	}
	if !slices.Equal(gotSecond, want) {
		t.Fatalf("second permutation = %#v, want canonical %#v", gotSecond, want)
	}

	decisionFor := func(pairs []finding.SupplyChainServiceWorkloadPair) finding.SupplyChainSuppressionDecision {
		return suppress.EvaluateSupplyChainSuppression(
			finding.SupplyChainImpactFinding{
				CVEID:                "CVE-2026-0597",
				WorkloadIDs:          []string{"workload-x"},
				ServiceIDs:           []string{"service-x"},
				ServiceWorkloadPairs: pairs,
			},
			[]suppress.VulnerabilitySuppression{{
				SuppressionID: "suppression-permutation",
				Source:        chain.VulnerabilitySuppressionSourcePolicy,
				Justification: chain.VulnerabilitySuppressionJustificationNotAffected,
				Scope: suppress.VulnerabilitySuppressionScope{
					CVEID:      "CVE-2026-0597",
					WorkloadID: "workload-x",
					ServiceID:  "service-x",
				},
			}},
			time.Date(2026, 5, 24, 0, 0, 0, 0, time.UTC),
		)
	}
	firstDecision := decisionFor(gotFirst)
	secondDecision := decisionFor(gotSecond)
	if firstDecision.State != suppress.SupplyChainSuppressionStateScopeMismatch {
		t.Fatalf("first decision state = %q, want %q", firstDecision.State, suppress.SupplyChainSuppressionStateScopeMismatch)
	}
	if firstDecision.Reason != secondDecision.Reason {
		t.Fatalf("permuted decision reasons differ:\nfirst:  %s\nsecond: %s", firstDecision.Reason, secondDecision.Reason)
	}
}

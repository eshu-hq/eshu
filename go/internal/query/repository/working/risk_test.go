// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import "testing"

func TestRiskTierThresholds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		signals RiskSignals
		want    string
	}{
		{"isolated repository", RiskSignals{}, RiskLow},
		{"few dependents", RiskSignals{ReverseDependents: 4, Environments: 2}, RiskLow},
		{"five dependents", RiskSignals{ReverseDependents: 5}, RiskMedium},
		{"one gitops target", RiskSignals{GitOpsTargets: 1}, RiskLow},
		{"five gitops targets", RiskSignals{GitOpsTargets: 5}, RiskMedium},
		{"one platform consumer", RiskSignals{PlatformConsumers: 1}, RiskMedium},
		{"three environments", RiskSignals{Environments: 3}, RiskMedium},
		{"twenty-five dependents", RiskSignals{ReverseDependents: 25}, RiskHigh},
		{"gitops hub with few dependents", RiskSignals{GitOpsTargets: 25}, RiskHigh},
		{"platform provider for ten consumers", RiskSignals{PlatformConsumers: 10}, RiskHigh},
		{"ten dependents across five environments", RiskSignals{ReverseDependents: 10, Environments: 5}, RiskHigh},
		{"hundred dependents", RiskSignals{ReverseDependents: 100}, RiskCritical},
		{"dependents plus gitops hub", RiskSignals{ReverseDependents: 25, GitOpsTargets: 25}, RiskCritical},
		{"dependents plus platform provider", RiskSignals{ReverseDependents: 25, PlatformConsumers: 10}, RiskCritical},
		{"just under critical", RiskSignals{ReverseDependents: 99, GitOpsTargets: 24, PlatformConsumers: 9}, RiskHigh},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := riskTier(tc.signals); got != tc.want {
				t.Fatalf("riskTier(%#v) = %q, want %q", tc.signals, got, tc.want)
			}
		})
	}
}

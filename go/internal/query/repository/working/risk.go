// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

// Risk tiers, lowest to highest.
const (
	RiskLow      = "low"
	RiskMedium   = "medium"
	RiskHigh     = "high"
	RiskCritical = "critical"
)

// riskTier maps the change-impact signals to a tier. The first matching row
// wins:
//
//	critical: reverse_dependents >= 100, or reverse_dependents >= 25 together
//	          with gitops_targets >= 25 or platform_consumers >= 10
//	high:     reverse_dependents >= 25, gitops_targets >= 25,
//	          platform_consumers >= 10, or reverse_dependents >= 10 across
//	          environments >= 5
//	medium:   reverse_dependents >= 5, gitops_targets >= 5,
//	          platform_consumers >= 1, or environments >= 3
//	low:      otherwise
//
// reverse_dependents is the exact reverse_dependents_count; gitops_targets
// counts gitops_controllers repositories with an outgoing edge (what the
// anchor deploys or discovers config in); platform_consumers counts
// repositories whose claims the anchor's XRDs satisfy; environments is the
// unfiltered canonical environment count.
func riskTier(s RiskSignals) string {
	switch {
	case s.ReverseDependents >= 100,
		s.ReverseDependents >= 25 && (s.GitOpsTargets >= 25 || s.PlatformConsumers >= 10):
		return RiskCritical
	case s.ReverseDependents >= 25, s.GitOpsTargets >= 25, s.PlatformConsumers >= 10,
		s.ReverseDependents >= 10 && s.Environments >= 5:
		return RiskHigh
	case s.ReverseDependents >= 5, s.GitOpsTargets >= 5, s.PlatformConsumers >= 1, s.Environments >= 3:
		return RiskMedium
	default:
		return RiskLow
	}
}

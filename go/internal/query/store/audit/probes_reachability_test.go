// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

// reachabilityCapabilities are the per-ecosystem reachability rows. Reachability
// is not a standalone read: it is the reachability block on a supply-chain
// impact finding, so these capabilities are answered by the impact list and
// explain reads and nothing else. Each is therefore probed with the impact list
// and explain finding reads (every gate, grant and filter variant), and not with
// the readiness block, which carries no reachability.
var reachabilityCapabilities = []string{
	"reachability.csharp.value_flow",
	"reachability.go.govulncheck",
	"reachability.java.value_flow",
	"reachability.javascript.value_flow",
	"reachability.jvm.bounded",
	"reachability.python.value_flow",
	"reachability.typescript.value_flow",
}

// reachabilityProbes re-runs the impact finding probes under each reachability
// capability, so the audit holds the reachability rows to the stores the finding
// read actually uses.
func reachabilityProbes() []probe {
	var out []probe
	for _, p := range coreProbes() {
		if p.capability != "supply_chain.impact_findings.list" && p.capability != "supply_chain.impact_explanation.read" {
			continue
		}
		for _, capability := range reachabilityCapabilities {
			out = append(out, probe{capability, p.capability + ", " + p.variant, p.run})
		}
	}
	return out
}

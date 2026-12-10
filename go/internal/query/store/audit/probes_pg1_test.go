// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

// pgProbes1 lists the first batch of probes for capabilities whose declared
// answering stores are Postgres only (#11212): the reducer-owned fact read
// models. Each family file owns its own list; this is the one registration
// point probes() calls.
func pgProbes1() []probe {
	var out []probe
	out = append(out, cicdProbes()...)
	out = append(out, cloudProbes()...)
	out = append(out, iacProbes()...)
	out = append(out, kubernetesObservabilityProbes()...)
	out = append(out, kubernetesLiveProbes()...)
	out = append(out, observabilityAssetsAndIncidentFleetProbes()...)
	out = append(out, secretsProbes()...)
	out = append(out, sbomProbes()...)
	out = append(out, reachabilityProbes()...)
	out = append(out, collectorProbes()...)
	out = append(out, readTableProbes()...)
	out = append(out, pgProbes3()...)
	return out
}

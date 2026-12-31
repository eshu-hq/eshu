// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector_test

import (
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// emitBenchCase binds one collector kind to the credential-free cassette that
// the emit benchmark replays through the real Claim -> ingest -> emit-facts
// path. CassettePath is relative to this package directory.
//
// All collector kinds use dedicated benchmark-only cassettes under
// testdata/emit_bench so emit benchmarks stay self-contained inside this
// package.
type emitBenchCase struct {
	Kind         scope.CollectorKind
	CassettePath string
}

// emitBenchExemption documents a collector kind that has no Claim -> ingest ->
// emit-facts cycle and therefore cannot carry an emit benchmark. The coverage
// guard treats an exemption as covered only when Reason is non-empty.
type emitBenchExemption struct {
	Kind   scope.CollectorKind
	Reason string
}

// benchCassette builds a path to a dedicated emit-benchmark cassette.
func benchCassette(name string) string {
	return "testdata/emit_bench/" + name + ".json"
}

// emitBenchCases lists every collector kind that emits facts, paired with the
// cassette that drives its emit benchmark. The coverage guard asserts that
// every scope.AllCollectorKinds() entry appears here or in emitBenchExemptions.
func emitBenchCases() []emitBenchCase {
	return []emitBenchCase{
		{Kind: scope.CollectorGit, CassettePath: benchCassette("git")},
		{Kind: scope.CollectorAWS, CassettePath: benchCassette("aws")},
		{Kind: scope.CollectorAzure, CassettePath: benchCassette("azure")},
		{Kind: scope.CollectorGCP, CassettePath: benchCassette("gcp")},
		{Kind: scope.CollectorTerraformState, CassettePath: benchCassette("terraform_state")},
		{Kind: scope.CollectorDocumentation, CassettePath: benchCassette("documentation")},
		{Kind: scope.CollectorOCIRegistry, CassettePath: benchCassette("oci_registry")},
		{Kind: scope.CollectorPackageRegistry, CassettePath: benchCassette("package_registry")},
		{Kind: scope.CollectorVulnerabilityIntelligence, CassettePath: benchCassette("vulnerability_intelligence")},
		{Kind: scope.CollectorSBOMAttestation, CassettePath: benchCassette("sbom_attestation")},
		{Kind: scope.CollectorSecurityAlert, CassettePath: benchCassette("security_alert")},
		{Kind: scope.CollectorCICDRun, CassettePath: benchCassette("ci_cd_run")},
		{Kind: scope.CollectorPagerDuty, CassettePath: benchCassette("pagerduty")},
		{Kind: scope.CollectorJira, CassettePath: benchCassette("jira")},
		{Kind: scope.CollectorScannerWorker, CassettePath: benchCassette("scanner_worker")},
		{Kind: scope.CollectorSemanticExtraction, CassettePath: benchCassette("semantic_extraction")},
		{Kind: scope.CollectorKubernetesLive, CassettePath: benchCassette("kubernetes_live")},
		{Kind: scope.CollectorVaultLive, CassettePath: benchCassette("vault_live")},
		{Kind: scope.CollectorPrometheusMimir, CassettePath: benchCassette("prometheus_mimir")},
		{Kind: scope.CollectorTempo, CassettePath: benchCassette("tempo")},
		{Kind: scope.CollectorGrafana, CassettePath: benchCassette("grafana")},
		{Kind: scope.CollectorLoki, CassettePath: benchCassette("loki")},
	}
}

// emitBenchExemptions lists collector kinds that are intentionally not covered
// by an emit benchmark, each with a documented reason.
func emitBenchExemptions() []emitBenchExemption {
	return []emitBenchExemption{
		{
			Kind: scope.CollectorWebhook,
			Reason: "webhook is a refresh-trigger collector, not a fact-emitting " +
				"source: it normalizes provider deliveries into refresh triggers " +
				"(see go/internal/workflow/webhook) and emits no facts.Envelope generation " +
				"through collector.Service, so there is no emit cycle to benchmark.",
		},
		{
			Kind: scope.CollectorCloudflare,
			Reason: "cloudflare is an out-of-tree satellite collector " +
				"(eshu-hq/eshu-collector-cloudflare, core_issued_grant, #12301) " +
				"with no in-tree collector.Service emit path or shipped cassette " +
				"yet; move to emitBenchCases once its cassette lands under #12316.",
		},
	}
}

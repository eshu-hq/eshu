// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

func TestBuildSupplyChainImpactReducerIntentNoFactNoIntent(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{{FactKind: chain.VulnerabilitySourceSnapshotFactKind}})
	if _, ok := BuildSupplyChainImpactReducerIntent("scope-1", "gen-1", lookup); ok {
		t.Fatal("queued a supply_chain_impact intent for a source-snapshot-only fact")
	}
}

func TestBuildSupplyChainImpactReducerIntentEmptyGeneration(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup(nil)
	if _, ok := BuildSupplyChainImpactReducerIntent("scope-1", "gen-1", lookup); ok {
		t.Fatal("queued a supply_chain_impact intent for a generation with no facts at all")
	}
}

func TestBuildSupplyChainImpactReducerIntentFromVulnerabilityCVEFact(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: chain.VulnerabilitySourceSnapshotFactKind},
		{
			FactKind:      chain.VulnerabilityCVEFactKind,
			FactID:        "cve-fact-1",
			SourceRef:     facts.Ref{SourceSystem: "vulnerability_intelligence"},
			CollectorKind: "vulnerability_intelligence",
		},
	})
	intent, ok := BuildSupplyChainImpactReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued for a vulnerability_cve fact")
	}
	if intent.Domain != reducer.DomainSupplyChainImpact {
		t.Fatalf("intent.Domain = %q, want supply_chain_impact", intent.Domain)
	}
	if intent.EntityKey != "supply_chain_impact:scope-1" {
		t.Fatalf("intent.EntityKey = %q", intent.EntityKey)
	}
	if intent.Reason != "supply-chain vulnerability evidence observed" {
		t.Fatalf("intent.Reason = %q", intent.Reason)
	}
	if intent.FactID != "cve-fact-1" {
		t.Fatalf("intent.FactID = %q, want the CVE fact", intent.FactID)
	}
}

func TestBuildSupplyChainImpactReducerIntentReasonBySourceKind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		factKind string
		reason   string
	}{
		{"security alert", facts.SecurityAlertRepositoryAlertFactKind, "provider security alert evidence observed"},
		{"package identity", chain.PackageRegistryPackageFactKind, "package registry identity observed"},
		{"SBOM component", chain.SBOMComponentFactKind, "SBOM package evidence observed"},
		{"SBOM document", chain.SBOMDocumentFactKind, "SBOM document evidence observed"},
		{"suppression", chain.VulnerabilitySuppressionFactKind, "vulnerability suppression evidence observed"},
		{"OCI manifest", chain.OCIImageManifestFactKind, "OCI image subject evidence observed"},
		{"OCI referrer", chain.OCIImageReferrerFactKind, "OCI image subject evidence observed"},
		{"runtime declaration", facts.RuntimeDeclarationVersionFactKind, "runtime declaration version evidence observed"},
		{"SSM application", cloud.SSMHostApplicationFactKind, "SSM host inventory evidence observed"},
		{"SSM platform", cloud.SSMHostPlatformFactKind, "SSM host inventory evidence observed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lookup := projectorintent.NewFactLookup([]facts.Envelope{{
				FactKind: tc.factKind,
				FactID:   "fact-" + tc.name,
			}})
			intent, ok := BuildSupplyChainImpactReducerIntent("scope-1", "gen-1", lookup)
			if !ok {
				t.Fatalf("no intent queued for a %s fact", tc.name)
			}
			if intent.Reason != tc.reason {
				t.Fatalf("intent.Reason = %q, want %q", intent.Reason, tc.reason)
			}
		})
	}
}

// TestBuildSupplyChainImpactReducerIntentEarliestAcrossKinds proves the
// anchor is the earliest accepted fact in original generation order across
// all thirteen candidate kinds, not the earliest fact of the first-checked
// kind.
func TestBuildSupplyChainImpactReducerIntentEarliestAcrossKinds(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: chain.SBOMComponentFactKind, FactID: "sbom-fact-1"},
		{FactKind: chain.VulnerabilityCVEFactKind, FactID: "cve-fact-2"},
	})
	intent, ok := BuildSupplyChainImpactReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued")
	}
	if intent.FactID != "sbom-fact-1" {
		t.Fatalf("intent.FactID = %q, want the earliest fact sbom-fact-1, even though vulnerability_cve is checked first in candidateFactKinds", intent.FactID)
	}
}

// TestBuildSupplyChainImpactReducerIntentSourceSystemFallsBackToCollectorKind
// pins the shared two-tier projectorintent.SourceSystem label this family
// uses verbatim: SourceRef.SourceSystem wins when set, else the trimmed
// CollectorKind.
func TestBuildSupplyChainImpactReducerIntentSourceSystemFallsBackToCollectorKind(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{{
		FactKind:      chain.VulnerabilityCVEFactKind,
		FactID:        "cve-fact-3",
		CollectorKind: "  vulnerability_intelligence  ",
	}})
	intent, ok := BuildSupplyChainImpactReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued for a vulnerability_cve fact")
	}
	if intent.SourceSystem != "vulnerability_intelligence" {
		t.Fatalf("intent.SourceSystem = %q, want the trimmed CollectorKind fallback", intent.SourceSystem)
	}
}

// TestBuildSupplyChainImpactReducerIntentGoSuccessorPass proves a
// go-reachability:// generation holding govulncheck evidence raises a
// supply_chain_impact pass (#10077): without it a successor generation
// never re-derives the findings that carry its verdict.
func TestBuildSupplyChainImpactReducerIntentGoSuccessorPass(t *testing.T) {
	t.Parallel()

	scopeID := "go-reachability://repository:r_1a2b3c4d"
	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: chain.VulnerabilityGoModuleEvidenceFactKind, FactID: "go-module-fact-1"},
		{FactKind: chain.VulnerabilityGoCallReachabilityFactKind, FactID: "go-call-fact-1"},
	})
	intent, ok := BuildSupplyChainImpactReducerIntent(scopeID, "gen-2", lookup)
	if !ok {
		t.Fatal("no intent queued for a go-reachability generation with Go evidence")
	}
	if intent.Domain != reducer.DomainSupplyChainImpact {
		t.Fatalf("intent.Domain = %q, want supply_chain_impact", intent.Domain)
	}
	if intent.EntityKey != "supply_chain_impact:"+scopeID {
		t.Fatalf("intent.EntityKey = %q", intent.EntityKey)
	}
	if intent.Reason != "go reachability evidence observed" {
		t.Fatalf("intent.Reason = %q", intent.Reason)
	}
	if intent.FactID != "go-module-fact-1" {
		t.Fatalf("intent.FactID = %q, want the earliest Go evidence fact", intent.FactID)
	}
}

// TestBuildSupplyChainImpactReducerIntentGoNoModulesPass proves a trusted
// no_go_modules generation (warning only, no Go facts) also raises a pass
// (#10077): that pass derives zero findings, so the writer retracts the
// previous generation's copies and the fan-out reopens the holders. The
// anchor is vulnerability.warning: the retraction fixture in
// store_live_test.go
// (TestListGoModuleRepositoriesDropsRepositoryAfterRetractionLive) seeds the
// post-retraction active generation holding exactly that kind, while
// scanner_worker.warning models transient scan failures that must never
// retract (see TestBuildSupplyChainImpactReducerIntentGoFailureWarningNoIntent).
func TestBuildSupplyChainImpactReducerIntentGoNoModulesPass(t *testing.T) {
	t.Parallel()

	scopeID := "go-reachability://repository:r_1a2b3c4d"
	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: chain.VulnerabilityWarningFactKind, FactID: "go-warning-1"},
	})
	intent, ok := BuildSupplyChainImpactReducerIntent(scopeID, "gen-3", lookup)
	if !ok {
		t.Fatal("no intent queued for a go-reachability warning-only generation")
	}
	if intent.Reason != "go reachability warning observed" {
		t.Fatalf("intent.Reason = %q, want the warning-anchored reason", intent.Reason)
	}
	if intent.FactID != "go-warning-1" {
		t.Fatalf("intent.FactID = %q, want the warning anchor", intent.FactID)
	}
}

// TestBuildSupplyChainImpactReducerIntentGoFailureWarningNoIntent proves a
// transient govulncheck failure never raises a retracting pass (#10077,
// review P1-1): the emitter models failed runs as scanner_worker.warning
// facts carrying the failure class in reason and warning_class (see
// deriveGoRunFacts: "a failed analysis must not ... retract a prior run's
// evidence"), so the trigger must ignore that kind whatever payload it
// carries. Both failure classes are covered.
func TestBuildSupplyChainImpactReducerIntentGoFailureWarningNoIntent(t *testing.T) {
	t.Parallel()

	for _, class := range []string{"analysis_failed", "toolchain_unsupported"} {
		t.Run(class, func(t *testing.T) {
			t.Parallel()

			lookup := projectorintent.NewFactLookup([]facts.Envelope{{
				FactKind: facts.ScannerWorkerWarningFactKind,
				FactID:   "go-failure-warning-" + class,
				Payload: map[string]any{
					"analyzer":            "go_reachability",
					"target_kind":         "repository",
					"target_locator_hash": "sha256:0000000000000000000000000000000000000000000000000000000000000000",
					"reason":              class,
					"warning_class":       class,
					"analysis_status":     "partial",
					"coverage_status":     "incomplete",
				},
			}})
			if _, ok := BuildSupplyChainImpactReducerIntent("go-reachability://repository:r_1a2b3c4d", "gen-4", lookup); ok {
				t.Fatalf("queued a supply_chain_impact intent for a %s scanner_worker.warning: a transient failure must not retract prior evidence", class)
			}
		})
	}
}

// TestBuildSupplyChainImpactReducerIntentGoEmptyGenerationNoIntent pins the
// scope-form trigger is not a blank pass: a go-reachability generation with
// no facts at all still raises nothing.
func TestBuildSupplyChainImpactReducerIntentGoEmptyGenerationNoIntent(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup(nil)
	if _, ok := BuildSupplyChainImpactReducerIntent("go-reachability://repository:r_1a2b3c4d", "gen-1", lookup); ok {
		t.Fatal("queued a supply_chain_impact intent for a go-reachability generation with no facts")
	}
}

// TestBuildSupplyChainImpactReducerIntentWarningAloneNoIntent pins the
// warning anchor is scoped to go-reachability generations: a warning on any
// other scope must not raise a pass. Both warning kinds are covered so the
// scope-form gate cannot be bypassed through either.
func TestBuildSupplyChainImpactReducerIntentWarningAloneNoIntent(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{facts.ScannerWorkerWarningFactKind, chain.VulnerabilityWarningFactKind} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			lookup := projectorintent.NewFactLookup([]facts.Envelope{
				{FactKind: kind, FactID: "warning-elsewhere"},
			})
			if _, ok := BuildSupplyChainImpactReducerIntent("scope-9", "gen-1", lookup); ok {
				t.Fatalf("queued a supply_chain_impact intent for a %s outside a go-reachability scope", kind)
			}
		})
	}
}

// TestBuildSupplyChainImpactReducerIntentSourceSystemPrefersSourceRef pins
// the tier ORDER, which the fallback test above cannot: it sets
// SourceRef.SourceSystem and CollectorKind to DIFFERENT values, so a
// regression that swapped the two tiers would change the result. A test
// where both tiers carry the same value passes either way and proves only
// that a label was produced.
func TestBuildSupplyChainImpactReducerIntentSourceSystemPrefersSourceRef(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{{
		FactKind:      chain.VulnerabilityCVEFactKind,
		FactID:        "cve-fact-4",
		CollectorKind: "osv_scanner",
		SourceRef:     facts.Ref{SourceSystem: "  vulnerability_intelligence  "},
	}})
	intent, ok := BuildSupplyChainImpactReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued for a vulnerability_cve fact")
	}
	if intent.SourceSystem != "vulnerability_intelligence" {
		t.Fatalf("intent.SourceSystem = %q, want the trimmed SourceRef.SourceSystem to win over CollectorKind %q",
			intent.SourceSystem, "osv_scanner")
	}
}

func TestBuildSupplyChainImpactReducerIntentNonDerivedScannerWorkerOSPackage(t *testing.T) {
	t.Parallel()

	for _, scopeID := range []string{
		"image:alpine:3.19",
		"image://ghcr.io/acme/app@sha256:abc",
		"scanner-worker:img-1",
		"scanner_worker:img-2",
	} {
		for _, factKind := range []string{chain.VulnerabilityOSPackageFactKind, facts.ScannerWorkerAnalysisFactKind} {
			t.Run(scopeID+"/"+factKind, func(t *testing.T) {
				t.Parallel()
				lookup := projectorintent.NewFactLookup([]facts.Envelope{{
					FactKind:      factKind,
					FactID:        "os-fact-1",
					CollectorKind: "scanner_worker",
				}})
				intent, ok := BuildSupplyChainImpactReducerIntent(scopeID, "gen-1", lookup)
				if !ok {
					t.Fatalf("expected supply_chain_impact intent for non-derived scope %q with %s", scopeID, factKind)
				}
				if intent.Domain != reducer.DomainSupplyChainImpact {
					t.Fatalf("intent.Domain = %q, want supply_chain_impact", intent.Domain)
				}
				if intent.EntityKey != "supply_chain_impact:"+scopeID {
					t.Fatalf("intent.EntityKey = %q", intent.EntityKey)
				}
				if intent.FactID != "os-fact-1" {
					t.Fatalf("intent.FactID = %q, want os-fact-1", intent.FactID)
				}
			})
		}
	}
}

func TestBuildSupplyChainImpactReducerIntentDerivedImageExcluded(t *testing.T) {
	t.Parallel()

	for _, factKind := range []string{chain.VulnerabilityOSPackageFactKind, facts.ScannerWorkerAnalysisFactKind} {
		t.Run(factKind, func(t *testing.T) {
			t.Parallel()
			lookup := projectorintent.NewFactLookup([]facts.Envelope{{
				FactKind:      factKind,
				FactID:        "derived-fact-1",
				CollectorKind: "scanner_worker",
			}})
			if _, ok := BuildSupplyChainImpactReducerIntent("image://derived/sha256:deadbeef", "gen-1", lookup); ok {
				t.Fatalf("derived image scope must not emit supply_chain_impact intent on %s", factKind)
			}
		})
	}
}

func TestBuildSupplyChainImpactReducerIntentScannerWorkerWarningNonRetraction(t *testing.T) {
	t.Parallel()

	// Warning alone must never emit.
	warningOnly := projectorintent.NewFactLookup([]facts.Envelope{{
		FactKind: facts.ScannerWorkerWarningFactKind,
		FactID:   "warn-1",
	}})
	if _, ok := BuildSupplyChainImpactReducerIntent("image:alpine:3.19", "gen-2", warningOnly); ok {
		t.Fatal("scanner_worker.warning alone must not emit supply_chain_impact intent")
	}

	// Failed scan carrying scanner_worker.warning + scanner_worker.analysis (no os_package) must not retract.
	warningWithAnalysis := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: facts.ScannerWorkerAnalysisFactKind, FactID: "analysis-1"},
		{FactKind: facts.ScannerWorkerWarningFactKind, FactID: "warn-2"},
	})
	if _, ok := BuildSupplyChainImpactReducerIntent("scanner-worker:img-1", "gen-2", warningWithAnalysis); ok {
		t.Fatal("scanner_worker.warning with analysis-only generation must not emit retracting supply_chain_impact intent")
	}
}

func TestBuildSupplyChainImpactReducerIntentAWSSSMAndGitRuntimeDeclarationFullPass(t *testing.T) {
	t.Parallel()

	ssmLookup := projectorintent.NewFactLookup([]facts.Envelope{
		{
			FactKind:      cloud.SSMHostApplicationFactKind,
			FactID:        "ssm-app-1",
			CollectorKind: "aws_ssm",
			SourceRef:     facts.Ref{SourceSystem: "aws_ssm"},
		},
	})
	ssmIntent, ok := BuildSupplyChainImpactReducerIntent("aws-ssm://111111111111/us-east-1", "gen-ssm", ssmLookup)
	if !ok {
		t.Fatal("aws-ssm:// generation with aws_ssm_host_application did not emit supply_chain_impact intent")
	}
	if ssmIntent.Reason != "SSM host inventory evidence observed" || ssmIntent.Payload != nil {
		t.Fatalf("unexpected SSM intent: %+v", ssmIntent)
	}

	gitRuntimeLookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: "repository", FactID: "repo-1", SourceRef: facts.Ref{SourceSystem: "git"}},
		{FactKind: facts.RuntimeDeclarationVersionFactKind, FactID: "rt-java7", SourceRef: facts.Ref{SourceSystem: "git"}},
	})
	gitIntent, ok := BuildSupplyChainImpactReducerIntent("git-repository-scope:repo:legacy-java", "gen-git", gitRuntimeLookup)
	if !ok {
		t.Fatal("git generation with runtime_declaration.version did not emit supply_chain_impact intent")
	}
	if got, _ := gitIntent.Payload[supplychaincore.PayloadKeyTrigger].(string); got == supplychaincore.TriggerManifestDependency {
		t.Fatalf("git generation carrying runtime_declaration.version emitted marker-only trigger instead of full pass: %+v", gitIntent)
	}
	if gitIntent.Reason != "runtime declaration version evidence observed" || gitIntent.FactID != "rt-java7" {
		t.Fatalf("unexpected git runtime intent: %+v", gitIntent)
	}
}

func TestBuildSupplyChainImpactReducerIntentSBOMDashAttestationNormalized(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup(nil)
	intent, ok := BuildSupplyChainImpactReducerIntent("sbom-attestation:acme/app", "gen-2", lookup)
	if !ok {
		t.Fatal("empty sbom-attestation: generation should emit SBOM removal retraction intent")
	}
	if intent.Reason != sbomEmptyRetractionReason {
		t.Fatalf("intent.Reason = %q, want %q", intent.Reason, sbomEmptyRetractionReason)
	}
}

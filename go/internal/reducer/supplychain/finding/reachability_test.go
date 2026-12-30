// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding_test

import (
	"testing"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestSupplyChainReachabilityStatesPreserveImpactTruth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		finding     scfinding.SupplyChainImpactFinding
		wantState   scfinding.SupplyChainReachabilityState
		wantSource  string
		wantImpact  scfinding.SupplyChainImpactStatus
		wantMissing string
	}{
		{
			name: "govulncheck symbol reachability is strongest reachable evidence",
			finding: scfinding.SupplyChainImpactFinding{
				Ecosystem:           "gomod",
				Status:              scfinding.SupplyChainImpactAffectedExact,
				RuntimeReachability: string(reach.GoVulnReachabilitySymbolReachable),
			},
			wantState:  scfinding.SupplyChainReachabilityReachable,
			wantSource: "govulncheck",
			wantImpact: scfinding.SupplyChainImpactAffectedExact,
		},
		{
			name: "govulncheck not called is explicit but not a clean finding",
			finding: scfinding.SupplyChainImpactFinding{
				Ecosystem:           "gomod",
				Status:              scfinding.SupplyChainImpactAffectedExact,
				RuntimeReachability: string(reach.GoVulnReachabilityNotCalled),
			},
			wantState:  scfinding.SupplyChainReachabilityNotCalled,
			wantSource: "govulncheck",
			wantImpact: scfinding.SupplyChainImpactAffectedExact,
		},
		{
			name: "package manifest evidence stays unknown reachability",
			finding: scfinding.SupplyChainImpactFinding{
				Ecosystem:           "npm",
				Status:              scfinding.SupplyChainImpactAffectedExact,
				RuntimeReachability: "package_manifest",
			},
			wantState:  scfinding.SupplyChainReachabilityUnknown,
			wantSource: "parser",
			wantImpact: scfinding.SupplyChainImpactAffectedExact,
		},
		{
			name: "missing Go scanner evidence is explicit missing evidence",
			finding: scfinding.SupplyChainImpactFinding{
				Ecosystem:        "gomod",
				Status:           scfinding.SupplyChainImpactAffectedExact,
				MissingEvidence:  []string{"govulncheck call-graph evidence missing"},
				RepositoryID:     "repo://example/go",
				ObservedVersion:  "v1.2.3",
				DependencyScope:  "runtime",
				DirectDependency: testutil.BoolPtr(true),
			},
			wantState:   scfinding.SupplyChainReachabilityMissingEvidence,
			wantSource:  "govulncheck",
			wantImpact:  scfinding.SupplyChainImpactAffectedExact,
			wantMissing: "govulncheck call-graph evidence missing",
		},
		{
			name: "missing Go scanner detail adds the required missing evidence",
			finding: scfinding.SupplyChainImpactFinding{
				Ecosystem:        "gomod",
				Status:           scfinding.SupplyChainImpactAffectedExact,
				RepositoryID:     "repo://example/go",
				ObservedVersion:  "v1.2.3",
				DependencyScope:  "runtime",
				DirectDependency: testutil.BoolPtr(true),
			},
			wantState:   scfinding.SupplyChainReachabilityMissingEvidence,
			wantSource:  "govulncheck",
			wantImpact:  scfinding.SupplyChainImpactAffectedExact,
			wantMissing: "govulncheck call-graph evidence missing",
		},
		{
			name: "ecosystem without vulnerability reachability scanner is unavailable",
			finding: scfinding.SupplyChainImpactFinding{
				Ecosystem:        "pypi",
				Status:           scfinding.SupplyChainImpactAffectedExact,
				RepositoryID:     "repo://example/python",
				ObservedVersion:  "2.0.0",
				DependencyScope:  "runtime",
				DirectDependency: testutil.BoolPtr(true),
			},
			wantState:  scfinding.SupplyChainReachabilityUnavailable,
			wantSource: "not_available",
			wantImpact: scfinding.SupplyChainImpactAffectedExact,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := reach.WithSupplyChainReachability(tc.finding)
			if got.Status != tc.wantImpact {
				t.Fatalf("Status = %q, want %q", got.Status, tc.wantImpact)
			}
			if got.Reachability.State != tc.wantState {
				t.Fatalf("Reachability.State = %q, want %q", got.Reachability.State, tc.wantState)
			}
			if got.Reachability.Source != tc.wantSource {
				t.Fatalf("Reachability.Source = %q, want %q", got.Reachability.Source, tc.wantSource)
			}
			if tc.wantMissing != "" && !testutil.StringSliceContains(got.Reachability.MissingEvidence, tc.wantMissing) {
				t.Fatalf("Reachability.MissingEvidence = %#v, want %q", got.Reachability.MissingEvidence, tc.wantMissing)
			}
		})
	}
}

func TestSupplyChainReachabilityPriorityUsesSignalWithoutChangingImpact(t *testing.T) {
	t.Parallel()

	notCalled := scfinding.WithSupplyChainImpactPriority(reach.WithSupplyChainReachability(scfinding.SupplyChainImpactFinding{
		Ecosystem:           "gomod",
		Status:              scfinding.SupplyChainImpactAffectedExact,
		CVSSScore:           9.8,
		RuntimeReachability: string(reach.GoVulnReachabilityNotCalled),
		ObservedVersion:     "v1.2.3",
	}))
	if notCalled.Status != scfinding.SupplyChainImpactAffectedExact {
		t.Fatalf("Status = %q, want affected_exact", notCalled.Status)
	}
	if !testutil.StringSliceContains(notCalled.PriorityReasonCodes, "reachability_not_called") {
		t.Fatalf("PriorityReasonCodes = %#v, want reachability_not_called", notCalled.PriorityReasonCodes)
	}

	reachable := scfinding.WithSupplyChainImpactPriority(reach.WithSupplyChainReachability(scfinding.SupplyChainImpactFinding{
		Ecosystem:           "gomod",
		Status:              scfinding.SupplyChainImpactAffectedExact,
		CVSSScore:           9.8,
		RuntimeReachability: string(reach.GoVulnReachabilitySymbolReachable),
		ObservedVersion:     "v1.2.3",
	}))
	if !testutil.StringSliceContains(reachable.PriorityReasonCodes, "reachable_code_evidence") {
		t.Fatalf("PriorityReasonCodes = %#v, want reachable_code_evidence", reachable.PriorityReasonCodes)
	}
	if reachable.Status != scfinding.SupplyChainImpactAffectedExact {
		t.Fatalf("Status = %q, want affected_exact", reachable.Status)
	}
}

func TestSupplyChainReachabilityLongTailEcosystemPackageEvidence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		finding      scfinding.SupplyChainImpactFinding
		wantSource   string
		wantEvidence string
		wantMissing  string
	}{
		{
			name: "Composer dependency path is reachable package evidence with PHP blockers",
			finding: scfinding.SupplyChainImpactFinding{
				Ecosystem:           "composer",
				Status:              scfinding.SupplyChainImpactAffectedExact,
				RuntimeReachability: "package_manifest",
				DependencyPath:      []string{"symfony/http-kernel"},
				DirectDependency:    testutil.BoolPtr(true),
			},
			wantSource:   "composer",
			wantEvidence: "composer_dependency_path",
			wantMissing:  "php autoload and dynamic dispatch evidence missing",
		},
		{
			name: "RubyGems dependency path is reachable package evidence with metaprogramming blockers",
			finding: scfinding.SupplyChainImpactFinding{
				Ecosystem:           "rubygems",
				Status:              scfinding.SupplyChainImpactAffectedExact,
				RuntimeReachability: "package_manifest",
				DependencyPath:      []string{"rails", "actionpack"},
				DirectDependency:    testutil.BoolPtr(false),
			},
			wantSource:   "bundler",
			wantEvidence: "bundler_dependency_path",
			wantMissing:  "ruby metaprogramming and autoload evidence missing",
		},
		{
			name: "Cargo dependency path is reachable package evidence with macro cfg blockers",
			finding: scfinding.SupplyChainImpactFinding{
				Ecosystem:           "cargo",
				Status:              scfinding.SupplyChainImpactAffectedExact,
				RuntimeReachability: "package_manifest",
				DependencyPath:      []string{"serde", "serde_derive", "proc-macro2"},
				DirectDependency:    testutil.BoolPtr(false),
			},
			wantSource:   "cargo",
			wantEvidence: "cargo_dependency_path",
			wantMissing:  "rust macro and cfg reachability evidence missing",
		},
		{
			name: "NuGet dependency path is reachable package evidence with dotnet blockers",
			finding: scfinding.SupplyChainImpactFinding{
				Ecosystem:           "nuget",
				Status:              scfinding.SupplyChainImpactAffectedExact,
				RuntimeReachability: "package_manifest",
				DependencyPath:      []string{"Newtonsoft.Json"},
				DirectDependency:    testutil.BoolPtr(true),
			},
			wantSource:   "nuget",
			wantEvidence: "nuget_dependency_path",
			wantMissing:  ".net reflection dependency-injection and generated-code evidence missing",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := reach.WithSupplyChainReachability(tc.finding)
			if got.Status != scfinding.SupplyChainImpactAffectedExact {
				t.Fatalf("Status = %q, want affected_exact", got.Status)
			}
			if got.Reachability.State != scfinding.SupplyChainReachabilityReachable {
				t.Fatalf("Reachability.State = %q, want reachable", got.Reachability.State)
			}
			if got.Reachability.Confidence != "partial" {
				t.Fatalf("Reachability.Confidence = %q, want partial", got.Reachability.Confidence)
			}
			if got.Reachability.Source != tc.wantSource {
				t.Fatalf("Reachability.Source = %q, want %q", got.Reachability.Source, tc.wantSource)
			}
			if got.Reachability.Evidence != tc.wantEvidence {
				t.Fatalf("Reachability.Evidence = %q, want %q", got.Reachability.Evidence, tc.wantEvidence)
			}
			if got.Reachability.LanguageMaturity != "partial" {
				t.Fatalf("Reachability.LanguageMaturity = %q, want partial", got.Reachability.LanguageMaturity)
			}
			if !testutil.StringSliceContains(got.Reachability.MissingEvidence, tc.wantMissing) {
				t.Fatalf("Reachability.MissingEvidence = %#v, want %q", got.Reachability.MissingEvidence, tc.wantMissing)
			}
		})
	}
}

func TestSupplyChainReachabilityLongTailPartialEvidenceStaysMissingEvidence(t *testing.T) {
	t.Parallel()

	got := reach.WithSupplyChainReachability(scfinding.SupplyChainImpactFinding{
		Ecosystem:           "nuget",
		Status:              scfinding.SupplyChainImpactAffectedExact,
		RuntimeReachability: "package_manifest",
		DependencyPath:      []string{"Legacy.Project", "Newtonsoft.Json"},
		DirectDependency:    testutil.BoolPtr(false),
		MissingEvidence: []string{
			"msbuild property unresolved: PackageVersion",
			"nuget project-reference resolution missing",
		},
	})

	if got.Reachability.State != scfinding.SupplyChainReachabilityMissingEvidence {
		t.Fatalf("Reachability.State = %q, want missing_evidence", got.Reachability.State)
	}
	if got.Reachability.Source != "nuget" {
		t.Fatalf("Reachability.Source = %q, want nuget", got.Reachability.Source)
	}
	if got.Reachability.Evidence != "nuget_dependency_path" {
		t.Fatalf("Reachability.Evidence = %q, want nuget_dependency_path", got.Reachability.Evidence)
	}
	for _, want := range []string{
		"msbuild property unresolved: PackageVersion",
		"nuget project-reference resolution missing",
	} {
		if !testutil.StringSliceContains(got.Reachability.MissingEvidence, want) {
			t.Fatalf("Reachability.MissingEvidence = %#v, want %q", got.Reachability.MissingEvidence, want)
		}
	}
}

func TestOwnedSBOMTargetSupplyChainReachabilityReasonStable(t *testing.T) {
	t.Parallel()

	const wantReason = "runtime, image, or SBOM evidence places the vulnerable component on an owned target"
	for _, evidence := range []string{"image_sbom", "image_os_package", "deployed_image", "host_sbom"} {
		got := reach.WithSupplyChainReachability(scfinding.SupplyChainImpactFinding{
			Ecosystem:           "npm",
			Status:              scfinding.SupplyChainImpactAffectedDerived,
			RuntimeReachability: evidence,
		})
		findingtest.AssertSupplyChainReachability(t, got, scfinding.SupplyChainReachabilityReachable, "runtime_or_sbom", evidence)
		if got.Reachability.Reason != wantReason {
			t.Fatalf("evidence=%q Reason = %q, want %q", evidence, got.Reachability.Reason, wantReason)
		}
	}
}

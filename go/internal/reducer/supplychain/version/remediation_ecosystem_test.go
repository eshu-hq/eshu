// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version_test

import (
	"testing"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

func TestBuildSupplyChainImpactRemediationSupportsLanguageEcosystems(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		finding           scfinding.SupplyChainImpactFinding
		wantReason        string
		wantConfidence    string
		wantAllowsFix     string
		wantFirstPatched  string
		wantParentPackage string
		wantMissing       string
	}{
		{
			name: "go module direct require must be bumped",
			finding: remediationFinding("gomod", "v1.2.3", "v1.2.0", "<v1.2.4", "v1.2.4",
				scfinding.SupplyChainVersionReasonGoSemverAffectedRange, true, []string{"example.com/mod"}),
			wantReason:       version.SupplyChainRemediationReasonDirectRangeBlocked,
			wantConfidence:   version.SupplyChainRemediationConfidenceExact,
			wantAllowsFix:    version.SupplyChainRemediationManifestBlocked,
			wantFirstPatched: "v1.2.4",
		},
		{
			name: "pypi specifier range admits fix",
			finding: remediationFinding("pypi", "2.31.0", ">=2.31,<3", "<2.31.1", "2.31.1",
				scfinding.SupplyChainVersionReasonPyPIPep440AffectedRange, true, []string{"requests"}),
			wantReason:       version.SupplyChainRemediationReasonDirectUpgradeAllowed,
			wantConfidence:   version.SupplyChainRemediationConfidenceExact,
			wantAllowsFix:    version.SupplyChainRemediationManifestAllowed,
			wantFirstPatched: "2.31.1",
		},
		{
			name: "pypi manifest-only range preserves missing installed version",
			finding: remediationFinding("pypi", "", ">=2.31,<3", "<2.31.1", "2.31.1",
				version.SupplyChainVersionReasonRangeOnlyManifest, true, []string{"requests"}),
			wantReason:       version.SupplyChainRemediationReasonDirectUpgradeAllowed,
			wantConfidence:   version.SupplyChainRemediationConfidenceExact,
			wantAllowsFix:    version.SupplyChainRemediationManifestAllowed,
			wantFirstPatched: "2.31.1",
			wantMissing:      version.SupplyChainRemediationMissingObservedVersion,
		},
		{
			name: "maven bracket range admits fix",
			finding: remediationFinding("maven", "3.9.8", "[3.8.0,4.0.0)", "[3.8.0,3.9.9)", "3.9.9",
				scfinding.SupplyChainVersionReasonMavenRangeMatch, true, []string{"org.apache.maven:maven-core"}),
			wantReason:       version.SupplyChainRemediationReasonDirectUpgradeAllowed,
			wantConfidence:   version.SupplyChainRemediationConfidenceExact,
			wantAllowsFix:    version.SupplyChainRemediationManifestAllowed,
			wantFirstPatched: "3.9.9",
		},
		{
			name: "gradle alias uses maven bracket semantics",
			finding: remediationFinding("gradle", "1.7.20", "[1.7.0,1.8.0)", "[1.7.0,1.7.21)", "1.7.21",
				scfinding.SupplyChainVersionReasonMavenRangeMatch, true, []string{"org.jetbrains.kotlin:kotlin-gradle-plugin"}),
			wantReason:       version.SupplyChainRemediationReasonDirectUpgradeAllowed,
			wantConfidence:   version.SupplyChainRemediationConfidenceExact,
			wantAllowsFix:    version.SupplyChainRemediationManifestAllowed,
			wantFirstPatched: "1.7.21",
		},
		{
			name: "nuget prerelease keeps semver ordering",
			finding: remediationFinding("nuget", "13.0.4-beta.1", "[13.0.0,14.0.0)", "[13.0.0,13.0.4)", "13.0.4",
				scfinding.SupplyChainVersionReasonNuGetSemverAffectedRange, true, []string{"Newtonsoft.Json"}),
			wantReason:       version.SupplyChainRemediationReasonDirectUpgradeAllowed,
			wantConfidence:   version.SupplyChainRemediationConfidenceExact,
			wantAllowsFix:    version.SupplyChainRemediationManifestAllowed,
			wantFirstPatched: "13.0.4",
		},
		{
			name: "cargo bare manifest requirement is caret-compatible",
			finding: remediationFinding("cargo", "1.0.116", "1.0.116", "<1.0.117", "1.0.117",
				scfinding.SupplyChainVersionReasonCargoSemverAffectedRange, true, []string{"serde"}),
			wantReason:       version.SupplyChainRemediationReasonDirectUpgradeAllowed,
			wantConfidence:   version.SupplyChainRemediationConfidenceExact,
			wantAllowsFix:    version.SupplyChainRemediationManifestAllowed,
			wantFirstPatched: "1.0.117",
		},
		{
			name: "composer constraint admits fix",
			finding: remediationFinding("composer", "2.4.1", "^2.4", "<2.4.3", "2.4.3",
				scfinding.SupplyChainVersionReasonComposerSemverAffectedRange, true, []string{"symfony/http-foundation"}),
			wantReason:       version.SupplyChainRemediationReasonDirectUpgradeAllowed,
			wantConfidence:   version.SupplyChainRemediationConfidenceExact,
			wantAllowsFix:    version.SupplyChainRemediationManifestAllowed,
			wantFirstPatched: "2.4.3",
		},
		{
			name: "rubygems transitive dependency names parent package",
			finding: remediationFinding("rubygems", "3.2.1", "~> 3.2.0", "<3.2.4", "3.2.4",
				scfinding.SupplyChainVersionReasonRubyGemsAffectedRange, false, []string{"rails", "rack"}),
			wantReason:        version.SupplyChainRemediationReasonTransitiveParentUpgrade,
			wantConfidence:    version.SupplyChainRemediationConfidencePartial,
			wantAllowsFix:     version.SupplyChainRemediationManifestUnknown,
			wantFirstPatched:  "3.2.4",
			wantParentPackage: "rails",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			remediation := version.BuildSupplyChainImpactRemediation(tc.finding)
			if remediation.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q; remediation=%#v", remediation.Reason, tc.wantReason, remediation)
			}
			if remediation.Confidence != tc.wantConfidence {
				t.Fatalf("Confidence = %q, want %q", remediation.Confidence, tc.wantConfidence)
			}
			if remediation.ManifestAllowsFix != tc.wantAllowsFix {
				t.Fatalf("ManifestAllowsFix = %q, want %q", remediation.ManifestAllowsFix, tc.wantAllowsFix)
			}
			if remediation.FirstPatchedVersion != tc.wantFirstPatched {
				t.Fatalf("FirstPatchedVersion = %q, want %q", remediation.FirstPatchedVersion, tc.wantFirstPatched)
			}
			if remediation.MatchReason != tc.finding.MatchReason {
				t.Fatalf("MatchReason = %q, want %q", remediation.MatchReason, tc.finding.MatchReason)
			}
			if remediation.FixedVersionSource != "ghsa" {
				t.Fatalf("FixedVersionSource = %q, want ghsa", remediation.FixedVersionSource)
			}
			if remediation.ParentPackage != tc.wantParentPackage {
				t.Fatalf("ParentPackage = %q, want %q", remediation.ParentPackage, tc.wantParentPackage)
			}
			if tc.wantMissing != "" && !findingtest.ContainsRemediationMissingEvidence(remediation, tc.wantMissing) {
				t.Fatalf("MissingEvidence = %#v, want %q", remediation.MissingEvidence, tc.wantMissing)
			}
		})
	}
}

func TestBuildSupplyChainImpactRemediationSupportsMultipleFixedBranchesPerEcosystem(t *testing.T) {
	t.Parallel()

	finding := remediationFinding("maven", "1.2.0", "[1.0.0,3.0.0)", "[1.0.0,1.2.9)", "2.0.0",
		scfinding.SupplyChainVersionReasonMavenRangeMatch, true, []string{"org.example:lib"})
	finding.FixedVersionSource = "osv"
	finding.FixedVersionBranches = []scfinding.FixedVersionBranch{
		{Version: "2.0.0", Source: "osv"},
		{Version: "1.2.9", Source: "ghsa"},
	}

	remediation := version.BuildSupplyChainImpactRemediation(finding)
	if remediation.Reason != version.SupplyChainRemediationReasonMultiplePatchedBranches {
		t.Fatalf("Reason = %q, want %q", remediation.Reason, version.SupplyChainRemediationReasonMultiplePatchedBranches)
	}
	if remediation.FirstPatchedVersion != "1.2.9" {
		t.Fatalf("FirstPatchedVersion = %q, want same-major branch 1.2.9", remediation.FirstPatchedVersion)
	}
	if remediation.FixedVersionSource != "ghsa" {
		t.Fatalf("FixedVersionSource = %q, want selected branch source ghsa", remediation.FixedVersionSource)
	}
	if remediation.Confidence != version.SupplyChainRemediationConfidencePartial {
		t.Fatalf("Confidence = %q, want partial", remediation.Confidence)
	}
	if got := findingtest.RemediationBranchVersions(remediation.PatchedVersionBranches); !got["1.2.9"] || !got["2.0.0"] {
		t.Fatalf("PatchedVersionBranches = %#v, want both 1.2.9 and 2.0.0", got)
	}
}

func TestBuildSupplyChainImpactRemediationSupportsVendorOSManagers(t *testing.T) {
	t.Parallel()

	rpm := remediationFinding("redhat", "1:3.0.7-18.el9_2", "", "1:3.0.7-18.el9_2", "1:3.0.7-19.el9_2",
		scfinding.SupplyChainVersionReasonRPMExactAffected, true, []string{"openssl"})
	rpm.FixedVersionSource = "redhat"
	rpm.FixedVersionBranches = []scfinding.FixedVersionBranch{{Version: "1:3.0.7-19.el9_2", Source: "redhat"}}

	remediation := version.BuildSupplyChainImpactRemediation(rpm)
	if remediation.Reason != version.SupplyChainRemediationReasonDirectUpgradeAllowed {
		t.Fatalf("rpm Reason = %q, want direct_upgrade_allowed", remediation.Reason)
	}
	if remediation.Confidence != version.SupplyChainRemediationConfidenceExact {
		t.Fatalf("rpm Confidence = %q, want exact", remediation.Confidence)
	}
	if remediation.FirstPatchedVersion != "1:3.0.7-19.el9_2" {
		t.Fatalf("rpm FirstPatchedVersion = %q, want vendor EVR fix", remediation.FirstPatchedVersion)
	}
	if remediation.FixedVersionSource != "redhat" {
		t.Fatalf("rpm FixedVersionSource = %q, want redhat", remediation.FixedVersionSource)
	}

	dpkg := remediationFinding("debian", "1.2.3-1", "", "1.2.3-1", "1.2.3-2",
		scfinding.SupplyChainVersionReasonDPKGExactAffected, true, []string{"openssl"})
	dpkg.FixedVersionSource = "debian"
	dpkg.FixedVersionBranches = []scfinding.FixedVersionBranch{{Version: "1.2.3-2", Source: "debian"}}

	dpkgRemediation := version.BuildSupplyChainImpactRemediation(dpkg)
	if dpkgRemediation.Reason != version.SupplyChainRemediationReasonDirectUpgradeAllowed {
		t.Fatalf("dpkg Reason = %q, want direct_upgrade_allowed", dpkgRemediation.Reason)
	}
	if dpkgRemediation.Confidence != version.SupplyChainRemediationConfidenceExact {
		t.Fatalf("dpkg Confidence = %q, want exact", dpkgRemediation.Confidence)
	}
	if dpkgRemediation.FirstPatchedVersion != "1.2.3-2" {
		t.Fatalf("dpkg FirstPatchedVersion = %q, want dpkg fixed version", dpkgRemediation.FirstPatchedVersion)
	}
	if findingtest.ContainsRemediationMissingEvidence(dpkgRemediation, version.SupplyChainRemediationMissingEcosystemUnsupported) {
		t.Fatalf("dpkg MissingEvidence = %#v, did not expect unsupported ecosystem evidence", dpkgRemediation.MissingEvidence)
	}
}

func remediationFinding(
	ecosystem string,
	observed string,
	requested string,
	vulnerableRange string,
	fixed string,
	matchReason string,
	direct bool,
	path []string,
) scfinding.SupplyChainImpactFinding {
	return scfinding.SupplyChainImpactFinding{
		Ecosystem:          ecosystem,
		ObservedVersion:    observed,
		RequestedRange:     requested,
		VulnerableRange:    vulnerableRange,
		FixedVersion:       fixed,
		FixedVersionSource: "ghsa",
		MatchReason:        matchReason,
		DependencyPath:     path,
		DependencyDepth:    len(path),
		DirectDependency:   testutil.BoolPtr(direct),
		FixedVersionBranches: []scfinding.FixedVersionBranch{
			{Version: fixed, Source: "ghsa"},
		},
	}
}

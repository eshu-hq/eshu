// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// mavenConsumptionFact builds a reducer_package_consumption_correlation
// fixture for one Maven coordinate observed by a repository manifest.
func mavenConsumptionFact(factID, packageID, repositoryID, observedVersion string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: correlation.PackageConsumptionFactKind,
		Payload: map[string]any{
			"package_id":       packageID,
			"repository_id":    repositoryID,
			"observed_version": observedVersion,
		},
	}
}

// ssmHostApplicationFact builds an aws_ssm_host_application fixture for one
// allowlisted AWS:Application inventory row.
func ssmHostApplicationFact(factID, instanceID, name, version string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: cloud.SSMHostApplicationFactKind,
		Payload: map[string]any{
			"partition":      "aws",
			"account_id":     "123456789012",
			"region":         "us-east-1",
			"instance_id":    instanceID,
			"resource_type":  "AWS::EC2::Instance",
			"source_type":    "AWS:Application",
			"schema_version": "1.0",
			"capture_time":   "2026-06-01T00:00:00Z",
			"name":           name,
			"version":        version,
		},
	}
}

func TestCPEMatchesMavenConsumptionExact(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-tomcat", "CVE-2026-9001", 8.6),
		vulnerabilityAffectedProductWithRangeFact(
			"prod-tomcat", "CVE-2026-9001",
			"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
			"match-tomcat-1", true,
			"9.0.0", "", "9.0.80", "",
		),
		mavenConsumptionFact("consume-tomcat", "pkg:maven/org.apache.tomcat/tomcat@9.0.80", "repo-legacy", "9.0.80"),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	if got.Confidence != "cpe_exact" {
		t.Fatalf("Confidence = %q, want cpe_exact", got.Confidence)
	}
	if got.RepositoryID != "repo-legacy" {
		t.Fatalf("RepositoryID = %q, want repo-legacy", got.RepositoryID)
	}
	if got.ObservedVersion != "9.0.80" {
		t.Fatalf("ObservedVersion = %q, want 9.0.80", got.ObservedVersion)
	}
	if got.PackageID != "pkg:maven/org.apache.tomcat/tomcat@9.0.80" {
		t.Fatalf("PackageID = %q, want the matched consumption row identity", got.PackageID)
	}
	if got.Ecosystem != "maven" {
		t.Fatalf("Ecosystem = %q, want maven", got.Ecosystem)
	}
	if got.PackageName != "org.apache.tomcat:tomcat" {
		t.Fatalf("PackageName = %q, want org.apache.tomcat:tomcat", got.PackageName)
	}
	if got.RuntimeReachability != "package_manifest" {
		t.Fatalf("RuntimeReachability = %q, want package_manifest", got.RuntimeReachability)
	}
	if got.Reachability == nil || got.Reachability.State != SupplyChainReachabilityUnknown {
		t.Fatalf("Reachability.State = %#v, want unknown for manifest-only evidence", got.Reachability)
	}
	for _, wantAbsent := range []string{"package version evidence missing", "image or SBOM attachment evidence missing"} {
		for _, missing := range got.MissingEvidence {
			if missing == wantAbsent {
				t.Fatalf("MissingEvidence = %#v, must not claim %q for an owned manifest match", got.MissingEvidence, wantAbsent)
			}
		}
	}
}

func TestCPEMatchesMavenConsumptionMapped(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-seam", "CVE-2026-9002", 9.1),
		vulnerabilityAffectedProductWithRangeFact(
			"prod-seam", "CVE-2026-9002",
			"cpe:2.3:a:jboss:seam:*:*:*:*:*:*:*:*",
			"match-seam-1", true,
			"2.0.0", "", "2.3.1", "",
		),
		mavenConsumptionFact("consume-seam", "pkg:maven/org.jboss.seam/jboss-seam@2.3.1", "repo-seam", "2.3.1"),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	if got.Confidence != "cpe_mapped" {
		t.Fatalf("Confidence = %q, want cpe_mapped", got.Confidence)
	}
	if got.RepositoryID != "repo-seam" {
		t.Fatalf("RepositoryID = %q, want repo-seam", got.RepositoryID)
	}
}

func TestCPEDoesNotMatchUnrelatedVendorCollision(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-collide", "CVE-2026-9003", 8.6),
		vulnerabilityAffectedProductWithRangeFact(
			"prod-collide", "CVE-2026-9003",
			"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
			"match-collide-1", true,
			"9.0.0", "", "9.0.80", "",
		),
		// Same artifact name, unrelated vendor: must not match.
		mavenConsumptionFact("consume-collide", "pkg:maven/org.example/tomcat@9.0.80", "repo-other", "9.0.80"),
	})

	if got := len(findings); got != 0 {
		t.Fatalf("len(findings) = %d, want 0 for unrelated vendor collision: %#v", got, findings)
	}
}

func TestCPEDoesNotMatchUnrelatedProductCollision(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-collide2", "CVE-2026-9004", 8.6),
		vulnerabilityAffectedProductWithRangeFact(
			"prod-collide2", "CVE-2026-9004",
			"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
			"match-collide2-1", true,
			"9.0.0", "", "9.0.80", "",
		),
		// Same vendor group, unrelated artifact: must not match.
		mavenConsumptionFact("consume-collide2", "pkg:maven/org.apache.tomcat/tomcat-native@9.0.80", "repo-other", "9.0.80"),
	})

	if got := len(findings); got != 0 {
		t.Fatalf("len(findings) = %d, want 0 for unrelated product collision: %#v", got, findings)
	}
}

func TestCPEDoesNotMatchConsumptionOutsideVersionBounds(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-bounds", "CVE-2026-9005", 8.6),
		vulnerabilityAffectedProductWithRangeFact(
			"prod-bounds", "CVE-2026-9005",
			"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
			"match-bounds-1", true,
			"9.0.0", "", "9.0.80", "",
		),
		mavenConsumptionFact("consume-bounds", "pkg:maven/org.apache.tomcat/tomcat@9.0.81", "repo-legacy", "9.0.81"),
	})

	if got := len(findings); got != 0 {
		t.Fatalf("len(findings) = %d, want 0 for consumption outside version bounds: %#v", got, findings)
	}
}

func TestCPEWildcardWithoutBoundsDoesNotMatchConsumption(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-amb", "CVE-2026-9006", 8.6),
		// Unbounded wildcard: fail closed, even with an identity match.
		vulnerabilityAffectedProductFact(
			"prod-amb", "CVE-2026-9006",
			"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
			"match-amb-1", true,
		),
		mavenConsumptionFact("consume-amb", "pkg:maven/org.apache.tomcat/tomcat@9.0.80", "repo-legacy", "9.0.80"),
	})

	if got := len(findings); got != 0 {
		t.Fatalf("len(findings) = %d, want 0 for ambiguous unbounded wildcard: %#v", got, findings)
	}
}

func TestCPEMatchesSSMHostApplication(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-ssm", "CVE-2026-9007", 8.6),
		vulnerabilityAffectedProductWithRangeFact(
			"prod-ssm", "CVE-2026-9007",
			"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
			"match-ssm-1", true,
			"8.5.0", "", "8.5.100", "",
		),
		ssmHostApplicationFact("ssm-tomcat", "i-0123456789abcdef0", "Apache Tomcat", "8.5.99"),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	if got.Confidence != "cpe_mapped" {
		t.Fatalf("Confidence = %q, want cpe_mapped", got.Confidence)
	}
	if got.ObservedVersion != "8.5.99" {
		t.Fatalf("ObservedVersion = %q, want 8.5.99", got.ObservedVersion)
	}
	if got.PackageName != "Apache Tomcat" {
		t.Fatalf("PackageName = %q, want the installed display name the token join verified", got.PackageName)
	}
	if got.RuntimeReachability != "host_inventory" {
		t.Fatalf("RuntimeReachability = %q, want host_inventory", got.RuntimeReachability)
	}
	if got.Reachability == nil || got.Reachability.State != SupplyChainReachabilityReachable {
		t.Fatalf("Reachability.State = %#v, want reachable for installed host software", got.Reachability)
	}
	// The host row carries no package identity, so only the attachment
	// entry must be absent: a host-anchored install never needs image or
	// SBOM evidence.
	for _, missing := range got.MissingEvidence {
		if missing == "image or SBOM attachment evidence missing" {
			t.Fatalf("MissingEvidence = %#v, must not demand image evidence for an owned host install", got.MissingEvidence)
		}
	}
}

// TestApplyCPEHostApplicationIdentityCarriesPackageIdentity pins the
// package-ID carry from an SSM host row that reports one: inventory rows
// without a package_id leave the finding's identity blank rather than
// inventing one.
func TestApplyCPEHostApplicationIdentityCarriesPackageIdentity(t *testing.T) {
	t.Parallel()

	finding := SupplyChainImpactFinding{}
	evaluate.ApplyCPEHostApplicationIdentity(&finding, evaluate.CpeConsumptionImpactPath{
		HostApps: []supplychainmodel.HostApplication{
			{FactID: "host-app-1", InstanceID: "i-1", Name: "Apache Tomcat", Version: "8.5.99", PackageID: "pkg:maven/org.apache.tomcat/tomcat@8.5.99"},
		},
	})
	if finding.PackageID != "pkg:maven/org.apache.tomcat/tomcat@8.5.99" {
		t.Fatalf("PackageID = %q, want the SSM row's package identity", finding.PackageID)
	}
	if finding.PackageName != "Apache Tomcat" {
		t.Fatalf("PackageName = %q, want the installed display name", finding.PackageName)
	}
	if finding.Ecosystem != "" {
		t.Fatalf("Ecosystem = %q, want blank: display names never prove the installer", finding.Ecosystem)
	}
}

func TestCPEMavenDependencyWithoutGHSAProducesRankedFinding(t *testing.T) {
	t.Parallel()

	// A Maven dependency with only an NVD CPE-only CVE still produces a
	// ranked owned finding instead of a silent weak_product drop. This test
	// proves the consumption join only: the EOL catalog plays no part in
	// producing the finding (tomcat 8.5 EOL status is pinned separately in
	// the eol package's TestResolveFrameworkTomcatEOL).
	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-legacy", "CVE-2026-9010", 9.8),
		vulnerabilityAffectedProductWithRangeFact(
			"prod-legacy", "CVE-2026-9010",
			"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
			"match-legacy-1", true,
			"8.5.0", "", "8.5.100", "",
		),
		mavenConsumptionFact("consume-legacy", "pkg:maven/org.apache.tomcat/tomcat@8.5.99", "repo-legacy", "8.5.99"),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	if got.Confidence != "cpe_exact" {
		t.Fatalf("Confidence = %q, want cpe_exact", got.Confidence)
	}
	if got.RepositoryID == "" {
		t.Fatal("legacy finding carries no RepositoryID: it is not ranked to an owner")
	}
}

func TestSupplyChainImpactHandlerReportsCPEConsumptionMatches(t *testing.T) {
	t.Parallel()

	scopeFacts := []facts.Envelope{
		vulnerabilityCVEFact("cve-1", "CVE-2026-0951", 8.6),
		vulnerabilityAffectedProductWithRangeFact(
			"prod-1", "CVE-2026-0951",
			"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
			"match-1", true,
			"9.0.0", "", "9.0.80", "",
		),
		mavenConsumptionFact("consume-1", "pkg:maven/org.apache.tomcat/tomcat@9.0.80", "repo-legacy", "9.0.80"),
	}

	result := handleSupplyChainImpactForSignal(t, scopeFacts)

	// The literal is the operator-facing contract; do not route it through the constant.
	got, ok := result.SubSignals["cpe_consumption_matches"]
	if !ok {
		t.Fatal("SubSignals[\"cpe_consumption_matches\"] missing; an operator cannot tell a clean pass from an unreported one")
	}
	if got != 1 {
		t.Fatalf("SubSignals[\"cpe_consumption_matches\"] = %v, want 1", got)
	}
}

func TestCPEDoesNotMatchSSMHostApplicationOutsideBounds(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-ssm2", "CVE-2026-9008", 8.6),
		vulnerabilityAffectedProductWithRangeFact(
			"prod-ssm2", "CVE-2026-9008",
			"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
			"match-ssm2-1", true,
			"8.5.0", "", "8.5.100", "",
		),
		ssmHostApplicationFact("ssm-tomcat2", "i-0123456789abcdef0", "Apache Tomcat", "10.1.0"),
	})

	if got := len(findings); got != 0 {
		t.Fatalf("len(findings) = %d, want 0 for host app outside bounds: %#v", got, findings)
	}
}

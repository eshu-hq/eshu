// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	scadvisory "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

func authorizedOSVAdvisories(tb testing.TB, names ...string) ([]facts.Envelope, []AdvisoryAuthorityDependency) {
	tb.Helper()
	var advisories []facts.Envelope
	for _, name := range names {
		for _, envelope := range testutil.ConvertedOSVFixture(tb, name, false) {
			if evaluate.AuthorizedImpactAdvisoryKind(envelope.FactKind) {
				advisories = append(advisories, envelope)
			}
		}
	}
	authority := []AdvisoryAuthorityDependency{{
		Kind: "public_registration", ID: "registration-osv", RevisionID: "revision-osv",
		AdvisoryScopeID: advisories[0].ScopeID, AdvisoryGenerationID: advisories[0].GenerationID,
		ConfigFingerprint: "config-osv", ProviderID: "osv", TrustedSourceClass: "osv",
		ContentProfile: "supply_chain_impact_v1",
	}}
	return advisories, authority
}

func authorizedOSVTarget(
	i int,
	advisories []facts.Envelope,
	authority []AdvisoryAuthorityDependency,
	row testutil.InstalledOSRow,
) AuthorizedScanImpactEvidence {
	target := fmt.Sprintf("image://derived/%064x", i+1)
	generation := fmt.Sprintf("scan-generation-%d", i)
	digest := fmt.Sprintf("sha256:%064x", i+1)
	osPackage := row.Envelope()
	osPackage.FactID = fmt.Sprintf("os-%s-%d", row.Name, i)
	osPackage.ScopeID = target
	osPackage.GenerationID = generation
	osPackage.SourceRef.SourceRecordID = target
	analysis := testutil.ScannerWorkerAnalysisFact(target, generation, digest, "registry.example/app@"+digest)
	analysis.SourceRef.SourceRecordID = target
	return AuthorizedScanImpactEvidence{
		ScanTargetID: target, ScanGenerationID: generation,
		OSPackages: []facts.Envelope{osPackage}, Analyses: []facts.Envelope{analysis},
		Advisories: advisories, AuthorityDependencies: authority, Complete: true,
	}
}

func osvDebianCurlFactWith(ranges ...supplychainmodel.AffectedRange) supplychainmodel.AffectedPackage {
	fact := testutil.OSVDebianCurlFact()
	fact.AffectedVersions = nil
	fact.AffectedRanges = ranges
	fact.FixedVersions = scversion.RangeFixedVersions(ranges)
	return fact
}

func classifyTaggedOSFact(
	fact supplychainmodel.AffectedPackage,
	row supplychainmodel.OSPackage,
	observed string,
) (supplychainmodel.AffectedPackage, scversion.SupplyChainVersionMatchDecision) {
	pkgs := scversion.SelectOSAdvisoryRelease([]supplychainmodel.AffectedPackage{fact}, row)
	decision := scversion.EvaluateSupplyChainVersionMatch("os", observed, "", scadvisory.SingleFixedVersion(pkgs[0].FixedVersions), pkgs)
	return pkgs[0], decision
}

const (
	unjoinableCVE       = "CVE-2023-9990"
	unjoinablePackageID = "pkg:deb/ubuntu/curl"
	unjoinablePURL      = "pkg:deb/ubuntu/curl?arch=amd64&distro=ubuntu-22.04"
	unjoinableVersion   = "1.0-3"
	unjoinableAdvisory  = "USN-9990-1"
)

func unjoinableRetractedCVE(how string) facts.Envelope {
	if how == "withdrawn" {
		return testutil.VulnerabilityCVEFactWithdrawn("cve-own", unjoinableCVE, "ubuntu", unjoinableAdvisory, 7.5, "HIGH",
			"2026-10-01T00:00:00Z", "2026-11-01T00:00:00Z")
	}
	cve := testutil.VulnerabilityCVEFactWithProvenance("cve-own", unjoinableCVE, "ubuntu", unjoinableAdvisory, 7.5, "", "HIGH", "2026-10-01T00:00:00Z")
	cve.Payload["status"] = "Rejected"
	return cve
}

func unjoinableRetractedPackage(ecosystem string) facts.Envelope {
	return facts.Envelope{FactID: "affected-own", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: map[string]any{
		"cve_id": unjoinableCVE, "advisory_id": unjoinableAdvisory, "source": "ubuntu", "ecosystem": ecosystem,
		"package_id": unjoinablePackageID, "package_name": "curl", "purl": unjoinablePURL, "affected_versions": []any{unjoinableVersion},
	}}
}

func unjoinableLiveCVE(source string) facts.Envelope {
	return testutil.VulnerabilityCVEFactWithProvenance("cve-other", unjoinableCVE, source, "EXT-1", 7.5, "", "HIGH", "2026-10-01T00:00:00Z")
}

func unjoinableLivePackage(source, ecosystem, purl string) facts.Envelope {
	payload := map[string]any{
		"cve_id": unjoinableCVE, "advisory_id": "EXT-1", "source": source, "ecosystem": ecosystem,
		"package_id": unjoinablePackageID, "package_name": "curl", "fixed_versions": []any{"1.0-2"},
	}
	if purl != "" {
		payload["purl"] = purl
	}
	return facts.Envelope{FactID: "affected-other", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: payload}
}

type vendorLineScenario struct {
	name                 string
	source               string
	packageID            string
	ecosystem            string
	advisory             string
	purlFormat           string
	version              string
	matchLine, otherLine string
	row                  func(release string) testutil.InstalledOSRow
	hostRelease          string
	derivation           string
	exactReason          string
}

var vendorLineScenarios = []vendorLineScenario{
	{
		name: "dpkg binary", source: "debian", packageID: "pkg:deb/debian/curl", ecosystem: "deb", advisory: "curl",
		purlFormat: "pkg:deb/debian/curl?arch=amd64&distro=%s", version: "1:1.0-3",
		matchLine: "debian-12", otherLine: "debian-11", hostRelease: "12",
		row:        func(release string) testutil.InstalledOSRow { return testutil.DebianCurl(release, "1:1.0-3") },
		derivation: evaluate.OsPackageMatchDerivationBinary, exactReason: scfinding.SupplyChainVersionReasonDPKGExactAffected,
	},
	{
		name: "dpkg source", source: "debian", packageID: "pkg:deb/debian/openssl", ecosystem: "deb", advisory: "openssl",
		purlFormat: "pkg:deb/debian/openssl?arch=source&distro=%s", version: "3.0.9-1",
		matchLine: "debian-12", otherLine: "debian-11", hostRelease: "12",
		row: func(release string) testutil.InstalledOSRow {
			return testutil.LibsslRow("debian", release, "3.0.9-1", "openssl")
		},
		derivation: evaluate.OsPackageMatchDerivationSource, exactReason: scfinding.SupplyChainVersionReasonDPKGExactAffected,
	},
	{
		name: "apk binary", source: "alpine", packageID: "pkg:apk/alpine/curl", ecosystem: "apk", advisory: "curl",
		purlFormat: "pkg:apk/alpine/curl?arch=x86_64&distro=%s", version: "8.15.0-r4",
		matchLine: "alpine-3.18", otherLine: "alpine-3.19", hostRelease: "3.18.4",
		row:        func(release string) testutil.InstalledOSRow { return testutil.AlpineCurl(release, "8.15.0-r4") },
		derivation: evaluate.OsPackageMatchDerivationBinary, exactReason: scfinding.SupplyChainVersionReasonAPKExactAffected,
	},
	{
		name: "apk source", source: "alpine", packageID: "pkg:apk/alpine/curl", ecosystem: "apk", advisory: "curl",
		purlFormat: "pkg:apk/alpine/curl?arch=source&distro=%s", version: "8.15.0-r4",
		matchLine: "alpine-3.18", otherLine: "alpine-3.19", hostRelease: "3.18.4",
		row: func(release string) testutil.InstalledOSRow {
			return testutil.InstalledOSRow{
				Vendor: "alpine", Release: release, Manager: "apk", Name: "libcurl", Arch: "x86_64",
				Version: "8.15.0-r4", Source: "curl",
			}
		},
		derivation: evaluate.OsPackageMatchDerivationSource, exactReason: scfinding.SupplyChainVersionReasonAPKExactAffected,
	},
}

func (s vendorLineScenario) affectedEnvelope(purl string) facts.Envelope {
	payload := map[string]any{
		"cve_id": testutil.VendorLineCVE, "advisory_id": "VENDOR-9945-1", "source": s.source,
		"package_id": s.packageID, "ecosystem": s.ecosystem, "package_name": s.advisory,
		"affected_versions": []any{s.version},
	}
	if purl != "" {
		payload["purl"] = purl
	}
	return facts.Envelope{FactID: "affected-vendor-9945", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: payload}
}

func (s vendorLineScenario) purl(line string) string {
	return fmt.Sprintf(s.purlFormat, line)
}

func repJoinAdvisory(envelope facts.Envelope, source string) facts.Envelope {
	envelope.ScopeID = "vuln-intel://" + source + "/feed"
	envelope.GenerationID = "gen-" + source
	envelope.SourceRef.SourceRecordID = envelope.FactID
	return envelope
}

func repJoinAuthority(source string) AdvisoryAuthorityDependency {
	return AdvisoryAuthorityDependency{
		Kind: "public_registration", ID: "registration-" + source, RevisionID: "revision-" + source,
		AdvisoryScopeID: "vuln-intel://" + source + "/feed", AdvisoryGenerationID: "gen-" + source,
		ConfigFingerprint: "config-" + source, ProviderID: source, TrustedSourceClass: source,
		ContentProfile: "supply_chain_impact_v1",
	}
}

func buildRetractionFinding(t *testing.T, envelopes ...facts.Envelope) SupplyChainImpactFinding {
	t.Helper()
	findings := BuildSupplyChainImpactFindings(envelopes)
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want exactly 1: %#v", len(findings), findings)
	}
	findings[0].Suppression = EvaluateSupplyChainSuppression(findings[0], nil, time.Unix(0, 0).UTC())
	return findings[0]
}

func retractionPackageFact(factID, cveID, source, advisoryID, fixedVersion string) facts.Envelope {
	return testutil.VulnerabilityAffectedPackageFactWithSource(
		factID, cveID, source, advisoryID, testutil.RetractionPackageID, "npm", "widget", "1.0.0", fixedVersion,
	)
}

func retractionConsumption() facts.Envelope {
	return testutil.PackageConsumptionFactWithRange("consume-1", testutil.RetractionPackageID, testutil.RepositoryID, "1.0.0")
}

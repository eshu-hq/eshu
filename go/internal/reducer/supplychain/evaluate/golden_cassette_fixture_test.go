// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// This file is the fast, Docker-free framework proof for the B-7
// golden-corpus cassette backfill (epic #5462 order-0 part B): it proves the
// envelope shapes the cassette's "debian-image" scope carries in
// testdata/cassettes/vulnerabilityintelligence/supply-chain-demo.json are
// schema-consistent with the CURRENT reducer and synthesize the intended
// supply-chain-impact truth, without needing the full live gate. The fact
// payloads below mirror the payloads committed in that cassette scope; the
// committed JSON itself is validated by TestCommittedCassettesValid and the
// live B-7 replay, so this file's unique value is the synthesis assertions
// (the derived finding shape and enrichment) the schema gate cannot check.
// This cassette scope carries an os_package fact but NO sibling
// scanner_worker.analysis fact, so after #5463 deleted the
// scope_id-as-SubjectDigest fallback the os_package-backed finding below
// asserts SubjectDigest is BLANK: classifySupplyChainImpactPackage anchors
// SubjectDigest on the real image_digest of a sibling scanner_worker.analysis
// fact joined by ScopeID+GenerationID, and with no such sibling here it must
// leave SubjectDigest empty rather than substituting the opaque scope_id (a
// scan-target locator, never a sha256). The finding itself is still retained
// because a vendor-matched os_package is its own owned anchor
// (supplyChainImpactFindingHasOwnedAnchor). #5464 adds the scanner_worker.
// analysis cassette fact + the queryable real-digest assertion.
const goldenCassetteDebianImageScopeID = "vulnerability_intelligence:supply-chain-demo:debian-image"

// TestGoldenCassetteDebianOSPackageChainSynthesizesFinding proves the
// debian/openssl CVE+affected_package+os_package chain the cassette backfill
// adds produces exactly one image_os_package-backed
// SupplyChainImpactAffectedExact finding, and that the epss_score /
// known_exploited enrichment facts for the same CVE populate the finding's
// risk signals (EPSSProbability, EPSSPercentile, KnownExploited,
// PriorityReason). It also proves the sibling standalone kinds
// (affected_product, reference, source_snapshot, warning) decode without
// error and without perturbing this finding, since they are schema-valid
// coverage facts the current reducer does not join into any finding
// (affected_product is shadowed because this CVE already has an
// affected_package; reference, source_snapshot, and warning have no case in
// addSupplyChainImpactIndexEntry). The scope carries no Go facts: the
// synthetic debian Go pair was deleted in #10030 (no real counterpart),
// and real scanner output lives in the orders-api scope.
func TestGoldenCassetteDebianOSPackageChainSynthesizesFinding(t *testing.T) {
	t.Parallel()

	envelopes := goldenCassetteDebianImageChainEnvelopes()

	findings := evaluate.BuildSupplyChainImpactFindings(envelopes)

	var got *finding.SupplyChainImpactFinding
	for i := range findings {
		if findings[i].CVEID == "CVE-2026-00010" {
			got = &findings[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("no finding for CVE-2026-00010 among %d findings: %#v", len(findings), findings)
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want exactly 1 (the affected_product fact for the same CVE must not "+
			"produce a second finding while an affected_package finding already exists): %#v",
			len(findings), findings)
	}

	findingtest.AssertSupplyChainImpactStatus(t, *got, finding.SupplyChainImpactAffectedExact)
	if got.RuntimeReachability != "image_os_package" {
		t.Fatalf("RuntimeReachability = %q, want image_os_package", got.RuntimeReachability)
	}
	if got.MatchReason != finding.SupplyChainVersionReasonDPKGExactAffected {
		t.Fatalf("MatchReason = %q, want exact DPKG affected-version evidence", got.MatchReason)
	}
	if got.DetectionProfile != finding.DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want precise for exact DPKG affected-version evidence", got.DetectionProfile)
	}
	if got.SubjectDigest != "" {
		t.Fatalf("SubjectDigest = %q, want empty: this cassette scope carries no "+
			"scanner_worker.analysis sibling fact, and #5463 deleted the scope_id-as-SubjectDigest "+
			"fallback, so an os_package finding with no real image digest leaves SubjectDigest blank "+
			"rather than substituting the scope_id %q", got.SubjectDigest, goldenCassetteDebianImageScopeID)
	}
	if got.ObservedVersion != "3.0.11-1~deb12u2" {
		t.Fatalf("ObservedVersion = %q, want the installed dpkg EVR", got.ObservedVersion)
	}
	if got.FixedVersionSource != "debian" {
		t.Fatalf("FixedVersionSource = %q, want debian", got.FixedVersionSource)
	}
	path := strings.Join(got.EvidencePath, " -> ")
	if !strings.Contains(path, chain.VulnerabilityOSPackageFactKind) {
		t.Fatalf("EvidencePath = %#v, want os package evidence", got.EvidencePath)
	}

	// Enrichment: epss_score + known_exploited populate risk signals for
	// every finding keyed on this CVE, including the os_package-backed one
	// (applyRiskSignals, product.go), regardless of
	// which extraction path produced the finding.
	if got.EPSSProbability != "0.87345" {
		t.Fatalf("EPSSProbability = %q, want 0.87345 from the epss_score fact", got.EPSSProbability)
	}
	if got.EPSSPercentile != "0.99" {
		t.Fatalf("EPSSPercentile = %q, want 0.99 (0.01-floored from 0.99012)", got.EPSSPercentile)
	}
	if !got.KnownExploited {
		t.Fatalf("KnownExploited = false, want true from the known_exploited fact")
	}
	// withSupplyChainImpactPriority (priority.go)
	// overwrites PriorityReason with the final triage-bucket sentence after
	// applyRiskSignals sets its own interim value, so KnownExploited's
	// effect is asserted through PriorityReasonCodes/PriorityContributions
	// instead of PriorityReason text.
	if !testutil.ContainsString(got.PriorityReasonCodes, "cisa_kev") {
		t.Fatalf("PriorityReasonCodes = %#v, want cisa_kev present", got.PriorityReasonCodes)
	}
}

// TestGoldenCassetteDebianImageChainEnvelopesDecodeWithoutQuarantine proves
// every envelope the cassette carries in the debian-image scope decodes
// cleanly through buildSupplyChainImpactFindingsWithQuarantine with zero
// quarantined facts and no fatal error, so none of the cassette payloads
// will surface as an input_invalid dead-letter or abort the golden-corpus
// gate's replay. The scope carries no Go facts since #10030 deleted the
// synthetic pair (no real counterpart); real scanner output is covered by
// the recorded-10030 tests.
func TestGoldenCassetteDebianImageChainEnvelopesDecodeWithoutQuarantine(t *testing.T) {
	t.Parallel()

	envelopes := goldenCassetteDebianImageChainEnvelopes()

	findings, quarantined, err := evaluate.BuildSupplyChainImpactFindingsWithQuarantine(envelopes)
	if err != nil {
		t.Fatalf("buildSupplyChainImpactFindingsWithQuarantine() error = %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %d, want 0: %#v", len(quarantined), quarantined)
	}
	if len(findings) == 0 {
		t.Fatalf("findings = 0, want at least the debian os_package finding")
	}
}

// goldenCassetteDebianImageChainEnvelopes returns the exact fact set (fact
// kind + payload) the cassette carries in the
// "vulnerability_intelligence:supply-chain-demo:debian-image" scope. Every
// envelope shares goldenCassetteDebianImageScopeID because a cassette scope
// has no per-fact ScopeID (see the file doc comment above). The scope
// carries no Go facts since #10030 deleted the synthetic pair.
func goldenCassetteDebianImageChainEnvelopes() []facts.Envelope {
	const scopeID = goldenCassetteDebianImageScopeID
	return []facts.Envelope{
		{
			FactID:   "debian-cve-scd-00010",
			FactKind: chain.VulnerabilityCVEFactKind,
			ScopeID:  scopeID,
			Payload: map[string]any{
				"collector_instance_id": "collector-vulnintel-scd",
				"source":                "debian",
				"source_schema_version": "1.0",
				"advisory_id":           "DSA-2026-00010",
				"cve_id":                "CVE-2026-00010",
				"aliases":               []any{"CVE-2026-00010", "DSA-2026-00010"},
				"related":               []any{},
				"summary":               "Synthetic supply-chain-demo Debian OpenSSL advisory",
				"details":               "Synthetic Debian security advisory for the golden-corpus replay cassette OS-package chain.",
				"published_at":          "2026-06-20T00:00:00Z",
				"modified_at":           "2026-06-24T00:00:00Z",
				"withdrawn_at":          "",
				"cvss_score":            7.5,
				"cvss_vector":           "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N",
				"severity_label":        "HIGH",
				"correlation_anchors":   []any{"CVE-2026-00010", "DSA-2026-00010"},
			},
		},
		{
			FactID:   "debian-affected-package-scd-00010",
			FactKind: chain.VulnerabilityAffectedPackageFactKind,
			ScopeID:  scopeID,
			Payload: map[string]any{
				"cve_id":            "CVE-2026-00010",
				"advisory_id":       "DSA-2026-00010",
				"source":            "debian",
				"package_id":        "pkg:deb/debian/openssl",
				"purl":              "pkg:deb/debian/openssl?arch=amd64&distro=debian-12",
				"ecosystem":         "deb",
				"package_name":      "openssl",
				"affected_versions": []any{"3.0.11-1~deb12u2"},
				"fixed_versions":    []any{"3.0.11-1~deb12u3"},
			},
		},
		{
			FactID:   "debian-os-package-scd-00010",
			FactKind: chain.VulnerabilityOSPackageFactKind,
			ScopeID:  scopeID,
			Payload: map[string]any{
				"distro":                 "debian",
				"distro_version":         "12",
				"package_manager":        "dpkg",
				"name":                   "openssl",
				"arch":                   "amd64",
				"repository_class":       "vendor",
				"vendor_advisory_source": "debian",
				"installed_version_raw":  "3.0.11-1~deb12u2",
				"purl":                   "pkg:deb/debian/openssl@3.0.11-1~deb12u2?arch=amd64&distro=debian-12",
			},
		},
		{
			FactID:   "debian-epss-scd-00010",
			FactKind: chain.VulnerabilityEPSSScoreFactKind,
			ScopeID:  scopeID,
			Payload: map[string]any{
				"cve_id":      "CVE-2026-00010",
				"probability": "0.87345",
				"percentile":  "0.99012",
				"score_date":  "2026-06-24",
			},
		},
		{
			FactID:   "debian-kev-scd-00010",
			FactKind: chain.VulnerabilityKnownExploitedFactKind,
			ScopeID:  scopeID,
			Payload: map[string]any{
				"cve_id":                        "CVE-2026-00010",
				"catalog_version":               "2026.06.24",
				"catalog_date_released":         "2026-06-24",
				"vendor_project":                "Debian Project",
				"product":                       "OpenSSL",
				"vulnerability_name":            "Synthetic Debian OpenSSL Advisory",
				"date_added":                    "2026-06-25",
				"short_description":             "Synthetic KEV entry for the golden-corpus replay cassette.",
				"required_action":               "Apply the vendor security update per Debian advisory guidance.",
				"due_date":                      "2026-07-15",
				"known_ransomware_campaign_use": "Unknown",
				"cwes":                          []any{"CWE-326"},
			},
		},
		{
			FactID:   "debian-reference-scd-00010",
			FactKind: chain.VulnerabilityReferenceFactKind,
			ScopeID:  scopeID,
			Payload: map[string]any{
				"url":                 "https://example.com/advisories/dsa-2026-00010",
				"advisory_id":         "DSA-2026-00010",
				"cve_id":              "CVE-2026-00010",
				"source":              "debian",
				"reference_type":      "ADVISORY",
				"correlation_anchors": []any{"CVE-2026-00010", "DSA-2026-00010", "https://example.com/advisories/dsa-2026-00010"},
			},
		},
		{
			FactID:   "debian-source-snapshot-scd-00010",
			FactKind: chain.VulnerabilitySourceSnapshotFactKind,
			ScopeID:  scopeID,
			Payload: map[string]any{
				"source":                 "debian",
				"complete":               true,
				"ecosystem":              "os",
				"cache_artifact_version": "vulnerability-source-cache.v1",
				"cache_snapshot_digest":  "sha256:deb1000000000000000000000000000000000000000000000000000000000010",
				"cache_updated_at":       "2026-06-24T00:00:00Z",
				"cache_freshness":        "fresh",
				"warning_code":           "",
				"warning_message":        "",
			},
		},
		{
			// Standalone: shadowed by the affected_package fact above for the
			// same CVE (buildSupplyChainImpactFindingsWithQuarantine only
			// consults index.affectedProducts when a CVE has zero
			// affectedPackages entries). Still schema-valid and still raises
			// per-kind coverage.
			FactID:   "debian-affected-product-scd-00010",
			FactKind: chain.VulnerabilityAffectedProductFactKind,
			ScopeID:  scopeID,
			Payload: map[string]any{
				"cve_id":            "CVE-2026-00010",
				"criteria":          "cpe:2.3:a:debian:openssl:3.0.11:*:*:*:*:*:*:*",
				"match_criteria_id": "supply-chain-demo-debian-openssl-00010",
				"vulnerable":        true,
			},
		},
		{
			// Standalone and schema-less (chain.VulnerabilityWarningFactKind is
			// registry-only per go/tools/internal/ifa/catalog_seed.go); no case in
			// addSupplyChainImpactIndexEntry consumes it.
			FactID:   "debian-warning-scd-00010",
			FactKind: chain.VulnerabilityWarningFactKind,
			ScopeID:  scopeID,
			Payload: map[string]any{
				"code":    "advisory_source_unavailable",
				"message": "Synthetic advisory source unavailable during collection.",
				"source":  "debian",
			},
		},
	}
}

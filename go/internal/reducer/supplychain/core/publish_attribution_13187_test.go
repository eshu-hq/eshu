// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// publishObservationRow builds one group observation for the publish-metadata
// selector proofs below (eshu-hq/eshu#13187). PublishedAt is the only date the
// selector reads; SourceUpdatedAt rides the same observation so the tests can
// prove the full triple comes from one row.
func publishObservationRow(factID, source, advisoryID, publishedAt, modifiedAt, withdrawnAt string) supplychainmodel.ImpactCVE {
	return supplychainmodel.ImpactCVE{
		FactID:          factID,
		CVEID:           "CVE-2026-13187",
		Source:          source,
		AdvisoryID:      advisoryID,
		PublishedAt:     publishedAt,
		SourceUpdatedAt: modifiedAt,
		WithdrawnAt:     withdrawnAt,
	}
}

const (
	publishAttributionGHSAID  = "GHSA-1318-aaaa-bbbb"
	publishAttributionNVDID   = "CVE-2026-13187"
	publishAttributionGHSAAt  = "2026-11-18T10:00:00Z"
	publishAttributionNVDAt   = "2026-11-20T10:00:00Z"
	publishAttributionNVDMod  = "2026-11-22T15:30:00Z"
	publishAttributionGHSAMod = "2026-11-19T08:00:00Z"
)

// TestPublishObservationSkipsHigherRankedEmptyPublishedAt pins the #13187
// selector contract: the GHSA observation outranks NVD for identity, severity,
// fix, and range, but it carries no publish instant, so the publish triple
// falls to the ranked NVD observation with a parseable PublishedAt. The full
// triple (PublishedAt, SourceUpdatedAt, Source) must come from that one NVD
// row, never mixed across observations.
func TestPublishObservationSkipsHigherRankedEmptyPublishedAt(t *testing.T) {
	t.Parallel()

	group := supplyChainCVEGroup{
		cveID: "CVE-2026-13187",
		observations: []supplychainmodel.ImpactCVE{
			publishObservationRow("pub-ghsa", "ghsa", publishAttributionGHSAID, "", publishAttributionGHSAMod, ""),
			publishObservationRow("pub-nvd", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, ""),
		},
	}
	if got := group.representative().FactID; got != "pub-ghsa" {
		t.Fatalf("representative = %q, want pub-ghsa (identity must stay GHSA-ranked)", got)
	}
	got := group.publishObservation()
	if got.FactID != "pub-nvd" {
		t.Fatalf("publishObservation = %q, want pub-nvd (GHSA carries no publish instant)", got.FactID)
	}
	if got.PublishedAt != publishAttributionNVDAt || got.SourceUpdatedAt != publishAttributionNVDMod || got.Source != "nvd" {
		t.Fatalf("publish triple = (%q, %q, %q), want the NVD row's (%q, %q, nvd)",
			got.PublishedAt, got.SourceUpdatedAt, got.Source, publishAttributionNVDAt, publishAttributionNVDMod)
	}
}

// TestPublishObservationSkipsUnparseablePublishedAt pins that an unparseable
// PublishedAt counts the same as an empty one: the higher-ranked observation
// is skipped for publish purposes.
func TestPublishObservationSkipsUnparseablePublishedAt(t *testing.T) {
	t.Parallel()

	group := supplyChainCVEGroup{
		cveID: "CVE-2026-13187",
		observations: []supplychainmodel.ImpactCVE{
			publishObservationRow("pub-ghsa", "ghsa", publishAttributionGHSAID, "not-a-date", publishAttributionGHSAMod, ""),
			publishObservationRow("pub-nvd", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, ""),
		},
	}
	if got := group.publishObservation().FactID; got != "pub-nvd" {
		t.Fatalf("publishObservation = %q, want pub-nvd (unparseable GHSA instant is skipped)", got)
	}
}

// TestPublishObservationSkipsWithdrawn pins that a withdrawn observation never
// supplies the publish triple even when its PublishedAt parses: withdrawal
// excludes the row from publish selection exactly as representative() excludes
// it from identity.
func TestPublishObservationSkipsWithdrawn(t *testing.T) {
	t.Parallel()

	group := supplyChainCVEGroup{
		cveID: "CVE-2026-13187",
		observations: []supplychainmodel.ImpactCVE{
			publishObservationRow("pub-ghsa", "ghsa", publishAttributionGHSAID, publishAttributionGHSAAt, publishAttributionGHSAMod, "2026-11-21T00:00:00Z"),
			publishObservationRow("pub-nvd", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, ""),
		},
	}
	if got := group.publishObservation().FactID; got != "pub-nvd" {
		t.Fatalf("publishObservation = %q, want pub-nvd (withdrawn GHSA is skipped)", got)
	}
}

// TestPublishObservationFallsBackToRepresentative pins the all-empty edge: when
// no non-withdrawn observation carries a parseable PublishedAt, the selector
// returns the representative, so all-empty groups stay unparseable exactly as
// current behavior reads them.
func TestPublishObservationFallsBackToRepresentative(t *testing.T) {
	t.Parallel()

	group := supplyChainCVEGroup{
		cveID: "CVE-2026-13187",
		observations: []supplychainmodel.ImpactCVE{
			publishObservationRow("pub-ghsa", "ghsa", publishAttributionGHSAID, "", publishAttributionGHSAMod, ""),
			publishObservationRow("pub-nvd", "nvd", publishAttributionNVDID, "bogus", publishAttributionNVDMod, ""),
		},
	}
	want := group.representative()
	got := group.publishObservation()
	if got.FactID != want.FactID {
		t.Fatalf("publishObservation = %q, want representative fallback %q", got.FactID, want.FactID)
	}
	if _, ok := ParsePublishInstant(got.PublishedAt); ok {
		t.Fatalf("fallback PublishedAt = %q, want unparseable (matching current behavior)", got.PublishedAt)
	}
}

// TestPublishObservationFactIDTiebreakIsDeterministic pins that two same-rank
// observations with parseable instants resolve by lowest FactID, independent
// of input order.
func TestPublishObservationFactIDTiebreakIsDeterministic(t *testing.T) {
	t.Parallel()

	low := publishObservationRow("pub-a-nvd", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, "")
	high := publishObservationRow("pub-b-nvd", "nvd", "CVE-2026-13187-b", publishAttributionNVDAt, publishAttributionNVDMod, "")
	forward := supplyChainCVEGroup{cveID: "CVE-2026-13187", observations: []supplychainmodel.ImpactCVE{low, high}}
	reverse := supplyChainCVEGroup{cveID: "CVE-2026-13187", observations: []supplychainmodel.ImpactCVE{high, low}}
	if got := forward.publishObservation().FactID; got != "pub-a-nvd" {
		t.Fatalf("forward publishObservation = %q, want pub-a-nvd (lowest FactID)", got)
	}
	if got := reverse.publishObservation().FactID; got != "pub-a-nvd" {
		t.Fatalf("reverse publishObservation = %q, want pub-a-nvd (order-independent)", got)
	}
}

// TestPublishObservationForScopePrefersOriginScope pins the CPE-path origin
// rule: among the reduced observations, the one sharing the product's admitted
// (ScopeID, GenerationID) wins for that product even when a higher-ranked
// source carries a parseable instant elsewhere. An unknown scope reports
// absence so the caller falls back to the group-wide publish observation.
func TestPublishObservationForScopePrefersOriginScope(t *testing.T) {
	t.Parallel()

	ghsa := publishObservationRow("pub-ghsa", "ghsa", publishAttributionGHSAID, publishAttributionGHSAAt, publishAttributionGHSAMod, "")
	ghsa.ScopeID, ghsa.GenerationID = "scope:origin-a", "generation:scope:origin-a"
	nvd := publishObservationRow("pub-nvd", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, "")
	nvd.ScopeID, nvd.GenerationID = "scope:origin-b", "generation:scope:origin-b"
	group := supplyChainCVEGroup{cveID: "CVE-2026-13187", observations: []supplychainmodel.ImpactCVE{ghsa, nvd}}

	got, ok := group.publishObservationForScope(advisoryCopyScope{scope: "scope:origin-b", generation: "generation:scope:origin-b"})
	if !ok || got.FactID != "pub-nvd" {
		t.Fatalf("publishObservationForScope(origin-b) = (%q, %v), want (pub-nvd, true)", got.FactID, ok)
	}
	if _, ok := group.publishObservationForScope(advisoryCopyScope{scope: "scope:unknown", generation: "generation:scope:unknown"}); ok {
		t.Fatalf("publishObservationForScope(unknown) = true, want false (caller falls back)")
	}
}

// publishAttributionGHSAFact builds one GHSA-ranked CVE observation with a
// source-reported score but no publish instant, in its own advisory scope.
func publishAttributionGHSAFact(factID, scopeID, cveID, advisoryID string, score float64, modifiedAt string) facts.Envelope {
	envelope := newestCopyCVE(factID, scopeID, cveID, "ghsa", advisoryID, score, modifiedAt, "", "")
	envelope.Payload["severity_label"] = "CRITICAL"
	return envelope
}

// publishAttributionNVDFact builds one NVD CVE observation with a parseable
// publish instant, in its own advisory scope.
func publishAttributionNVDFact(factID, scopeID, cveID string, score float64, publishedAt, modifiedAt string) facts.Envelope {
	envelope := newestCopyCVE(factID, scopeID, cveID, "nvd", cveID, score, modifiedAt, "", "")
	envelope.Payload["severity_label"] = "HIGH"
	envelope.Payload["published_at"] = publishedAt
	return envelope
}

// TestPackagePathPublishTripleComesFromOneLowerRankedObservation pins the
// #13187 package path: the GHSA-ranked representative names the finding and
// supplies severity, but it carries no publish instant, so the full publish
// triple (AdvisoryPublishedAt, AdvisoryUpdatedAt, AdvisoryPublishSource)
// comes from the NVD observation while identity and severity stay GHSA's.
//
// RED before the wiring fix: the triple reads the representative (empty
// PublishedAt, GHSA dates, "ghsa" source).
func TestPackagePathPublishTripleComesFromOneLowerRankedObservation(t *testing.T) {
	t.Parallel()

	const cveID = "CVE-2026-13210"
	const ghsaID = "GHSA-1321-aaaa-bbbb"
	ghsaMod := "2026-11-19T08:00:00Z"
	nvdPub := "2026-11-20T10:00:00Z"
	nvdMod := "2026-11-22T15:30:00Z"
	pkg := vulnerabilityAffectedPackageFact("e2e-pkg-pkg", cveID, testImpactPackageID, "npm", "example", "1.2.3", "1.3.0")
	pkg.Payload["source"] = "ghsa"
	pkg.Payload["advisory_id"] = ghsaID
	envelopes := []facts.Envelope{
		publishAttributionGHSAFact("e2e-pkg-ghsa", "scope:pub-a", cveID, ghsaID, 9.1, ghsaMod),
		publishAttributionNVDFact("e2e-pkg-nvd", "scope:pub-b", cveID, 7.5, nvdPub, nvdMod),
		pkg,
		packageConsumptionFactWithRange("e2e-pkg-consume", testImpactPackageID, testImpactRepositoryID, "1.2.3"),
	}
	findings := BuildSupplyChainImpactFindings(envelopes)
	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %#v", len(findings), findings)
	}
	got := findings[0]
	if got.AdvisoryPublishedAt != nvdPub || got.AdvisoryUpdatedAt != nvdMod || got.AdvisoryPublishSource != "nvd" {
		t.Fatalf("publish triple = (%q, %q, %q), want the NVD row's (%q, %q, nvd)",
			got.AdvisoryPublishedAt, got.AdvisoryUpdatedAt, got.AdvisoryPublishSource, nvdPub, nvdMod)
	}
	if got.CVEID != cveID || got.AdvisoryID != cveID {
		t.Fatalf("identity = (%q, %q), want (%q, %q) from the GHSA-ranked representative", got.CVEID, got.AdvisoryID, cveID, cveID)
	}
	if got.CVSSScore != 9.1 || got.SeverityLabel != "CRITICAL" {
		t.Fatalf("severity = (%v, %q), want the GHSA representative's (9.1, CRITICAL)", got.CVSSScore, got.SeverityLabel)
	}
	if !slices.Contains(got.EvidenceFactIDs, "e2e-pkg-ghsa") {
		t.Fatalf("EvidenceFactIDs = %v, want the GHSA representative e2e-pkg-ghsa", got.EvidenceFactIDs)
	}
}

// publishAttributionCPEEnvelopes builds the CPE-path origin proof: a
// GHSA-ranked representative in scope A and an NVD-origin affected_product in
// scope B. Under admission the product's own scope holds the NVD copy, so
// the NVD copy must supply the publish triple while the GHSA row keeps
// identity and severity.
func publishAttributionCPEEnvelopes(cveID string) []facts.Envelope {
	ghsa := publishAttributionGHSAFact("e2e-cpe-ghsa", "scope:cpe-a", cveID, "GHSA-1321-cccc-dddd", 9.1, "2026-11-19T08:00:00Z")
	ghsa.Payload["published_at"] = "2026-11-18T10:00:00Z"
	envelopes := []facts.Envelope{
		ghsa,
		publishAttributionNVDFact("e2e-cpe-nvd", "scope:cpe-b", cveID, 7.5, "2026-11-20T10:00:00Z", "2026-11-22T15:30:00Z"),
		newestCopyProduct("e2e-cpe-product", "scope:cpe-b", cveID, testImpactProductCriteria, testImpactMatchCriteriaID),
	}
	return append(envelopes, newestCopyProductAnchors(testImpactProductCriteria)...)
}

// TestCPEPathPublishTripleFollowsProductOrigin pins the #13187 CPE-path
// origin rule under admission: the representative is GHSA-ranked, but the
// product's admitted (scope_id, generation_id) holds the NVD copy, so the
// NVD copy supplies the publish triple while identity and severity stay
// GHSA's.
//
// RED before the wiring fix: the triple reads the representative ("ghsa").
func TestCPEPathPublishTripleFollowsProductOrigin(t *testing.T) {
	t.Parallel()

	const cveID = "CVE-2026-13211"
	findings := BuildSupplyChainImpactFindings(publishAttributionCPEEnvelopes(cveID))
	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %#v", len(findings), findings)
	}
	got := findings[0]
	if got.AdvisoryPublishedAt != "2026-11-20T10:00:00Z" || got.AdvisoryUpdatedAt != "2026-11-22T15:30:00Z" || got.AdvisoryPublishSource != "nvd" {
		t.Fatalf("publish triple = (%q, %q, %q), want the origin NVD copy's (2026-11-20T10:00:00Z, 2026-11-22T15:30:00Z, nvd)",
			got.AdvisoryPublishedAt, got.AdvisoryUpdatedAt, got.AdvisoryPublishSource)
	}
	if got.CVEID != cveID || got.AdvisoryID != cveID {
		t.Fatalf("identity = (%q, %q), want (%q, %q) from the GHSA-ranked representative", got.CVEID, got.AdvisoryID, cveID, cveID)
	}
	if got.CVSSScore != 9.1 || got.SeverityLabel != "CRITICAL" {
		t.Fatalf("severity = (%v, %q), want the GHSA representative's (9.1, CRITICAL)", got.CVSSScore, got.SeverityLabel)
	}
	if !slices.Contains(got.EvidenceFactIDs, "e2e-cpe-ghsa") {
		t.Fatalf("EvidenceFactIDs = %v, want the GHSA representative e2e-cpe-ghsa", got.EvidenceFactIDs)
	}
}

// TestCPEPathPublishTripleUnchangedWithoutAdmission pins the #13187 guard:
// when admission is inactive (an unreadable sibling keeps every product), the
// publish triple keeps today's behavior and reads the representative. It
// passes before and after the fix.
func TestCPEPathPublishTripleUnchangedWithoutAdmission(t *testing.T) {
	t.Parallel()

	const cveID = "CVE-2026-13212"
	envelopes := append(publishAttributionCPEEnvelopes(cveID), quarantinedCVEFact("e2e-cpe-quar", cveID, "nvd", cveID))
	findings := BuildSupplyChainImpactFindings(envelopes)
	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1 (every product stays while the key is unreadable): %#v", len(findings), findings)
	}
	got := findings[0]
	if got.AdvisoryPublishedAt != "2026-11-18T10:00:00Z" || got.AdvisoryUpdatedAt != "2026-11-19T08:00:00Z" || got.AdvisoryPublishSource != "ghsa" {
		t.Fatalf("publish triple = (%q, %q, %q), want today's representative behavior (2026-11-18T10:00:00Z, 2026-11-19T08:00:00Z, ghsa)",
			got.AdvisoryPublishedAt, got.AdvisoryUpdatedAt, got.AdvisoryPublishSource)
	}
}

// TestAdvisoryAgeFollowsFilledPublishInstant pins priority coherence
// (priority.go:244): when the publish selector fills a previously empty
// PublishedAt, the advisory-age contribution reads the filled dates, so the
// finding earns the recent-advisory contribution its NVD publish instant
// implies.
//
// RED before the wiring fix: PublishedAt stays empty and no advisory_age
// contribution exists.
func TestAdvisoryAgeFollowsFilledPublishInstant(t *testing.T) {
	t.Parallel()

	const cveID = "CVE-2026-13213"
	const ghsaID = "GHSA-1321-eeee-ffff"
	pkg := vulnerabilityAffectedPackageFact("e2e-age-pkg", cveID, testImpactPackageID, "npm", "example", "1.2.3", "1.3.0")
	pkg.Payload["source"] = "ghsa"
	pkg.Payload["advisory_id"] = ghsaID
	envelopes := []facts.Envelope{
		publishAttributionGHSAFact("e2e-age-ghsa", "scope:age-a", cveID, ghsaID, 9.1, "2026-11-19T08:00:00Z"),
		publishAttributionNVDFact("e2e-age-nvd", "scope:age-b", cveID, 7.5, "2026-11-20T10:00:00Z", "2026-11-21T15:30:00Z"),
		pkg,
		packageConsumptionFactWithRange("e2e-age-consume", testImpactPackageID, testImpactRepositoryID, "1.2.3"),
	}
	findings := BuildSupplyChainImpactFindings(envelopes)
	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %#v", len(findings), findings)
	}
	got := findings[0]
	if got.AdvisoryPublishedAt != "2026-11-20T10:00:00Z" {
		t.Fatalf("AdvisoryPublishedAt = %q, want the filled NVD instant", got.AdvisoryPublishedAt)
	}
	if !slices.Contains(got.PriorityReasonCodes, "advisory_age_recent") {
		t.Fatalf("PriorityReasonCodes = %v, want advisory_age_recent from the filled publish instant", got.PriorityReasonCodes)
	}
}

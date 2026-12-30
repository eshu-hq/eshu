// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory_test

import (
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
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

	group := advisory.SupplyChainCVEGroup{
		CveID: "CVE-2026-13187",
		Observations: []supplychainmodel.ImpactCVE{
			publishObservationRow("pub-ghsa", "ghsa", publishAttributionGHSAID, "", publishAttributionGHSAMod, ""),
			publishObservationRow("pub-nvd", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, ""),
		},
	}
	if got := group.Representative().FactID; got != "pub-ghsa" {
		t.Fatalf("representative = %q, want pub-ghsa (identity must stay GHSA-ranked)", got)
	}
	got := group.PublishObservation()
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

	group := advisory.SupplyChainCVEGroup{
		CveID: "CVE-2026-13187",
		Observations: []supplychainmodel.ImpactCVE{
			publishObservationRow("pub-ghsa", "ghsa", publishAttributionGHSAID, "not-a-date", publishAttributionGHSAMod, ""),
			publishObservationRow("pub-nvd", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, ""),
		},
	}
	if got := group.PublishObservation().FactID; got != "pub-nvd" {
		t.Fatalf("publishObservation = %q, want pub-nvd (unparseable GHSA instant is skipped)", got)
	}
}

// TestPublishObservationSkipsWithdrawn pins that a withdrawn observation never
// supplies the publish triple even when its PublishedAt parses: withdrawal
// excludes the row from publish selection exactly as representative() excludes
// it from identity.
func TestPublishObservationSkipsWithdrawn(t *testing.T) {
	t.Parallel()

	group := advisory.SupplyChainCVEGroup{
		CveID: "CVE-2026-13187",
		Observations: []supplychainmodel.ImpactCVE{
			publishObservationRow("pub-ghsa", "ghsa", publishAttributionGHSAID, publishAttributionGHSAAt, publishAttributionGHSAMod, "2026-11-21T00:00:00Z"),
			publishObservationRow("pub-nvd", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, ""),
		},
	}
	if got := group.PublishObservation().FactID; got != "pub-nvd" {
		t.Fatalf("publishObservation = %q, want pub-nvd (withdrawn GHSA is skipped)", got)
	}
}

// TestPublishObservationFallsBackToRepresentative pins the all-empty edge: when
// no non-withdrawn observation carries a parseable PublishedAt, the selector
// returns the representative, so all-empty groups stay unparseable exactly as
// current behavior reads them.
func TestPublishObservationFallsBackToRepresentative(t *testing.T) {
	t.Parallel()

	group := advisory.SupplyChainCVEGroup{
		CveID: "CVE-2026-13187",
		Observations: []supplychainmodel.ImpactCVE{
			publishObservationRow("pub-ghsa", "ghsa", publishAttributionGHSAID, "", publishAttributionGHSAMod, ""),
			publishObservationRow("pub-nvd", "nvd", publishAttributionNVDID, "bogus", publishAttributionNVDMod, ""),
		},
	}
	want := group.Representative()
	got := group.PublishObservation()
	if got.FactID != want.FactID {
		t.Fatalf("publishObservation = %q, want representative fallback %q", got.FactID, want.FactID)
	}
	if _, ok := advisory.ParsePublishInstant(got.PublishedAt); ok {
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
	forward := advisory.SupplyChainCVEGroup{CveID: "CVE-2026-13187", Observations: []supplychainmodel.ImpactCVE{low, high}}
	reverse := advisory.SupplyChainCVEGroup{CveID: "CVE-2026-13187", Observations: []supplychainmodel.ImpactCVE{high, low}}
	if got := forward.PublishObservation().FactID; got != "pub-a-nvd" {
		t.Fatalf("forward publishObservation = %q, want pub-a-nvd (lowest FactID)", got)
	}
	if got := reverse.PublishObservation().FactID; got != "pub-a-nvd" {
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
	group := advisory.SupplyChainCVEGroup{CveID: "CVE-2026-13187", Observations: []supplychainmodel.ImpactCVE{ghsa, nvd}}

	got, ok := group.PublishObservationForScope(advisory.AdvisoryCopyScope{Scope: "scope:origin-b", Generation: "generation:scope:origin-b"})
	if !ok || got.FactID != "pub-nvd" {
		t.Fatalf("publishObservationForScope(origin-b) = (%q, %v), want (pub-nvd, true)", got.FactID, ok)
	}
	if _, ok := group.PublishObservationForScope(advisory.AdvisoryCopyScope{Scope: "scope:unknown", Generation: "generation:scope:unknown"}); ok {
		t.Fatalf("publishObservationForScope(unknown) = true, want false (caller falls back)")
	}
}

// publishAttributionGHSAFact builds one GHSA-ranked CVE observation with a
// source-reported score but no publish instant, in its own advisory scope.
func publishAttributionGHSAFact(factID, scopeID, cveID, advisoryID string, score float64, modifiedAt string) facts.Envelope {
	envelope := testutil.NewestCopyCVE(factID, scopeID, cveID, "ghsa", advisoryID, score, modifiedAt, "", "")
	envelope.Payload["severity_label"] = "CRITICAL"
	return envelope
}

// publishAttributionNVDFact builds one NVD CVE observation with a parseable
// publish instant, in its own advisory scope.
func publishAttributionNVDFact(factID, scopeID, cveID string, score float64, publishedAt, modifiedAt string) facts.Envelope {
	envelope := testutil.NewestCopyCVE(factID, scopeID, cveID, "nvd", cveID, score, modifiedAt, "", "")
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
	pkg := testutil.VulnerabilityAffectedPackageFact("e2e-pkg-pkg", cveID, testutil.PackageID, "npm", "example", "1.2.3", "1.3.0")
	pkg.Payload["source"] = "ghsa"
	pkg.Payload["advisory_id"] = ghsaID
	envelopes := []facts.Envelope{
		publishAttributionGHSAFact("e2e-pkg-ghsa", "scope:pub-a", cveID, ghsaID, 9.1, ghsaMod),
		publishAttributionNVDFact("e2e-pkg-nvd", "scope:pub-b", cveID, 7.5, nvdPub, nvdMod),
		pkg,
		testutil.PackageConsumptionFactWithRange("e2e-pkg-consume", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
	}
	findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)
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
		testutil.NewestCopyProduct("e2e-cpe-product", "scope:cpe-b", cveID, testutil.ImpactProductCriteria, testutil.ImpactMatchCriteriaID),
	}
	return append(envelopes, testutil.NewestCopyProductAnchors(testutil.ImpactProductCriteria)...)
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
	findings := scevaluate.BuildSupplyChainImpactFindings(publishAttributionCPEEnvelopes(cveID))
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
	envelopes := append(publishAttributionCPEEnvelopes(cveID), testutil.QuarantinedCVEFact("e2e-cpe-quar", cveID, "nvd", cveID))
	findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)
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
	pkg := testutil.VulnerabilityAffectedPackageFact("e2e-age-pkg", cveID, testutil.PackageID, "npm", "example", "1.2.3", "1.3.0")
	pkg.Payload["source"] = "ghsa"
	pkg.Payload["advisory_id"] = ghsaID
	envelopes := []facts.Envelope{
		publishAttributionGHSAFact("e2e-age-ghsa", "scope:age-a", cveID, ghsaID, 9.1, "2026-11-19T08:00:00Z"),
		publishAttributionNVDFact("e2e-age-nvd", "scope:age-b", cveID, 7.5, "2026-11-20T10:00:00Z", "2026-11-21T15:30:00Z"),
		pkg,
		testutil.PackageConsumptionFactWithRange("e2e-age-consume", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
	}
	findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)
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

// TestPublishObservationForScopeEdgeCases pins the negative/fallback edges of
// publishObservationForScope: GenerationID mismatch on the same ScopeID does
// not match, and an origin-scope observation that is withdrawn or lacks a
// parseable PublishedAt reports absence so the caller falls back cleanly.
func TestPublishObservationForScopeEdgeCases(t *testing.T) {
	t.Parallel()

	nvdEmpty := publishObservationRow("pub-empty", "nvd", publishAttributionNVDID, "", publishAttributionNVDMod, "")
	nvdEmpty.ScopeID, nvdEmpty.GenerationID = "scope:edge-empty", "generation:scope:edge-empty"

	nvdWithdrawn := publishObservationRow("pub-withdrawn", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, "2026-11-23T00:00:00Z")
	nvdWithdrawn.ScopeID, nvdWithdrawn.GenerationID = "scope:edge-withdrawn", "generation:scope:edge-withdrawn"

	nvdValid := publishObservationRow("pub-valid", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, "")
	nvdValid.ScopeID, nvdValid.GenerationID = "scope:edge-gen", "generation:scope:edge-gen-1"

	group := advisory.SupplyChainCVEGroup{
		CveID:        "CVE-2026-13187",
		Observations: []supplychainmodel.ImpactCVE{nvdEmpty, nvdWithdrawn, nvdValid},
	}
	if got, ok := group.PublishObservationForScope(advisory.AdvisoryCopyScope{Scope: "scope:edge-empty", Generation: "generation:scope:edge-empty"}); ok {
		t.Fatalf("empty PublishedAt origin matched (%q, true), want false", got.FactID)
	}
	if got, ok := group.PublishObservationForScope(advisory.AdvisoryCopyScope{Scope: "scope:edge-withdrawn", Generation: "generation:scope:edge-withdrawn"}); ok {
		t.Fatalf("withdrawn origin matched (%q, true), want false", got.FactID)
	}
	if got, ok := group.PublishObservationForScope(advisory.AdvisoryCopyScope{Scope: "scope:edge-gen", Generation: "generation:scope:edge-gen-2"}); ok {
		t.Fatalf("mismatched GenerationID matched (%q, true), want false", got.FactID)
	}
}

// TestCPEPathPublishTripleHonorsTiedEqualSourceUpdatedAtNVDScopes pins the
// #10735/#13187 interaction: when two NVD copies tie on SourceUpdatedAt and
// lifecycle across scopes beside a parseable GHSA copy, BOTH admitted NVD
// scopes keep NVD's publish triple in both input orders (never falling back
// to GHSA on the scope whose NVD observation lost newestCopyCVEByRecord's
// FactID tiebreak).
func TestCPEPathPublishTripleHonorsTiedEqualSourceUpdatedAtNVDScopes(t *testing.T) {
	t.Parallel()

	const cveID = "CVE-2026-13214"
	const (
		criteriaA = "cpe:2.3:a:example:tied-pub-a:1.0:*:*:*:*:*:*:*"
		criteriaB = "cpe:2.3:a:example:tied-pub-b:1.0:*:*:*:*:*:*:*"
	)
	const tiedMod = "2026-11-22T15:30:00Z"
	const nvdPubA = "2026-11-20T10:00:00Z"
	const nvdPubB = "2026-11-20T11:00:00Z"

	for _, tc := range []struct {
		name   string
		aFirst bool
	}{
		{name: "scope A before scope B", aFirst: true},
		{name: "scope B before scope A", aFirst: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ghsa := publishAttributionGHSAFact("tie-pub-ghsa", "scope:tie-ghsa", cveID, "GHSA-1321-1111-2222", 9.1, "2026-11-19T08:00:00Z")
			ghsa.Payload["published_at"] = "2026-11-18T10:00:00Z"
			nvdA := publishAttributionNVDFact("tie-pub-nvd-a", "scope:tie-nvd-a", cveID, 7.5, nvdPubA, tiedMod)
			nvdB := publishAttributionNVDFact("tie-pub-nvd-b", "scope:tie-nvd-b", cveID, 7.5, nvdPubB, tiedMod)
			prodA := testutil.NewestCopyProduct("tie-pub-prod-a", "scope:tie-nvd-a", cveID, criteriaA, "match-tie-pub-a")
			prodB := testutil.NewestCopyProduct("tie-pub-prod-b", "scope:tie-nvd-b", cveID, criteriaB, "match-tie-pub-b")

			envelopes := []facts.Envelope{ghsa}
			if tc.aFirst {
				envelopes = append(envelopes, nvdA, prodA, nvdB, prodB)
			} else {
				envelopes = append(envelopes, nvdB, prodB, nvdA, prodA)
			}
			envelopes = append(envelopes, testutil.NewestCopyProductAnchors(criteriaA, criteriaB)...)

			findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)
			if len(findings) != 2 {
				t.Fatalf("len(findings) = %d, want 2: %#v", len(findings), findings)
			}
			for _, got := range findings {
				if got.AdvisoryPublishSource != "nvd" {
					t.Fatalf("finding %s AdvisoryPublishSource = %q (published=%q), want nvd for every admitted tied NVD scope",
						got.ProductCriteria, got.AdvisoryPublishSource, got.AdvisoryPublishedAt)
				}
				if got.ProductCriteria == criteriaA && got.AdvisoryPublishedAt != nvdPubA {
					t.Fatalf("criteriaA AdvisoryPublishedAt = %q, want %q", got.AdvisoryPublishedAt, nvdPubA)
				}
				if got.ProductCriteria == criteriaB && got.AdvisoryPublishedAt != nvdPubB {
					t.Fatalf("criteriaB AdvisoryPublishedAt = %q, want %q", got.AdvisoryPublishedAt, nvdPubB)
				}
			}
		})
	}
}

// TestCPEPathFallsBackToGroupPublishWhenOriginUnparseable pins the middle hop
// of the 3-step CPE chain: when the product's admitted origin scope has an
// empty PublishedAt, publish attribution falls back to the group-wide
// parseable observation (GHSA) rather than blanking dates.
func TestCPEPathFallsBackToGroupPublishWhenOriginUnparseable(t *testing.T) {
	t.Parallel()

	const cveID = "CVE-2026-13215"
	ghsa := publishAttributionGHSAFact("fb-cpe-ghsa", "scope:fb-ghsa", cveID, "GHSA-1321-3333-4444", 9.1, "2026-11-19T08:00:00Z")
	ghsa.Payload["published_at"] = "2026-11-18T10:00:00Z"
	nvdEmpty := testutil.NewestCopyCVE("fb-cpe-nvd", "scope:fb-nvd", cveID, "nvd", cveID, 7.5, "2026-11-22T15:30:00Z", "", "")
	envelopes := []facts.Envelope{
		ghsa,
		nvdEmpty,
		testutil.NewestCopyProduct("fb-cpe-prod", "scope:fb-nvd", cveID, testutil.ImpactProductCriteria, testutil.ImpactMatchCriteriaID),
	}
	envelopes = append(envelopes, testutil.NewestCopyProductAnchors(testutil.ImpactProductCriteria)...)

	findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)
	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %#v", len(findings), findings)
	}
	got := findings[0]
	if got.AdvisoryPublishedAt != "2026-11-18T10:00:00Z" || got.AdvisoryUpdatedAt != "2026-11-19T08:00:00Z" || got.AdvisoryPublishSource != "ghsa" {
		t.Fatalf("publish triple = (%q, %q, %q), want fallback GHSA triple (2026-11-18T10:00:00Z, 2026-11-19T08:00:00Z, ghsa)",
			got.AdvisoryPublishedAt, got.AdvisoryUpdatedAt, got.AdvisoryPublishSource)
	}
}

// TestCPEPathPublishTripleCoversNonSBOMConstructors pins origin publish
// attribution across the non-SBOM CPE constructors (Maven manifest CPE and
// consumption CPE), ensuring each passes publish rather than cve.
func TestCPEPathPublishTripleCoversNonSBOMConstructors(t *testing.T) {
	t.Parallel()

	const cveID = "CVE-2026-13216"
	ghsa := publishAttributionGHSAFact("nonsbom-ghsa", "scope:ns-ghsa", cveID, "GHSA-1321-5555-6666", 9.1, "2026-11-19T08:00:00Z")
	ghsa.Payload["published_at"] = "2026-11-18T10:00:00Z"
	nvd := publishAttributionNVDFact("nonsbom-nvd", "scope:ns-nvd", cveID, 7.5, "2026-11-20T10:00:00Z", "2026-11-22T15:30:00Z")
	prod := testutil.VulnerabilityAffectedProductWithRangeFact(
		"nonsbom-prod", cveID,
		"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
		"match-ns-tomcat", true,
		"9.0.0", "", "9.0.80", "",
	)
	prod.ScopeID = "scope:ns-nvd"
	prod.GenerationID = "generation:scope:ns-nvd"

	t.Run("maven manifest CPE constructor", func(t *testing.T) {
		t.Parallel()
		mavenDep := facts.Envelope{
			FactID:       "ns-maven-dep",
			ScopeID:      "repo-ns-maven",
			GenerationID: "gen-repo-ns-maven",
			FactKind:     factload.FactKindContentEntity,
			ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"repo_id":       "repo-ns-maven",
				"relative_path": "pom.xml",
				"entity_type":   "Variable",
				"entity_name":   "org.apache.tomcat:tomcat",
				"entity_metadata": map[string]any{
					"config_kind":       "dependency",
					"package_manager":   "maven",
					"section":           "dependencies",
					"value":             "9.0.80",
					"dependency_scope":  "compile",
					"direct_dependency": true,
				},
			},
		}
		findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
			ghsa,
			nvd,
			prod,
			mavenDep,
		})
		if len(findings) != 1 {
			t.Fatalf("len(findings) = %d, want 1: %#v", len(findings), findings)
		}
		got := findings[0]
		if got.AdvisoryPublishSource != "nvd" || got.AdvisoryPublishedAt != "2026-11-20T10:00:00Z" {
			t.Fatalf("maven CPE publish = (%q, %q), want (nvd, 2026-11-20T10:00:00Z)", got.AdvisoryPublishSource, got.AdvisoryPublishedAt)
		}
	})

	t.Run("consumption CPE constructor", func(t *testing.T) {
		t.Parallel()
		findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
			ghsa,
			nvd,
			prod,
			testutil.MavenConsumptionFact("ns-consume-tomcat", "pkg:maven/org.apache.tomcat/tomcat@9.0.80", "repo-ns-consume", "9.0.80"),
		})
		if len(findings) != 1 {
			t.Fatalf("len(findings) = %d, want 1: %#v", len(findings), findings)
		}
		got := findings[0]
		if got.AdvisoryPublishSource != "nvd" || got.AdvisoryPublishedAt != "2026-11-20T10:00:00Z" {
			t.Fatalf("consumption CPE publish = (%q, %q), want (nvd, 2026-11-20T10:00:00Z)", got.AdvisoryPublishSource, got.AdvisoryPublishedAt)
		}
	})
}

// TestPublishObservationForScopeRanksAndTiebreaksWithinSameScope pins rank
// precedence and deterministic FactID tiebreak when multiple parseable
// observations share one (ScopeID, GenerationID).
func TestPublishObservationForScopeRanksAndTiebreaksWithinSameScope(t *testing.T) {
	t.Parallel()

	origin := advisory.AdvisoryCopyScope{Scope: "scope:shared", Generation: "generation:scope:shared"}
	ghsa := publishObservationRow("pub-z-ghsa", "ghsa", publishAttributionGHSAID, publishAttributionGHSAAt, publishAttributionGHSAMod, "")
	ghsa.ScopeID, ghsa.GenerationID = origin.Scope, origin.Generation
	nvdLow := publishObservationRow("pub-a-nvd", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, "")
	nvdLow.ScopeID, nvdLow.GenerationID = origin.Scope, origin.Generation
	nvdHigh := publishObservationRow("pub-m-nvd", "nvd", publishAttributionNVDID, publishAttributionNVDAt, publishAttributionNVDMod, "")
	nvdHigh.ScopeID, nvdHigh.GenerationID = origin.Scope, origin.Generation

	// Higher-ranked GHSA beats lower-ranked NVD in both input orders even when NVD has a lower FactID.
	for _, obs := range [][]supplychainmodel.ImpactCVE{{nvdLow, ghsa}, {ghsa, nvdLow}} {
		got, ok := (advisory.SupplyChainCVEGroup{CveID: "CVE-2026-13187", Observations: obs}).PublishObservationForScope(origin)
		if !ok || got.FactID != "pub-z-ghsa" {
			t.Fatalf("same-scope rank order = (%q, %v), want (pub-z-ghsa, true)", got.FactID, ok)
		}
	}
	// Equal-ranked observations break ties deterministically by lowest FactID in both input orders.
	for _, obs := range [][]supplychainmodel.ImpactCVE{{nvdHigh, nvdLow}, {nvdLow, nvdHigh}} {
		got, ok := (advisory.SupplyChainCVEGroup{CveID: "CVE-2026-13187", Observations: obs}).PublishObservationForScope(origin)
		if !ok || got.FactID != "pub-a-nvd" {
			t.Fatalf("same-scope tiebreak = (%q, %v), want (pub-a-nvd, true)", got.FactID, ok)
		}
	}
}

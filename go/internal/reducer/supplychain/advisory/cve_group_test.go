// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

const testCriticalCVSSVector = "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"

func TestCVEGroupSeverityObservationTiersRanksAndTiebreaks(t *testing.T) {
	t.Parallel()

	// 1. Unscored higher-ranked representative (ghsa, tier 3, rank 1) yields to
	// lower-ranked observations across reported score (tier 0), vector-derived
	// score (tier 1), and label-only (tier 2), while keeping unscored rep when
	// nothing better exists.
	repUnscored := supplychainmodel.ImpactCVE{
		FactID: "rep-ghsa", CVEID: "CVE-2026-1001", Source: "ghsa", AdvisoryID: "GHSA-1001-aaaa-bbbb",
	}
	labelOnly := supplychainmodel.ImpactCVE{
		FactID: "lbl-osv", CVEID: "CVE-2026-1001", Source: "osv", AdvisoryID: "OSV-2026-1001",
		SeverityLabel: "HIGH",
	}
	vectorOnly := supplychainmodel.ImpactCVE{
		FactID: "vec-cvelist", CVEID: "CVE-2026-1001", Source: "cve_list", AdvisoryID: "CVE-2026-1001",
		CVSSVector: testCriticalCVSSVector,
	}
	reportedNVD := supplychainmodel.ImpactCVE{
		FactID: "rep-nvd", CVEID: "CVE-2026-1001", Source: "nvd", AdvisoryID: "CVE-2026-1001",
		CVSSScore: 7.5, SeverityLabel: "HIGH",
	}

	// Reported score (tier 0, rank 6) beats vector-only (tier 1) and label-only (tier 2, rank 5).
	groupReported := SupplyChainCVEGroup{
		CveID:        "CVE-2026-1001",
		Observations: []supplychainmodel.ImpactCVE{repUnscored, labelOnly, vectorOnly, reportedNVD},
	}
	if got := groupReported.SeverityObservation(repUnscored); got.FactID != reportedNVD.FactID {
		t.Fatalf("reported tier winner = %q, want %q", got.FactID, reportedNVD.FactID)
	}

	// Vector-derived score (tier 1, rank 6) beats label-only (tier 2, rank 5) and unscored (tier 3, rank 1).
	groupVector := SupplyChainCVEGroup{
		CveID:        "CVE-2026-1001",
		Observations: []supplychainmodel.ImpactCVE{repUnscored, labelOnly, vectorOnly},
	}
	if got := groupVector.SeverityObservation(repUnscored); got.FactID != vectorOnly.FactID {
		t.Fatalf("vector tier winner = %q, want %q", got.FactID, vectorOnly.FactID)
	}

	// Label-only (tier 2, rank 5) beats unscored representative (tier 3, rank 1).
	groupLabel := SupplyChainCVEGroup{
		CveID:        "CVE-2026-1001",
		Observations: []supplychainmodel.ImpactCVE{repUnscored, labelOnly},
	}
	if got := groupLabel.SeverityObservation(repUnscored); got.FactID != labelOnly.FactID {
		t.Fatalf("label tier winner = %q, want %q", got.FactID, labelOnly.FactID)
	}

	// Worse-tiered higher-ranked observation (ghsa unscored tier 3, rank 1) must
	// never displace an already-scored representative (nvd tier 0, rank 6).
	if got := groupReported.SeverityObservation(reportedNVD); got.FactID != reportedNVD.FactID {
		t.Fatalf("worse-tiered higher-ranked observation displaced scored rep: got %q, want %q", got.FactID, reportedNVD.FactID)
	}

	// 2. Within the same severity tier, source rank wins even when the lower-ranked
	// source has a smaller FactID ("a-nvd" < "z-ghsa").
	ghsaScoredLargeFact := supplychainmodel.ImpactCVE{
		FactID: "z-ghsa", CVEID: "CVE-2026-1002", Source: "ghsa", AdvisoryID: "GHSA-1002-aaaa-bbbb",
		CVSSScore: 6.5,
	}
	nvdScoredSmallFact := supplychainmodel.ImpactCVE{
		FactID: "a-nvd", CVEID: "CVE-2026-1002", Source: "nvd", AdvisoryID: "CVE-2026-1002",
		CVSSScore: 9.8,
	}
	for _, obs := range [][]supplychainmodel.ImpactCVE{
		{ghsaScoredLargeFact, nvdScoredSmallFact},
		{nvdScoredSmallFact, ghsaScoredLargeFact},
	} {
		group := SupplyChainCVEGroup{CveID: "CVE-2026-1002", Observations: obs}
		if got := group.SeverityObservation(ghsaScoredLargeFact); got.FactID != "z-ghsa" {
			t.Fatalf("same-tier rank (rep=ghsa) = %q, want z-ghsa", got.FactID)
		}
		if got := group.SeverityObservation(nvdScoredSmallFact); got.FactID != "z-ghsa" {
			t.Fatalf("same-tier rank (rep=nvd) = %q, want z-ghsa", got.FactID)
		}
	}

	// 3. Same severity tier AND same source rank: smaller FactID wins regardless of order.
	osvSmall := supplychainmodel.ImpactCVE{
		FactID: "a-osv", CVEID: "CVE-2026-1003", Source: "osv", AdvisoryID: "OSV-2026-1",
		CVSSScore: 8.1,
	}
	osvLarge := supplychainmodel.ImpactCVE{
		FactID: "z-osv", CVEID: "CVE-2026-1003", Source: "osv", AdvisoryID: "OSV-2026-2",
		CVSSScore: 5.4,
	}
	for _, obs := range [][]supplychainmodel.ImpactCVE{
		{repUnscored, osvSmall, osvLarge},
		{repUnscored, osvLarge, osvSmall},
	} {
		group := SupplyChainCVEGroup{CveID: "CVE-2026-1003", Observations: obs}
		if got := group.SeverityObservation(repUnscored); got.FactID != "a-osv" {
			t.Fatalf("same-tier same-rank (rep=unscored) = %q, want a-osv", got.FactID)
		}
		if got := group.SeverityObservation(osvLarge); got.FactID != "a-osv" {
			t.Fatalf("same-tier same-rank (rep=osvLarge) = %q, want a-osv", got.FactID)
		}
	}
}

func TestCVEGroupSeverityObservationRetractionAndSupersededRepresentative(t *testing.T) {
	t.Parallel()

	// 1. A superseded live representative whose newest copy is withdrawn earns no
	// severity of its own: when no other live record scores, its identity stays
	// intact while score/vector/label are blanked.
	olderLive := supplychainmodel.ImpactCVE{
		FactID:          "ghsa-old-live",
		CVEID:           "CVE-2026-1076",
		Source:          "ghsa",
		AdvisoryID:      "GHSA-1076-aaaa-bbbb",
		ScopeID:         "scope:w1",
		GenerationID:    "gen:w1",
		CVSSScore:       9.8,
		CVSSVector:      testCriticalCVSSVector,
		SeverityLabel:   "CRITICAL",
		SourceUpdatedAt: "2026-01-10T00:00:00Z",
	}
	newerWithdrawn := supplychainmodel.ImpactCVE{
		FactID:          "ghsa-new-withdrawn",
		CVEID:           "CVE-2026-1076",
		Source:          "ghsa",
		AdvisoryID:      "GHSA-1076-aaaa-bbbb",
		ScopeID:         "scope:w2",
		GenerationID:    "gen:w2",
		CVSSScore:       9.8,
		CVSSVector:      testCriticalCVSSVector,
		SeverityLabel:   "CRITICAL",
		SourceUpdatedAt: "2026-02-10T00:00:00Z",
		WithdrawnAt:     "2026-02-10T00:00:00Z",
	}
	supersededGroup := SupplyChainCVEGroup{
		CveID:        "CVE-2026-1076",
		Observations: []supplychainmodel.ImpactCVE{olderLive, newerWithdrawn},
	}
	rep := supersededGroup.Representative()
	if rep.FactID != olderLive.FactID {
		t.Fatalf("Representative() = %q, want non-withdrawn copy %q", rep.FactID, olderLive.FactID)
	}
	blanked := supersededGroup.SeverityObservation(rep)
	if blanked.FactID != olderLive.FactID {
		t.Fatalf("SeverityObservation FactID = %q, want representative %q", blanked.FactID, olderLive.FactID)
	}
	if blanked.CVSSScore != 0 || blanked.CVSSVector != "" || blanked.SeverityLabel != "" {
		t.Fatalf("superseded retracted copy leaked severity: %+v", blanked)
	}

	// When another live record exists alongside the superseded retracted record,
	// the live record supplies severity while retracted records are skipped.
	liveNVD := supplychainmodel.ImpactCVE{
		FactID: "nvd-live", CVEID: "CVE-2026-1076", Source: "nvd", AdvisoryID: "CVE-2026-1076",
		ScopeID: "scope:nvd", GenerationID: "gen:nvd", CVSSScore: 5.3, SeverityLabel: "MEDIUM",
	}
	mixedGroup := SupplyChainCVEGroup{
		CveID:        "CVE-2026-1076",
		Observations: []supplychainmodel.ImpactCVE{olderLive, newerWithdrawn, liveNVD},
	}
	if got := mixedGroup.SeverityObservation(rep); got.FactID != liveNVD.FactID || got.CVSSScore != 5.3 {
		t.Fatalf("mixed group SeverityObservation = %+v, want live NVD 5.3", got)
	}

	// 2. All-retracted group (rejected representative): keeps representative FactID
	// and blanks CVSSScore, CVSSVector, and SeverityLabel.
	rejectedRep := supplychainmodel.ImpactCVE{
		FactID:        "nvd-rejected",
		CVEID:         "CVE-2026-1077",
		Source:        "nvd",
		AdvisoryID:    "CVE-2026-1077",
		CVSSScore:     9.8,
		CVSSVector:    testCriticalCVSSVector,
		SeverityLabel: "CRITICAL",
		Status:        "Rejected",
	}
	allRetracted := SupplyChainCVEGroup{
		CveID:        "CVE-2026-1077",
		Observations: []supplychainmodel.ImpactCVE{rejectedRep},
	}
	gotRejected := allRetracted.SeverityObservation(rejectedRep)
	if gotRejected.FactID != rejectedRep.FactID {
		t.Fatalf("rejected group FactID = %q, want %q", gotRejected.FactID, rejectedRep.FactID)
	}
	if gotRejected.CVSSScore != 0 || gotRejected.CVSSVector != "" || gotRejected.SeverityLabel != "" {
		t.Fatalf("rejected group leaked severity: %+v", gotRejected)
	}
}

func TestCVEGroupNativeObservationsFiltersUpstreamCopiesWithoutMutatingInput(t *testing.T) {
	t.Parallel()

	nativeOne := supplychainmodel.ImpactCVE{FactID: "native-1", CVEID: "CVE-2026-2001"}
	upstream := supplychainmodel.ImpactCVE{FactID: "copy-1", CVEID: "CVE-2026-2001", UpstreamCopy: true}
	nativeTwo := supplychainmodel.ImpactCVE{FactID: "native-2", CVEID: "CVE-2026-2001"}

	noCopies := SupplyChainCVEGroup{
		CveID:        "CVE-2026-2001",
		Observations: []supplychainmodel.ImpactCVE{nativeOne, nativeTwo},
	}
	if got := noCopies.NativeObservations(); len(got.Observations) != 2 {
		t.Fatalf("no-copy NativeObservations len = %d, want 2", len(got.Observations))
	}

	orig := []supplychainmodel.ImpactCVE{nativeOne, upstream, nativeTwo}
	withCopy := SupplyChainCVEGroup{CveID: "CVE-2026-2001", Observations: orig}
	filtered := withCopy.NativeObservations()
	if len(filtered.Observations) != 2 || filtered.Observations[0].FactID != "native-1" || filtered.Observations[1].FactID != "native-2" {
		t.Fatalf("filtered NativeObservations = %+v, want [native-1, native-2]", filtered.Observations)
	}
	if orig[1].FactID != "copy-1" {
		t.Fatalf("NativeObservations mutated backing slice: %+v", orig)
	}
}

func TestCVEGroupPublishObservationAndForScope(t *testing.T) {
	t.Parallel()

	const (
		validAt = "2026-11-20T10:00:00Z"
		otherAt = "2026-11-18T08:00:00Z"
	)

	// 1. PublishObservation skips withdrawn, empty, and unparseable higher-ranked
	// observations while Representative() stays on the live GHSA observation.
	ghsaNoDate := supplychainmodel.ImpactCVE{
		FactID: "a-ghsa-empty", CVEID: "CVE-2026-3001", Source: "ghsa", AdvisoryID: "GHSA-3001-aaaa-bbbb",
	}
	ghsaBadDate := supplychainmodel.ImpactCVE{
		FactID: "b-ghsa-bad", CVEID: "CVE-2026-3001", Source: "ghsa", AdvisoryID: "GHSA-3001-cccc-dddd",
		PublishedAt: "not-an-instant",
	}
	ghsaWithdrawn := supplychainmodel.ImpactCVE{
		FactID: "c-ghsa-withdrawn", CVEID: "CVE-2026-3001", Source: "ghsa", AdvisoryID: "GHSA-3001-eeee-ffff",
		PublishedAt: otherAt, WithdrawnAt: " 2026-11-21T00:00:00Z ",
	}
	nvdValid := supplychainmodel.ImpactCVE{
		FactID: "z-nvd-valid", CVEID: "CVE-2026-3001", Source: "nvd", AdvisoryID: "CVE-2026-3001",
		PublishedAt: validAt,
	}
	skipGroup := SupplyChainCVEGroup{
		CveID:        "CVE-2026-3001",
		Observations: []supplychainmodel.ImpactCVE{ghsaNoDate, ghsaBadDate, ghsaWithdrawn, nvdValid},
	}
	if rep := skipGroup.Representative(); rep.FactID != ghsaNoDate.FactID {
		t.Fatalf("Representative() = %q, want %q", rep.FactID, ghsaNoDate.FactID)
	}
	if got := skipGroup.PublishObservation(); got.FactID != nvdValid.FactID {
		t.Fatalf("PublishObservation() = %q, want %q", got.FactID, nvdValid.FactID)
	}

	// Fallback to Representative() when no live observation has a parseable PublishedAt.
	fallbackGroup := SupplyChainCVEGroup{
		CveID:        "CVE-2026-3001",
		Observations: []supplychainmodel.ImpactCVE{ghsaNoDate, ghsaBadDate, ghsaWithdrawn},
	}
	if got := fallbackGroup.PublishObservation(); got.FactID != ghsaNoDate.FactID {
		t.Fatalf("fallback PublishObservation() = %q, want representative %q", got.FactID, ghsaNoDate.FactID)
	}

	// Source rank beats FactID order ("z-ghsa" beats "a-nvd") in both input orders.
	ghsaValidLargeFact := supplychainmodel.ImpactCVE{
		FactID: "z-ghsa-valid", CVEID: "CVE-2026-3002", Source: "ghsa", AdvisoryID: "GHSA-3002-aaaa-bbbb",
		ScopeID: "scope:s1", GenerationID: "gen:g1", PublishedAt: otherAt,
	}
	nvdValidSmallFact := supplychainmodel.ImpactCVE{
		FactID: "a-nvd-valid", CVEID: "CVE-2026-3002", Source: "nvd", AdvisoryID: "CVE-2026-3002",
		ScopeID: "scope:s1", GenerationID: "gen:g1", PublishedAt: validAt,
	}
	for _, obs := range [][]supplychainmodel.ImpactCVE{
		{ghsaValidLargeFact, nvdValidSmallFact},
		{nvdValidSmallFact, ghsaValidLargeFact},
	} {
		g := SupplyChainCVEGroup{CveID: "CVE-2026-3002", Observations: obs}
		if got := g.PublishObservation(); got.FactID != "z-ghsa-valid" {
			t.Fatalf("PublishObservation rank = %q, want z-ghsa-valid", got.FactID)
		}
		gotScoped, ok := g.PublishObservationForScope(AdvisoryCopyScope{Scope: "scope:s1", Generation: "gen:g1"})
		if !ok || gotScoped.FactID != "z-ghsa-valid" {
			t.Fatalf("PublishObservationForScope rank = (%q, %v), want (z-ghsa-valid, true)", gotScoped.FactID, ok)
		}
	}

	// Same-rank FactID tie-break in both orders (with higher-ranked empty-date GHSA present).
	nvdTieSmall := supplychainmodel.ImpactCVE{
		FactID: "a-nvd-tie", CVEID: "CVE-2026-3003", Source: "nvd", AdvisoryID: "CVE-2026-3003-a",
		ScopeID: "scope:tie", GenerationID: "gen:tie", PublishedAt: validAt,
	}
	nvdTieLarge := supplychainmodel.ImpactCVE{
		FactID: "z-nvd-tie", CVEID: "CVE-2026-3003", Source: "nvd", AdvisoryID: "CVE-2026-3003-b",
		ScopeID: "scope:tie", GenerationID: "gen:tie", PublishedAt: validAt,
	}
	ghsaScopedEmpty := supplychainmodel.ImpactCVE{
		FactID: "0-ghsa-empty", CVEID: "CVE-2026-3003", Source: "ghsa", AdvisoryID: "GHSA-3003-aaaa-bbbb",
		ScopeID: "scope:tie", GenerationID: "gen:tie",
	}
	for _, obs := range [][]supplychainmodel.ImpactCVE{
		{ghsaScopedEmpty, nvdTieSmall, nvdTieLarge},
		{ghsaScopedEmpty, nvdTieLarge, nvdTieSmall},
	} {
		g := SupplyChainCVEGroup{CveID: "CVE-2026-3003", Observations: obs}
		if got := g.PublishObservation(); got.FactID != "a-nvd-tie" {
			t.Fatalf("PublishObservation tiebreak = %q, want a-nvd-tie", got.FactID)
		}
		gotScoped, ok := g.PublishObservationForScope(AdvisoryCopyScope{Scope: "scope:tie", Generation: "gen:tie"})
		if !ok || gotScoped.FactID != "a-nvd-tie" {
			t.Fatalf("PublishObservationForScope tiebreak = (%q, %v), want (a-nvd-tie, true)", gotScoped.FactID, ok)
		}
	}

	// 2. PublishObservationForScope requires BOTH ScopeID and GenerationID to match,
	// skips withdrawn and unparseable rows in that scope, and reports false when none qualify.
	targetScope := AdvisoryCopyScope{Scope: "scope:target", Generation: "gen:target"}
	scopeGroup := SupplyChainCVEGroup{
		CveID: "CVE-2026-3004",
		Observations: []supplychainmodel.ImpactCVE{
			{
				FactID: "same-scope-wrong-gen", Source: "ghsa", AdvisoryID: "GHSA-3004-1111-2222",
				ScopeID: "scope:target", GenerationID: "gen:other", PublishedAt: otherAt,
			},
			{
				FactID: "wrong-scope-same-gen", Source: "ghsa", AdvisoryID: "GHSA-3004-3333-4444",
				ScopeID: "scope:other", GenerationID: "gen:target", PublishedAt: otherAt,
			},
			{
				FactID: "target-withdrawn", Source: "ghsa", AdvisoryID: "GHSA-3004-5555-6666",
				ScopeID: "scope:target", GenerationID: "gen:target", PublishedAt: otherAt, WithdrawnAt: "2026-11-22T00:00:00Z",
			},
			{
				FactID: "target-unparseable", Source: "ghsa", AdvisoryID: "GHSA-3004-7777-8888",
				ScopeID: "scope:target", GenerationID: "gen:target", PublishedAt: "invalid",
			},
			{
				FactID: "target-nvd-live", Source: "nvd", AdvisoryID: "CVE-2026-3004",
				ScopeID: "scope:target", GenerationID: "gen:target", PublishedAt: validAt,
			},
		},
	}
	gotTarget, ok := scopeGroup.PublishObservationForScope(targetScope)
	if !ok || gotTarget.FactID != "target-nvd-live" {
		t.Fatalf("PublishObservationForScope(target) = (%q, %v), want (target-nvd-live, true)", gotTarget.FactID, ok)
	}
	noMatchList := []AdvisoryCopyScope{
		{Scope: "scope:missing", Generation: "gen:target"},
		{Scope: "scope:target", Generation: "gen:missing"},
	}
	for _, missing := range noMatchList {
		if got, ok := scopeGroup.PublishObservationForScope(missing); ok || got.FactID != "" {
			t.Fatalf("PublishObservationForScope(%+v) = (%+v, %v), want (zero, false)", missing, got, ok)
		}
	}

	// Scope containing only withdrawn/unparseable rows returns false.
	unusableOnly := SupplyChainCVEGroup{
		CveID:        "CVE-2026-3004",
		Observations: slices.Clone(scopeGroup.Observations[:4]),
	}
	if got, ok := unusableOnly.PublishObservationForScope(targetScope); ok || got.FactID != "" {
		t.Fatalf("PublishObservationForScope(unusableOnly) = (%+v, %v), want (zero, false)", got, ok)
	}
}

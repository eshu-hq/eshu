// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func TestNewestCopyAfterAndCVEByRecord(t *testing.T) {
	t.Parallel()

	older := supplychainmodel.ImpactCVE{
		FactID: "z-older", Source: "nvd", AdvisoryID: "CVE-2026-4001",
		SourceUpdatedAt: "2026-01-01T00:00:00Z",
	}
	middle := supplychainmodel.ImpactCVE{
		FactID: "m-middle", Source: "nvd", AdvisoryID: "CVE-2026-4001",
		SourceUpdatedAt: "2026-02-01T00:00:00Z",
	}
	newer := supplychainmodel.ImpactCVE{
		FactID: "a-newer", Source: "nvd", AdvisoryID: "CVE-2026-4001",
		SourceUpdatedAt: "2026-03-01T00:00:00Z",
	}
	unstamped := supplychainmodel.ImpactCVE{
		FactID: "zz-unstamped", Source: "nvd", AdvisoryID: "CVE-2026-4001",
	}

	// Parseable timestamp always beats empty/unparseable.
	if !NewestCopyAfter(older, unstamped) || NewestCopyAfter(unstamped, older) {
		t.Fatal("stamped copy must beat unstamped copy in both directions")
	}
	// Newer timestamp beats older even with smaller FactID.
	if !NewestCopyAfter(newer, older) || NewestCopyAfter(older, newer) {
		t.Fatal("newer timestamp must beat older timestamp")
	}

	// Equal timestamp breaks live-over-retracted before FactID.
	liveSmall := supplychainmodel.ImpactCVE{
		FactID: "a-live", Source: "nvd", AdvisoryID: "CVE-2026-4001",
		SourceUpdatedAt: "2026-03-01T00:00:00Z", Status: "Analyzed",
	}
	retractedLarge := supplychainmodel.ImpactCVE{
		FactID: "z-rejected", Source: "nvd", AdvisoryID: "CVE-2026-4001",
		SourceUpdatedAt: "2026-03-01T00:00:00Z", Status: "Rejected",
	}
	if !NewestCopyAfter(liveSmall, retractedLarge) || NewestCopyAfter(retractedLarge, liveSmall) {
		t.Fatal("live copy must beat retracted copy on a timestamp tie")
	}

	// Equal timestamp and equal lifecycle break on greater FactID.
	liveLarge := supplychainmodel.ImpactCVE{
		FactID: "z-live", Source: "nvd", AdvisoryID: "CVE-2026-4001",
		SourceUpdatedAt: "2026-03-01T00:00:00Z", Status: "Analyzed",
	}
	if !NewestCopyAfter(liveLarge, liveSmall) || NewestCopyAfter(liveSmall, liveLarge) || NewestCopyAfter(liveSmall, liveSmall) {
		t.Fatal("same-lifecycle timestamp tie must break strictly on greater FactID")
	}

	// Single and all-distinct slices pass through unchanged.
	if got := NewestCopyCVEByRecord(nil); got != nil {
		t.Fatalf("NewestCopyCVEByRecord(nil) = %+v, want nil", got)
	}
	if got := NewestCopyCVEByRecord([]supplychainmodel.ImpactCVE{older}); len(got) != 1 || got[0].FactID != older.FactID {
		t.Fatalf("NewestCopyCVEByRecord(single) = %+v, want [%q]", got, older.FactID)
	}

	other := supplychainmodel.ImpactCVE{
		FactID: "ghsa-1", Source: "ghsa", AdvisoryID: "GHSA-4001-aaaa-bbbb",
		SourceUpdatedAt: "2026-01-15T00:00:00Z",
	}
	if got := NewestCopyCVEByRecord([]supplychainmodel.ImpactCVE{older, other}); len(got) != 2 {
		t.Fatalf("distinct keys NewestCopyCVEByRecord len = %d, want 2", len(got))
	}

	// Multi-copy election across 2 and 3 copies in forward and reverse arrival orders.
	orders := [][]supplychainmodel.ImpactCVE{
		{older, newer, other},
		{newer, older, other},
		{older, middle, newer, other},
		{newer, middle, older, other},
		{middle, older, other, newer},
	}
	for idx, input := range orders {
		got := NewestCopyCVEByRecord(input)
		if len(got) != 2 {
			t.Fatalf("order %d: len(NewestCopyCVEByRecord) = %d, want 2 (%+v)", idx, len(got), got)
		}
		var factIDs []string
		for _, cve := range got {
			factIDs = append(factIDs, cve.FactID)
		}
		if !slices.Contains(factIDs, newer.FactID) || !slices.Contains(factIDs, other.FactID) {
			t.Fatalf("order %d: surviving FactIDs = %v, want %q and %q", idx, factIDs, newer.FactID, other.FactID)
		}
	}
}

func TestNewestCopyAdvisoryInputsDropsOnlySupersededPackagesWhenWinnerCarriesPackage(t *testing.T) {
	t.Parallel()

	// Exercise both <=4 and >4 unique-key fast paths in hasDuplicateCopyKey.
	uniqueSix := []supplychainmodel.ImpactCVE{
		{FactID: "u1", Source: "nvd", AdvisoryID: "CVE-1"},
		{FactID: "u2", Source: "ghsa", AdvisoryID: "GHSA-1"},
		{FactID: "u3", Source: "osv", AdvisoryID: "OSV-1"},
		{FactID: "u4", Source: "cve_list", AdvisoryID: "CVE-1"},
		{FactID: "u5", Source: "debian", AdvisoryID: "DSA-1"},
		{FactID: "u6", Source: "ubuntu", AdvisoryID: "USN-1"},
	}
	lonePkg := []supplychainmodel.AffectedPackage{{FactID: "pkg-u1", Source: "nvd", AdvisoryID: "CVE-1"}}
	if gotCVEs, gotPkgs := NewestCopyAdvisoryInputs(uniqueSix, lonePkg); len(gotCVEs) != 6 || len(gotPkgs) != 1 {
		t.Fatalf("unique >4 fast path = (%d, %d), want (6, 1)", len(gotCVEs), len(gotPkgs))
	}

	// Duplicate key in >4 slice triggers the map duplicate detection path as well.
	dupSix := append(slices.Clone(uniqueSix), supplychainmodel.ImpactCVE{
		FactID: "u1-newer", Source: "nvd", AdvisoryID: "CVE-1", SourceUpdatedAt: "2026-04-01T00:00:00Z",
	})
	if gotCVEs, gotPkgs := NewestCopyAdvisoryInputs(dupSix, nil); len(gotCVEs) != 6 || gotPkgs != nil {
		t.Fatalf("duplicate >4 with nil pkgs = (%d, %v), want (6, nil)", len(gotCVEs), gotPkgs)
	}

	cveOld := supplychainmodel.ImpactCVE{
		FactID: "cve-old", Source: "nvd", AdvisoryID: "CVE-2026-4002",
		ScopeID: "scope:old", GenerationID: "gen:old", SourceUpdatedAt: "2026-01-01T00:00:00Z",
	}
	cveNew := supplychainmodel.ImpactCVE{
		FactID: "cve-new", Source: "nvd", AdvisoryID: "CVE-2026-4002",
		ScopeID: "scope:new", GenerationID: "gen:new", SourceUpdatedAt: "2026-02-01T00:00:00Z",
	}
	pkgOld := supplychainmodel.AffectedPackage{
		FactID: "pkg-old", Source: "nvd", AdvisoryID: "CVE-2026-4002",
		ScopeID: "scope:old", GenerationID: "gen:old", FixedVersions: []string{"1.0.1"},
	}
	pkgNew := supplychainmodel.AffectedPackage{
		FactID: "pkg-new", Source: "nvd", AdvisoryID: "CVE-2026-4002",
		ScopeID: "scope:new", GenerationID: "gen:new", FixedVersions: []string{"1.0.2"},
	}
	pkgUnmatchedScope := supplychainmodel.AffectedPackage{
		FactID: "pkg-unmatched-scope", Source: "nvd", AdvisoryID: "CVE-2026-4002",
		ScopeID: "scope:orphan", GenerationID: "gen:orphan", FixedVersions: []string{"1.0.3"},
	}
	pkgNoCVERecord := supplychainmodel.AffectedPackage{
		FactID: "pkg-ghsa-only", Source: "ghsa", AdvisoryID: "GHSA-4002-aaaa-bbbb",
		ScopeID: "scope:ghsa", GenerationID: "gen:ghsa", FixedVersions: []string{"1.0.4"},
	}

	// 1. Winner has its own package: losing copy's package (pkg-old) MUST drop,
	// while unmatched-scope and CVE-less packages remain.
	keptCVEs, keptPkgs := NewestCopyAdvisoryInputs(
		[]supplychainmodel.ImpactCVE{cveOld, cveNew},
		[]supplychainmodel.AffectedPackage{pkgOld, pkgNew, pkgUnmatchedScope, pkgNoCVERecord},
	)
	if len(keptCVEs) != 1 || keptCVEs[0].FactID != "cve-new" {
		t.Fatalf("keptCVEs = %+v, want [cve-new]", keptCVEs)
	}
	var keptPkgIDs []string
	for _, p := range keptPkgs {
		keptPkgIDs = append(keptPkgIDs, p.FactID)
	}
	wantPkgIDs := []string{"pkg-new", "pkg-unmatched-scope", "pkg-ghsa-only"}
	if !slices.Equal(keptPkgIDs, wantPkgIDs) {
		t.Fatalf("keptPkgs = %v, want %v (superseded pkg-old must drop)", keptPkgIDs, wantPkgIDs)
	}

	// 2. Winner carries NO package in its own scope: superseded copy's package stays.
	_, keptFallbackPkgs := NewestCopyAdvisoryInputs(
		[]supplychainmodel.ImpactCVE{cveOld, cveNew},
		[]supplychainmodel.AffectedPackage{pkgOld},
	)
	if len(keptFallbackPkgs) != 1 || keptFallbackPkgs[0].FactID != "pkg-old" {
		t.Fatalf("keptFallbackPkgs = %+v, want [pkg-old] preserved when winner has no package", keptFallbackPkgs)
	}
}

func TestNewestCopyAdmittedProductScopes(t *testing.T) {
	t.Parallel()

	// Empty or upstream-copy-only slices admit nothing.
	if scopes, obs := NewestCopyAdmittedProductScopes(nil); scopes != nil || obs != nil {
		t.Fatalf("nil input = (%v, %v), want (nil, nil)", scopes, obs)
	}
	upstreamOnly := []supplychainmodel.ImpactCVE{
		{FactID: "up-1", Source: "debian", AdvisoryID: "DSA-1", ScopeID: "scope:up", GenerationID: "gen:up", UpstreamCopy: true},
	}
	if scopes, obs := NewestCopyAdmittedProductScopes(upstreamOnly); scopes != nil || obs != nil {
		t.Fatalf("upstream-only = (%v, %v), want (nil, nil)", scopes, obs)
	}

	// Single native copy alongside an upstream copy admits only the native copy's scope with value true.
	scopeSingle := AdvisoryCopyScope{Scope: "scope:single", Generation: "gen:single"}
	singleNative := supplychainmodel.ImpactCVE{
		FactID: "nvd-single", Source: "nvd", AdvisoryID: "CVE-2026-4003",
		ScopeID: scopeSingle.Scope, GenerationID: scopeSingle.Generation,
		SourceUpdatedAt: "2026-01-10T00:00:00Z",
	}
	admittedSingle, obsSingle := NewestCopyAdmittedProductScopes([]supplychainmodel.ImpactCVE{upstreamOnly[0], singleNative})
	if !admittedSingle[scopeSingle] || len(admittedSingle) != 1 || len(obsSingle) != 1 || obsSingle[0].FactID != "nvd-single" {
		t.Fatalf("single native admitted = (%+v, %+v), want scopeSingle=true and [nvd-single]", admittedSingle, obsSingle)
	}

	// Multi-copy election across 3 copies in both forward and reverse orders admits only the newest scope.
	s1 := AdvisoryCopyScope{Scope: "scope:w1", Generation: "gen:w1"}
	s2 := AdvisoryCopyScope{Scope: "scope:w2", Generation: "gen:w2"}
	s3 := AdvisoryCopyScope{Scope: "scope:w3", Generation: "gen:w3"}
	c1 := supplychainmodel.ImpactCVE{FactID: "z-c1", Source: "nvd", AdvisoryID: "CVE-2026-4004", ScopeID: s1.Scope, GenerationID: s1.Generation, SourceUpdatedAt: "2026-01-01T00:00:00Z"}
	c2 := supplychainmodel.ImpactCVE{FactID: "m-c2", Source: "nvd", AdvisoryID: "CVE-2026-4004", ScopeID: s2.Scope, GenerationID: s2.Generation, SourceUpdatedAt: "2026-02-01T00:00:00Z"}
	c3 := supplychainmodel.ImpactCVE{FactID: "a-c3", Source: "nvd", AdvisoryID: "CVE-2026-4004", ScopeID: s3.Scope, GenerationID: s3.Generation, SourceUpdatedAt: "2026-03-01T00:00:00Z"}

	for idx, input := range [][]supplychainmodel.ImpactCVE{
		{c1, c2, c3},
		{c3, c2, c1},
		{c2, c3, c1},
	} {
		admitted, obs := NewestCopyAdmittedProductScopes(input)
		if !admitted[s3] || admitted[s1] || admitted[s2] || len(admitted) != 1 {
			t.Fatalf("order %d: admitted = %+v, want only %+v=true", idx, admitted, s3)
		}
		if len(obs) != 1 || obs[0].FactID != "a-c3" {
			t.Fatalf("order %d: admitted obs = %+v, want [a-c3]", idx, obs)
		}
	}

	// Tied instant + same lifecycle admits BOTH scopes; tied instant + retracted rival admits only live winner.
	tieA := supplychainmodel.ImpactCVE{FactID: "a-tie", Source: "nvd", AdvisoryID: "CVE-2026-4005", ScopeID: s1.Scope, GenerationID: s1.Generation, SourceUpdatedAt: "2026-03-01T00:00:00Z"}
	tieB := supplychainmodel.ImpactCVE{FactID: "z-tie", Source: "nvd", AdvisoryID: "CVE-2026-4005", ScopeID: s2.Scope, GenerationID: s2.Generation, SourceUpdatedAt: "2026-03-01T00:00:00Z"}
	tieRetracted := supplychainmodel.ImpactCVE{FactID: "zz-retracted", Source: "nvd", AdvisoryID: "CVE-2026-4005", ScopeID: s3.Scope, GenerationID: s3.Generation, SourceUpdatedAt: "2026-03-01T00:00:00Z", Status: "Rejected"}

	admittedTie, obsTie := NewestCopyAdmittedProductScopes([]supplychainmodel.ImpactCVE{tieA, tieB, tieRetracted})
	if !admittedTie[s1] || !admittedTie[s2] || admittedTie[s3] || len(obsTie) != 2 {
		t.Fatalf("tied instant admitted = (%+v, %+v), want s1=true, s2=true, s3=false", admittedTie, obsTie)
	}
}

func TestBuildAdvisoryProvenanceObservationsSourceAndScopePairing(t *testing.T) {
	t.Parallel()

	// 1. Different logical sources never cross-pair, even when AdvisoryID is empty
	// on one side or ScopeID/GenerationID match.
	ghsaCVE := supplychainmodel.ImpactCVE{
		FactID: "cve-ghsa", CVEID: "CVE-2026-4006", Source: "ghsa", AdvisoryID: "GHSA-4006-aaaa-bbbb",
		ScopeID: "scope:shared", GenerationID: "gen:shared", CVSSScore: 8.8,
	}
	nvdPkgOnly := supplychainmodel.AffectedPackage{
		FactID: "pkg-nvd", CVEID: "CVE-2026-4006", Source: "nvd",
		ScopeID: "scope:shared", GenerationID: "gen:shared", FixedVersions: []string{"2.0.0"},
	}
	unpaired := BuildAdvisoryProvenanceObservations(
		[]supplychainmodel.ImpactCVE{ghsaCVE},
		[]supplychainmodel.AffectedPackage{nvdPkgOnly},
	)
	if len(unpaired) != 2 {
		t.Fatalf("mismatched-source observations len = %d, want 2 (%+v)", len(unpaired), unpaired)
	}
	if unpaired[0].CVEFactID != "cve-ghsa" || unpaired[0].AffectedFactID != "" {
		t.Fatalf("ghsa observation wrongly paired with nvd package: %+v", unpaired[0])
	}
	if unpaired[1].AffectedFactID != "pkg-nvd" || unpaired[1].CVEFactID != "" {
		t.Fatalf("unmatched nvd package observation = %+v", unpaired[1])
	}

	// 2. Same logical source + matching (ScopeID, GenerationID) beats an earlier
	// fallback package of the same source in input order, while distinct AdvisoryIDs stay separate.
	pkgWrongAdvisory := supplychainmodel.AffectedPackage{
		FactID: "pkg-ghsa-other", CVEID: "CVE-2026-4006", Source: "ghsa", AdvisoryID: "GHSA-9999-zzzz-yyyy",
		ScopeID: "scope:shared", GenerationID: "gen:shared", FixedVersions: []string{"9.9.9"},
	}
	pkgFallbackScope := supplychainmodel.AffectedPackage{
		FactID: "pkg-ghsa-fallback", CVEID: "CVE-2026-4006", Source: "ghsa", AdvisoryID: "GHSA-4006-aaaa-bbbb",
		ScopeID: "scope:earlier", GenerationID: "gen:earlier", FixedVersions: []string{"1.0.0"},
	}
	pkgExactScope := supplychainmodel.AffectedPackage{
		FactID: "pkg-ghsa-exact", CVEID: "CVE-2026-4006", Source: "ghsa", AdvisoryID: "GHSA-4006-aaaa-bbbb",
		ScopeID: "scope:shared", GenerationID: "gen:shared", FixedVersions: []string{"1.1.0"},
	}
	paired := BuildAdvisoryProvenanceObservations(
		[]supplychainmodel.ImpactCVE{ghsaCVE},
		[]supplychainmodel.AffectedPackage{pkgWrongAdvisory, pkgFallbackScope, pkgExactScope},
	)
	if len(paired) != 3 {
		t.Fatalf("paired observations len = %d, want 3 (%+v)", len(paired), paired)
	}
	if paired[0].CVEFactID != "cve-ghsa" || paired[0].AffectedFactID != "pkg-ghsa-exact" || !slices.Equal(paired[0].FixedVersions, []string{"1.1.0"}) {
		t.Fatalf("exact-scope package must pair with ghsa CVE, got %+v", paired[0])
	}
}

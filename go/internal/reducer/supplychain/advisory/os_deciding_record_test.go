// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func TestOSHoldingFixMultiWindowRangesAndEdgeCases(t *testing.T) {
	t.Parallel()

	factWithEvents := func(id string, events ...supplychainmodel.AffectedRangeEvent) supplychainmodel.AffectedPackage {
		return supplychainmodel.AffectedPackage{
			FactID:      id,
			AdvisoryID:  id,
			Source:      "debian",
			ReleaseLine: "debian:12",
			AffectedRanges: []supplychainmodel.AffectedRange{
				{Kind: "ECOSYSTEM", Events: events},
			},
		}
	}

	tests := []struct {
		name string
		pkgs []supplychainmodel.AffectedPackage
		want []OsHoldingFact
	}{
		{
			name: "closed earlier window below observed is ignored in favor of active window fix",
			pkgs: []supplychainmodel.AffectedPackage{
				factWithEvents("a",
					supplychainmodel.AffectedRangeEvent{Introduced: "1.0-1"},
					supplychainmodel.AffectedRangeEvent{Fixed: "3.0-1"},
					supplychainmodel.AffectedRangeEvent{Introduced: "4.0-1"},
					supplychainmodel.AffectedRangeEvent{Fixed: "8.0-1"},
				),
				factWithEvents("b",
					supplychainmodel.AffectedRangeEvent{Introduced: "0"},
					supplychainmodel.AffectedRangeEvent{Fixed: "7.0-1"},
				),
			},
			want: []OsHoldingFact{{FactID: "a", FixRank: 2}, {FactID: "b", FixRank: 1}},
		},
		{
			name: "multiple fixes above observed in ascending order pick the lowest fix above observed",
			pkgs: []supplychainmodel.AffectedPackage{
				factWithEvents("a",
					supplychainmodel.AffectedRangeEvent{Introduced: "4.0-1"},
					supplychainmodel.AffectedRangeEvent{Fixed: "7.0-1"},
					supplychainmodel.AffectedRangeEvent{Introduced: "8.0-1"},
					supplychainmodel.AffectedRangeEvent{Fixed: "9.0-1"},
				),
				factWithEvents("b",
					supplychainmodel.AffectedRangeEvent{Introduced: "0"},
					supplychainmodel.AffectedRangeEvent{Fixed: "8.0-1"},
				),
			},
			want: []OsHoldingFact{{FactID: "a", FixRank: 1}, {FactID: "b", FixRank: 2}},
		},
		{
			name: "multiple fixes above observed in descending order still pick the lowest fix above observed",
			pkgs: []supplychainmodel.AffectedPackage{
				factWithEvents("a",
					supplychainmodel.AffectedRangeEvent{Introduced: "8.0-1"},
					supplychainmodel.AffectedRangeEvent{Fixed: "9.0-1"},
					supplychainmodel.AffectedRangeEvent{Introduced: "4.0-1"},
					supplychainmodel.AffectedRangeEvent{Fixed: "7.0-1"},
				),
				factWithEvents("b",
					supplychainmodel.AffectedRangeEvent{Introduced: "0"},
					supplychainmodel.AffectedRangeEvent{Fixed: "8.0-1"},
				),
			},
			want: []OsHoldingFact{{FactID: "a", FixRank: 1}, {FactID: "b", FixRank: 2}},
		},
		{
			name: "equal fixes share a rank while an unfixed holder keeps rank zero",
			pkgs: []supplychainmodel.AffectedPackage{
				factWithEvents("a",
					supplychainmodel.AffectedRangeEvent{Introduced: "0"},
					supplychainmodel.AffectedRangeEvent{Fixed: "7.0-1"},
				),
				factWithEvents("b",
					supplychainmodel.AffectedRangeEvent{Introduced: "0"},
				),
				factWithEvents("c",
					supplychainmodel.AffectedRangeEvent{Introduced: "0"},
					supplychainmodel.AffectedRangeEvent{Fixed: "7.0-1"},
				),
			},
			want: []OsHoldingFact{
				{FactID: "a", FixRank: 1},
				{FactID: "b", FixRank: 0},
				{FactID: "c", FixRank: 1},
			},
		},
		{
			name: "untagged fact without release evidence does not hold while exact version list holds",
			pkgs: []supplychainmodel.AffectedPackage{
				{
					FactID:     "untagged",
					AdvisoryID: "untagged",
					Source:     "osv",
					AffectedRanges: []supplychainmodel.AffectedRange{
						{Kind: "ECOSYSTEM", Events: []supplychainmodel.AffectedRangeEvent{{Introduced: "0"}, {Fixed: "9.0-1"}}},
					},
				},
				{
					FactID:           "exact-list",
					AdvisoryID:       "exact-list",
					Source:           "debian",
					ReleaseLine:      "debian:12",
					AffectedVersions: []string{"5.0-1"},
				},
			},
			want: []OsHoldingFact{{FactID: "exact-list", FixRank: 0}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := OsHoldingFacts("5.0-1", "debian", tc.pkgs, ""); !slices.Equal(got, tc.want) {
				t.Fatalf("OsHoldingFacts() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestOSHoldingFactsForRowGuardsAndEcosystemComparators(t *testing.T) {
	t.Parallel()

	pkgs := []supplychainmodel.AffectedPackage{
		{
			FactID: "a", AdvisoryID: "ADV-1", Source: "osv", ReleaseLine: "line",
			AffectedRanges: []supplychainmodel.AffectedRange{
				{Kind: "ECOSYSTEM", Events: []supplychainmodel.AffectedRangeEvent{{Introduced: "0"}, {Fixed: "2.0.0-1"}}},
			},
		},
		{
			FactID: "b", AdvisoryID: "ADV-2", Source: "osv", ReleaseLine: "line",
			AffectedRanges: []supplychainmodel.AffectedRange{
				{Kind: "ECOSYSTEM", Events: []supplychainmodel.AffectedRangeEvent{{Introduced: "0"}, {Fixed: "3.0.0-1"}}},
			},
		},
	}

	// Guard exits: single fact, blank observed, unsupported ecosystem, missing OS package, version conflict.
	if got := OsHoldingFacts("1.0.0-1", "debian", pkgs[:1], ""); got != nil {
		t.Fatalf("single pkg OsHoldingFacts = %+v, want nil", got)
	}
	if got := OsHoldingFacts("   ", "debian", pkgs, ""); got != nil {
		t.Fatalf("blank observed OsHoldingFacts = %+v, want nil", got)
	}
	if got := OsHoldingFacts("1.0.0-1", "npm", pkgs, ""); got != nil {
		t.Fatalf("non-OS ecosystem OsHoldingFacts = %+v, want nil", got)
	}

	osPkg := supplychainmodel.OSPackage{InstalledVersion: "1.0.0-1", PackageManager: "dpkg"}
	repPkg := supplychainmodel.AffectedPackage{Ecosystem: "os"}
	if got := OsHoldingFactsForRow(osPkg, repPkg, pkgs, false, false); got != nil {
		t.Fatalf("hasOSPackage=false OsHoldingFactsForRow = %+v, want nil", got)
	}
	if got := OsHoldingFactsForRow(osPkg, repPkg, pkgs, true, true); got != nil {
		t.Fatalf("osVersionConflict=true OsHoldingFactsForRow = %+v, want nil", got)
	}

	// Valid OS package row with "os" ecosystem derives family via PackageManager across dpkg, rpm, and apk.
	for _, tc := range []struct {
		pm               string
		observed, f1, f2 string
	}{
		{"dpkg", "1.0.0-1", "2.0.0-1", "3.0.0-1"},
		{"rpm", "1.0.0-1", "2.0.0-1", "3.0.0-1"},
		{"apk", "1.0.0-r1", "2.0.0-r1", "3.0.0-r1"},
	} {
		pmPkgs := []supplychainmodel.AffectedPackage{
			{
				FactID: "a", AdvisoryID: "ADV-1", Source: "osv", ReleaseLine: "line",
				AffectedRanges: []supplychainmodel.AffectedRange{
					{Kind: "ECOSYSTEM", Events: []supplychainmodel.AffectedRangeEvent{{Introduced: "0"}, {Fixed: tc.f1}}},
				},
			},
			{
				FactID: "b", AdvisoryID: "ADV-2", Source: "osv", ReleaseLine: "line",
				AffectedRanges: []supplychainmodel.AffectedRange{
					{Kind: "ECOSYSTEM", Events: []supplychainmodel.AffectedRangeEvent{{Introduced: "0"}, {Fixed: tc.f2}}},
				},
			},
		}
		row := supplychainmodel.OSPackage{InstalledVersion: tc.observed, PackageManager: tc.pm}
		got := OsHoldingFactsForRow(row, repPkg, pmPkgs, true, false)
		want := []OsHoldingFact{{FactID: "a", FixRank: 1}, {FactID: "b", FixRank: 2}}
		if !slices.Equal(got, want) {
			t.Fatalf("pm=%s OsHoldingFactsForRow = %+v, want %+v", tc.pm, got, want)
		}
	}
}

func TestMarkOSHoldingObservationsAndDecidingObservation(t *testing.T) {
	t.Parallel()

	// 1. Live holder with higher FixRank beats an earlier lower-ranked holder,
	// while a zero-rank holder neither displaces a fixed holder nor gets displaced
	// by another zero-rank holder.
	observations := []AdvisoryProvenanceObservation{
		{Source: "nvd", AdvisoryID: "CVE-2026-5001"}, // no AffectedFactID -> ignored for identity
		{Source: "debian", AdvisoryID: "DSA-retracted", AffectedFactID: "fact-retracted", Status: "withdrawn"},
		{Source: "debian", AdvisoryID: "DSA-low", AffectedFactID: "fact-low"},
		{Source: "debian", AdvisoryID: "DSA-unfixed", AffectedFactID: "fact-unfixed"},
		{Source: "debian", AdvisoryID: "DSA-high", AffectedFactID: "fact-high"},
	}
	MarkOSHoldingObservations(observations, []OsHoldingFact{
		{FactID: "fact-low", FixRank: 1},
		{FactID: "fact-unfixed", FixRank: 0},
		{FactID: "fact-high", FixRank: 2},
	})
	idx, holds := DecidingObservation(observations)
	if !holds || idx != 4 || observations[idx].AdvisoryID != "DSA-high" {
		t.Fatalf("DecidingObservation(holders) = (%d, %v), want (4/DSA-high, true)", idx, holds)
	}

	// Zero-rank holder first is not displaced by a later fixed holder because laterHoldingFix
	// compares only when both holders carry a positive FixRank.
	zeroFirst := []AdvisoryProvenanceObservation{
		{Source: "debian", AdvisoryID: "DSA-unfixed-first", AffectedFactID: "fact-unfixed", HoldsInstalled: true, HoldingFixRank: 0},
		{Source: "debian", AdvisoryID: "DSA-fixed-second", AffectedFactID: "fact-fixed", HoldsInstalled: true, HoldingFixRank: 2},
	}
	if idx, holds := DecidingObservation(zeroFirst); !holds || idx != 0 {
		t.Fatalf("DecidingObservation(zeroFirst) = (%d, %v), want (0, true)", idx, holds)
	}

	// 2. No live holder: first live observation with AffectedFactID wins with holds=false.
	noHolders := []AdvisoryProvenanceObservation{
		{Source: "nvd", AdvisoryID: "CVE-2026-5001"},
		{Source: "debian", AdvisoryID: "DSA-retracted", AffectedFactID: "fact-r", WithdrawnAt: "2026-03-01T00:00:00Z"},
		{Source: "debian", AdvisoryID: "DSA-live-1", AffectedFactID: "fact-1"},
		{Source: "debian", AdvisoryID: "DSA-live-2", AffectedFactID: "fact-2"},
	}
	if idx, holds := DecidingObservation(noHolders); holds || idx != 2 {
		t.Fatalf("DecidingObservation(noHolders) = (%d, %v), want (2, false)", idx, holds)
	}

	// 3. All observations with AffectedFactID retracted: first retracted wins with holds=false.
	allRetracted := []AdvisoryProvenanceObservation{
		{Source: "nvd", AdvisoryID: "CVE-2026-5001"},
		{Source: "debian", AdvisoryID: "DSA-r1", AffectedFactID: "fact-r1", Status: "Rejected"},
		{Source: "debian", AdvisoryID: "DSA-r2", AffectedFactID: "fact-r2", Status: "Withdrawn"},
	}
	if idx, holds := DecidingObservation(allRetracted); holds || idx != 1 {
		t.Fatalf("DecidingObservation(allRetracted) = (%d, %v), want (1, false)", idx, holds)
	}

	// 4. No observation carries AffectedFactID: returns (-1, false).
	scoreOnly := []AdvisoryProvenanceObservation{{Source: "nvd", AdvisoryID: "CVE-2026-5001"}}
	if idx, holds := DecidingObservation(scoreOnly); holds || idx != -1 {
		t.Fatalf("DecidingObservation(scoreOnly) = (%d, %v), want (-1, false)", idx, holds)
	}
}

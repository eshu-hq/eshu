// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
)

// TestOSHoldingFactsAcrossRanges pins how a fact with several ECOSYSTEM ranges ranks:
// only a range holding the installed version offers a fix, and among those the
// highest fix counts (#9914).
func TestOSHoldingFactsAcrossRanges(t *testing.T) {
	t.Parallel()

	window := func(introduced, fixed string) model.AffectedRange {
		return model.AffectedRange{Kind: "ECOSYSTEM", Events: []model.AffectedRangeEvent{{Introduced: introduced}, {Fixed: fixed}}}
	}
	fact := func(id string, ranges ...model.AffectedRange) model.AffectedPackage {
		return model.AffectedPackage{FactID: id, AdvisoryID: id, Source: "debian", ReleaseLine: "host:line", AffectedRanges: ranges}
	}
	tests := []struct {
		name string
		pkgs []model.AffectedPackage
		want []OsHoldingFact
	}{
		{
			"of two ranges holding the version, the higher fix ranks the fact",
			[]model.AffectedPackage{fact("a", window("0", "7.0-1"), window("0", "9.0-1")), fact("b", window("0", "8.0-1"))},
			[]OsHoldingFact{{FactID: "a", FixRank: 2}, {FactID: "b", FixRank: 1}},
		},
		{
			"a range that does not hold the version offers no fix",
			[]model.AffectedPackage{fact("a", window("20.0-1", "30.0-1"), window("0", "7.0-1")), fact("b", window("0", "8.0-1"))},
			[]OsHoldingFact{{FactID: "a", FixRank: 1}, {FactID: "b", FixRank: 2}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := OsHoldingFacts("5.0-1", "debian", tc.pkgs, ""); !slices.Equal(got, tc.want) {
				t.Errorf("holders = %+v, want %+v", got, tc.want)
			}
		})
	}
}

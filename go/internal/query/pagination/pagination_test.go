// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagination

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestOffsetExactBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		returned  int
		limit     int
		offset    int
		total     int
		hasMore   bool
		rollup    string
		wantTotal int
		wantAcc   TotalCountAccuracy
		wantPages int
		wantPage  int
		wantNext  map[string]any
	}{
		{
			name:      "empty result",
			returned:  0,
			limit:     50,
			offset:    0,
			total:     0,
			hasMore:   false,
			rollup:    "count_security_findings",
			wantTotal: 0,
			wantAcc:   AccuracyExact,
			wantPages: 0,
			wantPage:  1,
			wantNext:  nil,
		},
		{
			name:      "single partial page",
			returned:  12,
			limit:     50,
			offset:    0,
			total:     12,
			hasMore:   false,
			wantTotal: 12,
			wantAcc:   AccuracyExact,
			wantPages: 1,
			wantPage:  1,
			wantNext:  nil,
		},
		{
			name:      "exact multiple boundary total == limit",
			returned:  50,
			limit:     50,
			offset:    0,
			total:     50,
			hasMore:   false,
			wantTotal: 50,
			wantAcc:   AccuracyExact,
			wantPages: 1,
			wantPage:  1,
			wantNext:  nil,
		},
		{
			name:      "boundary total == limit + 1 first page",
			returned:  50,
			limit:     50,
			offset:    0,
			total:     51,
			hasMore:   true,
			rollup:    "count_security_findings",
			wantTotal: 51,
			wantAcc:   AccuracyExact,
			wantPages: 2,
			wantPage:  1,
			wantNext:  map[string]any{"offset": 50},
		},
		{
			name:      "boundary total == limit + 1 last page",
			returned:  1,
			limit:     50,
			offset:    50,
			total:     51,
			hasMore:   false,
			wantTotal: 51,
			wantAcc:   AccuracyExact,
			wantPages: 2,
			wantPage:  2,
			wantNext:  nil,
		},
		{
			name:      "budget trimmed mid-page preserves exact total",
			returned:  17,
			limit:     50,
			offset:    50,
			total:     28047,
			hasMore:   true,
			rollup:    "count_security_findings",
			wantTotal: 28047,
			wantAcc:   AccuracyExact,
			wantPages: 561,
			wantPage:  2,
			wantNext:  map[string]any{"offset": 67},
		},
		{
			name:      "stale count smaller than observed window downgrades to lower_bound",
			returned:  10,
			limit:     10,
			offset:    0,
			total:     10,
			hasMore:   true,
			wantTotal: 11,
			wantAcc:   AccuracyLowerBound,
			wantPages: 2,
			wantPage:  1,
			wantNext:  map[string]any{"offset": 10},
		},
		{
			name:      "past-end offset preserves exact total without fabricating offset",
			returned:  0,
			limit:     10,
			offset:    50,
			total:     3,
			hasMore:   false,
			wantTotal: 3,
			wantAcc:   AccuracyExact,
			wantPages: 1,
			wantPage:  6,
			wantNext:  nil,
		},
		{
			name:      "empty grant with nonzero offset preserves exact zero",
			returned:  0,
			limit:     10,
			offset:    50,
			total:     0,
			hasMore:   false,
			wantTotal: 0,
			wantAcc:   AccuracyExact,
			wantPages: 0,
			wantPage:  6,
			wantNext:  nil,
		},
		{
			name:      "zero returned with hasMore omits non-advancing next_args",
			returned:  0,
			limit:     50,
			offset:    0,
			total:     5,
			hasMore:   true,
			wantTotal: 5,
			wantAcc:   AccuracyExact,
			wantPages: 1,
			wantPage:  1,
			wantNext:  nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := OffsetExact(tc.returned, tc.limit, tc.offset, tc.total, tc.hasMore, tc.rollup)
			if got.Mode != ModeOffset {
				t.Errorf("Mode = %q, want %q", got.Mode, ModeOffset)
			}
			if got.Returned != tc.returned || got.Limit != tc.limit {
				t.Errorf("Returned/Limit = %d/%d, want %d/%d", got.Returned, got.Limit, tc.returned, tc.limit)
			}
			if got.TotalCount != tc.wantTotal || got.TotalCountAccuracy != tc.wantAcc {
				t.Errorf("TotalCount/Accuracy = %d/%q, want %d/%q", got.TotalCount, got.TotalCountAccuracy, tc.wantTotal, tc.wantAcc)
			}
			if got.TotalPages != tc.wantPages || got.CurrentPage != tc.wantPage {
				t.Errorf("TotalPages/CurrentPage = %d/%d, want %d/%d", got.TotalPages, got.CurrentPage, tc.wantPages, tc.wantPage)
			}
			if got.HasMore != tc.hasMore {
				t.Errorf("HasMore = %v, want %v", got.HasMore, tc.hasMore)
			}
			if !reflect.DeepEqual(got.NextArgs, tc.wantNext) {
				t.Errorf("NextArgs = %#v, want %#v", got.NextArgs, tc.wantNext)
			}
			if got.SuggestedRollupTool != tc.rollup {
				t.Errorf("SuggestedRollupTool = %q, want %q", got.SuggestedRollupTool, tc.rollup)
			}
		})
	}
}

func TestOffsetLowerBoundBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		returned  int
		limit     int
		offset    int
		hasMore   bool
		wantTotal int
		wantAcc   TotalCountAccuracy
		wantPages int
		wantPage  int
		wantNext  map[string]any
	}{
		{
			name:      "empty first page is exact zero",
			returned:  0,
			limit:     25,
			offset:    0,
			hasMore:   false,
			wantTotal: 0,
			wantAcc:   AccuracyExact,
			wantPages: 0,
			wantPage:  1,
		},
		{
			name:      "exact multiple terminal first page is exact",
			returned:  25,
			limit:     25,
			offset:    0,
			hasMore:   false,
			wantTotal: 25,
			wantAcc:   AccuracyExact,
			wantPages: 1,
			wantPage:  1,
		},
		{
			name:      "truncated first page reports lower_bound with total_pages >= 2",
			returned:  25,
			limit:     25,
			offset:    0,
			hasMore:   true,
			wantTotal: 26,
			wantAcc:   AccuracyLowerBound,
			wantPages: 2,
			wantPage:  1,
			wantNext:  map[string]any{"offset": 25},
		},
		{
			name:      "terminal second page with items is exact offset + returned",
			returned:  4,
			limit:     25,
			offset:    25,
			hasMore:   false,
			wantTotal: 29,
			wantAcc:   AccuracyExact,
			wantPages: 2,
			wantPage:  2,
		},
		{
			name:      "empty page past end of offset range stays lower_bound",
			returned:  0,
			limit:     25,
			offset:    100,
			hasMore:   false,
			wantTotal: 0,
			wantAcc:   AccuracyLowerBound,
			wantPages: 0,
			wantPage:  5,
		},
		{
			name:      "zero returned with hasMore omits non-advancing next_args and does not fabricate offset+1",
			returned:  0,
			limit:     10,
			offset:    50,
			hasMore:   true,
			wantTotal: 0,
			wantAcc:   AccuracyLowerBound,
			wantPages: 0,
			wantPage:  6,
			wantNext:  nil,
		},
		{
			name:      "zero returned at offset zero with hasMore omits non-advancing next_args",
			returned:  0,
			limit:     50,
			offset:    0,
			hasMore:   true,
			wantTotal: 0,
			wantAcc:   AccuracyLowerBound,
			wantPages: 0,
			wantPage:  1,
			wantNext:  nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := OffsetLowerBound(tc.returned, tc.limit, tc.offset, tc.hasMore, "")
			if got.TotalCount != tc.wantTotal || got.TotalCountAccuracy != tc.wantAcc {
				t.Errorf("TotalCount/Accuracy = %d/%q, want %d/%q", got.TotalCount, got.TotalCountAccuracy, tc.wantTotal, tc.wantAcc)
			}
			if got.TotalPages != tc.wantPages || got.CurrentPage != tc.wantPage {
				t.Errorf("TotalPages/CurrentPage = %d/%d, want %d/%d", got.TotalPages, got.CurrentPage, tc.wantPages, tc.wantPage)
			}
			if !reflect.DeepEqual(got.NextArgs, tc.wantNext) {
				t.Errorf("NextArgs = %#v, want %#v", got.NextArgs, tc.wantNext)
			}
		})
	}
}

func TestCursorExactAndLowerBound(t *testing.T) {
	t.Parallel()

	next := map[string]any{"after_finding_id": "f-50"}
	exactFirst := CursorExact(50, 50, 120, false, true, next, "count_supply_chain_impact_findings")
	if exactFirst.Mode != ModeCursor || exactFirst.TotalCount != 120 || exactFirst.TotalCountAccuracy != AccuracyExact ||
		exactFirst.TotalPages != 3 || exactFirst.CurrentPage != 1 || !exactFirst.HasMore ||
		!reflect.DeepEqual(exactFirst.NextArgs, next) || exactFirst.SuggestedRollupTool != "count_supply_chain_impact_findings" {
		t.Fatalf("unexpected CursorExact first page: %+v", exactFirst)
	}
	// Mutating caller map must not mutate stored NextArgs.
	next["after_finding_id"] = "mutated"
	if exactFirst.NextArgs["after_finding_id"] != "f-50" {
		t.Fatalf("NextArgs was aliased to caller map: %+v", exactFirst.NextArgs)
	}

	exactCursor := CursorExact(20, 50, 120, true, false, map[string]any{"after_finding_id": "ignored"}, "count_supply_chain_impact_findings")
	if exactCursor.CurrentPage != 0 || exactCursor.TotalPages != 3 || exactCursor.HasMore || exactCursor.NextArgs != nil {
		t.Fatalf("unexpected CursorExact post-cursor terminal page: %+v", exactCursor)
	}

	lbFirstTerminal := CursorLowerBound(50, 50, false, false, nil, "count_cloud_resources")
	if lbFirstTerminal.TotalCount != 50 || lbFirstTerminal.TotalCountAccuracy != AccuracyExact || lbFirstTerminal.TotalPages != 1 || lbFirstTerminal.CurrentPage != 1 {
		t.Fatalf("unexpected CursorLowerBound single-page exact: %+v", lbFirstTerminal)
	}

	lbFirstTrunc := CursorLowerBound(50, 50, false, true, map[string]any{"after_resource_type": "aws_s3_bucket", "after_id": "u-50"}, "count_cloud_resources")
	if lbFirstTrunc.TotalCount != 51 || lbFirstTrunc.TotalCountAccuracy != AccuracyLowerBound || lbFirstTrunc.TotalPages != 2 || lbFirstTrunc.CurrentPage != 1 || !lbFirstTrunc.HasMore {
		t.Fatalf("unexpected CursorLowerBound first truncated page: %+v", lbFirstTrunc)
	}

	lbLaterTerminal := CursorLowerBound(7, 50, true, false, nil, "count_cloud_resources")
	if lbLaterTerminal.TotalCount != 7 || lbLaterTerminal.TotalCountAccuracy != AccuracyLowerBound || lbLaterTerminal.TotalPages != 1 || lbLaterTerminal.CurrentPage != 0 || lbLaterTerminal.HasMore {
		t.Fatalf("unexpected CursorLowerBound post-cursor terminal page: %+v", lbLaterTerminal)
	}

	scanZero := CursorLowerBoundScan(0, 50, false, true, false, nil, "count_cloud_resources")
	if scanZero.TotalCount != 0 || scanZero.TotalCountAccuracy != AccuracyLowerBound ||
		scanZero.TotalPages != 0 || scanZero.CurrentPage != 1 || !scanZero.HasMore || scanZero.NextArgs != nil {
		t.Fatalf("unexpected CursorLowerBoundScan zero-match scan-capped page: %+v", scanZero)
	}

	scanPartial := CursorLowerBoundScan(2, 2, false, true, false, map[string]any{"after_id": "u-2"}, "count_cloud_resources")
	if scanPartial.TotalCount != 2 || scanPartial.TotalCountAccuracy != AccuracyLowerBound ||
		scanPartial.TotalPages != 1 || scanPartial.CurrentPage != 1 || !scanPartial.HasMore || scanPartial.NextArgs["after_id"] != "u-2" {
		t.Fatalf("unexpected CursorLowerBoundScan unproved-more page: %+v", scanPartial)
	}

	scanObserved := CursorLowerBoundScan(2, 2, false, true, true, map[string]any{"after_id": "u-2"}, "count_cloud_resources")
	if scanObserved.TotalCount != 3 || scanObserved.TotalCountAccuracy != AccuracyLowerBound ||
		scanObserved.TotalPages != 2 || scanObserved.CurrentPage != 1 || !scanObserved.HasMore {
		t.Fatalf("unexpected CursorLowerBoundScan observed-more page: %+v", scanObserved)
	}
}

func TestWithMinTotalCountRecomputesTotalPages(t *testing.T) {
	t.Parallel()

	lb := OffsetLowerBound(8, 10, 0, true, "count_security_findings")
	if lb.TotalCount != 9 || lb.TotalPages != 1 {
		t.Fatalf("precondition failed: %+v", lb)
	}
	raised := lb.WithMinTotalCount(11)
	if raised.TotalCount != 11 || raised.TotalPages != 2 || raised.TotalCountAccuracy != AccuracyLowerBound {
		t.Fatalf("WithMinTotalCount(11) = %+v, want total=11 pages=2 acc=lower_bound", raised)
	}
	// Smaller or equal minTotal is a no-op.
	unchanged := raised.WithMinTotalCount(5)
	if unchanged.TotalCount != 11 || unchanged.TotalPages != 2 {
		t.Fatalf("WithMinTotalCount(5) mutated metadata: %+v", unchanged)
	}
	// Raising above an exact total downgrades accuracy to lower_bound.
	exact := OffsetExact(2, 10, 0, 2, false, "")
	downgraded := exact.WithMinTotalCount(15)
	if downgraded.TotalCount != 15 || downgraded.TotalPages != 2 || downgraded.TotalCountAccuracy != AccuracyLowerBound {
		t.Fatalf("WithMinTotalCount on exact = %+v, want total=15 pages=2 acc=lower_bound", downgraded)
	}
}

func TestMetadataJSONOmitsEmptyOptionalFields(t *testing.T) {
	t.Parallel()

	m := OffsetExact(0, 50, 0, 0, false, "")
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, omitted := range []string{"next_args", "suggested_rollup_tool"} {
		if _, ok := decoded[omitted]; ok {
			t.Errorf("expected %q omitted when empty, got %s", omitted, string(raw))
		}
	}
	for _, required := range []string{"mode", "returned", "limit", "total_count", "total_count_accuracy", "total_pages", "current_page", "has_more"} {
		if _, ok := decoded[required]; !ok {
			t.Errorf("expected required key %q in %s", required, string(raw))
		}
	}
}

// TestOffsetPageLowerBoundNeverAddsForeignOffset proves the mixed-unit
// constructor bounds total_count by the returned items alone, so an offset
// counted in groups or raw rows never inflates the item total.
func TestOffsetPageLowerBoundNeverAddsForeignOffset(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name                    string
		returned, limit, offset int
		hasMore                 bool
		wantTotal, wantPages    int
		wantAccuracy            TotalCountAccuracy
	}{
		{name: "first complete page", returned: 3, limit: 10, offset: 0, wantTotal: 3, wantPages: 1, wantAccuracy: AccuracyExact},
		{name: "first page with more", returned: 10, limit: 10, offset: 0, hasMore: true, wantTotal: 10, wantPages: 1, wantAccuracy: AccuracyLowerBound},
		{name: "later final page", returned: 2, limit: 10, offset: 40, wantTotal: 2, wantPages: 1, wantAccuracy: AccuracyLowerBound},
		{name: "later page with more", returned: 4, limit: 10, offset: 40, hasMore: true, wantTotal: 4, wantPages: 1, wantAccuracy: AccuracyLowerBound},
		{name: "past end", returned: 0, limit: 10, offset: 40, wantTotal: 0, wantPages: 0, wantAccuracy: AccuracyLowerBound},
	}
	for _, tc := range cases {
		got := OffsetPageLowerBound(tc.returned, tc.limit, tc.offset, tc.hasMore, "")
		if got.TotalCount != tc.wantTotal || got.TotalPages != tc.wantPages || got.TotalCountAccuracy != tc.wantAccuracy {
			t.Errorf("%s: total=%d pages=%d accuracy=%s, want %d %d %s", tc.name,
				got.TotalCount, got.TotalPages, got.TotalCountAccuracy, tc.wantTotal, tc.wantPages, tc.wantAccuracy)
		}
		if got.NextArgs != nil || got.HasMore != tc.hasMore || got.Returned != tc.returned {
			t.Errorf("%s: metadata = %#v, want caller-owned next_args and echoed has_more/returned", tc.name, got)
		}
	}
}

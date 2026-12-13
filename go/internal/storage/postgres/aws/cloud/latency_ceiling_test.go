// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud_test

import (
	"strings"
	"testing"
	"time"
)

// TestUncachedP95CeilingAtRaceBoundaries pins the RE:12583-arb4 race ceiling,
// min(series p50 + 50ms, 260ms), on the p95 sample (sorted[23]). Two samples at
// the ceiling fail; the single slowest sample has no limit of its own.
//
// The 260ms cap binds only from a 210ms series median, which already fails the
// median budget, so those rows carry the median violation too.
func TestUncachedP95CeilingAtRaceBoundaries(t *testing.T) {
	t.Parallel()
	const (
		median = "LoadGlobalExposureTargets p50="
		p95    = "LoadGlobalExposureTargets p95="
	)
	tests := map[string]struct {
		global []time.Duration
		want   []string
	}{
		"p50 85ms, two at +50ms": {
			repeatMS(23, 85, 135, 135),
			[]string{p95 + "135ms exceeded 135ms p95 ceiling"},
		},
		"p50 85ms, two at +49ms":  {repeatMS(23, 85, 134, 134), nil},
		"p50 85ms, one at +200ms": {repeatMS(24, 85, 285), nil},
		"p50 85ms, one at 60s":    {repeatMS(24, 85, 60000), nil},
		"p50 209ms, two at 259ms": {repeatMS(23, 209, 259, 259), []string{p95 + "259ms exceeded 259ms p95 ceiling"}},
		"p50 209ms, two at 258ms": {repeatMS(23, 209, 258, 258), nil},
		"p50 210ms, two at 259ms": {repeatMS(23, 210, 259, 259), []string{median + "210ms exceeded"}},
		"p50 210ms, two at 260ms": {
			repeatMS(23, 210, 260, 260),
			[]string{median + "210ms exceeded", p95 + "260ms exceeded 260ms p95 ceiling"},
		},
	}
	for name, tc := range tests {
		series := quietSeries()
		series.Global = tc.global
		got := scaledLatencyViolations(series, wantRaceLatencyBudgets)
		if !hasViolationPrefixes(got, tc.want) {
			t.Errorf("%s: violations = %q, want one per prefix %q", name, got, tc.want)
		}
	}
}

func TestScaledLatencyViolationsBoundariesAndEmptySeries(t *testing.T) {
	t.Parallel()
	// Just under every limit: uniform 209.999ms global; WAF with six samples
	// at the p80 rank or above (sorted[19..24]) just under 250ms, two of them
	// (sorted[23..24]) just under the 209ms median + 50ms; cached with two
	// samples at 24.9ms, under the 25ms cap.
	under := quietSeries()
	under.Global = repeatMS(25, 209.999)
	under.WAFUncached = repeatMS(19, 209, 249.999, 249.999, 249.999, 249.999, 258.999, 258.999)
	under.WAFCached = repeatMS(23, 7.999, 24.9, 24.9)
	if got := scaledLatencyViolations(under, wantRaceLatencyBudgets); len(got) != 0 {
		t.Fatalf("values just under every limit flagged: %q", got)
	}
	// Five samples at 258ms sit at sorted[20..24], so p80 and p95 hold; a
	// sixth moves sorted[19] and fails p80 only.
	five := quietSeries()
	five.WAFUncached = repeatMS(20, 209, 258, 258, 258, 258, 258)
	if got := scaledLatencyViolations(five, wantRaceLatencyBudgets); len(got) != 0 {
		t.Fatalf("five samples at p50 + 49ms flagged: %q", got)
	}
	five.WAFUncached[0] = 258 * time.Millisecond
	if got := scaledLatencyViolations(five, wantRaceLatencyBudgets); len(got) != 1 ||
		!strings.HasPrefix(got[0], "LoadCloudflareWAFRulesets uncached p80=258ms exceeded 250ms") {
		t.Fatalf("six slow samples: violations = %q, want only the p80 breach", got)
	}
	// One sample of any size passes: it sits at sorted[24], above p95.
	one := quietSeries()
	one.Global = repeatMS(24, 74, 60000)
	one.WAFUncached = repeatMS(20, 209, 255, 255, 255, 255, 60000)
	one.WAFCached = repeatMS(24, 3, 60000)
	if got := scaledLatencyViolations(one, wantRaceLatencyBudgets); len(got) != 0 {
		t.Fatalf("one sample of any size flagged: %q", got)
	}
	empty := scaledLatencyViolations(latencySeries{}, wantRaceLatencyBudgets)
	if len(empty) != 3 {
		t.Fatalf("empty series: violations = %q, want one per series", empty)
	}
}

func TestUncachedP95CeilingTracksSeriesMedianUpToCap(t *testing.T) {
	t.Parallel()
	for p50, want := range map[time.Duration]time.Duration{
		0:                       50 * time.Millisecond,
		85 * time.Millisecond:   135 * time.Millisecond,
		209 * time.Millisecond:  259 * time.Millisecond,
		210 * time.Millisecond:  260 * time.Millisecond,
		250 * time.Millisecond:  260 * time.Millisecond,
		2000 * time.Millisecond: 260 * time.Millisecond,
	} {
		if got := wantRaceLatencyBudgets.uncachedP95Ceiling(p50); got != want {
			t.Errorf("race uncachedP95Ceiling(%s) = %s, want %s", p50, got, want)
		}
		if got := wantNoRaceLatencyBudgets.uncachedP95Ceiling(p50); got != 50*time.Millisecond {
			t.Errorf("no-race uncachedP95Ceiling(%s) = %s, want flat 50ms", p50, got)
		}
	}
}

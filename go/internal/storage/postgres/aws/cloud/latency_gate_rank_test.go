// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud_test

import (
	"slices"
	"testing"
	"time"
)

// TestScaledLatencyViolationsPinsMedianRank pins the median rank each limit
// reads, from both sides. With 12 fast and 13 slow samples, sorted[12] is the
// first slow sample, so the median limit fires; a lower rank would read a fast
// sample and pass a series whose majority is over budget.
func TestScaledLatencyViolationsPinsMedianRank(t *testing.T) {
	t.Parallel()
	slowMajority := repeatMS(12, 50, slices.Repeat([]float64{220}, 13)...)
	cases := []struct {
		name   string
		series latencySeries
		want   string
	}{
		{
			name:   "global uncached",
			series: latencySeries{Global: slowMajority, WAFUncached: repeatMS(25, 82), WAFCached: repeatMS(25, 3)},
			want:   "LoadGlobalExposureTargets p50=220ms exceeded 210ms median budget",
		},
		{
			name:   "WAF uncached",
			series: latencySeries{Global: repeatMS(25, 74), WAFUncached: slowMajority, WAFCached: repeatMS(25, 3)},
			want:   "LoadCloudflareWAFRulesets uncached p50=220ms exceeded 210ms median budget",
		},
		{
			name: "WAF cached",
			series: latencySeries{
				Global: repeatMS(25, 74), WAFUncached: repeatMS(25, 82),
				WAFCached: repeatMS(12, 3, slices.Repeat([]float64{9}, 13)...),
			},
			want: "LoadCloudflareWAFRulesets cached p50=9ms exceeded 8ms median budget",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := scaledLatencyViolations(tc.series, wantRaceLatencyBudgets)
			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("scaledLatencyViolations() = %q, want exactly [%q]", got, tc.want)
			}
		})
	}
	// The other direction: with 13 fast and 12 slow samples sorted[12] is
	// the last fast one, so each median passes. A higher rank would read a
	// slow sample and fail a series whose majority is within budget.
	fastMajority := latencySeries{
		Global:      repeatMS(13, 50, slices.Repeat([]float64{220}, 12)...),
		WAFUncached: repeatMS(13, 50, slices.Repeat([]float64{220}, 12)...),
		WAFCached:   repeatMS(13, 3, slices.Repeat([]float64{9}, 12)...),
	}
	if got := scaledLatencyViolations(fastMajority, wantRaceLatencyBudgets); len(got) != 0 {
		t.Fatalf("13 fast and 12 slow samples per series: violations = %q, want none", got)
	}
}

// TestScaledLatencyViolationsCachedCeilingReadsUncachedMedian pins the rank
// the cached p95 ceiling takes from the uncached WAF series. Its median is
// sorted[12] = 30ms, so the ceiling is clamp(15ms, 10ms, 25ms) = 15ms and a
// 12ms cached p95 passes. Reading a lower rank (14ms) would drop the ceiling
// to the 10ms floor and fail it; the second case shows that floor failing.
func TestScaledLatencyViolationsCachedCeilingReadsUncachedMedian(t *testing.T) {
	t.Parallel()
	cached := repeatMS(23, 3, 12, 12)
	pass := latencySeries{
		Global:      repeatMS(25, 74),
		WAFUncached: repeatMS(12, 14, slices.Repeat([]float64{30}, 13)...),
		WAFCached:   cached,
	}
	if got := scaledLatencyViolations(pass, wantRaceLatencyBudgets); len(got) != 0 {
		t.Fatalf("cached p95 12ms under a 15ms ceiling: violations = %q, want none", got)
	}
	floor := latencySeries{
		Global:      repeatMS(25, 74),
		WAFUncached: repeatMS(13, 14, slices.Repeat([]float64{30}, 12)...),
		WAFCached:   cached,
	}
	got := scaledLatencyViolations(floor, wantRaceLatencyBudgets)
	want := "LoadCloudflareWAFRulesets cached p95=12ms exceeded 10ms p95 ceiling (clamp(WAF uncached p50 14ms / 2, 10ms, 25ms))"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("cached p95 12ms under the 10ms floor: violations = %q, want exactly [%q]", got, want)
	}
}

// TestLatencySummaryRendersEachRankAndLimit pins the summary line an operator
// reads on a failing run: each series' p50, p80, and p95 (all different
// here) next to the limit applied to it.
func TestLatencySummaryRendersEachRankAndLimit(t *testing.T) {
	t.Parallel()
	steps := func(step float64) []time.Duration {
		values := make([]float64, 25)
		for i := range values {
			values[i] = float64(i+1) * step
		}
		return ms(values...)
	}
	series := latencySeries{Global: steps(10), WAFUncached: steps(4), WAFCached: steps(0.5)}
	want := "LoadGlobalExposureTargets p50=130ms p80=200ms p95=240ms (p95<430ms); " +
		"LoadCloudflareWAFRulesets uncached p50=52ms p80=80ms p95=96ms (p95<352ms); " +
		"LoadCloudflareWAFRulesets cached p50=6.5ms p80=10ms p95=12ms (p95<25ms) " +
		"(uncached limits p50<210ms p80<250ms; cached limit p50<8ms; SQL EXPLAIN budget <50ms)"
	if got := latencySummary(series, wantRaceLatencyBudgets); got != want {
		t.Fatalf("latencySummary() =\n%s\nwant\n%s", got, want)
	}
	series.WAFCached = nil
	wantEmpty := "LoadGlobalExposureTargets p50=130ms p80=200ms p95=240ms (p95<430ms); " +
		"LoadCloudflareWAFRulesets uncached p50=52ms p80=80ms p95=96ms (p95<352ms); " +
		"LoadCloudflareWAFRulesets cached no samples " +
		"(uncached limits p50<210ms p80<250ms; cached limit p50<8ms; SQL EXPLAIN budget <50ms)"
	if got := latencySummary(series, wantRaceLatencyBudgets); got != wantEmpty {
		t.Fatalf("latencySummary() with no cached samples =\n%s\nwant\n%s", got, wantEmpty)
	}
}

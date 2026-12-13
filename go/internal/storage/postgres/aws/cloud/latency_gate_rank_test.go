// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud_test

import (
	"slices"
	"strings"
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
		Global:      repeatMS(13, 200, slices.Repeat([]float64{220}, 12)...),
		WAFUncached: repeatMS(13, 200, slices.Repeat([]float64{220}, 12)...),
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
	want := "LoadGlobalExposureTargets p50=130ms p80=200ms p95=240ms (p95<180ms); " +
		"LoadCloudflareWAFRulesets uncached p50=52ms p80=80ms p95=96ms (p95<102ms); " +
		"LoadCloudflareWAFRulesets cached p50=6.5ms p80=10ms p95=12ms (p95<25ms) " +
		"(uncached limits p50<210ms p80<250ms; cached limit p50<8ms; SQL EXPLAIN budget <50ms)"
	if got := latencySummary(series, wantRaceLatencyBudgets); got != want {
		t.Fatalf("latencySummary() =\n%s\nwant\n%s", got, want)
	}
	series.WAFCached = nil
	wantEmpty := "LoadGlobalExposureTargets p50=130ms p80=200ms p95=240ms (p95<180ms); " +
		"LoadCloudflareWAFRulesets uncached p50=52ms p80=80ms p95=96ms (p95<102ms); " +
		"LoadCloudflareWAFRulesets cached no samples " +
		"(uncached limits p50<210ms p80<250ms; cached limit p50<8ms; SQL EXPLAIN budget <50ms)"
	if got := latencySummary(series, wantRaceLatencyBudgets); got != wantEmpty {
		t.Fatalf("latencySummary() with no cached samples =\n%s\nwant\n%s", got, wantEmpty)
	}
}

// TestScaledLatencyEmptyWAFUncachedSeries pins the empty-slice guard in
// medianOrZero. When WAFUncached is nil while Global and WAFCached are full,
// scaledLatencyViolations must report only the missing uncached series and
// still evaluate the cached p95 ceiling against a zero uncached median, and
// latencySummary must render without panicking.
func TestScaledLatencyEmptyWAFUncachedSeries(t *testing.T) {
	t.Parallel()
	series := quietSeries()
	series.WAFUncached = nil

	got := scaledLatencyViolations(series, wantRaceLatencyBudgets)
	want := []string{"LoadCloudflareWAFRulesets uncached: no latency samples recorded"}
	if !slices.Equal(got, want) {
		t.Fatalf("scaledLatencyViolations(nil WAFUncached) = %q, want %q", got, want)
	}

	wantSummary := "LoadGlobalExposureTargets p50=74ms p80=74ms p95=74ms (p95<124ms); " +
		"LoadCloudflareWAFRulesets uncached no samples; " +
		"LoadCloudflareWAFRulesets cached p50=3ms p80=3ms p95=3ms (p95<10ms) " +
		"(uncached limits p50<210ms p80<250ms; cached limit p50<8ms; SQL EXPLAIN budget <50ms)"
	if summary := latencySummary(series, wantRaceLatencyBudgets); summary != wantSummary {
		t.Fatalf("latencySummary(nil WAFUncached) =\n%s\nwant\n%s", summary, wantSummary)
	}
}

// TestLatencySampleLinesZeroMedianLogsNoStalls pins the median <= 0 guard in
// latencySampleLines. A series whose median is zero (13 samples at 0 and 12 at
// 5ms) must not emit LATENCY STALL OBSERVED lines.
func TestLatencySampleLinesZeroMedianLogsNoStalls(t *testing.T) {
	t.Parallel()
	series := quietSeries()
	series.WAFCached = repeatMS(13, 0, slices.Repeat([]float64{5}, 12)...)

	lines := latencySampleLines(series)
	if len(lines) != 3 {
		t.Fatalf("latencySampleLines(zero median) returned %d lines, want 3 sample lines and no stalls:\n%s",
			len(lines), strings.Join(lines, "\n"))
	}
	for _, line := range lines {
		if strings.Contains(line, "LATENCY STALL OBSERVED") {
			t.Fatalf("unexpected stall line for zero-median series: %s", line)
		}
	}
}

// TestLatencySampleLinesUnequalPairedSeriesLogsMissing pins the i >= len(other)
// guard in pairedWith. When Global has 25 samples with a stall at iteration 24
// and WAFUncached has only 24 samples, the stall line must report the paired
// sample as missing rather than panicking out of bounds.
func TestLatencySampleLinesUnequalPairedSeriesLogsMissing(t *testing.T) {
	t.Parallel()
	series := quietSeries()
	series.Global[24] = 200 * time.Millisecond
	series.WAFUncached = series.WAFUncached[:24]

	lines := latencySampleLines(series)
	if len(lines) != 4 {
		t.Fatalf("latencySampleLines(unequal paired series) returned %d lines, want 3 sample lines + 1 stall line:\n%s",
			len(lines), strings.Join(lines, "\n"))
	}
	want := `LATENCY STALL OBSERVED series="LoadGlobalExposureTargets" iter=24 value=200ms median=74ms paired=LoadCloudflareWAFRulesets uncached=missing`
	if lines[3] != want {
		t.Fatalf("stall line =\n%s\nwant\n%s", lines[3], want)
	}
}

// TestLatencySampleLinesPinsStallMedianRank pins the median rank behind the
// LATENCY STALL OBSERVED threshold. Sorted, the Global series is 12 samples at
// 40ms, sorted[12] = 50ms, 10 at 60ms, then 90ms and 100ms, so p50 differs
// from every neighbouring rank. Only the 100ms sample reaches twice the 50ms
// median; a lower rank (40ms) would also mark 90ms, and a higher rank (60ms)
// would mark nothing.
func TestLatencySampleLinesPinsStallMedianRank(t *testing.T) {
	t.Parallel()
	series := quietSeries()
	global := repeatMS(12, 40, slices.Repeat([]float64{60}, 10)...)
	global = append(global, ms(50, 90, 100)...)
	global[2], global[24] = global[24], global[2]
	series.Global = global

	lines := latencySampleLines(series)
	if len(lines) != 4 {
		t.Fatalf("latencySampleLines(spread Global) returned %d lines, want 3 sample lines + 1 stall line:\n%s",
			len(lines), strings.Join(lines, "\n"))
	}
	want := `LATENCY STALL OBSERVED series="LoadGlobalExposureTargets" iter=2 value=100ms median=50ms paired=LoadCloudflareWAFRulesets uncached=82ms`
	if lines[3] != want {
		t.Fatalf("stall line =\n%s\nwant\n%s", lines[3], want)
	}
}

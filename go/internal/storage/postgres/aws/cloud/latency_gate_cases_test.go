// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// wantRaceLatencyBudgets is the -race limit set the binding #12583 rulings
// set. The race-tagged TestScaledLatencyBudgets pins scaledLatencyBudgets to
// it, so the hermetic cases below exercise the limits CI applies.
var wantRaceLatencyBudgets = latencyBudgets{
	UncachedMedian:        210 * time.Millisecond,
	UncachedP80:           250 * time.Millisecond,
	UncachedP95OverMedian: 300 * time.Millisecond,
	UncachedP95Cap:        500 * time.Millisecond,
	CachedMedian:          8 * time.Millisecond,
	CachedP95Floor:        10 * time.Millisecond,
	CachedP95Cap:          25 * time.Millisecond,
}

// wantNoRaceLatencyBudgets keeps the pre-#12583 strict limits (uncached p95
// and cached p95 under 50ms and 10ms) for runs without -race. The uncached
// over-median allowance equals the cap, so the p95 ceiling is a flat 50ms.
var wantNoRaceLatencyBudgets = latencyBudgets{
	UncachedMedian:        50 * time.Millisecond,
	UncachedP80:           50 * time.Millisecond,
	UncachedP95OverMedian: 50 * time.Millisecond,
	UncachedP95Cap:        50 * time.Millisecond,
	CachedMedian:          8 * time.Millisecond,
	CachedP95Floor:        10 * time.Millisecond,
	CachedP95Cap:          10 * time.Millisecond,
}

// ms converts millisecond values into durations.
func ms(values ...float64) []time.Duration {
	out := make([]time.Duration, len(values))
	for i, v := range values {
		out[i] = time.Duration(v * float64(time.Millisecond))
	}
	return out
}

// repeatMS returns n samples of v milliseconds followed by extra.
func repeatMS(n int, v float64, extra ...float64) []time.Duration {
	out := make([]float64, 0, n+len(extra))
	for range n {
		out = append(out, v)
	}
	return ms(append(out, extra...)...)
}

// quietSeries is a quiet CI run: uncached medians near 80ms, cached near 3ms.
func quietSeries() latencySeries {
	return latencySeries{
		Global:      repeatMS(25, 74),
		WAFUncached: repeatMS(25, 82),
		WAFCached:   repeatMS(25, 3),
	}
}

func TestPercentileDurationRanksForTwentyFiveUnsortedSamples(t *testing.T) {
	t.Parallel()
	// Iteration order 1ms..25ms, reversed and interleaved, so a missing sort
	// returns the wrong value. Sorted, value k+1 sits at sorted[k].
	samples := make([]time.Duration, 0, 25)
	for i := 25; i >= 1; i -= 2 {
		samples = append(samples, time.Duration(i)*time.Millisecond)
	}
	for i := 2; i <= 24; i += 2 {
		samples = append(samples, time.Duration(i)*time.Millisecond)
	}
	for pct, wantIdx := range map[int]int{50: 12, 80: 19, 95: 23} {
		want := time.Duration(wantIdx+1) * time.Millisecond
		if got := percentileDuration(samples, pct); got != want {
			t.Errorf("percentileDuration(n=25, p%d) = %s, want sorted[%d] = %s", pct, got, wantIdx, want)
		}
	}
}

func TestScaledLatencyViolationsPassesObservedFailingRunShapes(t *testing.T) {
	t.Parallel()
	// The three postgres-scheduled jobs that failed the old p95 gate on #12583,
	// rebuilt from each job's logged p50/p95 per series (two slow samples where
	// p95 sat far above p50). These use the fewest slow samples consistent with
	// the logs. The logs recorded only p50 and p95, so they do not show how
	// many slow samples each run had; the worst-case rebuilds below fail p80.
	tests := map[string]latencySeries{
		"job 150269716611 WAF uncached p95 282.3ms": {
			Global:      repeatMS(23, 74.2, 87.0, 87.0),
			WAFUncached: repeatMS(23, 82.5, 282.3, 283.0),
			WAFCached:   repeatMS(25, 3.1),
		},
		"job 150120628012 global p95 278.5ms": {
			Global:      repeatMS(23, 74.4, 278.5, 279.0),
			WAFUncached: repeatMS(23, 82.6, 95.0, 95.0),
			WAFCached:   repeatMS(23, 3.7, 5.1, 5.1),
		},
		"job 150128480973 cached p95 10.93ms": {
			Global:      repeatMS(25, 113.0),
			WAFUncached: repeatMS(25, 123.8),
			WAFCached:   repeatMS(23, 4.5, 10.93, 11.0),
		},
	}
	for name, series := range tests {
		if got := scaledLatencyViolations(series, wantRaceLatencyBudgets); len(got) != 0 {
			t.Errorf("%s: flagged %v", name, got)
		}
	}
}

func TestScaledLatencyViolationsFailsWorstCaseRebuildsOfFailingRuns(t *testing.T) {
	t.Parallel()
	// The two uncached failing jobs rebuilt with the most slow samples their
	// logged p50/p95 allow: 13 samples at p50 and 12 at p95. Then sorted[19]
	// is the logged p95, so each run fails p80. Those runs pass the new gate
	// only if at most 5 of their 25 samples were at or above 250ms.
	tests := map[string]struct {
		series latencySeries
		want   string
	}{
		"job 150269716611 WAF uncached 13@82.5ms + 12@282.3ms": {
			latencySeries{
				Global:      repeatMS(23, 74.2, 87.0, 87.0),
				WAFUncached: repeatMS(13, 82.5, 282.3, 282.3, 282.3, 282.3, 282.3, 282.3, 282.3, 282.3, 282.3, 282.3, 282.3, 282.3),
				WAFCached:   repeatMS(25, 3.1),
			},
			fmt.Sprintf("LoadCloudflareWAFRulesets uncached p80=%s exceeded 250ms p80 budget", ms(282.3)[0]),
		},
		"job 150120628012 global 13@74.4ms + 12@278.5ms": {
			latencySeries{
				Global:      repeatMS(13, 74.4, 278.5, 278.5, 278.5, 278.5, 278.5, 278.5, 278.5, 278.5, 278.5, 278.5, 278.5, 278.5),
				WAFUncached: repeatMS(23, 82.6, 95.0, 95.0),
				WAFCached:   repeatMS(23, 3.7, 5.1, 5.1),
			},
			fmt.Sprintf("LoadGlobalExposureTargets p80=%s exceeded 250ms p80 budget", ms(278.5)[0]),
		},
	}
	for name, tc := range tests {
		got := scaledLatencyViolations(tc.series, wantRaceLatencyBudgets)
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: violations = %q, want exactly %q", name, got, tc.want)
		}
	}
}

func TestScaledLatencyViolationsAcceptedProvisionalShape(t *testing.T) {
	t.Parallel()
	checkRaceAcceptedShape(t, wantRaceLatencyBudgets)
}

// checkRaceAcceptedShape pins the shape ruling RE:12583-arb3 accepted on
// #12583. Because the p95 ceiling rises with the series median, 20 samples
// at 200ms and 5 at 499ms pass the race limits, although main failed that
// series on p95 < 250ms. A later tightening must flip the passing case on
// purpose. One more slow sample fails p80, and 1ms more on the 5 slow
// samples fails p95.
func checkRaceAcceptedShape(t *testing.T, budgets latencyBudgets) {
	t.Helper()
	accepted := quietSeries()
	accepted.Global = repeatMS(20, 200, 499, 499, 499, 499, 499)
	if got := scaledLatencyViolations(accepted, budgets); len(got) != 0 {
		t.Errorf("arb3 accepted shape 20@200ms + 5@499ms: flagged %q", got)
	}
	tests := map[string]struct {
		global []time.Duration
		want   string
	}{
		"20@200ms + 5@500ms": {
			repeatMS(20, 200, 500, 500, 500, 500, 500),
			"LoadGlobalExposureTargets p95=500ms exceeded 500ms p95 ceiling (min(series p50 200ms + 300ms, 500ms))",
		},
		"19@200ms + 6@499ms": {
			repeatMS(19, 200, 499, 499, 499, 499, 499, 499),
			"LoadGlobalExposureTargets p80=499ms exceeded 250ms p80 budget",
		},
	}
	for name, tc := range tests {
		series := quietSeries()
		series.Global = tc.global
		got := scaledLatencyViolations(series, budgets)
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: violations = %q, want exactly %q", name, got, tc.want)
		}
	}
}

func TestScaledLatencyViolationsFailsRegressionShapes(t *testing.T) {
	t.Parallel()
	checkRaceRegressionShapes(t, wantRaceLatencyBudgets)
}

// checkRaceRegressionShapes asserts that each regression shape breaks
// exactly one race limit. TestScaledLatencyViolationsFailsRegressionShapes
// runs it on wantRaceLatencyBudgets. The race-tagged
// TestScaledLatencyBudgetsJudgeRaceShapes runs it on scaledLatencyBudgets(),
// so a changed race constant fails on behavior, not only on the struct pin.
func checkRaceRegressionShapes(t *testing.T, budgets latencyBudgets) {
	t.Helper()
	tests := map[string]struct {
		mutate func(*latencySeries)
		want   string
	}{
		"uniform uncached 210ms": {
			func(s *latencySeries) { s.WAFUncached = repeatMS(25, 210) },
			"LoadCloudflareWAFRulesets uncached p50=210ms exceeded 210ms median budget",
		},
		"six uncached samples at 250ms": {
			func(s *latencySeries) { s.Global = repeatMS(19, 74, 250, 250, 250, 250, 250, 250) },
			"LoadGlobalExposureTargets p80=250ms exceeded 250ms p80 budget",
		},
		"two uncached samples at series p50 + 300ms": {
			func(s *latencySeries) { s.WAFUncached = repeatMS(23, 82, 382, 382) },
			"LoadCloudflareWAFRulesets uncached p95=382ms exceeded 382ms p95 ceiling (min(series p50 82ms + 300ms, 500ms))",
		},
		"two uncached samples at series p50 + 300ms with p80 far above p50": {
			// sorted[12] = 82ms and sorted[19] = 200ms, so a ceiling keyed on
			// p80 instead of p50 would pass this run.
			func(s *latencySeries) {
				s.WAFUncached = repeatMS(13, 82, 200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 382, 382)
			},
			"LoadCloudflareWAFRulesets uncached p95=382ms exceeded 382ms p95 ceiling (min(series p50 82ms + 300ms, 500ms))",
		},
		"five uncached samples at series p50 + 400ms": {
			func(s *latencySeries) { s.Global = repeatMS(20, 74, 474, 474, 474, 474, 474) },
			"LoadGlobalExposureTargets p95=474ms exceeded 374ms p95 ceiling",
		},
		"two uncached samples at 500ms with series p50 200ms": {
			func(s *latencySeries) { s.Global = repeatMS(23, 200, 500, 500) },
			"LoadGlobalExposureTargets p95=500ms exceeded 500ms p95 ceiling (min(series p50 200ms + 300ms, 500ms))",
		},
		"cached median 8ms": {
			func(s *latencySeries) { s.WAFCached = repeatMS(25, 8) },
			"LoadCloudflareWAFRulesets cached p50=8ms exceeded 8ms median budget",
		},
		"two cached samples at half the uncached WAF median": {
			func(s *latencySeries) {
				s.WAFUncached = repeatMS(25, 40)
				s.WAFCached = repeatMS(23, 3, 20, 20)
			},
			"LoadCloudflareWAFRulesets cached p95=20ms exceeded 20ms p95 ceiling",
		},
		"two cached samples at half the uncached WAF median with WAF p80 far above p50": {
			// WAF uncached sorted[12] = 40ms and sorted[19] = 100ms, so a cached
			// ceiling keyed on the WAF p80 (25ms) instead of its p50 (20ms)
			// would pass this run.
			func(s *latencySeries) {
				s.WAFUncached = repeatMS(13, 40, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100)
				s.WAFCached = repeatMS(23, 3, 20, 20)
			},
			"LoadCloudflareWAFRulesets cached p95=20ms exceeded 20ms p95 ceiling",
		},
		"two cached samples at the 10ms floor": {
			func(s *latencySeries) {
				s.WAFUncached = repeatMS(25, 15)
				s.WAFCached = repeatMS(23, 3, 10, 10)
			},
			"LoadCloudflareWAFRulesets cached p95=10ms exceeded 10ms p95 ceiling",
		},
		"two cached samples at the 25ms cap": {
			func(s *latencySeries) { s.WAFCached = repeatMS(23, 3, 25, 25) },
			"LoadCloudflareWAFRulesets cached p95=25ms exceeded 25ms p95 ceiling",
		},
	}
	for name, tc := range tests {
		series := quietSeries()
		tc.mutate(&series)
		got := scaledLatencyViolations(series, budgets)
		if len(got) != 1 || !strings.HasPrefix(got[0], tc.want) {
			t.Errorf("%s: violations = %q, want exactly one starting %q", name, got, tc.want)
		}
	}
}

func TestScaledLatencyViolationsLabelsTheBrokenSeries(t *testing.T) {
	t.Parallel()
	// Each series breaks a different limit, so a label swap or a series wired
	// to the wrong slot fails here.
	series := latencySeries{
		Global:      repeatMS(25, 300),
		WAFUncached: repeatMS(19, 82, 260, 260, 260, 260, 260, 260),
		WAFCached:   repeatMS(25, 9),
	}
	got := scaledLatencyViolations(series, wantRaceLatencyBudgets)
	want := []string{
		"LoadGlobalExposureTargets p50=300ms exceeded 210ms median budget",
		"LoadGlobalExposureTargets p80=300ms exceeded 250ms p80 budget",
		"LoadCloudflareWAFRulesets uncached p80=260ms exceeded 250ms p80 budget",
		"LoadCloudflareWAFRulesets cached p50=9ms exceeded 8ms median budget",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("violations =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestScaledLatencyViolationsBoundariesAndEmptySeries(t *testing.T) {
	t.Parallel()
	// Just under every limit: uniform 209.999ms global; WAF with six samples
	// at the p80 rank or above (sorted[19..24]) just under 250ms, two of them
	// (sorted[23..24]) just under the 82ms median + 300ms; cached with two
	// samples at 24.9ms, under the 25ms cap.
	under := quietSeries()
	under.Global = repeatMS(25, 209.999)
	under.WAFUncached = repeatMS(19, 82, 249.999, 249.999, 249.999, 249.999, 381.999, 381.999)
	under.WAFCached = repeatMS(23, 7.999, 24.9, 24.9)
	if got := scaledLatencyViolations(under, wantRaceLatencyBudgets); len(got) != 0 {
		t.Fatalf("values just under every limit flagged: %q", got)
	}
	// Five samples at the series median + 299ms sit at sorted[20..24], so p80
	// and p95 hold; a sixth moves sorted[19] and fails p80 only.
	five := quietSeries()
	five.WAFUncached = repeatMS(20, 82, 381, 381, 381, 381, 381)
	if got := scaledLatencyViolations(five, wantRaceLatencyBudgets); len(got) != 0 {
		t.Fatalf("five samples at p50 + 299ms flagged: %q", got)
	}
	five.WAFUncached[0] = 381 * time.Millisecond
	if got := scaledLatencyViolations(five, wantRaceLatencyBudgets); len(got) != 1 ||
		!strings.HasPrefix(got[0], "LoadCloudflareWAFRulesets uncached p80=381ms exceeded 250ms") {
		t.Fatalf("six slow samples: violations = %q, want only the p80 breach", got)
	}
	// One sample of any size passes: it sits at sorted[24], above p95. With
	// four more at the median + 299ms, five samples sit past the p80 limit.
	one := quietSeries()
	one.Global = repeatMS(24, 74, 60000)
	one.WAFUncached = repeatMS(20, 82, 381, 381, 381, 381, 60000)
	one.WAFCached = repeatMS(24, 3, 60000)
	if got := scaledLatencyViolations(one, wantRaceLatencyBudgets); len(got) != 0 {
		t.Fatalf("one sample of any size flagged: %q", got)
	}
	// With the series median at 200ms or more the p95 ceiling caps at 500ms.
	capped := quietSeries()
	capped.Global = repeatMS(23, 200, 499.999, 499.999)
	if got := scaledLatencyViolations(capped, wantRaceLatencyBudgets); len(got) != 0 {
		t.Fatalf("p50 200ms with two samples at 499.999ms flagged: %q", got)
	}
	empty := scaledLatencyViolations(latencySeries{}, wantRaceLatencyBudgets)
	if len(empty) != 3 {
		t.Fatalf("empty series: violations = %q, want one per series", empty)
	}
}

func TestUncachedP95CeilingTracksSeriesMedianUpToCap(t *testing.T) {
	t.Parallel()
	for p50, want := range map[time.Duration]time.Duration{
		0:                       300 * time.Millisecond,
		82 * time.Millisecond:   382 * time.Millisecond,
		199 * time.Millisecond:  499 * time.Millisecond,
		200 * time.Millisecond:  500 * time.Millisecond,
		210 * time.Millisecond:  500 * time.Millisecond,
		2000 * time.Millisecond: 500 * time.Millisecond,
	} {
		if got := wantRaceLatencyBudgets.uncachedP95Ceiling(p50); got != want {
			t.Errorf("race uncachedP95Ceiling(%s) = %s, want %s", p50, got, want)
		}
		if got := wantNoRaceLatencyBudgets.uncachedP95Ceiling(p50); got != 50*time.Millisecond {
			t.Errorf("no-race uncachedP95Ceiling(%s) = %s, want flat 50ms", p50, got)
		}
	}
}

func TestCachedP95CeilingClamps(t *testing.T) {
	t.Parallel()
	b := wantRaceLatencyBudgets
	for uncached, want := range map[time.Duration]time.Duration{
		0:                       10 * time.Millisecond,
		15 * time.Millisecond:   10 * time.Millisecond,
		40 * time.Millisecond:   20 * time.Millisecond,
		50 * time.Millisecond:   25 * time.Millisecond,
		82 * time.Millisecond:   25 * time.Millisecond,
		200 * time.Millisecond:  25 * time.Millisecond,
		2000 * time.Millisecond: 25 * time.Millisecond,
	} {
		if got := b.cachedP95Ceiling(uncached); got != want {
			t.Errorf("race cachedP95Ceiling(%s) = %s, want %s", uncached, got, want)
		}
		if got := wantNoRaceLatencyBudgets.cachedP95Ceiling(uncached); got != 10*time.Millisecond {
			t.Errorf("no-race cachedP95Ceiling(%s) = %s, want 10ms", uncached, got)
		}
	}
}

func TestScaledLatencyViolationsNoRaceKeepsStrictLimits(t *testing.T) {
	t.Parallel()
	checkNoRaceStrictShapes(t, wantNoRaceLatencyBudgets)
}

// checkNoRaceStrictShapes asserts the exact violations each shape gets
// under the no-race limits. TestScaledLatencyViolationsNoRaceKeepsStrictLimits
// runs it on wantNoRaceLatencyBudgets. The no-race-tagged
// TestScaledLatencyBudgetsJudgeNoRaceShapes runs it on scaledLatencyBudgets(),
// so a changed no-race constant fails on behavior, not only on the struct pin.
func checkNoRaceStrictShapes(t *testing.T, budgets latencyBudgets) {
	t.Helper()
	tests := map[string]struct {
		mutate func(*latencySeries)
		want   []string
	}{
		// The stalls fill sorted[20..24], so only p95 breaks the 50ms limit.
		"60ms stall on every fifth call": {
			func(s *latencySeries) { s.Global = repeatMS(20, 20, 60, 60, 60, 60, 60) },
			[]string{"LoadGlobalExposureTargets p95=60ms exceeded 50ms p95 ceiling"},
		},
		"uniform uncached 50ms": {
			func(s *latencySeries) { s.Global = repeatMS(25, 50) },
			[]string{
				"LoadGlobalExposureTargets p50=50ms exceeded 50ms median budget",
				"LoadGlobalExposureTargets p80=50ms exceeded 50ms p80 budget",
				"LoadGlobalExposureTargets p95=50ms exceeded 50ms p95 ceiling",
			},
		},
		"cached median 8ms": {
			func(s *latencySeries) { s.WAFCached = repeatMS(25, 8) },
			[]string{"LoadCloudflareWAFRulesets cached p50=8ms exceeded 8ms median budget"},
		},
		// WAF uncached p50 40ms puts WAF p50 / 2 above the 10ms cap.
		"two cached samples at 10ms over the cap": {
			func(s *latencySeries) { s.WAFCached = repeatMS(23, 1, 10, 10) },
			[]string{"LoadCloudflareWAFRulesets cached p95=10ms exceeded 10ms p95 ceiling"},
		},
		// WAF uncached p50 15ms puts WAF p50 / 2 below the 10ms floor.
		"two cached samples at 10ms on the floor": {
			func(s *latencySeries) {
				s.WAFUncached = repeatMS(25, 15)
				s.WAFCached = repeatMS(23, 1, 10, 10)
			},
			[]string{"LoadCloudflareWAFRulesets cached p95=10ms exceeded 10ms p95 ceiling"},
		},
	}
	for name, tc := range tests {
		series := latencySeries{
			Global:      repeatMS(25, 20),
			WAFUncached: repeatMS(25, 40),
			WAFCached:   repeatMS(25, 1),
		}
		tc.mutate(&series)
		got := scaledLatencyViolations(series, budgets)
		ok := len(got) == len(tc.want)
		for i := 0; ok && i < len(got); i++ {
			ok = strings.HasPrefix(got[i], tc.want[i])
		}
		if !ok {
			t.Errorf("%s: violations = %q, want one per prefix %q", name, got, tc.want)
		}
	}
}

func TestLatencySampleLinesLogsEverySampleAndStalls(t *testing.T) {
	t.Parallel()
	series := quietSeries()
	series.Global[3] = 148 * time.Millisecond // exactly 2x the 74ms median
	series.Global[4] = 147 * time.Millisecond // just under 2x
	series.WAFUncached[17] = 282 * time.Millisecond
	series.WAFCached[0] = 7 * time.Millisecond
	lines := latencySampleLines(series)
	if len(lines) != 6 {
		t.Fatalf("lines = %d, want 3 sample lines + 3 stall lines:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if !strings.HasPrefix(lines[0], `LATENCY SAMPLES series="LoadGlobalExposureTargets" n=25 iteration_order_ms=[74.000 74.000 74.000 148.000 147.000 74.000`) {
		t.Errorf("global sample line out of iteration order: %s", lines[0])
	}
	want := []string{
		`LATENCY STALL OBSERVED series="LoadGlobalExposureTargets" iter=3 value=148ms median=74ms paired=LoadCloudflareWAFRulesets uncached=82ms`,
		`LATENCY STALL OBSERVED series="LoadCloudflareWAFRulesets uncached" iter=17 value=282ms median=82ms paired=LoadGlobalExposureTargets=74ms`,
		`LATENCY STALL OBSERVED series="LoadCloudflareWAFRulesets cached" iter=0 value=7ms median=3ms paired=none (cached loop calls one loader)`,
	}
	if got := strings.Join(lines[3:], "\n"); got != strings.Join(want, "\n") {
		t.Errorf("stall lines =\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
	if got := latencySampleLines(quietSeries()); len(got) != 3 {
		t.Errorf("quiet run: lines = %q, want 3 sample lines and no stall marker", got)
	}
}

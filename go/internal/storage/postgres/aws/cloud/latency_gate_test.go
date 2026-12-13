// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud_test

import (
	"fmt"
	"strings"
	"time"
)

// Series labels used in every latency log line and violation message.
const (
	globalSeriesLabel      = "LoadGlobalExposureTargets"
	wafUncachedSeriesLabel = "LoadCloudflareWAFRulesets uncached"
	wafCachedSeriesLabel   = "LoadCloudflareWAFRulesets cached"
)

// latencySeries holds the repeated-call samples the scaled latency proof
// takes, each in iteration order. Global[i] and WAFUncached[i] come from the
// same loop iteration, so they are paired in time. WAFCached comes from a
// later loop that calls only the cached loader.
type latencySeries struct {
	Global      []time.Duration
	WAFUncached []time.Duration
	WAFCached   []time.Duration
}

// latencyBudgets holds the strict-less-than limits the scaled latency proof
// applies. Percentile ranks follow percentileDuration: for 25 samples p50 is
// sorted[12], p80 is sorted[19], and p95 is sorted[23].
//
// Each uncached series' p95 ceiling scales with that series' own median:
// min(series p50 + UncachedP95OverMedian, UncachedP95Cap). The cached p95
// ceiling scales with the same run's uncached WAF median:
// clamp(WAF uncached p50 / 2, CachedP95Floor, CachedP95Cap).
type latencyBudgets struct {
	UncachedMedian        time.Duration
	UncachedP80           time.Duration
	UncachedP95OverMedian time.Duration
	UncachedP95Cap        time.Duration
	CachedMedian          time.Duration
	CachedP95Floor        time.Duration
	CachedP95Cap          time.Duration
}

// uncachedP95Ceiling returns the p95 limit for an uncached series whose own
// median is seriesP50.
func (b latencyBudgets) uncachedP95Ceiling(seriesP50 time.Duration) time.Duration {
	return min(seriesP50+b.UncachedP95OverMedian, b.UncachedP95Cap)
}

// cachedP95Ceiling returns the cached p95 limit for a run whose uncached WAF
// median is uncachedP50.
func (b latencyBudgets) cachedP95Ceiling(uncachedP50 time.Duration) time.Duration {
	return min(max(uncachedP50/2, b.CachedP95Floor), b.CachedP95Cap)
}

// scaledLatencyViolations judges the three scaled latency series against
// budgets and returns one labelled message per broken limit, in series order.
//
// The median limit catches a change that slows most calls. For each uncached
// series, the p80 limit fails a run with more than five samples at or above
// it, and the p95 limit fails a run with more than one sample at or above
// min(that series' p50 + UncachedP95OverMedian, UncachedP95Cap). So a series
// passes with up to five samples at or above the p80 limit when at most one of
// them reaches the p95 ceiling; that one may be any size, because the slowest
// sample has no limit of its own. The failing CI runs on #12583 had at least
// two uncached samples about 200ms slower than the rest, a TCP zero-window
// stall in the test transport (RE:12583-arb4).
//
// The cached p95 limit likewise tolerates one cached sample of any size; the
// rest must stay below the cached p95 ceiling.
//
// An empty series is a violation, so a broken loop cannot pass vacuously.
func scaledLatencyViolations(series latencySeries, budgets latencyBudgets) []string {
	var out []string
	uncached := []struct {
		label   string
		samples []time.Duration
	}{
		{globalSeriesLabel, series.Global},
		{wafUncachedSeriesLabel, series.WAFUncached},
	}
	for _, s := range uncached {
		if len(s.samples) == 0 {
			out = append(out, s.label+": no latency samples recorded")
			continue
		}
		p50 := percentileDuration(s.samples, 50)
		out = appendLimit(out, s.label, "p50", p50, budgets.UncachedMedian, "median budget")
		out = appendLimit(out, s.label, "p80", percentileDuration(s.samples, 80), budgets.UncachedP80, "p80 budget")
		out = appendLimit(out, s.label, "p95", percentileDuration(s.samples, 95), budgets.uncachedP95Ceiling(p50),
			fmt.Sprintf("p95 ceiling (min(series p50 %s + %s, %s))", p50, budgets.UncachedP95OverMedian, budgets.UncachedP95Cap))
	}
	if len(series.WAFCached) == 0 {
		return append(out, wafCachedSeriesLabel+": no latency samples recorded")
	}
	out = appendLimit(out, wafCachedSeriesLabel, "p50", percentileDuration(series.WAFCached, 50), budgets.CachedMedian, "median budget")
	uncachedP50 := medianOrZero(series.WAFUncached)
	out = appendLimit(out, wafCachedSeriesLabel, "p95", percentileDuration(series.WAFCached, 95), budgets.cachedP95Ceiling(uncachedP50),
		fmt.Sprintf("p95 ceiling (clamp(WAF uncached p50 %s / 2, %s, %s))", uncachedP50, budgets.CachedP95Floor, budgets.CachedP95Cap))
	return out
}

func appendLimit(out []string, label, rank string, got, limit time.Duration, what string) []string {
	if got < limit {
		return out
	}
	return append(out, fmt.Sprintf("%s %s=%s exceeded %s %s", label, rank, got, limit, what))
}

func medianOrZero(samples []time.Duration) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	return percentileDuration(samples, 50)
}

// latencySampleLines renders every sample of every series in iteration order,
// one line per series, followed by one LATENCY STALL OBSERVED line for each
// sample at or above twice its series median. The proof logs these lines on
// pass and on fail, so a CI log keeps the per-call evidence for a slow run.
func latencySampleLines(series latencySeries) []string {
	pairedWith := func(label string, other []time.Duration) func(int) string {
		return func(i int) string {
			if i >= len(other) {
				return label + "=missing"
			}
			return fmt.Sprintf("%s=%s", label, other[i])
		}
	}
	entries := []struct {
		label   string
		samples []time.Duration
		paired  func(int) string
	}{
		{globalSeriesLabel, series.Global, pairedWith(wafUncachedSeriesLabel, series.WAFUncached)},
		{wafUncachedSeriesLabel, series.WAFUncached, pairedWith(globalSeriesLabel, series.Global)},
		{wafCachedSeriesLabel, series.WAFCached, func(int) string { return "none (cached loop calls one loader)" }},
	}
	var lines, stalls []string
	for _, e := range entries {
		values := make([]string, len(e.samples))
		for i, d := range e.samples {
			values[i] = fmt.Sprintf("%.3f", float64(d)/float64(time.Millisecond))
		}
		lines = append(lines, fmt.Sprintf("LATENCY SAMPLES series=%q n=%d iteration_order_ms=[%s]",
			e.label, len(e.samples), strings.Join(values, " ")))
		median := medianOrZero(e.samples)
		if median <= 0 {
			continue
		}
		for i, d := range e.samples {
			if d >= 2*median {
				stalls = append(stalls, fmt.Sprintf("LATENCY STALL OBSERVED series=%q iter=%d value=%s median=%s paired=%s",
					e.label, i, d, median, e.paired(i)))
			}
		}
	}
	return append(lines, stalls...)
}

// latencySummary renders the p50/p80/p95 of each series next to the limits
// applied to it.
func latencySummary(series latencySeries, budgets latencyBudgets) string {
	ranks := func(label string, s []time.Duration, p95Limit func(time.Duration) time.Duration) string {
		if len(s) == 0 {
			return label + " no samples"
		}
		p50 := percentileDuration(s, 50)
		return fmt.Sprintf("%s p50=%s p80=%s p95=%s (p95<%s)", label,
			p50, percentileDuration(s, 80), percentileDuration(s, 95), p95Limit(p50))
	}
	cachedLimit := func(time.Duration) time.Duration {
		return budgets.cachedP95Ceiling(medianOrZero(series.WAFUncached))
	}
	return fmt.Sprintf("%s; %s; %s (uncached limits p50<%s p80<%s; cached limit p50<%s; SQL EXPLAIN budget <50ms)",
		ranks(globalSeriesLabel, series.Global, budgets.uncachedP95Ceiling),
		ranks(wafUncachedSeriesLabel, series.WAFUncached, budgets.uncachedP95Ceiling),
		ranks(wafCachedSeriesLabel, series.WAFCached, cachedLimit),
		budgets.UncachedMedian, budgets.UncachedP80, budgets.CachedMedian)
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"testing"
	"time"
)

// TestEnrichmentLatencyBudgetForSource11466 pins the arbiter-approved
// per-source budgets for eshu-hq/eshu#11466: first_epss carries a
// provisional ingestion-anchored ceiling per score_date bucket, while
// cisa_kev is observe-only with no numeric budget, so a zero duration
// must never read as a budget or a pass.
func TestEnrichmentLatencyBudgetForSource11466(t *testing.T) {
	t.Parallel()

	t.Run("first_epss is provisional with p50 and p95 ceilings", func(t *testing.T) {
		t.Parallel()
		budget := EnrichmentLatencyBudgetForSource(EnrichmentSourceFirstEPSS)
		if budget.Source != EnrichmentSourceFirstEPSS {
			t.Fatalf("budget source = %q, want %q", budget.Source, EnrichmentSourceFirstEPSS)
		}
		if budget.Tier != EnrichmentLatencyTierProvisional {
			t.Fatalf("budget tier = %q, want provisional", budget.Tier)
		}
		if budget.P50Max != 24*time.Hour {
			t.Fatalf("p50 max = %v, want 24h", budget.P50Max)
		}
		if budget.P95Max != 48*time.Hour {
			t.Fatalf("p95 max = %v, want 48h", budget.P95Max)
		}
		if budget.ReRatifyAfterScoreDateCycles != 7 {
			t.Fatalf("re-ratify cycles = %d, want 7", budget.ReRatifyAfterScoreDateCycles)
		}
	})

	t.Run("cisa_kev is observe-only with no numeric budget", func(t *testing.T) {
		t.Parallel()
		budget := EnrichmentLatencyBudgetForSource(EnrichmentSourceCISAKEV)
		if budget.Tier != EnrichmentLatencyTierObserveOnly {
			t.Fatalf("budget tier = %q, want observe-only", budget.Tier)
		}
		if budget.P50Max != 0 || budget.P95Max != 0 {
			t.Fatalf("KEV budget maxima = %v/%v, want zero (no budget)", budget.P50Max, budget.P95Max)
		}
	})

	t.Run("unknown sources fail closed to observe-only", func(t *testing.T) {
		t.Parallel()
		for _, source := range []string{"osv", "", "github_advisory"} {
			budget := EnrichmentLatencyBudgetForSource(source)
			if budget.Tier != EnrichmentLatencyTierObserveOnly {
				t.Fatalf("source %q tier = %q, want observe-only fail-closed", source, budget.Tier)
			}
			if budget.P50Max != 0 || budget.P95Max != 0 {
				t.Fatalf("source %q maxima = %v/%v, want zero (no budget)", source, budget.P50Max, budget.P95Max)
			}
		}
	})

	t.Run("cohort sufficiency constants and steady-state T0", func(t *testing.T) {
		t.Parallel()
		if EnrichmentLatencyMinSamples != 100 {
			t.Fatalf("min samples = %d, want 100", EnrichmentLatencyMinSamples)
		}
		if EnrichmentLatencyMinGenerations != 2 {
			t.Fatalf("min generations = %d, want 2", EnrichmentLatencyMinGenerations)
		}
		wantT0 := time.Date(2026, time.November, 26, 14, 14, 40, 0, time.UTC)
		if !EnrichmentLatencySteadyStateT0.Equal(wantT0) {
			t.Fatalf("steady-state T0 = %v, want %v", EnrichmentLatencySteadyStateT0, wantT0)
		}
	})
}

// TestEvaluateEnrichmentLatencyBucket11466 pins the bucket verdict order:
// tier first, then the cohort sufficiency guard, then the p50/p95
// ceilings. Observe-only always wins over the numeric comparison, so a
// zero duration on an observe-only source never reads as passing a zero
// budget.
func TestEvaluateEnrichmentLatencyBucket11466(t *testing.T) {
	t.Parallel()

	sufficient := EnrichmentLatencyBucketStats{
		Bucket:      "first_epss:2026-05-17",
		Samples:     EnrichmentLatencyMinSamples,
		Generations: EnrichmentLatencyMinGenerations,
		P50:         24 * time.Hour,
		P95:         48 * time.Hour,
	}

	t.Run("epss at the ceilings passes", func(t *testing.T) {
		t.Parallel()
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource(EnrichmentSourceFirstEPSS), sufficient)
		if verdict.Verdict != EnrichmentLatencyVerdictPass {
			t.Fatalf("verdict = %+v, want pass", verdict)
		}
		if verdict.Tier != EnrichmentLatencyTierProvisional {
			t.Fatalf("verdict tier = %q, want provisional", verdict.Tier)
		}
	})

	t.Run("epss p50 over the ceiling breaches", func(t *testing.T) {
		t.Parallel()
		stats := sufficient
		stats.P50 = 24*time.Hour + time.Second
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource(EnrichmentSourceFirstEPSS), stats)
		if verdict.Verdict != EnrichmentLatencyVerdictBreach {
			t.Fatalf("verdict = %+v, want breach", verdict)
		}
	})

	t.Run("epss p95 over the ceiling breaches", func(t *testing.T) {
		t.Parallel()
		stats := sufficient
		stats.P50 = time.Hour
		stats.P95 = 48*time.Hour + time.Second
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource(EnrichmentSourceFirstEPSS), stats)
		if verdict.Verdict != EnrichmentLatencyVerdictBreach {
			t.Fatalf("verdict = %+v, want breach", verdict)
		}
	})

	t.Run("epss p99 and max are report-only", func(t *testing.T) {
		t.Parallel()
		stats := sufficient
		stats.P50 = time.Hour
		stats.P95 = 2 * time.Hour
		stats.P99 = 30 * 24 * time.Hour
		stats.Max = 90 * 24 * time.Hour
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource(EnrichmentSourceFirstEPSS), stats)
		if verdict.Verdict != EnrichmentLatencyVerdictPass {
			t.Fatalf("verdict = %+v, want pass (p99/max report-only)", verdict)
		}
	})

	t.Run("too few samples is an insufficient cohort", func(t *testing.T) {
		t.Parallel()
		stats := sufficient
		stats.Samples = EnrichmentLatencyMinSamples - 1
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource(EnrichmentSourceFirstEPSS), stats)
		if verdict.Verdict != EnrichmentLatencyVerdictInsufficientCohort {
			t.Fatalf("verdict = %+v, want insufficient_cohort", verdict)
		}
	})

	t.Run("too few generations is an insufficient cohort", func(t *testing.T) {
		t.Parallel()
		stats := sufficient
		stats.Generations = EnrichmentLatencyMinGenerations - 1
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource(EnrichmentSourceFirstEPSS), stats)
		if verdict.Verdict != EnrichmentLatencyVerdictInsufficientCohort {
			t.Fatalf("verdict = %+v, want insufficient_cohort", verdict)
		}
	})

	t.Run("insufficient cohort wins over a breaching EPSS bucket", func(t *testing.T) {
		t.Parallel()
		stats := sufficient
		stats.Samples = 1
		stats.P50 = 100 * time.Hour
		stats.P95 = 100 * time.Hour
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource(EnrichmentSourceFirstEPSS), stats)
		if verdict.Verdict != EnrichmentLatencyVerdictInsufficientCohort {
			t.Fatalf("verdict = %+v, want insufficient_cohort before breach", verdict)
		}
	})

	t.Run("KEV zero durations never read as a passing budget", func(t *testing.T) {
		t.Parallel()
		stats := EnrichmentLatencyBucketStats{
			Bucket:      "cisa_kev:true",
			Samples:     EnrichmentLatencyMinSamples,
			Generations: EnrichmentLatencyMinGenerations,
			P50:         0,
			P95:         0,
		}
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource(EnrichmentSourceCISAKEV), stats)
		if verdict.Verdict != EnrichmentLatencyVerdictObserveOnly {
			t.Fatalf("verdict = %+v, want observe_only", verdict)
		}
	})

	t.Run("KEV observe-only wins over insufficient cohort and breach", func(t *testing.T) {
		t.Parallel()
		thinBig := EnrichmentLatencyBucketStats{
			Bucket:      "cisa_kev:true",
			Samples:     1,
			Generations: 1,
			P50:         500 * time.Hour,
			P95:         500 * time.Hour,
		}
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource(EnrichmentSourceCISAKEV), thinBig)
		if verdict.Verdict != EnrichmentLatencyVerdictObserveOnly {
			t.Fatalf("verdict = %+v, want observe_only", verdict)
		}
	})

	t.Run("unknown source never returns a pass verdict", func(t *testing.T) {
		t.Parallel()
		stats := sufficient
		stats.Bucket = "osv:2026-05-17"
		stats.P50 = 0
		stats.P95 = 0
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource("osv"), stats)
		if verdict.Verdict != EnrichmentLatencyVerdictObserveOnly {
			t.Fatalf("verdict = %+v, want observe_only fail-closed", verdict)
		}
	})

	t.Run("verdict echoes the bucket stats and budget", func(t *testing.T) {
		t.Parallel()
		verdict := EvaluateEnrichmentLatencyBucket(EnrichmentLatencyBudgetForSource(EnrichmentSourceFirstEPSS), sufficient)
		if verdict.Stats.Bucket != sufficient.Bucket {
			t.Fatalf("verdict bucket = %q, want %q", verdict.Stats.Bucket, sufficient.Bucket)
		}
		if verdict.Budget.P50Max != 24*time.Hour || verdict.Budget.P95Max != 48*time.Hour {
			t.Fatalf("verdict budget = %+v, want 24h/48h ceilings", verdict.Budget)
		}
	})

	t.Run("hand-constructed provisional budget with non-positive ceiling fails closed to observe_only", func(t *testing.T) {
		t.Parallel()
		zeroLag := EnrichmentLatencyBucketStats{
			Bucket:      "first_epss:2026-12-22",
			Samples:     EnrichmentLatencyMinSamples,
			Generations: EnrichmentLatencyMinGenerations,
			P50:         0,
			P95:         0,
		}
		cases := []struct {
			name   string
			budget EnrichmentLatencyBudget
		}{
			{
				name: "both ceilings zero",
				budget: EnrichmentLatencyBudget{
					Source: EnrichmentSourceFirstEPSS,
					Tier:   EnrichmentLatencyTierProvisional,
				},
			},
			{
				name: "zero p50 ceiling",
				budget: EnrichmentLatencyBudget{
					Source: EnrichmentSourceFirstEPSS,
					Tier:   EnrichmentLatencyTierProvisional,
					P50Max: 0,
					P95Max: 48 * time.Hour,
				},
			},
			{
				name: "zero p95 ceiling",
				budget: EnrichmentLatencyBudget{
					Source: EnrichmentSourceFirstEPSS,
					Tier:   EnrichmentLatencyTierProvisional,
					P50Max: 24 * time.Hour,
					P95Max: 0,
				},
			},
			{
				name: "negative ceiling",
				budget: EnrichmentLatencyBudget{
					Source: EnrichmentSourceFirstEPSS,
					Tier:   EnrichmentLatencyTierProvisional,
					P50Max: -1 * time.Second,
					P95Max: 48 * time.Hour,
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				verdict := EvaluateEnrichmentLatencyBucket(tc.budget, zeroLag)
				if verdict.Verdict != EnrichmentLatencyVerdictObserveOnly {
					t.Fatalf("verdict = %+v, want observe_only for non-positive ceiling", verdict)
				}
			})
		}
	})
}

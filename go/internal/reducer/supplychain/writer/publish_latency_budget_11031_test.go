// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

// Failing-first proof for eshu-hq/eshu#11031 criterion 6 (Lane 1C):
// per-source publish-to-finding latency budgets. The budgets below are QA
// cohort regression ceilings judged on a QA cohort read, not runtime
// enforcement or a user-facing freshness promise. Max and p99 stay
// report-only for every source: only p50 and p95 judge pass/breach.

import (
	"testing"
	"time"
)

// TestPublishLatencySteadyStateT011031 pins the steady-state T0: findings
// published before 2026-12-01T00:00:00Z measure fleet age (backfill), never
// publish-to-finding latency.
func TestPublishLatencySteadyStateT011031(t *testing.T) {
	t.Parallel()

	want := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	if !PublishLatencySteadyStateT0.Equal(want) {
		t.Fatalf("PublishLatencySteadyStateT0 = %v, want %v", PublishLatencySteadyStateT0, want)
	}
}

// TestPublishLatencyBudgets11031 pins the per-source budget table: budgets
// are never pooled across sources, and ObserveOnly sources carry no numeric
// ceiling (zero duration must never read as a budget).
func TestPublishLatencyBudgets11031(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		source      string
		wantSource  string
		tier        PublishLatencyTier
		p50         time.Duration
		p95         time.Duration
		observeOnly bool
	}{
		{
			name:       "osv approved with 2h p50 and 48h p95",
			source:     "osv",
			wantSource: "osv",
			tier:       PublishLatencyTierApproved,
			p50:        2 * time.Hour,
			p95:        48 * time.Hour,
		},
		{
			name:       "osv uppercase normalized",
			source:     "OSV",
			wantSource: "osv",
			tier:       PublishLatencyTierApproved,
			p50:        2 * time.Hour,
			p95:        48 * time.Hour,
		},
		{
			name:       "osv whitespace padded normalized",
			source:     " osv ",
			wantSource: "osv",
			tier:       PublishLatencyTierApproved,
			p50:        2 * time.Hour,
			p95:        48 * time.Hour,
		},
		{
			name:       "ghsa provisional with 24h p50 and 7d p95",
			source:     "ghsa",
			wantSource: "ghsa",
			tier:       PublishLatencyTierProvisional,
			p50:        24 * time.Hour,
			p95:        7 * 24 * time.Hour,
		},
		{
			name:       "ghsa mixed case and whitespace normalized",
			source:     "\tGHSA\n",
			wantSource: "ghsa",
			tier:       PublishLatencyTierProvisional,
			p50:        24 * time.Hour,
			p95:        7 * 24 * time.Hour,
		},
		{
			name:        "nvd observe-only carries no numeric ceiling",
			source:      "nvd",
			wantSource:  "nvd",
			tier:        PublishLatencyTierObserveOnly,
			observeOnly: true,
		},
		{
			name:        "nvd mixed case normalized",
			source:      "NvD",
			wantSource:  "nvd",
			tier:        PublishLatencyTierObserveOnly,
			observeOnly: true,
		},
		{
			name:        "cve_list observe-only carries no numeric ceiling",
			source:      "cve_list",
			wantSource:  "cve_list",
			tier:        PublishLatencyTierObserveOnly,
			observeOnly: true,
		},
		{
			name:        "cve_list padded mixed case normalized",
			source:      " CVE_List ",
			wantSource:  "cve_list",
			tier:        PublishLatencyTierObserveOnly,
			observeOnly: true,
		},
		{
			name:        "unknown source fails closed to observe-only",
			source:      "not-a-source",
			wantSource:  "not-a-source",
			tier:        PublishLatencyTierObserveOnly,
			observeOnly: true,
		},
		{
			name:        "padded mixed-case unknown source fails closed with normalized key",
			source:      "  UNKNOWN-SRC\t",
			wantSource:  "unknown-src",
			tier:        PublishLatencyTierObserveOnly,
			observeOnly: true,
		},
		{
			name:        "empty source fails closed to observe-only",
			source:      "",
			wantSource:  "",
			tier:        PublishLatencyTierObserveOnly,
			observeOnly: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			budget := PublishLatencyBudgetForSource(tc.source)
			if budget.Source != tc.wantSource {
				t.Fatalf("PublishLatencyBudgetForSource(%q).Source = %q, want %q", tc.source, budget.Source, tc.wantSource)
			}
			if budget.Tier != tc.tier {
				t.Fatalf("PublishLatencyBudgetForSource(%q).Tier = %q, want %q", tc.source, budget.Tier, tc.tier)
			}
			if tc.observeOnly {
				if budget.P50Ceiling != 0 || budget.P95Ceiling != 0 {
					t.Fatalf("PublishLatencyBudgetForSource(%q) ceilings = (%v, %v), want (0, 0): zero duration must never read as a budget",
						tc.source, budget.P50Ceiling, budget.P95Ceiling)
				}
				return
			}
			if budget.P50Ceiling != tc.p50 {
				t.Fatalf("PublishLatencyBudgetForSource(%q).P50Ceiling = %v, want %v", tc.source, budget.P50Ceiling, tc.p50)
			}
			if budget.P95Ceiling != tc.p95 {
				t.Fatalf("PublishLatencyBudgetForSource(%q).P95Ceiling = %v, want %v", tc.source, budget.P95Ceiling, tc.p95)
			}
		})
	}
}

// TestPublishLatencyGHSANote11031 pins the ghsa provisional label: the ghsa
// ceilings are a tightened provisional per-finding baseline on the
// non-retroactive cohort, not a user-facing freshness promise (#13186);
// #13212 replaces the 30-day soak with the first sufficient post-#13212 QA
// cohort read and a separate arbiter ruling for promotion.
func TestPublishLatencyGHSANote11031(t *testing.T) {
	t.Parallel()

	budget := PublishLatencyBudgetForSource("ghsa")
	if budget.Tier != PublishLatencyTierProvisional {
		t.Fatalf("ghsa tier = %q, want %q", budget.Tier, PublishLatencyTierProvisional)
	}
	want := "provisional per-finding baseline (p50 <= 24h, p95 <= 7d) on the non-retroactive cohort excluding modified_at - published_at > 24h and not_affected_known_fixed findings (known-fixed), not a user-facing freshness promise; re-ratify on the first post-#13212 QA cohort read meeting the sufficiency floors (>= 100 samples, >= 10 distinct CVEs, >= 2 publish days); promotion to Approved requires a separate arbiter ruling on that read"
	if budget.Note != want {
		t.Fatalf("ghsa note = %q, want %q", budget.Note, want)
	}
	if PublishLatencyGHSAP95Ceiling != 7*24*time.Hour {
		t.Fatalf("PublishLatencyGHSAP95Ceiling = %v, want 168h", PublishLatencyGHSAP95Ceiling)
	}
	if PublishLatencyGHSAP50Ceiling != 24*time.Hour {
		t.Fatalf("PublishLatencyGHSAP50Ceiling = %v, want 24h", PublishLatencyGHSAP50Ceiling)
	}
}

// TestEvaluatePublishLatencyCohortGHSAQACohort13186 judges the QA
// non-retroactive ghsa cohort from #13186 (4089 samples, 145 distinct CVEs,
// 12 publish days, p50 2.87h, p95 214.57h) against the tightened 7d p95
// ceiling: it breaches on p95 alone, and the same shape at exactly 7d passes.
func TestEvaluatePublishLatencyCohortGHSAQACohort13186(t *testing.T) {
	t.Parallel()

	p50 := 2*time.Hour + 52*time.Minute + 12*time.Second   // 2.87h
	p95 := 214*time.Hour + 34*time.Minute + 12*time.Second // 214.57h
	breach := EvaluatePublishLatencyCohort("ghsa", 4089, 145, 12, p50, p95)
	if breach.Verdict != PublishLatencyVerdictBreach {
		t.Fatalf("QA cohort verdict = %q, want %q", breach.Verdict, PublishLatencyVerdictBreach)
	}
	if breach.BreachP50 {
		t.Fatalf("QA cohort BreachP50 = true, want false (p50 %v under 24h)", p50)
	}
	if !breach.BreachP95 {
		t.Fatalf("QA cohort BreachP95 = false, want true (p95 %v over 7d)", p95)
	}
	if breach.Tier != PublishLatencyTierProvisional || breach.P50Ceiling != 24*time.Hour || breach.P95Ceiling != 7*24*time.Hour {
		t.Fatalf("QA cohort budget = (%q, %v, %v), want provisional 24h/168h", breach.Tier, breach.P50Ceiling, breach.P95Ceiling)
	}

	atCeiling := EvaluatePublishLatencyCohort("ghsa", 4089, 145, 12, p50, 7*24*time.Hour)
	if atCeiling.Verdict != PublishLatencyVerdictPass {
		t.Fatalf("p95 == 7d verdict = %q, want %q", atCeiling.Verdict, PublishLatencyVerdictPass)
	}
	if atCeiling.BreachP95 {
		t.Fatal("p95 == 7d BreachP95 = true, want false (at ceiling passes)")
	}
}

// TestEvaluatePublishLatencyCohort11031 pins the cohort verdict order:
// observe-only tier first, then the cohort sufficiency guard (n >= 100
// samples, >= 10 CVEs, >= 2 publish days), then the p50/p95 ceilings. A thin
// cohort never reads pass or breach.
func TestEvaluatePublishLatencyCohort11031(t *testing.T) {
	t.Parallel()

	full := struct {
		samples      int
		distinctCVEs int
		publishDays  int
	}{samples: 100, distinctCVEs: 10, publishDays: 2}

	cases := []struct {
		name         string
		source       string
		samples      int
		distinctCVEs int
		publishDays  int
		p50          time.Duration
		p95          time.Duration
		verdict      string
		breachP50    bool
		breachP95    bool
	}{
		{
			name:         "osv inside both ceilings passes",
			source:       "osv",
			samples:      full.samples,
			distinctCVEs: full.distinctCVEs,
			publishDays:  full.publishDays,
			p50:          2 * time.Hour,
			p95:          48 * time.Hour,
			verdict:      PublishLatencyVerdictPass,
		},
		{
			name:         "osv p50 breach fails even when p95 holds",
			source:       "osv",
			samples:      full.samples,
			distinctCVEs: full.distinctCVEs,
			publishDays:  full.publishDays,
			p50:          2*time.Hour + time.Second,
			p95:          time.Hour,
			verdict:      PublishLatencyVerdictBreach,
			breachP50:    true,
		},
		{
			name:         "osv p95 breach fails even when p50 holds",
			source:       "osv",
			samples:      full.samples,
			distinctCVEs: full.distinctCVEs,
			publishDays:  full.publishDays,
			p50:          time.Minute,
			p95:          48*time.Hour + time.Second,
			verdict:      PublishLatencyVerdictBreach,
			breachP95:    true,
		},
		{
			name:         "osv double breach flags both ceilings",
			source:       "osv",
			samples:      full.samples,
			distinctCVEs: full.distinctCVEs,
			publishDays:  full.publishDays,
			p50:          3 * time.Hour,
			p95:          72 * time.Hour,
			verdict:      PublishLatencyVerdictBreach,
			breachP50:    true,
			breachP95:    true,
		},
		{
			name:         "ghsa provisional breach is still a breach verdict",
			source:       "ghsa",
			samples:      full.samples,
			distinctCVEs: full.distinctCVEs,
			publishDays:  full.publishDays,
			p50:          25 * time.Hour,
			p95:          time.Hour,
			verdict:      PublishLatencyVerdictBreach,
			breachP50:    true,
		},
		{
			name:         "ghsa inside both baselines passes",
			source:       "ghsa",
			samples:      full.samples,
			distinctCVEs: full.distinctCVEs,
			publishDays:  full.publishDays,
			p50:          time.Hour,
			p95:          24 * time.Hour,
			verdict:      PublishLatencyVerdictPass,
		},
		{
			name:         "too few samples is insufficient cohort, never breach",
			source:       "osv",
			samples:      99,
			distinctCVEs: full.distinctCVEs,
			publishDays:  full.publishDays,
			p50:          720 * time.Hour,
			p95:          8760 * time.Hour,
			verdict:      PublishLatencyVerdictInsufficientCohort,
		},
		{
			name:         "too few CVEs is insufficient cohort, never breach",
			source:       "osv",
			samples:      full.samples,
			distinctCVEs: 9,
			publishDays:  full.publishDays,
			p50:          720 * time.Hour,
			p95:          8760 * time.Hour,
			verdict:      PublishLatencyVerdictInsufficientCohort,
		},
		{
			name:         "single publish day is insufficient cohort, never pass",
			source:       "osv",
			samples:      full.samples,
			distinctCVEs: full.distinctCVEs,
			publishDays:  1,
			p50:          time.Nanosecond,
			p95:          time.Nanosecond,
			verdict:      PublishLatencyVerdictInsufficientCohort,
		},
		{
			name:         "nvd observe-only never passes, even with a full fast cohort",
			source:       "nvd",
			samples:      full.samples,
			distinctCVEs: full.distinctCVEs,
			publishDays:  full.publishDays,
			p50:          time.Nanosecond,
			p95:          time.Nanosecond,
			verdict:      PublishLatencyVerdictObserveOnly,
		},
		{
			name:         "cve_list observe-only never breaches, even with a slow cohort",
			source:       "cve_list",
			samples:      10000,
			distinctCVEs: 500,
			publishDays:  60,
			p50:          8760 * time.Hour,
			p95:          87600 * time.Hour,
			verdict:      PublishLatencyVerdictObserveOnly,
		},
		{
			name:         "unknown source never passes, even with a full fast cohort",
			source:       "not-a-source",
			samples:      full.samples,
			distinctCVEs: full.distinctCVEs,
			publishDays:  full.publishDays,
			p50:          time.Nanosecond,
			p95:          time.Nanosecond,
			verdict:      PublishLatencyVerdictObserveOnly,
		},
		{
			name:         "thin nvd observe-only returns observe_only before sufficiency guard",
			source:       "nvd",
			samples:      1,
			distinctCVEs: 1,
			publishDays:  1,
			p50:          8760 * time.Hour,
			p95:          87600 * time.Hour,
			verdict:      PublishLatencyVerdictObserveOnly,
		},
		{
			name:         "empty cve_list observe-only returns observe_only before sufficiency guard",
			source:       "cve_list",
			samples:      0,
			distinctCVEs: 0,
			publishDays:  0,
			p50:          0,
			p95:          0,
			verdict:      PublishLatencyVerdictObserveOnly,
		},
		{
			name:         "thin padded unknown source returns observe_only before sufficiency guard",
			source:       "  UNKNOWN-SRC  ",
			samples:      5,
			distinctCVEs: 1,
			publishDays:  1,
			p50:          999 * time.Hour,
			p95:          999 * time.Hour,
			verdict:      PublishLatencyVerdictObserveOnly,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := EvaluatePublishLatencyCohort(tc.source, tc.samples, tc.distinctCVEs, tc.publishDays, tc.p50, tc.p95)
			if got.Verdict != tc.verdict {
				t.Fatalf("EvaluatePublishLatencyCohort(%q, n=%d cves=%d days=%d, p50=%v, p95=%v).Verdict = %q, want %q",
					tc.source, tc.samples, tc.distinctCVEs, tc.publishDays, tc.p50, tc.p95, got.Verdict, tc.verdict)
			}
			if got.BreachP50 != tc.breachP50 {
				t.Fatalf("BreachP50 = %v, want %v", got.BreachP50, tc.breachP50)
			}
			if got.BreachP95 != tc.breachP95 {
				t.Fatalf("BreachP95 = %v, want %v", got.BreachP95, tc.breachP95)
			}
		})
	}
}

// TestEvaluatePublishLatencyCohortCarriesBudget11031 proves the verdict
// echoes the judging budget: the tier and ceilings on the verdict match the
// lookup, so a reader can tell which budget judged the cohort.
func TestEvaluatePublishLatencyCohortCarriesBudget11031(t *testing.T) {
	t.Parallel()

	got := EvaluatePublishLatencyCohort("osv", 100, 10, 2, time.Minute, time.Hour)
	budget := PublishLatencyBudgetForSource("osv")
	if got.Tier != budget.Tier {
		t.Fatalf("verdict tier = %q, want budget tier %q", got.Tier, budget.Tier)
	}
	if got.P50Ceiling != budget.P50Ceiling || got.P95Ceiling != budget.P95Ceiling {
		t.Fatalf("verdict ceilings = (%v, %v), want budget ceilings (%v, %v)",
			got.P50Ceiling, got.P95Ceiling, budget.P50Ceiling, budget.P95Ceiling)
	}
	if got.Source != "osv" {
		t.Fatalf("verdict source = %q, want osv", got.Source)
	}
}

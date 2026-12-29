// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"time"
)

// This file owns the enrichment-arrival-to-rescore latency budgets for
// eshu-hq/eshu#11466 (EPSS and KEV; part of #9209), under the arbiter
// ruling recorded on the issue. It is pure constants, lookup, and a
// bucket verdict evaluator: no I/O, no wire surface.
//
// Endpoints (never pooled across sources or value buckets, and never
// cited as publish-to-finding evidence under #11031 / #9209 criterion 6):
//
//   - T_ingest is anchor_ingested_at frozen at stamp time (migration 553)
//     from scope_generations.ingested_at of the winner's selected enrichment
//     fact (vulnerability.epss_score or vulnerability.known_exploited).
//   - T_carry is
//     supply_chain_impact_winners_enrichment_first_carry.first_carried_at,
//     set once per value in the resweep transaction (migration 359).
//
// Buckets stay per value: first_epss:<score_date>, cisa_kev:true, and
// cisa_kev:false never pool with each other or across sources. The
// steady-state T0 is the migration 359 applied instant; samples
// ingested before it measure fleet age, not rescore latency (see
// EnrichmentLatencySteadyStateT0 and the cohort classifier in
// enrichment_carry.go).

// EnrichmentLatencyTier grades how far a per-source latency budget may
// be trusted. A provisional budget is an approved ceiling that still
// awaits re-ratification; observe-only sources carry no numeric budget
// at all.
type EnrichmentLatencyTier string

// EnrichmentLatencyTierProvisional defines a supply-chain domain constant in the winners package.
const

// EnrichmentLatencyTierProvisional is an arbiter-approved provisional
// ceiling that must be re-ratified after further cycles accumulate.
EnrichmentLatencyTierProvisional EnrichmentLatencyTier = "provisional"

// EnrichmentLatencyTierObserveOnly defines a supply-chain domain constant in the winners package.
const

// EnrichmentLatencyTierObserveOnly carries no numeric budget: the
// source is measured and reported, but no pass or breach verdict is
// possible.
EnrichmentLatencyTierObserveOnly EnrichmentLatencyTier = "observe_only"

// EnrichmentLatencyMinSamples defines a supply-chain domain constant in the winners package.
const

// EnrichmentLatencyMinSamples is the minimum per-bucket sample count
// before a budget verdict is possible.
EnrichmentLatencyMinSamples = 100

// EnrichmentLatencyMinGenerations defines a supply-chain domain constant in the winners package.
const

// EnrichmentLatencyMinGenerations is the minimum per-bucket
// generation count before a budget verdict is possible.
EnrichmentLatencyMinGenerations = 2

// EnrichmentLatencyFirstEPSSP50Max defines a supply-chain domain constant in the winners package.
const

// EnrichmentLatencyFirstEPSSP50Max caps the first_epss per-bucket
// p50 arrival-to-rescore lag under the provisional budget.
EnrichmentLatencyFirstEPSSP50Max = 24 * time.Hour

// EnrichmentLatencyFirstEPSSP95Max defines a supply-chain domain constant in the winners package.
const

// EnrichmentLatencyFirstEPSSP95Max caps the first_epss per-bucket
// p95 arrival-to-rescore lag under the provisional budget.
EnrichmentLatencyFirstEPSSP95Max = 48 * time.Hour

// EnrichmentLatencyFirstEPSSReRatificationCycles defines a supply-chain domain constant in the winners package.
const

// EnrichmentLatencyFirstEPSSReRatificationCycles is the number of
// further score_date cycles after which the provisional first_epss
// ceiling must be re-ratified.
EnrichmentLatencyFirstEPSSReRatificationCycles = 7

// EnrichmentLatencySteadyStateT0 is the steady-state T0 for the
// enrichment-arrival-to-rescore cohort: the migration 359 applied
// instant recorded in QA (2026-11-26T14:14:40Z). Samples ingested
// before T0 are backfill and measure fleet age, not rescore latency.
var EnrichmentLatencySteadyStateT0 = time.Date(2026, time.November, 26, 14, 14, 40, 0, time.UTC)

// EnrichmentLatencyBudget is the per-source latency budget. For
// observe-only sources P50Max and P95Max are zero, meaning no budget:
// zero must never be compared as a ceiling.
type EnrichmentLatencyBudget struct {
	// Source is the enrichment source the budget applies to.
	Source string
	// Tier grades the budget (provisional or observe-only).
	Tier EnrichmentLatencyTier
	// P50Max caps the per-bucket p50 lag; zero for observe-only sources.
	P50Max time.Duration
	// P95Max caps the per-bucket p95 lag; zero for observe-only sources.
	P95Max time.Duration
	// ReRatifyAfterScoreDateCycles is the further score_date cycles
	// after which a provisional budget must be re-ratified. It is
	// meaningful only for first_epss; zero otherwise.
	ReRatifyAfterScoreDateCycles int
}

// EnrichmentLatencyVerdictPass means a sufficient provisional
// cohort satisfied every numeric ceiling.
const EnrichmentLatencyVerdictPass = "pass"

// EnrichmentLatencyVerdictBreach means a sufficient provisional cohort
// exceeded at least one numeric ceiling.
const EnrichmentLatencyVerdictBreach = "breach"

// EnrichmentLatencyVerdictObserveOnly means the source carries no
// numeric budget, so no pass or breach verdict is possible.
const EnrichmentLatencyVerdictObserveOnly = "observe_only"

// EnrichmentLatencyVerdictInsufficientCohort means the per-value bucket
// fell below the cohort sufficiency guard, so no budget judgment is
// made.
const EnrichmentLatencyVerdictInsufficientCohort = "insufficient_cohort"

// EnrichmentLatencyBucketStats carries the measured lag percentiles for
// one per-value bucket. P99 and Max are report-only: they inform the
// re-ratification review but never decide a verdict.
type EnrichmentLatencyBucketStats struct {
	// Bucket names the per-value cohort (for example
	// "first_epss:2026-05-17" or "cisa_kev:true").
	Bucket string
	// Samples is the per-bucket in-cohort sample count.
	Samples int
	// Generations is the per-bucket distinct generation count.
	Generations int
	// P50 is the per-bucket median arrival-to-rescore lag.
	P50 time.Duration
	// P95 is the per-bucket 95th-percentile arrival-to-rescore lag.
	P95 time.Duration
	// P99 is the per-bucket 99th-percentile lag (report-only).
	P99 time.Duration
	// Max is the per-bucket maximum lag (report-only).
	Max time.Duration
}

// EnrichmentLatencyBucketVerdict is the outcome of judging one bucket
// against its source budget.
type EnrichmentLatencyBucketVerdict struct {
	// Verdict is one of the EnrichmentLatencyVerdict constants.
	Verdict string
	// Tier echoes the budget tier that produced the verdict.
	Tier EnrichmentLatencyTier
	// Budget echoes the budget the bucket was judged against.
	Budget EnrichmentLatencyBudget
	// Stats echoes the bucket statistics that were judged.
	Stats EnrichmentLatencyBucketStats
}

// EnrichmentLatencyBudgetForSource returns the latency budget for one
// enrichment source. first_epss carries the arbiter-approved
// provisional ceiling; cisa_kev is observe-only (no numeric or
// provisional budget: zero is never a budget, cisa_kev:false is
// excluded as no-ingest-anchor, and upstream date_added is rejected as
// fleet age; migration 553/#13189 freezes stamp-time anchors). Unknown
// sources fail closed to observe-only, so they can never pass.
func EnrichmentLatencyBudgetForSource(source string) EnrichmentLatencyBudget {
	switch source {
	case EnrichmentSourceFirstEPSS:
		return EnrichmentLatencyBudget{
			Source:                       source,
			Tier:                         EnrichmentLatencyTierProvisional,
			P50Max:                       EnrichmentLatencyFirstEPSSP50Max,
			P95Max:                       EnrichmentLatencyFirstEPSSP95Max,
			ReRatifyAfterScoreDateCycles: EnrichmentLatencyFirstEPSSReRatificationCycles,
		}
	default:
		return EnrichmentLatencyBudget{
			Source: source,
			Tier:   EnrichmentLatencyTierObserveOnly,
		}
	}
}

// EvaluateEnrichmentLatencyBucket judges one per-value bucket against
// its source budget. The order is fixed: an observe-only tier always
// yields observe_only (so a zero lag can never pass a zero, meaning
// absent, budget); then the cohort sufficiency guard yields
// insufficient_cohort below EnrichmentLatencyMinSamples samples or
// EnrichmentLatencyMinGenerations generations; then the p50 and p95
// ceilings decide pass or breach. P99 and Max stay report-only.
func EvaluateEnrichmentLatencyBucket(budget EnrichmentLatencyBudget, stats EnrichmentLatencyBucketStats) EnrichmentLatencyBucketVerdict {
	verdict := EnrichmentLatencyBucketVerdict{
		Tier:   budget.Tier,
		Budget: budget,
		Stats:  stats,
	}
	if budget.Tier != EnrichmentLatencyTierProvisional || budget.P50Max <= 0 || budget.P95Max <= 0 {
		verdict.Verdict = EnrichmentLatencyVerdictObserveOnly
		return verdict
	}
	if stats.Samples < EnrichmentLatencyMinSamples || stats.Generations < EnrichmentLatencyMinGenerations {
		verdict.Verdict = EnrichmentLatencyVerdictInsufficientCohort
		return verdict
	}
	if stats.P50 > budget.P50Max || stats.P95 > budget.P95Max {
		verdict.Verdict = EnrichmentLatencyVerdictBreach
		return verdict
	}
	verdict.Verdict = EnrichmentLatencyVerdictPass
	return verdict
}

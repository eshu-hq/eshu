// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"time"
)

// EnrichmentSourceFirstEPSS defines a supply-chain domain constant in the winners package.
const

// EnrichmentSourceFirstEPSS is the EPSS rescore feed: the carried
// value is the selected EPSS score_date (a whole-universe rescore day
// identifies its values).
EnrichmentSourceFirstEPSS = "first_epss"

// EnrichmentSourceCISAKEV defines a supply-chain domain constant in the winners package.
const

// EnrichmentSourceCISAKEV is the CISA KEV feed: the carried value is
// the winners-visible KnownExploited flag.
EnrichmentSourceCISAKEV = "cisa_kev"

// EnrichmentCohortExclusionUnknownSource defines a supply-chain domain constant in the winners package.
const

// EnrichmentCohortExclusionUnknownSource marks a sample naming a
// source outside the measured enrichment pair (a defense-in-depth
// verdict: the stamp table CHECK already refuses such rows).
EnrichmentCohortExclusionUnknownSource = "unknown-source"

// EnrichmentCohortExclusionUnknownValue defines a supply-chain domain constant in the winners package.
const

// EnrichmentCohortExclusionUnknownValue marks an empty value
// identity (no EPSS selected, nothing carried to measure).
EnrichmentCohortExclusionUnknownValue = "unknown-value"

// EnrichmentCohortExclusionNoStamp defines a supply-chain domain constant in the winners package.
const

// EnrichmentCohortExclusionNoStamp marks a zero first-carry instant:
// the winners row carries a value the stamp table never recorded
// (written before stamp deployment). First-carried is never
// back-estimated.
EnrichmentCohortExclusionNoStamp = "no-stamp"

// EnrichmentCohortExclusionNoIngestAnchor defines a supply-chain domain constant in the winners package.
const

// EnrichmentCohortExclusionNoIngestAnchor marks a sample whose QA
// join found no ingestion anchor: a KEV-false-by-default carry has no
// KEV fact, so there is no generation ingested_at to measure from.
EnrichmentCohortExclusionNoIngestAnchor = "no-ingest-anchor"

// EnrichmentCohortExclusionCarriedBeforeIngest defines a supply-chain domain constant in the winners package.
const

// EnrichmentCohortExclusionCarriedBeforeIngest marks a first-carry
// instant before the ingestion anchor (clock skew, future-dated
// correction), which would otherwise poison budget stats with a
// negative lag.
EnrichmentCohortExclusionCarriedBeforeIngest = "carried-before-ingest"

// EnrichmentCohortExclusionBackfill defines a supply-chain domain constant in the winners package.
const

// EnrichmentCohortExclusionBackfill marks a sample ingested before
// the per-source steady-state T0: it measures fleet age, not
// enrichment-arrival-to-rescore latency.
EnrichmentCohortExclusionBackfill = "backfill-before-t0"

// EnrichmentCarryVerdict is the steady-state cohort decision for one
// stamped enrichment value: either an in-cohort sample with its lag
// (first-carried minus ingest) in its per-value bucket, or an exclusion
// with its counted reason.
type EnrichmentCarryVerdict struct {
	InCohort        bool
	ExclusionReason string
	Lag             time.Duration
	// Bucket names the per-value cohort: source + ":" + value_identity
	// (for example "first_epss:2026-05-17" or "cisa_kev:true"), so KEV
	// flips land in distinct buckets and rescores never pool.
	Bucket string
	// ValueIdentity echoes the stamped value the verdict judged.
	ValueIdentity string
}

// ClassifyEnrichmentCarrySample decides whether one stamped enrichment
// value enters the steady-state enrichment-arrival-to-rescore cohort. A
// sample enters only with a known source, a non-empty value identity, a
// real first-carry instant, a real ingestion anchor, first-carry at or
// after ingest, and ingest at or after t0 (the per-source T0 the QA harness
// supplies; this function only judges). Pure: every input arrives as an
// argument, so the rule is unit-provable without a database.
func ClassifyEnrichmentCarrySample(source, valueIdentity string, firstCarriedAt, tIngest, t0 time.Time) EnrichmentCarryVerdict {
	verdict := EnrichmentCarryVerdict{ValueIdentity: valueIdentity}
	switch source {
	case EnrichmentSourceFirstEPSS, EnrichmentSourceCISAKEV:
		verdict.Bucket = source + ":" + valueIdentity
	default:
		verdict.ExclusionReason = EnrichmentCohortExclusionUnknownSource
		return verdict
	}
	if valueIdentity == "" {
		verdict.ExclusionReason = EnrichmentCohortExclusionUnknownValue
		return verdict
	}
	if firstCarriedAt.IsZero() {
		verdict.ExclusionReason = EnrichmentCohortExclusionNoStamp
		return verdict
	}
	if tIngest.IsZero() {
		verdict.ExclusionReason = EnrichmentCohortExclusionNoIngestAnchor
		return verdict
	}
	if firstCarriedAt.Before(tIngest) {
		verdict.ExclusionReason = EnrichmentCohortExclusionCarriedBeforeIngest
		return verdict
	}
	if tIngest.Before(t0) {
		verdict.ExclusionReason = EnrichmentCohortExclusionBackfill
		return verdict
	}
	verdict.InCohort = true
	verdict.Lag = firstCarriedAt.Sub(tIngest)
	return verdict
}

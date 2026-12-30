// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"strings"
	"time"
)

// This file owns the per-source publish-to-finding latency budgets for
// eshu-hq/eshu#11031 criterion 6 (per-source time from upstream publish to
// finding), under binding arbiter approval.
//
// The budgets below are QA cohort regression ceilings judged on a QA cohort
// read: they are not runtime enforcement and not a user-facing freshness
// promise. The Approved tier (osv) is a regression ceiling; the Provisional
// tier (ghsa) is a per-finding baseline pending tail decomposition (#13186)
// and must be re-ratified on the stated trigger; the ObserveOnly tier (nvd,
// cve_list, and every unknown source) carries no numeric ceiling. Max and
// p99 are report-only for every source: only p50 and p95 judge pass/breach.
//
// Publish instants (matching first_seen.go): OSV record.Published, NVD
// published (never lastModified), GHSA advisory.PublishedAt, CVE List
// CVEMetadata.DatePublished. Cohort membership itself is decided by
// ClassifyPublishCohortSampleWithImpactStatus (known-fixed, backfill,
// no-stamp, unparseable-publish, publish-after-first-seen, and retroactive
// edit exclusions); this file only judges an already-formed cohort's p50/p95
// against its source budget.
//
// GHSA budget decomposition (eshu-hq/eshu#13186): the ghsa p95 ceiling is
// the tightened provisional per-finding baseline (p50 <= 24h, p95 <= 7d) on
// the non-retroactive cohort, which excludes upstream retroactive edits
// with modified_at - published_at > 24h. GHSA stays Provisional on that
// cohort, not a user-facing freshness promise.
//
// #13212 resolved with zero active ingest-to-finding pipeline defects
// across the 12 non-retroactive GHSA CVEs (2+9+1 classification): 2 CVEs
// (CVE-2026-137201, CVE-2026-140097) were the one-time #13106 canonical
// CVE re-keying cutover at 2026-12-21T14:27:38.776196Z, with earlier GHSA-*
// stamps already at 1.54h and 2.41h; 9 CVEs were a cross-source osv ->
// ghsa credit split plus late-appearing dependencies and post-fix upgrades,
// where the fast 80-95% majority stamped in 49 min-4.5h under set-once osv
// and only 1-16 late stragglers per CVE stamped under ghsa; and 1 CVE
// (CVE-2026-85393) was a multi-GHSA-advisory boundary artifact at 24.83h,
// within the 7d ceiling. Canonical CVE re-keys now preserve prior alias
// first_seen_at stamps and not_affected_known_fixed findings are excluded
// as known-fixed across all cohorts.
//
// The cohort key is the stamp's set-once publish_source
// (supply_chain_impact_finding_first_seen.publish_source), never the
// winner's current provenance array. Set-once preservation is intentional:
// never restamp or pool across sources.
//
// The clean post-cutover cohort is non-retroactive, non-known-fixed
// GHSA-stamped findings with published_at >= 2026-12-22T00:00:00Z.
// Re-ratify on the first sufficient post-cutover QA cohort read meeting
// the sufficiency floors (n >= 100, >= 10 distinct CVEs, >= 2 publish
// days), with no fixed observation soak; promotion to Approved requires a
// separate arbiter ruling on that read.
//
// The Dec 1 per-finding non-retroactive breach (p95 = 211.87h, n = 4,134,
// 144 CVEs, 12 publish days; 214.57h at #13186) is retired as
// artifact-explained: re-keying plus straggler skew on late-appearing
// dependencies and post-fix upgrades. Report-only per-CVE first-finding
// latency across all sources is p50 = 2.61h, p95 = 17.31h. The early
// 2026-12-22 clean read is n = 221, 10 CVEs, 1 publish day ->
// insufficient_cohort (p50 = 1.10h, p95 = 1.39h).
//
// Structural NVD cohort note (eshu-hq/eshu#13187): NVD emits no
// vulnerability.affected_package and ranks below GHSA/OSV/CVE List on
// language ecosystems by design, so winner-level selected_publish_source =
// 'nvd' credit exists only on the product/CPE path (and when higher-ranked
// observations lack a parseable publish instant). The publish-metadata
// selector (publishObservation in first_seen.go) implements this: the full
// publish triple comes from that one observation, never mixed across
// observations. nvd remains ObserveOnly with no numeric ceiling.

// PublishLatencyTier names the approval tier of one source's latency budget:
// Approved is a regression ceiling, Provisional is a per-finding baseline
// pending re-ratification, and ObserveOnly carries no numeric ceiling.
type PublishLatencyTier string

// PublishLatencyTierApproved defines a supply-chain domain constant in the writer package.
const

// PublishLatencyTierApproved marks a regression ceiling judged on a QA
// cohort read (osv): not runtime enforcement, not a user-facing promise.
PublishLatencyTierApproved PublishLatencyTier = "approved"

// PublishLatencyTierProvisional defines a supply-chain domain constant in the writer package.
const

// PublishLatencyTierProvisional marks a per-finding baseline (ghsa) that
// must be re-ratified on the stated trigger; a breach opens an
// investigation rather than a freshness incident.
PublishLatencyTierProvisional PublishLatencyTier = "provisional"

// PublishLatencyTierObserveOnly defines a supply-chain domain constant in the writer package.
const

// PublishLatencyTierObserveOnly marks a source with no numeric ceiling
// approved (nvd, cve_list, and every unknown source): its lags are
// observed and reported, never judged pass or breach.
PublishLatencyTierObserveOnly PublishLatencyTier = "observe_only"

// PublishLatencySteadyStateT0 is the steady-state cohort start: findings
// published before it measure fleet age (backfill exclusion), never
// publish-to-finding latency.
var PublishLatencySteadyStateT0 = time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

// PublishLatencyMinSamples defines a supply-chain domain constant in the writer package.
const

// PublishLatencyMinSamples is the minimum in-cohort sample count that
// can judge a budget.
PublishLatencyMinSamples = 100

// PublishLatencyMinDistinctCVEs defines a supply-chain domain constant in the writer package.
const

// PublishLatencyMinDistinctCVEs is the minimum distinct CVE count that
// can judge a budget.
PublishLatencyMinDistinctCVEs = 10

// PublishLatencyMinPublishDays defines a supply-chain domain constant in the writer package.
const

// PublishLatencyMinPublishDays is the minimum distinct publish-day count
// that can judge a budget.
PublishLatencyMinPublishDays = 2

// PublishLatencyVerdictPass defines a supply-chain domain constant in the writer package.
const

// PublishLatencyVerdictPass means the full cohort met both judged
// ceilings (p50 and p95 at or under budget).
PublishLatencyVerdictPass = "pass"

// PublishLatencyVerdictBreach defines a supply-chain domain constant in the writer package.
const

// PublishLatencyVerdictBreach means the full cohort exceeded the p50
// ceiling, the p95 ceiling, or both.
PublishLatencyVerdictBreach = "breach"

// PublishLatencyVerdictInsufficientCohort defines a supply-chain domain constant in the writer package.
const

// PublishLatencyVerdictInsufficientCohort means the cohort missed at
// least one sufficiency floor, so the budget is not judged at all.
PublishLatencyVerdictInsufficientCohort = "insufficient_cohort"

// PublishLatencyVerdictObserveOnly defines a supply-chain domain constant in the writer package.
const

// PublishLatencyVerdictObserveOnly means the source carries no numeric
// ceiling, so its lags are reported but never judged.
PublishLatencyVerdictObserveOnly = "observe_only"

// PublishLatencySourceOSV defines a supply-chain domain constant in the writer package.
const

// PublishLatencySourceOSV is the OSV budget key (record.Published).
PublishLatencySourceOSV = "osv"

// PublishLatencySourceGHSA defines a supply-chain domain constant in the writer package.
const

// PublishLatencySourceGHSA is the GHSA budget key
// (advisory.PublishedAt).
PublishLatencySourceGHSA = "ghsa"

// PublishLatencySourceNVD defines a supply-chain domain constant in the writer package.
const

// PublishLatencySourceNVD is the NVD cohort key (published, never
// lastModified). NVD is ObserveOnly: no numeric ceiling is approved.
PublishLatencySourceNVD = "nvd"

// PublishLatencySourceCVEList defines a supply-chain domain constant in the writer package.
const

// PublishLatencySourceCVEList is the CVE List cohort key
// (CVEMetadata.DatePublished). CVE List is ObserveOnly: no numeric
// ceiling is approved.
PublishLatencySourceCVEList = "cve_list"

// PublishLatencyOSVP50Ceiling defines a supply-chain domain constant in the writer package.
const

// PublishLatencyOSVP50Ceiling is the osv p50 regression ceiling.
PublishLatencyOSVP50Ceiling = 2 * time.Hour

// PublishLatencyOSVP95Ceiling defines a supply-chain domain constant in the writer package.
const

// PublishLatencyOSVP95Ceiling is the osv p95 regression ceiling.
PublishLatencyOSVP95Ceiling = 48 * time.Hour

// PublishLatencyGHSAP50Ceiling defines a supply-chain domain constant in the writer package.
const

// PublishLatencyGHSAP50Ceiling is the ghsa provisional p50 baseline on
// the non-retroactive cohort (#13186).
PublishLatencyGHSAP50Ceiling = 24 * time.Hour

// PublishLatencyGHSAP95Ceiling defines a supply-chain domain constant in the writer package.
const

// PublishLatencyGHSAP95Ceiling is the ghsa provisional p95 baseline on
// the non-retroactive cohort, tightened from 21d to 7d by the #13186
// tail decomposition.
PublishLatencyGHSAP95Ceiling = 7 * 24 * time.Hour

// PublishLatencyGHSAProvisionalNote is the mandatory label on the ghsa
// budget: the tightened provisional per-finding baseline on the
// non-retroactive cohort (excluding modified_at - published_at > 24h), not
// a user-facing freshness promise. #13212 preserves prior alias
// first_seen_at stamps across canonical CVE re-keys and excludes
// not_affected_known_fixed findings as known-fixed across all cohorts;
// re-ratify on the first sufficient post-#13212 QA cohort read, and promote
// to Approved only under a separate approval decision (#13186, #13212).
const PublishLatencyGHSAProvisionalNote = "provisional per-finding baseline (p50 <= 24h, p95 <= 7d) on the non-retroactive cohort excluding modified_at - published_at > 24h and not_affected_known_fixed findings (known-fixed), not a user-facing freshness promise; re-ratify on the first post-#13212 QA cohort read meeting the sufficiency floors (>= 100 samples, >= 10 distinct CVEs, >= 2 publish days); promotion to Approved requires a separate arbiter ruling on that read"

// PublishLatencyBudget is one source's publish-to-finding latency budget: its
// approval tier and, for judged tiers only, its p50/p95 ceilings. ObserveOnly
// budgets leave both ceilings at zero, and zero never compares as a budget
// because EvaluatePublishLatencyCohort returns before comparing.
type PublishLatencyBudget struct {
	// Source is the normalized source key this budget judges (osv, ghsa,
	// nvd, cve_list, or the unknown key as passed).
	Source string
	// Tier is the budget's approval tier.
	Tier PublishLatencyTier
	// P50Ceiling is the judged p50 ceiling; zero means no ceiling approved.
	P50Ceiling time.Duration
	// P95Ceiling is the judged p95 ceiling; zero means no ceiling approved.
	P95Ceiling time.Duration
	// Note carries the mandatory provisional label on the ghsa budget and is
	// empty for every other source.
	Note string
}

// PublishLatencyBudgetForSource returns the latency budget for one source
// key. Matching is case- and whitespace-insensitive; budgets are never
// pooled across sources. nvd, cve_list, and every unknown or empty key fail
// closed to ObserveOnly with no numeric ceiling, so they can never read a
// pass or breach verdict.
func PublishLatencyBudgetForSource(source string) PublishLatencyBudget {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case PublishLatencySourceOSV:
		return PublishLatencyBudget{
			Source:     PublishLatencySourceOSV,
			Tier:       PublishLatencyTierApproved,
			P50Ceiling: PublishLatencyOSVP50Ceiling,
			P95Ceiling: PublishLatencyOSVP95Ceiling,
		}
	case PublishLatencySourceGHSA:
		return PublishLatencyBudget{
			Source:     PublishLatencySourceGHSA,
			Tier:       PublishLatencyTierProvisional,
			P50Ceiling: PublishLatencyGHSAP50Ceiling,
			P95Ceiling: PublishLatencyGHSAP95Ceiling,
			Note:       PublishLatencyGHSAProvisionalNote,
		}
	case PublishLatencySourceNVD:
		return PublishLatencyBudget{
			Source: PublishLatencySourceNVD,
			Tier:   PublishLatencyTierObserveOnly,
		}
	case PublishLatencySourceCVEList:
		return PublishLatencyBudget{
			Source: PublishLatencySourceCVEList,
			Tier:   PublishLatencyTierObserveOnly,
		}
	default:
		return PublishLatencyBudget{
			Source: strings.ToLower(strings.TrimSpace(source)),
			Tier:   PublishLatencyTierObserveOnly,
		}
	}
}

// PublishLatencyCohortVerdict is the budget judgment for one source cohort:
// which budget judged it and whether it passed, breached, was too thin to
// judge, or is observed only. P99 and max stay report-only inputs to the QA
// read and never appear here because they never judge the verdict.
type PublishLatencyCohortVerdict struct {
	// Source is the normalized source key the cohort was judged under.
	Source string
	// Tier is the budget tier that judged the cohort.
	Tier PublishLatencyTier
	// Verdict is one of pass, breach, insufficient_cohort, or observe_only.
	Verdict string
	// P50Ceiling echoes the judging budget's p50 ceiling (zero when none).
	P50Ceiling time.Duration
	// P95Ceiling echoes the judging budget's p95 ceiling (zero when none).
	P95Ceiling time.Duration
	// BreachP50 reports whether the cohort p50 exceeded the budget ceiling.
	BreachP50 bool
	// BreachP95 reports whether the cohort p95 exceeded the budget ceiling.
	BreachP95 bool
}

// EvaluatePublishLatencyCohort judges one source cohort's p50 and p95 against
// its source budget. It checks the tier first (ObserveOnly returns
// observe_only before any comparison, so a zero ceiling never compares as a
// budget), then the cohort sufficiency guard (below 100 samples, 10 distinct
// CVEs, or 2 publish days the verdict is insufficient_cohort, never
// pass/breach), then the p50/p95 ceilings (either one over is a breach).
// Pure: the caller supplies the already-computed cohort quantiles.
func EvaluatePublishLatencyCohort(source string, samples int, distinctCVEs int, publishDays int, p50 time.Duration, p95 time.Duration) PublishLatencyCohortVerdict {
	budget := PublishLatencyBudgetForSource(source)
	verdict := PublishLatencyCohortVerdict{
		Source:     budget.Source,
		Tier:       budget.Tier,
		P50Ceiling: budget.P50Ceiling,
		P95Ceiling: budget.P95Ceiling,
	}
	if budget.Tier == PublishLatencyTierObserveOnly {
		verdict.Verdict = PublishLatencyVerdictObserveOnly
		return verdict
	}
	if samples < PublishLatencyMinSamples || distinctCVEs < PublishLatencyMinDistinctCVEs || publishDays < PublishLatencyMinPublishDays {
		verdict.Verdict = PublishLatencyVerdictInsufficientCohort
		return verdict
	}
	verdict.BreachP50 = p50 > budget.P50Ceiling
	verdict.BreachP95 = p95 > budget.P95Ceiling
	if verdict.BreachP50 || verdict.BreachP95 {
		verdict.Verdict = PublishLatencyVerdictBreach
		return verdict
	}
	verdict.Verdict = PublishLatencyVerdictPass
	return verdict
}

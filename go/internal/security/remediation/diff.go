// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

// DiffInput supplies baseline snapshots, current findings (or current
// snapshots), and scan-coverage posture rows for longitudinal evaluation.
type DiffInput struct {
	BaselineDate             time.Time
	CurrentDate              time.Time
	EvaluatedAt              time.Time
	ScanFreshnessWindow      time.Duration
	BaselineSnapshots        []cloudposture.SnapshotRow
	CurrentSnapshots         []cloudposture.SnapshotRow
	CurrentCoverageSnapshots []cloudposture.SnapshotRow
	CurrentFindings          []cloudposture.FindingRow
	CurrentPosture           []cloudposture.PostureRow
	Accounts                 []cloudposture.AccountMetadataRow
	BaselineTruncated        bool
	CurrentTruncated         bool
	PostureTruncated         bool
}

// DiffResult holds the full scan-lapse-safe longitudinal vulnerability diff,
// rollups, and explicit scan-lapse warnings.
type DiffResult struct {
	Totals            DiffCounts
	ByAccount         []AccountRollup
	ByResourceType    []ResourceTypeRollup
	BySeverity        []SeverityRollup
	Deltas            []FindingDelta
	ScanLapseWarnings []ScanLapseWarning
	Truncated         bool
	TruncationReasons []string
}

type resourceKey struct {
	provider      string
	sourceService string
	accountID     string
	region        string
	resourceType  string
	resourceID    string
}

type scopeCoverageKey struct {
	provider      string
	sourceService string
	accountID     string
	region        string
	resourceType  string
}

type normalizedFinding struct {
	id            FindingIdentity
	severity      string
	scanStatus    string
	truncated     bool
	lastScannedAt *time.Time
}

type resourceCoverage struct {
	scanStatus    string
	truncated     bool
	active        bool
	lastScannedAt *time.Time
}

// ComputeVulnerabilityDiff compares baseline snapshot findings against current
// active findings (or current snapshot rows when CurrentDate is set) and
// classifies every delta into one of four mutually exclusive buckets while
// never counting scan-lapsed disappearances as remediated.
func ComputeVulnerabilityDiff(input DiffInput) DiffResult {
	freshness := input.ScanFreshnessWindow
	if freshness <= 0 {
		freshness = DefaultScanFreshnessWindow
	}
	refTime := input.EvaluatedAt.UTC()
	if !input.CurrentDate.IsZero() {
		dayEnd := input.CurrentDate.UTC().Truncate(24 * time.Hour).Add(24*time.Hour - time.Nanosecond)
		if refTime.IsZero() || refTime.After(dayEnd) {
			refTime = dayEnd
		}
	}

	baselineMap, baselineDate := indexBaselineSnapshots(input.BaselineSnapshots, input.BaselineDate)
	currentMap := indexCurrentFindings(input)
	resCov, healthyScope := buildCoverageIndex(input, baselineDate, refTime, freshness)

	acc := newDiffAccumulator(input.Accounts)
	if input.BaselineTruncated {
		acc.addTruncation("baseline_snapshots_truncated")
	}
	if input.CurrentTruncated {
		acc.addTruncation("current_findings_truncated")
	}
	if input.PostureTruncated {
		acc.addTruncation("current_posture_truncated")
	}

	for _, key := range sortedFindingKeys(baselineMap) {
		base := baselineMap[key]
		if _, stillPresent := currentMap[key]; stillPresent {
			acc.recordUnchanged(base)
			continue
		}
		classification, status, reason, scannedAt := classifyDisappearedFinding(
			base, baselineDate, refTime, freshness,
			input.BaselineTruncated, input.CurrentTruncated || input.PostureTruncated,
			resCov, healthyScope,
		)
		acc.recordDelta(FindingDelta{
			Identity:       base.id,
			Classification: classification,
			Severity:       base.severity,
			ScanStatus:     status,
			Reason:         reason,
			LastScannedAt:  scannedAt,
		})
	}

	for _, key := range sortedFindingKeys(currentMap) {
		curr := currentMap[key]
		if _, inBaseline := baselineMap[key]; inBaseline {
			continue
		}
		acc.recordDelta(FindingDelta{
			Identity:       curr.id,
			Classification: DeltaNewlyIntroduced,
			Severity:       curr.severity,
			Reason:         "absent_in_baseline",
		})
	}

	return acc.finalize()
}

func indexBaselineSnapshots(rows []cloudposture.SnapshotRow, explicitDate time.Time) (map[FindingIdentity]normalizedFinding, time.Time) {
	out := make(map[FindingIdentity]normalizedFinding, len(rows))
	baselineDate := explicitDate.UTC().Truncate(24 * time.Hour)
	for _, r := range rows {
		if baselineDate.IsZero() && !r.SnapshotDate.IsZero() {
			baselineDate = r.SnapshotDate.UTC().Truncate(24 * time.Hour)
		}
		if isCoverageOnlySnapshot(r) {
			continue
		}
		nf := normalizeSnapshotFinding(r)
		mergeNormalizedFinding(out, nf)
	}
	return out, baselineDate
}

func indexCurrentFindings(input DiffInput) map[FindingIdentity]normalizedFinding {
	if !input.CurrentDate.IsZero() {
		out := make(map[FindingIdentity]normalizedFinding, len(input.CurrentSnapshots))
		for _, r := range input.CurrentSnapshots {
			if isCoverageOnlySnapshot(r) {
				continue
			}
			mergeNormalizedFinding(out, normalizeSnapshotFinding(r))
		}
		return out
	}
	out := make(map[FindingIdentity]normalizedFinding, len(input.CurrentFindings))
	for _, r := range input.CurrentFindings {
		state := strings.ToUpper(strings.TrimSpace(r.RecordState))
		if state != "" && state != "ACTIVE" {
			continue
		}
		mergeNormalizedFinding(out, normalizeLiveFinding(r))
	}
	return out
}

func mergeNormalizedFinding(out map[FindingIdentity]normalizedFinding, nf normalizedFinding) {
	existing, ok := out[nf.id]
	if !ok {
		out[nf.id] = nf
		return
	}
	if nf.truncated {
		existing.truncated = true
	}
	if severityOrder(nf.severity) < severityOrder(existing.severity) {
		existing.severity = nf.severity
	}
	if existing.scanStatus != nf.scanStatus {
		if existing.scanStatus == "" || existing.scanStatus == "ACTIVE" || (nf.scanStatus != "" && nf.scanStatus != "ACTIVE" && nf.scanStatus < existing.scanStatus) {
			existing.scanStatus = nf.scanStatus
		}
	}
	if nf.lastScannedAt != nil && (existing.lastScannedAt == nil || nf.lastScannedAt.After(*existing.lastScannedAt)) {
		existing.lastScannedAt = cloneTimePtr(nf.lastScannedAt)
	}
	out[nf.id] = existing
}

func buildCoverageIndex(
	input DiffInput,
	baselineDate, refTime time.Time,
	freshness time.Duration,
) (map[resourceKey]resourceCoverage, map[scopeCoverageKey]bool) {
	resCov := make(map[resourceKey]resourceCoverage)
	if !input.CurrentDate.IsZero() {
		covRows := input.CurrentCoverageSnapshots
		if len(covRows) == 0 {
			covRows = input.CurrentSnapshots
		}
		for _, r := range covRows {
			rk := normalizeResourceKey(r.Provider, r.SourceService, r.AccountID, r.Region, r.ResourceType, r.ResourceID)
			cov := resourceCoverage{
				scanStatus:    normalizeScanStatus(r.ScanStatus),
				truncated:     r.Truncated,
				active:        r.ResourceActive,
				lastScannedAt: cloneTimePtr(r.LastScannedAt),
			}
			resCov[rk] = mergeCoverage(resCov[rk], cov, hasCoverage(resCov, rk))
		}
	} else {
		for _, r := range input.CurrentPosture {
			rk := normalizeResourceKey(r.Provider, r.SourceService, r.AccountID, r.Region, r.ResourceType, r.ResourceID)
			cov := resourceCoverage{
				scanStatus:    normalizeScanStatus(r.ScanStatus),
				truncated:     r.Truncated,
				active:        true,
				lastScannedAt: cloneTimePtr(r.LastScannedAt),
			}
			resCov[rk] = mergeCoverage(resCov[rk], cov, hasCoverage(resCov, rk))
		}
	}

	healthyScope := make(map[scopeCoverageKey]bool)
	for rk, cov := range resCov {
		if !cov.active {
			continue
		}
		if ok, _ := isCoverageHealthyAndFresh(cov, baselineDate, refTime, freshness); ok {
			sk := scopeCoverageKey{
				provider:      rk.provider,
				sourceService: rk.sourceService,
				accountID:     rk.accountID,
				region:        rk.region,
				resourceType:  rk.resourceType,
			}
			healthyScope[sk] = true
		}
	}
	return resCov, healthyScope
}

func hasCoverage(m map[resourceKey]resourceCoverage, k resourceKey) bool {
	_, ok := m[k]
	return ok
}

func mergeCoverage(existing, next resourceCoverage, had bool) resourceCoverage {
	if !had {
		return next
	}
	merged := existing
	merged.truncated = merged.truncated || next.truncated
	merged.active = merged.active && next.active
	if merged.scanStatus != next.scanStatus {
		if merged.scanStatus == "ACTIVE" || (next.scanStatus != "ACTIVE" && next.scanStatus < merged.scanStatus) {
			merged.scanStatus = next.scanStatus
		}
	}
	if merged.lastScannedAt == nil || merged.lastScannedAt.IsZero() || next.lastScannedAt == nil || next.lastScannedAt.IsZero() {
		merged.lastScannedAt = nil
	} else if next.lastScannedAt.Before(*merged.lastScannedAt) {
		merged.lastScannedAt = next.lastScannedAt
	}
	return merged
}

func classifyDisappearedFinding(
	base normalizedFinding,
	baselineDate, refTime time.Time,
	freshness time.Duration,
	baselineTruncated, currentTruncated bool,
	resCov map[resourceKey]resourceCoverage,
	healthyScope map[scopeCoverageKey]bool,
) (DeltaClassification, string, string, *time.Time) {
	if base.truncated || baselineTruncated {
		return DeltaClosedScanStopped, base.scanStatus, "baseline_snapshot_truncated", cloneTimePtr(base.lastScannedAt)
	}
	if currentTruncated {
		return DeltaClosedScanStopped, "TRUNCATED", "current_query_truncated", cloneTimePtr(base.lastScannedAt)
	}

	rk := resourceKey{
		provider:      base.id.Provider,
		sourceService: base.id.SourceService,
		accountID:     base.id.AccountID,
		region:        base.id.Region,
		resourceType:  base.id.ResourceType,
		resourceID:    base.id.ResourceID,
	}
	sk := scopeCoverageKey{
		provider:      base.id.Provider,
		sourceService: base.id.SourceService,
		accountID:     base.id.AccountID,
		region:        base.id.Region,
		resourceType:  base.id.ResourceType,
	}

	cov, exists := resCov[rk]
	if exists && cov.active {
		if ok, reason := isCoverageHealthyAndFresh(cov, baselineDate, refTime, freshness); ok {
			return DeltaPatchedOnActive, cov.scanStatus, "verified_patched_on_active_resource", cloneTimePtr(cov.lastScannedAt)
		} else {
			return DeltaClosedScanStopped, cov.scanStatus, reason, cloneTimePtr(cov.lastScannedAt)
		}
	}

	// Explicitly recorded inactive/degraded snapshot row must NEVER be masked as
	// replaced/retired by healthy sibling scans.
	if exists && !cov.active {
		if ok, reason := isCoverageHealthyAndFresh(cov, baselineDate, refTime, freshness); !ok {
			return DeltaClosedScanStopped, cov.scanStatus, reason, cloneTimePtr(cov.lastScannedAt)
		}
	}

	// Resource absent from active inventory (or ResourceActive=false in a healthy
	// snapshot): classify as replaced/retired ONLY when sibling coverage in the
	// same account, region, and resource type is proven active, fresh, and
	// non-truncated.
	if healthyScope[sk] {
		return DeltaClosedReplacedOrRetired, "ACTIVE", "resource_absent_with_active_sibling_scans", cloneTimePtr(cov.lastScannedAt)
	}

	return DeltaClosedScanStopped, "UNKNOWN", "no_active_scanner_coverage_in_scope", cloneTimePtr(base.lastScannedAt)
}

func isCoverageHealthyAndFresh(
	cov resourceCoverage,
	baselineDate, refTime time.Time,
	freshness time.Duration,
) (bool, string) {
	if cov.scanStatus != "ACTIVE" {
		return false, fmt.Sprintf("scan_status_%s", strings.ToLower(cov.scanStatus))
	}
	if cov.truncated {
		return false, "current_posture_truncated"
	}
	if cov.lastScannedAt == nil || cov.lastScannedAt.IsZero() {
		return false, "missing_last_scanned_at"
	}
	scanned := cov.lastScannedAt.UTC()
	if !baselineDate.IsZero() && scanned.Before(baselineDate) {
		return false, "scan_older_than_baseline"
	}
	if !refTime.IsZero() && scanned.After(refTime) {
		return false, "scan_in_future_relative_to_evaluation"
	}
	if !refTime.IsZero() && freshness > 0 && scanned.Before(refTime.Add(-freshness)) {
		return false, "scan_stale_beyond_freshness_window"
	}
	return true, ""
}

func isCoverageOnlySnapshot(r cloudposture.SnapshotRow) bool {
	return strings.TrimSpace(r.CVEID) == "" &&
		strings.TrimSpace(r.PackageName) == "" &&
		strings.TrimSpace(r.FindingKey) == ""
}

func normalizeSnapshotFinding(r cloudposture.SnapshotRow) normalizedFinding {
	return normalizedFinding{
		id:            normalizeFindingIdentity(r.Provider, r.SourceService, r.AccountID, r.Region, r.ResourceType, r.ResourceID, r.CVEID, r.PackageName, r.FindingKey),
		severity:      normalizeSeverity(r.SeverityLabel),
		scanStatus:    normalizeScanStatus(r.ScanStatus),
		truncated:     r.Truncated,
		lastScannedAt: cloneTimePtr(r.LastScannedAt),
	}
}

func normalizeLiveFinding(r cloudposture.FindingRow) normalizedFinding {
	fk := strings.TrimSpace(r.DedupKey)
	if fk == "" {
		fk = strings.TrimSpace(r.FindingID)
	}
	return normalizedFinding{
		id:       normalizeFindingIdentity(r.Provider, r.SourceService, r.AccountID, r.Region, r.ResourceType, r.ResourceID, r.CVEID, r.PackageName, fk),
		severity: normalizeSeverity(r.SeverityLabel),
	}
}

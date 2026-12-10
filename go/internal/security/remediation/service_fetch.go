// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func (s *ProgressService) loadEvaluationInputs(ctx context.Context, req ProgressRequest, now time.Time) (loadedInputs, error) {
	var out loadedInputs
	var err error

	out.baselineDate, out.hasBaseline, err = s.resolveBaselineDate(ctx, req, now)
	if err != nil {
		return loadedInputs{}, err
	}
	if out.hasBaseline {
		out.baselineRows, out.baselineTrunc, err = s.fetchSnapshots(ctx, req, out.baselineDate, strings.ToUpper(strings.TrimSpace(req.CVEID)))
		if err != nil {
			return loadedInputs{}, err
		}
		out.baselineAvailable = len(out.baselineRows) > 0
	}

	out.currentMode = "live"
	if !req.CurrentDate.IsZero() {
		out.currentMode = "snapshot"
		// Fetch unfiltered CurrentDate snapshots (no CVEID SQL filter) so
		// coverage-only rows and non-matching CVE rows needed for per-resource
		// scan coverage are preserved.
		out.currentSnaps, out.currentTrunc, err = s.fetchSnapshots(ctx, req, req.CurrentDate.UTC().Truncate(24*time.Hour), "")
		if err != nil {
			return loadedInputs{}, err
		}
		out.postureTrunc = out.currentTrunc
		out.snapshotPosture = derivePostureFromSnapshots(out.currentSnaps)
		snapFindingsSrc := out.currentSnaps
		if strings.TrimSpace(req.CVEID) != "" {
			snapFindingsSrc = filterSnapshotsByCVE(out.currentSnaps, req.CVEID)
		}
		out.snapshotFindings = deriveFindingsFromSnapshots(snapFindingsSrc)
	} else {
		out.currentFindings, out.currentTrunc, err = s.fetchFindings(ctx, req)
		if err != nil {
			return loadedInputs{}, err
		}
		out.postureRows, out.postureTrunc, err = s.fetchPosture(ctx, req)
		if err != nil {
			return loadedInputs{}, err
		}
	}

	out.accountRows, out.accountsTrunc, err = s.fetchAccounts(ctx, req)
	if err != nil {
		return loadedInputs{}, err
	}
	out.taChecks, out.taEvaluated, out.taTrunc, err = s.fetchTrustedAdvisor(ctx, req)
	if err != nil {
		return loadedInputs{}, err
	}
	out.regressions, out.regrEvaluated, out.regrTrunc, err = s.fetchRegressions(ctx, req)
	if err != nil {
		return loadedInputs{}, err
	}
	out.workItems, out.wiEvaluated, out.wiTrunc, err = s.fetchWorkItems(ctx, req)
	if err != nil {
		return loadedInputs{}, err
	}
	return out, nil
}

func (s *ProgressService) resolveBaselineDate(ctx context.Context, req ProgressRequest, now time.Time) (time.Time, bool, error) {
	if !req.BaselineDate.IsZero() {
		return req.BaselineDate.UTC().Truncate(24 * time.Hour), true, nil
	}
	windowDays := req.BaselineWindowDays
	if windowDays <= 0 {
		windowDays = 30
	}
	hasCurrentDate := !req.CurrentDate.IsZero()
	today := now.UTC().Truncate(24 * time.Hour)
	anchor := today
	if hasCurrentDate {
		anchor = req.CurrentDate.UTC().Truncate(24 * time.Hour)
	}
	ageDays := max(0, int(today.Sub(anchor)/(24*time.Hour)))
	dateLimit := min(cloudposture.MaxQueryLimit, max(60, ageDays+windowDays+30))
	dates, err := s.snapshots.ListDates(ctx, req.ScopeIDs, strings.TrimSpace(req.AccountID), dateLimit)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("%w: list snapshot dates: %w", ErrStoreRead, err)
	}
	if len(dates) == 0 {
		return time.Time{}, false, nil
	}

	target := anchor.AddDate(0, 0, -windowDays)

	eligible := make([]time.Time, 0, len(dates))
	for _, d := range dates {
		day := d.UTC().Truncate(24 * time.Hour)
		if hasCurrentDate && day.After(anchor) {
			continue
		}
		eligible = append(eligible, day)
	}
	if len(eligible) == 0 {
		return time.Time{}, false, nil
	}
	sort.Slice(eligible, func(i, j int) bool {
		return eligible[i].After(eligible[j])
	})
	for _, day := range eligible {
		if !day.After(target) {
			return day, true, nil
		}
	}
	return eligible[len(eligible)-1], true, nil
}

func (s *ProgressService) fetchSnapshots(ctx context.Context, req ProgressRequest, day time.Time, cveFilter string) ([]cloudposture.SnapshotRow, bool, error) {
	var all []cloudposture.SnapshotRow
	pageSize := cloudposture.MaxQueryLimit
	for page := range s.maxFetchPages {
		rows, err := s.snapshots.ListByDate(ctx, cloudposture.SnapshotFilter{
			ScopeIDs:     req.ScopeIDs,
			SnapshotDate: day,
			AccountID:    strings.TrimSpace(req.AccountID),
			Region:       strings.ToLower(strings.TrimSpace(req.Region)),
			ResourceType: strings.ToUpper(strings.TrimSpace(req.ResourceType)),
			CVEID:        cveFilter,
			Limit:        pageSize,
			Offset:       page * pageSize,
		})
		if err != nil {
			return nil, false, fmt.Errorf("%w: list snapshots for %s: %w", ErrStoreRead, day.Format("2006-01-02"), err)
		}
		all = append(all, rows...)
		if len(rows) < pageSize {
			return all, false, nil
		}
	}
	return all, true, nil
}

func (s *ProgressService) fetchFindings(ctx context.Context, req ProgressRequest) ([]cloudposture.FindingRow, bool, error) {
	var all []cloudposture.FindingRow
	pageSize := cloudposture.MaxQueryLimit
	for page := range s.maxFetchPages {
		rows, err := s.findings.List(ctx, cloudposture.FindingFilter{
			ScopeIDs:     req.ScopeIDs,
			AccountID:    strings.TrimSpace(req.AccountID),
			Region:       strings.ToLower(strings.TrimSpace(req.Region)),
			ResourceType: strings.ToUpper(strings.TrimSpace(req.ResourceType)),
			CVEID:        strings.ToUpper(strings.TrimSpace(req.CVEID)),
			RecordState:  "ACTIVE",
			Limit:        pageSize,
			Offset:       page * pageSize,
		})
		if err != nil {
			return nil, false, fmt.Errorf("%w: list active findings: %w", ErrStoreRead, err)
		}
		all = append(all, rows...)
		if len(rows) < pageSize {
			return all, false, nil
		}
	}
	return all, true, nil
}

func (s *ProgressService) fetchPosture(ctx context.Context, req ProgressRequest) ([]cloudposture.PostureRow, bool, error) {
	var all []cloudposture.PostureRow
	pageSize := cloudposture.MaxQueryLimit
	for page := range s.maxFetchPages {
		rows, err := s.posture.List(ctx, cloudposture.PostureFilter{
			ScopeIDs:     req.ScopeIDs,
			AccountID:    strings.TrimSpace(req.AccountID),
			Region:       strings.ToLower(strings.TrimSpace(req.Region)),
			ResourceType: strings.ToUpper(strings.TrimSpace(req.ResourceType)),
			Limit:        pageSize,
			Offset:       page * pageSize,
		})
		if err != nil {
			return nil, false, fmt.Errorf("%w: list vulnerability posture: %w", ErrStoreRead, err)
		}
		all = append(all, rows...)
		if len(rows) < pageSize {
			return all, false, nil
		}
	}
	return all, true, nil
}

func (s *ProgressService) fetchAccounts(ctx context.Context, req ProgressRequest) ([]cloudposture.AccountMetadataRow, bool, error) {
	if s.accounts == nil {
		return nil, false, nil
	}
	var all []cloudposture.AccountMetadataRow
	pageSize := cloudposture.MaxQueryLimit
	accountIDFilter := strings.TrimSpace(req.AccountID)
	if s.workItems != nil {
		// Preserve org-wide alias/tag uniqueness during Jira ticket correlation
		// even when req.AccountID narrows posture and findings queries.
		accountIDFilter = ""
	}
	for page := range s.maxFetchPages {
		rows, err := s.accounts.List(ctx, cloudposture.AccountMetadataFilter{
			ScopeIDs:  req.ScopeIDs,
			AccountID: accountIDFilter,
			Limit:     pageSize,
			Offset:    page * pageSize,
		})
		if err != nil {
			return nil, false, fmt.Errorf("%w: list account metadata: %w", ErrStoreRead, err)
		}
		all = append(all, rows...)
		if len(rows) < pageSize {
			return all, false, nil
		}
	}
	return all, true, nil
}

func (s *ProgressService) fetchTrustedAdvisor(ctx context.Context, req ProgressRequest) ([]cloudposture.TrustedAdvisorCheckRow, bool, bool, error) {
	if s.trustedAdvisor == nil {
		return nil, false, false, nil
	}
	var all []cloudposture.TrustedAdvisorCheckRow
	pageSize := cloudposture.MaxQueryLimit
	for page := range s.maxFetchPages {
		rows, err := s.trustedAdvisor.ListChecks(ctx, cloudposture.TrustedAdvisorCheckFilter{
			ScopeIDs:  req.ScopeIDs,
			AccountID: strings.TrimSpace(req.AccountID),
			Limit:     pageSize,
			Offset:    page * pageSize,
		})
		if err != nil {
			return nil, false, false, fmt.Errorf("%w: list trusted advisor checks: %w", ErrStoreRead, err)
		}
		all = append(all, rows...)
		if len(rows) < pageSize {
			return all, true, false, nil
		}
	}
	return all, true, true, nil
}

func (s *ProgressService) fetchRegressions(ctx context.Context, req ProgressRequest) ([]AMIRegressionSignal, bool, bool, error) {
	if s.regressions == nil {
		return nil, false, false, nil
	}
	reqLimit := MaxResultLimit
	rows, err := s.regressions.ListAMIRegressions(ctx, RegressionFilter{
		ScopeIDs:  req.ScopeIDs,
		AccountID: strings.TrimSpace(req.AccountID),
		Region:    strings.ToLower(strings.TrimSpace(req.Region)),
		Limit:     reqLimit,
	})
	if err != nil {
		return nil, false, false, fmt.Errorf("%w: list ami regressions: %w", ErrStoreRead, err)
	}
	return rows, true, len(rows) >= reqLimit, nil
}

func (s *ProgressService) fetchWorkItems(ctx context.Context, req ProgressRequest) ([]WorkItem, bool, bool, error) {
	if s.workItems == nil {
		return nil, false, false, nil
	}
	var all []WorkItem
	reqLimit := MaxResultLimit
	for page := range s.maxFetchPages {
		rows, err := s.workItems.ListWorkItems(ctx, WorkItemFilter{
			ScopeIDs:   req.ScopeIDs,
			ProjectKey: strings.ToUpper(strings.TrimSpace(req.ProjectKey)),
			Limit:      reqLimit,
			Offset:     page * reqLimit,
		})
		if err != nil {
			return nil, false, false, fmt.Errorf("%w: list work items: %w", ErrStoreRead, err)
		}
		all = append(all, rows...)
		if len(rows) < reqLimit {
			return all, true, false, nil
		}
	}
	return all, true, true, nil
}

func filterSnapshotsByCVE(rows []cloudposture.SnapshotRow, cveID string) []cloudposture.SnapshotRow {
	want := strings.ToUpper(strings.TrimSpace(cveID))
	if want == "" {
		return rows
	}
	var out []cloudposture.SnapshotRow
	for _, r := range rows {
		if strings.ToUpper(strings.TrimSpace(r.CVEID)) == want {
			out = append(out, r)
		}
	}
	return out
}

func deriveFindingsFromSnapshots(rows []cloudposture.SnapshotRow) []cloudposture.FindingRow {
	if len(rows) == 0 {
		return nil
	}
	out := make([]cloudposture.FindingRow, 0, len(rows))
	for _, s := range rows {
		if isCoverageOnlySnapshot(s) {
			continue
		}
		out = append(out, cloudposture.FindingRow{
			ScopeID:          s.ScopeID,
			Provider:         s.Provider,
			SourceService:    s.SourceService,
			DedupKey:         s.FindingKey,
			FindingID:        s.FindingKey,
			AccountID:        s.AccountID,
			Region:           s.Region,
			ResourceType:     s.ResourceType,
			ResourceID:       s.ResourceID,
			ImageDigest:      s.ImageDigest,
			Platform:         s.Platform,
			CVEID:            s.CVEID,
			PackageName:      s.PackageName,
			InstalledVersion: s.InstalledVersion,
			FixedVersion:     s.FixedVersion,
			SeverityLabel:    s.SeverityLabel,
			FixAvailable:     s.FixAvailable,
			ExploitAvailable: s.ExploitAvailable,
			RecordState:      "ACTIVE",
			ObservedAt:       s.CapturedAt,
		})
	}
	return out
}

func derivePostureFromSnapshots(rows []cloudposture.SnapshotRow) []cloudposture.PostureRow {
	if len(rows) == 0 {
		return nil
	}
	covByRes := make(map[resourceKey]resourceCoverage)
	findingsByRes := make(map[resourceKey]map[FindingIdentity]normalizedFinding)
	sampleByRes := make(map[resourceKey]cloudposture.SnapshotRow)

	for _, r := range rows {
		rk := normalizeResourceKey(r.Provider, r.SourceService, r.AccountID, r.Region, r.ResourceType, r.ResourceID)
		cov := resourceCoverage{
			scanStatus:    normalizeScanStatus(r.ScanStatus),
			truncated:     r.Truncated,
			active:        r.ResourceActive,
			lastScannedAt: cloneTimePtr(r.LastScannedAt),
		}
		covByRes[rk] = mergeCoverage(covByRes[rk], cov, hasCoverage(covByRes, rk))
		if _, ok := sampleByRes[rk]; !ok {
			sampleByRes[rk] = r
		}
		if !isCoverageOnlySnapshot(r) {
			fmap := findingsByRes[rk]
			if fmap == nil {
				fmap = make(map[FindingIdentity]normalizedFinding)
				findingsByRes[rk] = fmap
			}
			mergeNormalizedFinding(fmap, normalizeSnapshotFinding(r))
		}
	}

	out := make([]cloudposture.PostureRow, 0, len(covByRes))
	for rk, cov := range covByRes {
		if !cov.active && cov.scanStatus == "ACTIVE" && !cov.truncated {
			continue
		}
		sample := sampleByRes[rk]
		row := cloudposture.PostureRow{
			ScopeID:       sample.ScopeID,
			Provider:      rk.provider,
			SourceService: rk.sourceService,
			AccountID:     rk.accountID,
			Region:        rk.region,
			ResourceType:  rk.resourceType,
			ResourceID:    rk.resourceID,
			Platform:      sample.Platform,
			ImageDigest:   sample.ImageDigest,
			ScanStatus:    cov.scanStatus,
			Truncated:     cov.truncated,
			LastScannedAt: cloneTimePtr(cov.lastScannedAt),
			ObservedAt:    sample.CapturedAt,
		}
		for _, nf := range findingsByRes[rk] {
			row.TotalFindingsCount++
			switch nf.severity {
			case "CRITICAL":
				row.CriticalCount++
			case "HIGH":
				row.HighCount++
			case "MEDIUM":
				row.MediumCount++
			case "LOW":
				row.LowCount++
			case "INFORMATIONAL":
				row.InformationalCount++
			}
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		if out[i].Region != out[j].Region {
			return out[i].Region < out[j].Region
		}
		if out[i].ResourceType != out[j].ResourceType {
			return out[i].ResourceType < out[j].ResourceType
		}
		return out[i].ResourceID < out[j].ResourceID
	})
	return out
}

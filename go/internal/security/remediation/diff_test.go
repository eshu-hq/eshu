// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func timePtr(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}

func baseSnap(acct, region, rtype, rid, cve, pkg, fk, sev string, day time.Time) cloudposture.SnapshotRow {
	return cloudposture.SnapshotRow{
		ScopeID:        "scope-1",
		SnapshotDate:   day,
		Provider:       "aws",
		SourceService:  "inspector2",
		AccountID:      acct,
		Region:         region,
		ResourceType:   rtype,
		ResourceID:     rid,
		CVEID:          cve,
		PackageName:    pkg,
		FindingKey:     fk,
		ScanStatus:     "ACTIVE",
		Truncated:      false,
		ResourceActive: true,
		SeverityLabel:  sev,
		LastScannedAt:  timePtr(day.Add(2 * time.Hour)),
		CapturedAt:     day.Add(3 * time.Hour),
	}
}

func activeFinding(acct, region, rtype, rid, cve, pkg, fk, sev string, obs time.Time) cloudposture.FindingRow {
	return cloudposture.FindingRow{
		ScopeID:       "scope-1",
		Provider:      "aws",
		SourceService: "inspector2",
		DedupKey:      fk,
		FindingID:     fk,
		AccountID:     acct,
		Region:        region,
		ResourceType:  rtype,
		ResourceID:    rid,
		CVEID:         cve,
		PackageName:   pkg,
		SeverityLabel: sev,
		RecordState:   "ACTIVE",
		ObservedAt:    obs,
	}
}

func activePosture(acct, region, rtype, rid, scanStatus string, truncated bool, scannedAt time.Time) cloudposture.PostureRow {
	return cloudposture.PostureRow{
		ScopeID:       "scope-1",
		Provider:      "aws",
		SourceService: "inspector2",
		AccountID:     acct,
		Region:        region,
		ResourceType:  rtype,
		ResourceID:    rid,
		ScanStatus:    scanStatus,
		Truncated:     truncated,
		LastScannedAt: timePtr(scannedAt),
		ObservedAt:    scannedAt,
	}
}

func TestComputeVulnerabilityDiffAllFourBucketsAndRollups(t *testing.T) {
	t.Parallel()

	baselineDay := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	freshScan := now.Add(-2 * time.Hour)

	baseline := []cloudposture.SnapshotRow{
		// 1. Patched on active resource (i-active0001 still ACTIVE & fresh)
		baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-active0001", "CVE-2026-0001", "openssl", "fk-1", "CRITICAL", baselineDay),
		// 2. Unchanged (still present in current active findings)
		baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-active0001", "CVE-2026-0002", "curl", "fk-2", "HIGH", baselineDay),
		// 3. Closed because resource replaced/retired (i-retired0001 gone, sibling i-active0001 is ACTIVE & fresh)
		baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-retired0001", "CVE-2026-0003", "glibc", "fk-3", "HIGH", baselineDay),
		// 4. Closed scan stopped unverified (account 222222222222 has INACTIVE scan)
		baseSnap("222222222222", "us-west-2", "AWS_ECR_CONTAINER_IMAGE", "sha256:img1", "CVE-2026-0004", "zlib", "fk-4", "CRITICAL", baselineDay),
	}

	currentFindings := []cloudposture.FindingRow{
		// Unchanged
		activeFinding("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-active0001", "CVE-2026-0002", "curl", "fk-2", "HIGH", freshScan),
		// Newly introduced
		activeFinding("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-active0001", "CVE-2026-0005", "kernel", "fk-5", "MEDIUM", freshScan),
		// Archived finding must be ignored
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			DedupKey: "fk-archived", AccountID: "123456789012", Region: "us-east-1",
			ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-active0001",
			CVEID: "CVE-2026-9999", PackageName: "bash", SeverityLabel: "LOW",
			RecordState: "ARCHIVED", ObservedAt: freshScan,
		},
	}

	posture := []cloudposture.PostureRow{
		activePosture("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-active0001", "ACTIVE", false, freshScan),
		activePosture("222222222222", "us-west-2", "AWS_ECR_CONTAINER_IMAGE", "sha256:img1", "INACTIVE", false, freshScan),
	}

	accounts := []cloudposture.AccountMetadataRow{
		{AccountID: "123456789012", Alias: "app-prod-account", Environment: cloudposture.AccountEnvProd},
		{AccountID: "222222222222", Alias: "data-nonprod-account", Environment: cloudposture.AccountEnvNonProd},
	}

	res := ComputeVulnerabilityDiff(DiffInput{
		BaselineDate:        baselineDay,
		EvaluatedAt:         now,
		ScanFreshnessWindow: 48 * time.Hour,
		BaselineSnapshots:   baseline,
		CurrentFindings:     currentFindings,
		CurrentPosture:      posture,
		Accounts:            accounts,
	})

	// Totals & conservation invariants
	if res.Totals.BaselineCount != 4 {
		t.Fatalf("BaselineCount = %d, want 4", res.Totals.BaselineCount)
	}
	if res.Totals.CurrentCount != 2 {
		t.Fatalf("CurrentCount = %d, want 2", res.Totals.CurrentCount)
	}
	if res.Totals.PatchedOnActiveCount != 1 {
		t.Fatalf("PatchedOnActiveCount = %d, want 1", res.Totals.PatchedOnActiveCount)
	}
	if res.Totals.ClosedReplacedOrRetiredCount != 1 {
		t.Fatalf("ClosedReplacedOrRetiredCount = %d, want 1", res.Totals.ClosedReplacedOrRetiredCount)
	}
	if res.Totals.ClosedScanStoppedUnverifiedCount != 1 {
		t.Fatalf("ClosedScanStoppedUnverifiedCount = %d, want 1", res.Totals.ClosedScanStoppedUnverifiedCount)
	}
	if res.Totals.NewlyIntroducedCount != 1 {
		t.Fatalf("NewlyIntroducedCount = %d, want 1", res.Totals.NewlyIntroducedCount)
	}
	if res.Totals.UnchangedCount != 1 {
		t.Fatalf("UnchangedCount = %d, want 1", res.Totals.UnchangedCount)
	}
	// CRITICAL INVARIANT: RemediatedCount excludes closed_scan_stopped_unverified!
	if res.Totals.RemediatedCount != 2 {
		t.Fatalf("RemediatedCount = %d, want 2 (1 patched + 1 retired, never scan-stopped)", res.Totals.RemediatedCount)
	}
	// VerifiedRemediationRate = 2 / 4 * 100 = 50.0 (never divides by 3!)
	if res.Totals.VerifiedRemediationRate != 50.0 {
		t.Fatalf("VerifiedRemediationRate = %v, want 50.0", res.Totals.VerifiedRemediationRate)
	}
	if len(res.Deltas) != 4 {
		t.Fatalf("len(Deltas) = %d, want 4", len(res.Deltas))
	}

	// Scan lapse warning surfaced explicitly for account 222222222222
	if len(res.ScanLapseWarnings) != 1 {
		t.Fatalf("len(ScanLapseWarnings) = %d, want 1", len(res.ScanLapseWarnings))
	}
	w := res.ScanLapseWarnings[0]
	if w.AccountID != "222222222222" || w.Region != "us-west-2" || w.ResourceID != "sha256:img1" || w.AffectedFindingsCount != 1 {
		t.Fatalf("unexpected ScanLapseWarning: %+v", w)
	}

	// Rollups by account, resource_type, severity
	if len(res.ByAccount) != 2 {
		t.Fatalf("len(ByAccount) = %d, want 2", len(res.ByAccount))
	}
	if res.ByAccount[0].AccountID != "123456789012" || res.ByAccount[0].AccountAlias != "app-prod-account" || res.ByAccount[0].ScanLapsed {
		t.Fatalf("unexpected ByAccount[0]: %+v", res.ByAccount[0])
	}
	if res.ByAccount[1].AccountID != "222222222222" || !res.ByAccount[1].ScanLapsed || res.ByAccount[1].Counts.RemediatedCount != 0 {
		t.Fatalf("unexpected ByAccount[1]: %+v", res.ByAccount[1])
	}
	if len(res.ByResourceType) != 2 {
		t.Fatalf("len(ByResourceType) = %d, want 2", len(res.ByResourceType))
	}
	if len(res.BySeverity) != 3 {
		t.Fatalf("len(BySeverity) = %d, want 3 (CRITICAL, HIGH, MEDIUM)", len(res.BySeverity))
	}
	if res.BySeverity[0].Severity != "CRITICAL" || res.BySeverity[1].Severity != "HIGH" || res.BySeverity[2].Severity != "MEDIUM" {
		t.Fatalf("unexpected severity ordering: %+v", res.BySeverity)
	}
}

func TestComputeVulnerabilityDiffScanLapseConditionsNeverCountAsRemediated(t *testing.T) {
	t.Parallel()

	baselineDay := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)
	staleOld := now.Add(-72 * time.Hour)
	olderThanBaseline := baselineDay.Add(-24 * time.Hour)

	cases := []struct {
		name       string
		snap       cloudposture.SnapshotRow
		posture    []cloudposture.PostureRow
		baseTrunc  bool
		currTrunc  bool
		wantReason string
	}{
		{
			name:       "scan_status INACTIVE",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000001", "CVE-2026-1001", "openssl", "fk-1", "CRITICAL", baselineDay),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000001", "INACTIVE", false, fresh)},
			wantReason: "scan_status_inactive",
		},
		{
			name:       "scan_status UNSUPPORTED",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000002", "CVE-2026-1002", "openssl", "fk-2", "CRITICAL", baselineDay),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000002", "UNSUPPORTED", false, fresh)},
			wantReason: "scan_status_unsupported",
		},
		{
			name:       "scan_status SUSPENDED",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000003", "CVE-2026-1003", "openssl", "fk-3", "HIGH", baselineDay),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000003", "SUSPENDED", false, fresh)},
			wantReason: "scan_status_suspended",
		},
		{
			name:       "scan_status TRUNCATED",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000004", "CVE-2026-1004", "openssl", "fk-4", "HIGH", baselineDay),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000004", "TRUNCATED", false, fresh)},
			wantReason: "scan_status_truncated",
		},
		{
			name:       "scan_status UNKNOWN",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000005", "CVE-2026-1005", "openssl", "fk-5", "HIGH", baselineDay),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000005", "UNKNOWN", false, fresh)},
			wantReason: "scan_status_unknown",
		},
		{
			name:       "posture truncated true",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000006", "CVE-2026-1006", "openssl", "fk-6", "CRITICAL", baselineDay),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000006", "ACTIVE", true, fresh)},
			wantReason: "current_posture_truncated",
		},
		{
			name:       "missing last_scanned_at",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000007", "CVE-2026-1007", "openssl", "fk-7", "CRITICAL", baselineDay),
			posture:    []cloudposture.PostureRow{{ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2", AccountID: "111111111111", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-00000007", ScanStatus: "ACTIVE", ObservedAt: fresh}},
			wantReason: "missing_last_scanned_at",
		},
		{
			name:       "stale last_scanned_at beyond freshness window",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000008", "CVE-2026-1008", "openssl", "fk-8", "CRITICAL", baselineDay),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000008", "ACTIVE", false, staleOld)},
			wantReason: "scan_stale_beyond_freshness_window",
		},
		{
			name:       "last_scanned_at older than baseline",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000009", "CVE-2026-1009", "openssl", "fk-9", "CRITICAL", baselineDay),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000009", "ACTIVE", false, olderThanBaseline)},
			wantReason: "scan_older_than_baseline",
		},
		{
			name:       "no active posture observations in account/region",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000010", "CVE-2026-1010", "openssl", "fk-10", "CRITICAL", baselineDay),
			posture:    nil,
			wantReason: "no_active_scanner_coverage_in_scope",
		},
		{
			name: "baseline snapshot row marked truncated",
			snap: func() cloudposture.SnapshotRow {
				r := baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000011", "CVE-2026-1011", "openssl", "fk-11", "CRITICAL", baselineDay)
				r.Truncated = true
				return r
			}(),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000011", "ACTIVE", false, fresh)},
			wantReason: "baseline_snapshot_truncated",
		},
		{
			name:       "current findings query truncated",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000012", "CVE-2026-1012", "openssl", "fk-12", "CRITICAL", baselineDay),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000012", "ACTIVE", false, fresh)},
			currTrunc:  true,
			wantReason: "current_query_truncated",
		},
		{
			name:       "baseline query truncated",
			snap:       baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000013", "CVE-2026-1013", "openssl", "fk-13", "CRITICAL", baselineDay),
			posture:    []cloudposture.PostureRow{activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-00000013", "ACTIVE", false, fresh)},
			baseTrunc:  true,
			wantReason: "baseline_snapshot_truncated",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := ComputeVulnerabilityDiff(DiffInput{
				BaselineDate:        baselineDay,
				EvaluatedAt:         now,
				ScanFreshnessWindow: 48 * time.Hour,
				BaselineSnapshots:   []cloudposture.SnapshotRow{tc.snap},
				CurrentPosture:      tc.posture,
				BaselineTruncated:   tc.baseTrunc,
				CurrentTruncated:    tc.currTrunc,
			})
			if res.Totals.RemediatedCount != 0 {
				t.Fatalf("RemediatedCount = %d, want 0", res.Totals.RemediatedCount)
			}
			if res.Totals.VerifiedRemediationRate != 0 {
				t.Fatalf("VerifiedRemediationRate = %v, want 0", res.Totals.VerifiedRemediationRate)
			}
			if res.Totals.ClosedScanStoppedUnverifiedCount != 1 {
				t.Fatalf("ClosedScanStoppedUnverifiedCount = %d, want 1", res.Totals.ClosedScanStoppedUnverifiedCount)
			}
			if len(res.Deltas) != 1 || res.Deltas[0].Classification != DeltaClosedScanStopped {
				t.Fatalf("unexpected deltas: %+v", res.Deltas)
			}
			if res.Deltas[0].Reason != tc.wantReason {
				t.Fatalf("delta reason = %q, want %q", res.Deltas[0].Reason, tc.wantReason)
			}
			if len(res.ScanLapseWarnings) == 0 {
				t.Fatalf("expected ScanLapseWarning for %s", tc.name)
			}
		})
	}
}

func TestComputeVulnerabilityDiffSnapshotToSnapshotMode(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)

	baseline := []cloudposture.SnapshotRow{
		baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-snap0001", "CVE-2026-2001", "openssl", "fk-1", "CRITICAL", day1),
		baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-snap0002", "CVE-2026-2002", "curl", "fk-2", "HIGH", day1),
	}
	// On day2, i-snap0001 has a clean coverage marker (ACTIVE, fresh) and no findings;
	// i-snap0002 is retired (ResourceActive=false) while i-snap0001 is actively scanned.
	currentSnaps := []cloudposture.SnapshotRow{
		{
			ScopeID: "scope-1", SnapshotDate: day2, Provider: "aws", SourceService: "inspector2",
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-snap0001",
			ScanStatus: "ACTIVE", ResourceActive: true, LastScannedAt: timePtr(day2.Add(6 * time.Hour)),
		},
		{
			ScopeID: "scope-1", SnapshotDate: day2, Provider: "aws", SourceService: "inspector2",
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-snap0002",
			ScanStatus: "ACTIVE", ResourceActive: false, LastScannedAt: timePtr(day2.Add(6 * time.Hour)),
		},
	}

	res := ComputeVulnerabilityDiff(DiffInput{
		BaselineDate:        day1,
		CurrentDate:         day2,
		EvaluatedAt:         day2.Add(12 * time.Hour),
		ScanFreshnessWindow: 48 * time.Hour,
		BaselineSnapshots:   baseline,
		CurrentSnapshots:    currentSnaps,
	})

	if res.Totals.PatchedOnActiveCount != 1 {
		t.Fatalf("PatchedOnActiveCount = %d, want 1", res.Totals.PatchedOnActiveCount)
	}
	if res.Totals.ClosedReplacedOrRetiredCount != 1 {
		t.Fatalf("ClosedReplacedOrRetiredCount = %d, want 1", res.Totals.ClosedReplacedOrRetiredCount)
	}
	if res.Totals.RemediatedCount != 2 || res.Totals.VerifiedRemediationRate != 100.0 {
		t.Fatalf("unexpected totals: %+v", res.Totals)
	}
}

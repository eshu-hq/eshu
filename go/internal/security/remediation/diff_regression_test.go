// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func TestDiffRegressionSnapshotModeNeverFallsBackToLivePosture(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	baseline := []cloudposture.SnapshotRow{
		baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-snapfallback1", "CVE-2026-0001", "openssl", "fk-1", "CRITICAL", day1),
	}
	// Live posture exists and is healthy, but CurrentDate snapshot is EMPTY.
	livePosture := []cloudposture.PostureRow{
		activePosture("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-snapfallback1", "ACTIVE", false, now.Add(-1*time.Hour)),
	}

	res := ComputeVulnerabilityDiff(DiffInput{
		BaselineDate:        day1,
		CurrentDate:         day2,
		EvaluatedAt:         now,
		ScanFreshnessWindow: 48 * time.Hour,
		BaselineSnapshots:   baseline,
		CurrentSnapshots:    nil,
		CurrentPosture:      livePosture,
	})

	if res.Totals.RemediatedCount != 0 || res.Totals.ClosedScanStoppedUnverifiedCount != 1 {
		t.Fatalf("snapshot mode with empty CurrentSnapshots must never fall back to live CurrentPosture, got totals=%+v", res.Totals)
	}
}

func TestDiffRegressionFutureScanAndMergeCoverageNilDegradation(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)
	day2End := day2.Add(23 * time.Hour)

	baseline := []cloudposture.SnapshotRow{
		baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-future0001", "CVE-2026-0001", "openssl", "fk-1", "CRITICAL", day1),
		baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-nilmerge01", "CVE-2026-0002", "curl", "fk-2", "HIGH", day1),
	}
	// i-future0001 has LastScannedAt strictly AFTER day2 end (June 10).
	// i-nilmerge01 has two coverage rows: one nil LastScannedAt, one fresh. Nil must NOT be masked.
	currentSnaps := []cloudposture.SnapshotRow{
		{
			ScopeID: "scope-1", SnapshotDate: day2, Provider: "aws", SourceService: "inspector2",
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-future0001",
			ScanStatus: "ACTIVE", ResourceActive: true, LastScannedAt: timePtr(day2.Add(48 * time.Hour)),
		},
		{
			ScopeID: "scope-1", SnapshotDate: day2, Provider: "aws", SourceService: "inspector2",
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-nilmerge01",
			ScanStatus: "ACTIVE", ResourceActive: true, LastScannedAt: nil,
		},
		{
			ScopeID: "scope-2", SnapshotDate: day2, Provider: "aws", SourceService: "inspector2",
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-nilmerge01",
			ScanStatus: "ACTIVE", ResourceActive: true, LastScannedAt: timePtr(day2.Add(6 * time.Hour)),
		},
	}

	res := ComputeVulnerabilityDiff(DiffInput{
		BaselineDate:        day1,
		CurrentDate:         day2,
		EvaluatedAt:         day2End,
		ScanFreshnessWindow: 48 * time.Hour,
		BaselineSnapshots:   baseline,
		CurrentSnapshots:    currentSnaps,
	})

	if res.Totals.RemediatedCount != 0 || res.Totals.ClosedScanStoppedUnverifiedCount != 2 {
		t.Fatalf("future scan and nil-merged lastScannedAt must both be closed_scan_stopped_unverified, got totals=%+v deltas=%+v", res.Totals, res.Deltas)
	}
}

func TestDiffRegressionCrossResourceTypeLapseAndInactiveSnapshotGuard(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)
	fresh := day2.Add(4 * time.Hour)

	baseline := []cloudposture.SnapshotRow{
		// ECR image disappears while ONLY EC2 has active sibling coverage in same account/region.
		baseSnap("123456789012", "us-east-1", "AWS_ECR_CONTAINER_IMAGE", "sha256:ecr1", "CVE-2026-0001", "zlib", "fk-1", "CRITICAL", day1),
		// EC2 instance explicitly recorded ResourceActive=false AND ScanStatus=INACTIVE while sibling EC2 is ACTIVE.
		baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-inact0001", "CVE-2026-0002", "openssl", "fk-2", "HIGH", day1),
	}
	currentSnaps := []cloudposture.SnapshotRow{
		{
			ScopeID: "scope-1", SnapshotDate: day2, Provider: "aws", SourceService: "inspector2",
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-sibling01",
			ScanStatus: "ACTIVE", ResourceActive: true, LastScannedAt: timePtr(fresh),
		},
		{
			ScopeID: "scope-1", SnapshotDate: day2, Provider: "aws", SourceService: "inspector2",
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-inact0001",
			ScanStatus: "INACTIVE", ResourceActive: false, LastScannedAt: timePtr(fresh),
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

	if res.Totals.RemediatedCount != 0 || res.Totals.ClosedScanStoppedUnverifiedCount != 2 {
		t.Fatalf("cross-ResourceType sibling and explicit INACTIVE ResourceActive=false snapshot must both be scan-stopped, got totals=%+v deltas=%+v", res.Totals, res.Deltas)
	}
}

func TestDiffRegressionDuplicateCurrentSeverityAndDeterministicLapseWarning(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	// Two findings with same FindingIdentity in different scopes: CRITICAL then LOW.
	// Highest severity (CRITICAL) must win regardless of slice order.
	fCrit := activeFinding("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-dup0001", "CVE-2026-0009", "openssl", "fk-dup", "CRITICAL", fresh)
	fLow := activeFinding("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-dup0001", "CVE-2026-0009", "openssl", "fk-dup", "LOW", fresh)
	fLow.ScopeID = "scope-2"

	res := ComputeVulnerabilityDiff(DiffInput{
		BaselineDate:        day1,
		EvaluatedAt:         now,
		ScanFreshnessWindow: 48 * time.Hour,
		CurrentFindings:     []cloudposture.FindingRow{fCrit, fLow},
	})
	if len(res.Deltas) != 1 || res.Deltas[0].Severity != "CRITICAL" {
		t.Fatalf("duplicate current finding must preserve highest severity CRITICAL, got %+v", res.Deltas)
	}

	// Multiple baseline findings collapsing to same scope warning must yield deterministic LastScannedAt across repeated runs.
	t1 := day1.Add(1 * time.Hour)
	t2 := day1.Add(5 * time.Hour)
	s1 := baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-det0001", "CVE-2026-0011", "a", "fk-1", "HIGH", day1)
	s1.LastScannedAt = timePtr(t1)
	s2 := baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-det0002", "CVE-2026-0012", "b", "fk-2", "HIGH", day1)
	s2.LastScannedAt = timePtr(t2)

	var firstTime *time.Time
	for i := range 25 {
		r := ComputeVulnerabilityDiff(DiffInput{
			BaselineDate:      day1,
			EvaluatedAt:       now,
			BaselineSnapshots: []cloudposture.SnapshotRow{s1, s2},
		})
		if len(r.ScanLapseWarnings) != 1 || r.ScanLapseWarnings[0].LastScannedAt == nil {
			t.Fatalf("run %d: unexpected warnings %+v", i, r.ScanLapseWarnings)
		}
		got := r.ScanLapseWarnings[0].LastScannedAt
		if firstTime == nil {
			firstTime = got
		} else if !got.Equal(*firstTime) {
			t.Fatalf("run %d: non-deterministic ScanLapseWarning.LastScannedAt: got %v, first %v", i, got, firstTime)
		}
	}
}

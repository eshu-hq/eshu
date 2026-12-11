// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func TestProgressServiceCapsScanLapseWarnings(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	const totalWarnings = 260
	baseline := make([]cloudposture.SnapshotRow, 0, totalWarnings)
	posture := make([]cloudposture.PostureRow, 0, totalWarnings)
	for i := range totalWarnings {
		resID := fmt.Sprintf("i-%08d", i)
		baseline = append(baseline, baseSnap(
			"123456789012", "us-east-1", "AWS_EC2_INSTANCE", resID,
			"CVE-2026-0001", "openssl", fmt.Sprintf("fk-%04d", i), "CRITICAL", day1,
		))
		posture = append(posture, activePosture(
			"123456789012", "us-east-1", "AWS_EC2_INSTANCE", resID,
			"INACTIVE", false, fresh,
		))
	}

	svc, err := NewProgressService(Config{
		Snapshots: &stubSnapshotReader{
			dates:  []time.Time{day1},
			byDate: map[string][]cloudposture.SnapshotRow{"2026-06-01": baseline},
		},
		Posture:  &stubPostureReader{rows: posture},
		Findings: &stubFindingReader{},
		Clock:    clock.NewSimulated(now),
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}

	report, err := svc.Evaluate(context.Background(), ProgressRequest{})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if len(report.ScanLapseWarnings) != DefaultMaxScanLapseWarnings {
		t.Fatalf("len(ScanLapseWarnings) = %d, want %d", len(report.ScanLapseWarnings), DefaultMaxScanLapseWarnings)
	}
	if report.TotalScanLapseWarnings != totalWarnings {
		t.Fatalf("TotalScanLapseWarnings = %d, want %d", report.TotalScanLapseWarnings, totalWarnings)
	}
	if !report.ScanLapseWarningsTruncated {
		t.Fatal("expected ScanLapseWarningsTruncated=true")
	}
	if !report.Truncated || !report.Truth.PartialOrTruncated {
		t.Fatalf("expected Truncated=true and PartialOrTruncated=true, got %+v", report.Truth)
	}
	if !report.Truth.ScanLapseDetected {
		t.Fatal("expected ScanLapseDetected=true when warnings are capped")
	}
	if !slices.Contains(report.Truth.TruncationReasons, "scan_lapse_warnings_limit_reached") {
		t.Fatalf("TruncationReasons = %v, want scan_lapse_warnings_limit_reached", report.Truth.TruncationReasons)
	}
	if report.Totals.ClosedScanStoppedUnverifiedCount != totalWarnings {
		t.Fatalf("ClosedScanStoppedUnverifiedCount = %d, want %d", report.Totals.ClosedScanStoppedUnverifiedCount, totalWarnings)
	}

	custom, err := svc.Evaluate(context.Background(), ProgressRequest{MaxScanLapseWarnings: 25})
	if err != nil {
		t.Fatalf("Evaluate(MaxScanLapseWarnings=25) error = %v", err)
	}
	if len(custom.ScanLapseWarnings) != 25 || custom.TotalScanLapseWarnings != totalWarnings || !custom.ScanLapseWarningsTruncated {
		t.Fatalf("custom cap = (len=%d total=%d trunc=%v), want (25, %d, true)",
			len(custom.ScanLapseWarnings), custom.TotalScanLapseWarnings, custom.ScanLapseWarningsTruncated, totalWarnings)
	}

	uncapped, err := svc.Evaluate(context.Background(), ProgressRequest{MaxScanLapseWarnings: totalWarnings})
	if err != nil {
		t.Fatalf("Evaluate(uncapped) error = %v", err)
	}
	if len(uncapped.ScanLapseWarnings) != totalWarnings || uncapped.TotalScanLapseWarnings != totalWarnings || uncapped.ScanLapseWarningsTruncated {
		t.Fatalf("uncapped = (len=%d total=%d trunc=%v), want (%d, %d, false)",
			len(uncapped.ScanLapseWarnings), uncapped.TotalScanLapseWarnings, uncapped.ScanLapseWarningsTruncated, totalWarnings, totalWarnings)
	}
	if slices.Contains(uncapped.Truth.TruncationReasons, "scan_lapse_warnings_limit_reached") {
		t.Fatalf("unexpected scan_lapse_warnings_limit_reached when uncapped: %v", uncapped.Truth.TruncationReasons)
	}
}

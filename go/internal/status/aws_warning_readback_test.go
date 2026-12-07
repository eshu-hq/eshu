// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status_test

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/cloud"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

func TestCollectorRuntimeStatusesMarksDeniedAWSServicesAsPartial(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 7, 13, 30, 0, 0, time.UTC)
	report := status.BuildReport(
		status.RawSnapshot{
			AsOf: now,
			Coordinator: &status.CoordinatorSnapshot{
				CollectorInstances: []collector.InstanceSummary{{
					InstanceID:     "collector-aws-claims",
					CollectorKind:  "aws",
					Mode:           "claim",
					Enabled:        true,
					ClaimsEnabled:  true,
					LastObservedAt: now.Add(-2 * time.Minute),
					UpdatedAt:      now.Add(-1 * time.Minute),
				}},
			},
			AWSCloudScans: []cloud.AWSScanStatus{{
				CollectorInstanceID: "collector-aws-claims",
				AccountID:           "123456789012",
				Region:              "us-east-1",
				ServiceKind:         "ecr",
				ScopeID:             "aws:123456789012:us-east-1:aws",
				GenerationID:        "gen-1",
				Status:              "succeeded",
				CommitStatus:        "committed",
				WarningCount:        3,
				DeniedServices:      []string{"ec2", "iam"},
				SkippedServices:     []string{"eks"},
				LastObservedAt:      now.Add(-2 * time.Minute),
				UpdatedAt:           now.Add(-1 * time.Minute),
			}},
		},
		status.DefaultOptions(),
	)

	rows := collector.RuntimeStatuses(report.CollectorEvidence())
	if len(rows) != 1 {
		t.Fatalf("runtime rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Health != "partial" {
		t.Fatalf("health = %q, want partial (must not hide denied services behind observed)", row.Health)
	}
	if row.WarningCount != 3 {
		t.Fatalf("WarningCount = %d, want 3", row.WarningCount)
	}
	if strings.Join(row.DeniedServices, ",") != "ec2,iam" {
		t.Fatalf("DeniedServices = %v, want [ec2 iam]", row.DeniedServices)
	}
	if strings.Join(row.SkippedServices, ",") != "eks" {
		t.Fatalf("SkippedServices = %v, want [eks]", row.SkippedServices)
	}
	if !strings.Contains(row.Detail, "denied_services=ec2,iam") {
		t.Fatalf("Detail = %q, want denied_services=ec2,iam", row.Detail)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"testing"
	"time"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/cloud"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

func TestCollectorReadinessSurfacesPartialAWSDeniedServices(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 21, 14, 0, 0, 0, time.UTC)
	reader := fakeStatusReader{snapshot: statuspkg.RawSnapshot{
		AsOf: now,
		Coordinator: &statuspkg.CoordinatorSnapshot{
			CollectorInstances: []collector.InstanceSummary{{
				InstanceID:     "collector-aws",
				CollectorKind:  "aws",
				Enabled:        true,
				ClaimsEnabled:  true,
				LastObservedAt: now,
				UpdatedAt:      now,
			}},
		},
		AWSCloudScans: []cloud.AWSScanStatus{{
			CollectorInstanceID: "collector-aws",
			AccountID:           "123456789012",
			Region:              "us-east-1",
			ServiceKind:         "ecr",
			ScopeID:             "aws:123456789012:us-east-1:aws",
			GenerationID:        "gen-1",
			Status:              "succeeded",
			CommitStatus:        "committed",
			WarningCount:        3,
			WarningsTruncated:   true,
			DeniedServices:      []string{"ec2", "iam"},
			SkippedServices:     []string{"eks"},
			LastObservedAt:      now,
			UpdatedAt:           now,
		}},
		CollectorFactEvidence: []collector.FactEvidence{{
			InstanceID:       "collector-aws",
			CollectorKind:    "aws",
			EvidenceSource:   "reducer_facts",
			ObservationCount: 5,
			LastObservedAt:   now,
			UpdatedAt:        now,
		}},
	}}

	aws := collectorReadinessByKind(t, getCollectorReadinessBody(t, reader))["aws"]
	if aws["promotion_state"] != collector.PromotionPartial || aws["health"] != "partial" {
		t.Fatalf("aws state/health = (%v, %v), want (partial, partial)", aws["promotion_state"], aws["health"])
	}
	if aws["warning_count"] != float64(3) {
		t.Fatalf("warning_count = %#v, want 3", aws["warning_count"])
	}
	if got, ok := aws["warnings_truncated"].(bool); !ok || !got {
		t.Fatalf("warnings_truncated = %#v, want true", aws["warnings_truncated"])
	}
	denied, ok := aws["denied_services"].([]any)
	if !ok || len(denied) != 2 || denied[0] != "ec2" || denied[1] != "iam" {
		t.Fatalf("denied_services = %#v, want [ec2 iam]", aws["denied_services"])
	}
	skipped, ok := aws["skipped_services"].([]any)
	if !ok || len(skipped) != 1 || skipped[0] != "eks" {
		t.Fatalf("skipped_services = %#v, want [eks]", aws["skipped_services"])
	}
}

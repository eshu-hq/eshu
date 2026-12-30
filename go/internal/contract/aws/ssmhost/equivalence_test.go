// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestExtractAndAssessHosts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 1, 12, 0, 0, 0, time.UTC)
	capture := now.Add(-10 * time.Minute).Format(time.RFC3339)
	appEnv := facts.Envelope{
		FactID:     "app-1",
		FactKind:   cloud.SSMHostApplicationFactKind,
		ObservedAt: now,
		Payload: map[string]any{
			"partition":      "aws",
			"account_id":     "123456789012",
			"region":         "us-east-1",
			"instance_id":    "i-1234567890abcdef0",
			"resource_type":  "AWS::EC2::Instance",
			"source_type":    "AWS:Application",
			"schema_version": "1.0",
			"capture_time":   capture,
			"name":           "openssl",
			"version":        "3.0.1",
		},
	}
	platEnv := facts.Envelope{
		FactID:     "plat-1",
		FactKind:   cloud.SSMHostPlatformFactKind,
		ObservedAt: now,
		Payload: map[string]any{
			"partition":        "aws",
			"account_id":       "123456789012",
			"region":           "us-east-1",
			"instance_id":      "i-1234567890abcdef0",
			"resource_type":    "AWS::EC2::Instance",
			"source_type":      "ssm_inventory",
			"capture_time":     capture,
			"observation_time": capture,
			"platform_type":    "Linux",
			"platform_name":    "Amazon Linux",
			"platform_version": "2023",
		},
	}

	apps, platforms, quarantined, err := ExtractObservations([]facts.Envelope{appEnv}, []facts.Envelope{platEnv})
	if err != nil {
		t.Fatalf("ExtractObservations() error = %v", err)
	}
	if len(apps) != 1 || len(platforms) != 1 || len(quarantined) != 0 {
		t.Fatalf("ExtractObservations() = (%d apps, %d platforms, %d quarantined), want (1, 1, 0)", len(apps), len(platforms), len(quarantined))
	}

	bounds := Bounds{
		MaxCaptureAge:             time.Hour,
		MaxCrossTypeSkew:          30 * time.Minute,
		MaxPlatformObservationAge: time.Hour,
	}
	assessed, err := AssessHosts(apps, platforms, bounds, now)
	if err != nil {
		t.Fatalf("AssessHosts() error = %v", err)
	}
	if len(assessed) != 1 || !assessed[0].AppVerdict.Complete || !assessed[0].PairedPlatformSources["ssm_inventory"] {
		t.Fatalf("AssessHosts() = %+v, want 1 complete paired host", assessed)
	}
}

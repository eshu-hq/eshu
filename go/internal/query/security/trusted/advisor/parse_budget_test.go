// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisor

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func testEscapedAdvisorEnvelopeBytes(t *testing.T, data any, truth *querycontract.TruthEnvelope) int {
	t.Helper()
	compact, err := json.Marshal(querycontract.ResponseEnvelope{Data: data, Truth: truth})
	if err != nil {
		t.Fatalf("marshal compact envelope: %v", err)
	}
	escaped, err := json.Marshal(string(compact))
	if err != nil {
		t.Fatalf("marshal escaped envelope string: %v", err)
	}
	return len(escaped)
}

func TestFitChecksAndResourcesBudgetAccountForMCPEscapedWireBytes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("fitChecksBudget trims payloads that cross 256 KiB after JSON-string escaping", func(t *testing.T) {
		t.Parallel()

		checks := make([]CheckItem, 345)
		for i := range checks {
			checks[i] = CheckItem{
				Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
				CheckID:           fmt.Sprintf("chk-%05d", i),
				RecommendationARN: fmt.Sprintf("arn:aws:trustedadvisor::123456789012:recommendation/rec-%05d", i),
				Name:              fmt.Sprintf("Security Groups Unrestricted Access %04d", i),
				Status:            "ERROR", Source: "ta_check", AWSService: "ec2", Category: "security",
				Pillars:           []string{"security", "operational_excellence", "reliability"},
				Description:       "Checks security groups for overly permissive ingress rules.",
				RecommendedAction: "Restrict ingress rules to known CIDR blocks.",
				ErrorCount:        4, WarningCount: 2, OKCount: 10,
				ConsoleURL:    "https://console.aws.amazon.com/trustedadvisor/home",
				LastUpdatedAt: &now, ObservedAt: now,
			}
		}
		resp := CheckListResponse{
			Checks:     checks,
			Count:      len(checks),
			Limit:      len(checks),
			Offset:     0,
			Pagination: pagination.OffsetExact(len(checks), len(checks), 0, len(checks), false, SuggestedRollupTool),
		}
		truth := querycontract.BuildTruthEnvelope(querycontract.ProfileProduction, CapabilityChecksList, querycontract.TruthBasisSemanticFacts, "test")

		compact, err := json.Marshal(querycontract.ResponseEnvelope{Data: resp, Truth: truth})
		if err != nil {
			t.Fatalf("marshal compact: %v", err)
		}
		rawEscaped := testEscapedAdvisorEnvelopeBytes(t, resp, truth)
		if len(compact) >= MaxResponseBytes-2048 || rawEscaped <= MaxResponseBytes {
			t.Fatalf("checks fixture must sit in raw-vs-escaped cliff: compact=%d escaped=%d", len(compact), rawEscaped)
		}

		got, gotTruth := fitChecksBudget(resp, truth)
		if escaped := testEscapedAdvisorEnvelopeBytes(t, got, gotTruth); escaped >= MaxResponseBytes-2048 {
			t.Fatalf("fitted checks escaped bytes = %d, want < %d", escaped, MaxResponseBytes-2048)
		}
		if !got.Truncated || gotTruth == nil || !gotTruth.Truncated || len(got.Checks) >= len(checks) {
			t.Fatalf("expected trimmed checks: truncated=%v truth=%+v count=%d", got.Truncated, gotTruth, len(got.Checks))
		}
	})

	t.Run("fitResourcesBudget trims payloads that cross 256 KiB after JSON-string escaping", func(t *testing.T) {
		t.Parallel()

		resources := make([]ResourceItem, 375)
		for i := range resources {
			resources[i] = ResourceItem{
				Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
				CheckID:           fmt.Sprintf("chk-%05d", i),
				RecommendationARN: fmt.Sprintf("arn:aws:trustedadvisor::123456789012:recommendation/rec-%05d", i),
				ResourceID:        fmt.Sprintf("res-%05d", i),
				TargetResourceID:  fmt.Sprintf("sg-%08x", i),
				ResourceType:      "AWS::EC2::SecurityGroup",
				ResourceARN:       fmt.Sprintf("arn:aws:ec2:us-east-1:123456789012:security-group/sg-%08x", i),
				Status:            "ERROR", Source: "ta_check", AWSService: "ec2",
				ExclusionStatus:    "included",
				CorrelationAnchors: []string{fmt.Sprintf("sg-%08x", i), "123456789012"},
				Metadata:           map[string]string{"vpc": "vpc-12345678", "port": "22", "cidr": "0.0.0.0/0"},
				LastUpdatedAt:      &now, ObservedAt: now,
			}
		}
		resp := ResourceListResponse{
			Resources:  resources,
			Count:      len(resources),
			Limit:      len(resources),
			Offset:     0,
			Pagination: pagination.OffsetExact(len(resources), len(resources), 0, len(resources), false, SuggestedRollupTool),
		}
		truth := querycontract.BuildTruthEnvelope(querycontract.ProfileProduction, CapabilityResourcesList, querycontract.TruthBasisSemanticFacts, "test")

		compact, err := json.Marshal(querycontract.ResponseEnvelope{Data: resp, Truth: truth})
		if err != nil {
			t.Fatalf("marshal compact: %v", err)
		}
		rawEscaped := testEscapedAdvisorEnvelopeBytes(t, resp, truth)
		if len(compact) >= MaxResponseBytes-2048 || rawEscaped <= MaxResponseBytes {
			t.Fatalf("resources fixture must sit in raw-vs-escaped cliff: compact=%d escaped=%d", len(compact), rawEscaped)
		}

		got, gotTruth := fitResourcesBudget(resp, truth)
		if escaped := testEscapedAdvisorEnvelopeBytes(t, got, gotTruth); escaped >= MaxResponseBytes-2048 {
			t.Fatalf("fitted resources escaped bytes = %d, want < %d", escaped, MaxResponseBytes-2048)
		}
		if !got.Truncated || gotTruth == nil || !gotTruth.Truncated || len(got.Resources) >= len(resources) {
			t.Fatalf("expected trimmed resources: truncated=%v truth=%+v count=%d", got.Truncated, gotTruth, len(got.Resources))
		}
	})
}

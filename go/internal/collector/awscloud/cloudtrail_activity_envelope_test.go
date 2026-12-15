// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscloud

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestNewCloudTrailActivitySummaryEnvelopeValidRoundTrip(t *testing.T) {
	t.Parallel()

	boundary := Boundary{
		AccountID:           "123456789012",
		Region:              "us-east-1",
		ServiceKind:         "cloudtrail",
		ScopeID:             "aws:123456789012:us-east-1:cloudtrail",
		GenerationID:        "gen-1",
		CollectorInstanceID: "collector-1",
		FencingToken:        7,
		ObservedAt:          time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
	}
	ip := "198.51.100.42"
	ua := "aws-cli/2.15.0"
	ro := true
	env, err := NewCloudTrailActivitySummaryEnvelope(CloudTrailActivitySummaryObservation{
		Boundary:               boundary,
		AnchorFindingUID:       "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/f-1",
		AnchorFindingUpdatedAt: "2026-12-15T11:30:00Z",
		AnchorKind:             awsv1.CloudTrailAnchorKindAccessKeyID,
		AnchorValue:            "ASIAEXAMPLE123456789",
		WindowStart:            "2026-12-15T10:00:00Z",
		WindowEnd:              "2026-12-15T12:30:00Z",
		Events: []awsv1.CloudTrailActivityEvent{{
			EventID:         "evt-1",
			EventTime:       "2026-12-15T11:15:00Z",
			EventSource:     "s3.amazonaws.com",
			EventName:       "GetObject",
			AWSRegion:       "us-east-1",
			SourceIPAddress: &ip,
			UserAgent:       &ua,
			ReadOnly:        &ro,
			ResourceARNs:    []string{"arn:aws:s3:::example-bucket/key"},
		}},
		Truncated:     false,
		SourceService: "guardduty",
	})
	if err != nil {
		t.Fatalf("NewCloudTrailActivitySummaryEnvelope() error = %v", err)
	}
	if env.FactKind != cloud.AWSCloudTrailActivitySummaryFactKind {
		t.Fatalf("FactKind = %q, want %q", env.FactKind, cloud.AWSCloudTrailActivitySummaryFactKind)
	}
	if env.SchemaVersion != cloud.AWSCloudTrailActivitySummarySchemaVersion {
		t.Fatalf("SchemaVersion = %q, want %q", env.SchemaVersion, cloud.AWSCloudTrailActivitySummarySchemaVersion)
	}
	decoded, err := factschema.DecodeAWSCloudTrailActivitySummary(factschema.Envelope{
		FactKind:      env.FactKind,
		SchemaVersion: env.SchemaVersion,
		Payload:       env.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeAWSCloudTrailActivitySummary() error = %v", err)
	}
	if decoded.AnchorFindingUID != "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/f-1" {
		t.Fatalf("AnchorFindingUID = %q", decoded.AnchorFindingUID)
	}
	if len(decoded.Events) != 1 || decoded.Events[0].EventID != "evt-1" {
		t.Fatalf("Events = %+v", decoded.Events)
	}
}

func TestNewCloudTrailActivitySummaryEnvelopeRejectsInvalidWindowOrARN(t *testing.T) {
	t.Parallel()

	boundary := Boundary{
		AccountID:           "123456789012",
		Region:              "us-east-1",
		ServiceKind:         "cloudtrail",
		ScopeID:             "aws:123456789012:us-east-1:cloudtrail",
		GenerationID:        "gen-1",
		CollectorInstanceID: "collector-1",
		FencingToken:        7,
		ObservedAt:          time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
	}

	if _, err := NewCloudTrailActivitySummaryEnvelope(CloudTrailActivitySummaryObservation{
		Boundary:               boundary,
		AnchorFindingUID:       "f-1",
		AnchorFindingUpdatedAt: "2026-12-15T11:30:00Z",
		AnchorKind:             awsv1.CloudTrailAnchorKindAccessKeyID,
		AnchorValue:            "ASIAEXAMPLE123456789",
		WindowStart:            "2026-12-14T10:00:00Z",
		WindowEnd:              "2026-12-15T11:00:00Z", // > 24h
	}); err == nil {
		t.Fatal("expected error for window > 24h")
	}

	if _, err := NewCloudTrailActivitySummaryEnvelope(CloudTrailActivitySummaryObservation{
		Boundary:               boundary,
		AnchorFindingUID:       "f-1",
		AnchorFindingUpdatedAt: "2026-12-15T11:30:00Z",
		AnchorKind:             awsv1.CloudTrailAnchorKindAccessKeyID,
		AnchorValue:            "ASIAEXAMPLE123456789",
		WindowStart:            "2026-12-15T10:00:00Z",
		WindowEnd:              "2026-12-15T12:00:00Z",
		Events: []awsv1.CloudTrailActivityEvent{{
			EventID:      "evt-1",
			EventTime:    "2026-12-15T11:00:00Z",
			EventSource:  "s3.amazonaws.com",
			EventName:    "GetObject",
			AWSRegion:    "us-east-1",
			ResourceARNs: []string{"not-an-arn"},
		}},
	}); err == nil {
		t.Fatal("expected error for non-arn resource_arns entry")
	}
}

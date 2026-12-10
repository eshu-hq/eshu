// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	securityfindingv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityfinding/v1"
)

func trustedAdvisorCheckEnvelope(schemaVersion string, payload map[string]any) Envelope {
	return Envelope{
		FactKind:      FactKindCloudTrustedAdvisorCheck,
		SchemaVersion: schemaVersion,
		Payload:       payload,
	}
}

func trustedAdvisorResourceEnvelope(schemaVersion string, payload map[string]any) Envelope {
	return Envelope{
		FactKind:      FactKindCloudTrustedAdvisorResource,
		SchemaVersion: schemaVersion,
		Payload:       payload,
	}
}

func validTrustedAdvisorCheckPayload() map[string]any {
	return map[string]any{
		"provider":         "aws",
		"account_id":       "123456789012",
		"check_id":         "check-s3-public-access",
		"dedup_key":        "aws:123456789012:ta_check:check-s3-public-access",
		"name":             "Amazon S3 Bucket Permissions",
		"status":           securityfindingv1.TrustedAdvisorStatusError,
		"source":           securityfindingv1.TrustedAdvisorSourceTACheck,
		"error_count":      int64(2),
		"warning_count":    int64(1),
		"ok_count":         int64(14),
		"suppressed_count": int64(0),
	}
}

func validTrustedAdvisorResourcePayload() map[string]any {
	return map[string]any{
		"provider":    "aws",
		"account_id":  "123456789012",
		"check_id":    "check-s3-public-access",
		"resource_id": "ta-res-001",
		"dedup_key":   "aws:123456789012:check-s3-public-access:ta-res-001",
		"status":      securityfindingv1.TrustedAdvisorStatusWarning,
	}
}

func TestDecodeCloudTrustedAdvisorCheck_RoundTripAndValidation(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }

	t.Run("full payload direct and wire JSON", func(t *testing.T) {
		t.Parallel()
		want := securityfindingv1.CloudTrustedAdvisorCheck{
			Provider:            "aws",
			AccountID:           "123456789012",
			CheckID:             "check-s3-public-access",
			DedupKey:            "aws:123456789012:ta_check:check-s3-public-access",
			Name:                "Amazon S3 Bucket Permissions",
			Status:              securityfindingv1.TrustedAdvisorStatusError,
			Source:              securityfindingv1.TrustedAdvisorSourceTACheck,
			ErrorCount:          2,
			WarningCount:        1,
			OKCount:             14,
			SuppressedCount:     0,
			CollectorInstanceID: strPtr("aws-cloud-prod-1"),
			Region:              strPtr("us-east-1"),
			RecommendationARN:   strPtr("arn:aws:trustedadvisor::123456789012:recommendation/rec-001"),
			AWSService:          strPtr("s3"),
			Category:            strPtr("security"),
			Pillars:             []string{"security", "operational_excellence"},
			Description:         strPtr("Checks S3 buckets for open access permissions."),
			RecommendedAction:   strPtr("Enable S3 Block Public Access."),
			LastUpdatedAt:       strPtr("2026-12-10T10:00:00Z"),
			ConsoleURL:          strPtr("https://console.aws.amazon.com/trustedadvisor/home"),
		}
		assertTrustedAdvisorCheckRoundTrip(t, want)
	})

	t.Run("minimal payload omits optionals", func(t *testing.T) {
		t.Parallel()
		want := securityfindingv1.CloudTrustedAdvisorCheck{
			Provider:  "aws",
			AccountID: "123456789012",
			CheckID:   "check-rds-idle",
			DedupKey:  "aws:123456789012:rds:check-rds-idle",
			Name:      "Amazon RDS Idle DB Instances",
			Status:    securityfindingv1.TrustedAdvisorStatusOK,
			Source:    securityfindingv1.TrustedAdvisorSourceRDS,
		}
		payload, err := EncodeCloudTrustedAdvisorCheck(want)
		if err != nil {
			t.Fatalf("EncodeCloudTrustedAdvisorCheck() error = %v", err)
		}
		for _, optKey := range []string{
			"collector_instance_id", "region", "recommendation_arn", "aws_service",
			"category", "pillars", "description", "recommended_action",
			"last_updated_at", "console_url",
		} {
			if _, present := payload[optKey]; present {
				t.Fatalf("absent optional key %q unexpectedly encoded", optKey)
			}
		}
		assertTrustedAdvisorCheckRoundTrip(t, want)
	})

	for _, field := range []string{"provider", "account_id", "check_id", "dedup_key", "name", "status", "source"} {
		field := field
		t.Run("missing/"+field, func(t *testing.T) {
			t.Parallel()
			payload := validTrustedAdvisorCheckPayload()
			delete(payload, field)
			got, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("1.0.0", payload))
			assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorCheck, field, "")
			if !reflect.DeepEqual(got, securityfindingv1.CloudTrustedAdvisorCheck{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
		t.Run("blank/"+field, func(t *testing.T) {
			t.Parallel()
			payload := validTrustedAdvisorCheckPayload()
			payload[field] = "  "
			got, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("1.0.0", payload))
			assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorCheck, "", field)
			if !reflect.DeepEqual(got, securityfindingv1.CloudTrustedAdvisorCheck{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
	}

	for _, field := range []string{"error_count", "warning_count", "ok_count", "suppressed_count"} {
		field := field
		t.Run("missing/"+field, func(t *testing.T) {
			t.Parallel()
			payload := validTrustedAdvisorCheckPayload()
			delete(payload, field)
			got, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("1.0.0", payload))
			assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorCheck, field, "")
			if !reflect.DeepEqual(got, securityfindingv1.CloudTrustedAdvisorCheck{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
		t.Run("negative/"+field, func(t *testing.T) {
			t.Parallel()
			payload := validTrustedAdvisorCheckPayload()
			payload[field] = int64(-1)
			got, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("1.0.0", payload))
			assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorCheck, "", field)
			if !reflect.DeepEqual(got, securityfindingv1.CloudTrustedAdvisorCheck{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
		t.Run("fractional_json_number/"+field, func(t *testing.T) {
			t.Parallel()
			payload := validTrustedAdvisorCheckPayload()
			payload[field] = json.Number("2.5")
			got, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("1.0.0", payload))
			assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorCheck, "", field)
			if !reflect.DeepEqual(got, securityfindingv1.CloudTrustedAdvisorCheck{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
	}

	t.Run("all valid enums accepted", func(t *testing.T) {
		t.Parallel()
		for _, status := range []string{
			securityfindingv1.TrustedAdvisorStatusError,
			securityfindingv1.TrustedAdvisorStatusWarning,
			securityfindingv1.TrustedAdvisorStatusOK,
		} {
			payload := validTrustedAdvisorCheckPayload()
			payload["status"] = status
			if _, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("1.0.0", payload)); err != nil {
				t.Fatalf("status=%q error = %v", status, err)
			}
		}
		for _, src := range []string{
			securityfindingv1.TrustedAdvisorSourceTACheck,
			securityfindingv1.TrustedAdvisorSourceSecurityHub,
			securityfindingv1.TrustedAdvisorSourceRDS,
			securityfindingv1.TrustedAdvisorSourceWellArchitected,
			securityfindingv1.TrustedAdvisorSourceComputeOptimizer,
			securityfindingv1.TrustedAdvisorSourceCostOptimizationHub,
			securityfindingv1.TrustedAdvisorSourceOther,
		} {
			payload := validTrustedAdvisorCheckPayload()
			payload["source"] = src
			if _, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("1.0.0", payload)); err != nil {
				t.Fatalf("source=%q error = %v", src, err)
			}
		}
	})

	for _, tc := range []struct {
		name  string
		field string
		value any
	}{
		{name: "status lowercase", field: "status", value: "ok"},
		{name: "status unknown", field: "status", value: "NOT_AVAILABLE"},
		{name: "source uppercase", field: "source", value: "TA_CHECK"},
		{name: "source unknown", field: "source", value: "inspector2"},
		{name: "last_updated_at invalid", field: "last_updated_at", value: "2026-12-10"},
		{name: "last_updated_at empty", field: "last_updated_at", value: ""},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload := validTrustedAdvisorCheckPayload()
			payload[tc.field] = tc.value
			got, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("1.0.0", payload))
			assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorCheck, "", tc.field)
			if !reflect.DeepEqual(got, securityfindingv1.CloudTrustedAdvisorCheck{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
	}

	t.Run("unsupported major dead-letters", func(t *testing.T) {
		t.Parallel()
		_, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("2.0.0", validTrustedAdvisorCheckPayload()))
		if !errors.Is(err, ErrUnsupportedSchemaMajor) {
			t.Fatalf("error = %v, want errors.Is ErrUnsupportedSchemaMajor", err)
		}
		assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorCheck, "", "")
	})
}

func TestDecodeCloudTrustedAdvisorResource_RoundTripAndValidation(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }

	t.Run("full payload direct and wire JSON", func(t *testing.T) {
		t.Parallel()
		want := securityfindingv1.CloudTrustedAdvisorResource{
			Provider:            "aws",
			AccountID:           "123456789012",
			CheckID:             "check-s3-public-access",
			ResourceID:          "ta-res-001",
			DedupKey:            "aws:123456789012:check-s3-public-access:ta-res-001",
			Status:              securityfindingv1.TrustedAdvisorStatusError,
			CollectorInstanceID: strPtr("aws-cloud-prod-1"),
			Region:              strPtr("us-east-1"),
			RecommendationARN:   strPtr("arn:aws:trustedadvisor::123456789012:recommendation/rec-001"),
			Source:              strPtr(securityfindingv1.TrustedAdvisorSourceSecurityHub),
			AWSService:          strPtr("s3"),
			ResourceType:        strPtr("aws_s3_bucket"),
			ResourceARN:         strPtr("arn:aws:s3:::example-public-bucket"),
			TargetResourceID:    strPtr("example-public-bucket"),
			ExclusionStatus:     strPtr("INCLUDED"),
			IsExcluded:          boolPtr(false),
			CorrelationAnchors:  []string{"arn:aws:s3:::example-public-bucket", "example-public-bucket"},
			Metadata: map[string]string{
				"bucket_name": "example-public-bucket",
				"acl_grant":   "AllUsers",
			},
			LastUpdatedAt: strPtr("2026-12-10T10:15:00Z"),
		}
		assertTrustedAdvisorResourceRoundTrip(t, want)
	})

	t.Run("minimal payload omits optionals and null optional source decodes nil", func(t *testing.T) {
		t.Parallel()
		want := securityfindingv1.CloudTrustedAdvisorResource{
			Provider:   "aws",
			AccountID:  "123456789012",
			CheckID:    "check-s3-public-access",
			ResourceID: "ta-res-002",
			DedupKey:   "aws:123456789012:check-s3-public-access:ta-res-002",
			Status:     securityfindingv1.TrustedAdvisorStatusOK,
		}
		payload, err := EncodeCloudTrustedAdvisorResource(want)
		if err != nil {
			t.Fatalf("EncodeCloudTrustedAdvisorResource() error = %v", err)
		}
		for _, optKey := range []string{
			"collector_instance_id", "region", "recommendation_arn", "source",
			"aws_service", "resource_type", "resource_arn", "target_resource_id",
			"exclusion_status", "is_excluded", "correlation_anchors",
			"metadata", "last_updated_at",
		} {
			if _, present := payload[optKey]; present {
				t.Fatalf("absent optional key %q unexpectedly encoded", optKey)
			}
		}
		assertTrustedAdvisorResourceRoundTrip(t, want)

		payload["source"] = nil
		got, err := DecodeCloudTrustedAdvisorResource(trustedAdvisorResourceEnvelope("1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudTrustedAdvisorResource(null source) error = %v", err)
		}
		if got.Source != nil {
			t.Fatalf("Source = %v, want nil", got.Source)
		}
	})

	for _, field := range []string{"provider", "account_id", "check_id", "resource_id", "dedup_key", "status"} {
		field := field
		t.Run("missing/"+field, func(t *testing.T) {
			t.Parallel()
			payload := validTrustedAdvisorResourcePayload()
			delete(payload, field)
			got, err := DecodeCloudTrustedAdvisorResource(trustedAdvisorResourceEnvelope("1.0.0", payload))
			assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorResource, field, "")
			if !reflect.DeepEqual(got, securityfindingv1.CloudTrustedAdvisorResource{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
		t.Run("blank/"+field, func(t *testing.T) {
			t.Parallel()
			payload := validTrustedAdvisorResourcePayload()
			payload[field] = "\t\n"
			got, err := DecodeCloudTrustedAdvisorResource(trustedAdvisorResourceEnvelope("1.0.0", payload))
			assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorResource, "", field)
			if !reflect.DeepEqual(got, securityfindingv1.CloudTrustedAdvisorResource{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
	}

	for _, tc := range []struct {
		name  string
		field string
		value any
	}{
		{name: "status lowercase", field: "status", value: "warning"},
		{name: "status unknown", field: "status", value: "SUPPRESSED"},
		{name: "source empty", field: "source", value: ""},
		{name: "source unknown", field: "source", value: "guardduty"},
		{name: "last_updated_at invalid", field: "last_updated_at", value: "2026-12-10 10:00:00Z"},
		{name: "last_updated_at empty", field: "last_updated_at", value: ""},
		{name: "metadata nil value rejected", field: "metadata", value: map[string]any{"k": nil}},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload := validTrustedAdvisorResourcePayload()
			payload[tc.field] = tc.value
			got, err := DecodeCloudTrustedAdvisorResource(trustedAdvisorResourceEnvelope("1.0.0", payload))
			assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorResource, "", tc.field)
			if !reflect.DeepEqual(got, securityfindingv1.CloudTrustedAdvisorResource{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
	}

	t.Run("unsupported major dead-letters", func(t *testing.T) {
		t.Parallel()
		_, err := DecodeCloudTrustedAdvisorResource(trustedAdvisorResourceEnvelope("2.0.0", validTrustedAdvisorResourcePayload()))
		if !errors.Is(err, ErrUnsupportedSchemaMajor) {
			t.Fatalf("error = %v, want errors.Is ErrUnsupportedSchemaMajor", err)
		}
		assertStrictKindInputInvalid(t, err, FactKindCloudTrustedAdvisorResource, "", "")
	})
}

func assertTrustedAdvisorCheckRoundTrip(t *testing.T, want securityfindingv1.CloudTrustedAdvisorCheck) {
	t.Helper()

	payload, err := EncodeCloudTrustedAdvisorCheck(want)
	if err != nil {
		t.Fatalf("EncodeCloudTrustedAdvisorCheck() error = %v, want nil", err)
	}
	gotDirect, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("1.0.0", payload))
	if err != nil {
		t.Fatalf("DecodeCloudTrustedAdvisorCheck(direct) error = %v, want nil", err)
	}
	if !reflect.DeepEqual(gotDirect, want) {
		t.Fatalf("direct round trip mismatch:\ngot:  %+v\nwant: %+v", gotDirect, want)
	}
	wire := jsonRoundTripPayload(t, payload)
	gotWire, err := DecodeCloudTrustedAdvisorCheck(trustedAdvisorCheckEnvelope("1.0.0", wire))
	if err != nil {
		t.Fatalf("DecodeCloudTrustedAdvisorCheck(wire) error = %v, want nil", err)
	}
	if !reflect.DeepEqual(gotWire, want) {
		t.Fatalf("wire round trip mismatch:\ngot:  %+v\nwant: %+v", gotWire, want)
	}
}

func assertTrustedAdvisorResourceRoundTrip(t *testing.T, want securityfindingv1.CloudTrustedAdvisorResource) {
	t.Helper()

	payload, err := EncodeCloudTrustedAdvisorResource(want)
	if err != nil {
		t.Fatalf("EncodeCloudTrustedAdvisorResource() error = %v, want nil", err)
	}
	gotDirect, err := DecodeCloudTrustedAdvisorResource(trustedAdvisorResourceEnvelope("1.0.0", payload))
	if err != nil {
		t.Fatalf("DecodeCloudTrustedAdvisorResource(direct) error = %v, want nil", err)
	}
	if !reflect.DeepEqual(gotDirect, want) {
		t.Fatalf("direct round trip mismatch:\ngot:  %+v\nwant: %+v", gotDirect, want)
	}
	wire := jsonRoundTripPayload(t, payload)
	gotWire, err := DecodeCloudTrustedAdvisorResource(trustedAdvisorResourceEnvelope("1.0.0", wire))
	if err != nil {
		t.Fatalf("DecodeCloudTrustedAdvisorResource(wire) error = %v, want nil", err)
	}
	if !reflect.DeepEqual(gotWire, want) {
		t.Fatalf("wire round trip mismatch:\ngot:  %+v\nwant: %+v", gotWire, want)
	}
}

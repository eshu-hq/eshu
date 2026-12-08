// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	securityfindingv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityfinding/v1"
)

func securityFindingEnvelope(schemaVersion string, payload map[string]any) Envelope {
	return Envelope{
		FactKind:      FactKindCloudSecurityFinding,
		SchemaVersion: schemaVersion,
		Payload:       payload,
	}
}

func validSecurityFindingPayload() map[string]any {
	return map[string]any{
		"provider":       "aws",
		"source_service": "guardduty",
		"account_id":     "123456789012",
		"region":         "us-east-1",
		"finding_id":     "finding-001",
		"dedup_key":      "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/finding-001",
		"finding_type":   "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS",
		"severity_label": securityfindingv1.SeverityLabelHigh,
		"record_state":   securityfindingv1.RecordStateActive,
	}
}

func assertSecurityFindingInputInvalid(t *testing.T, err error, wantField, wantSubstr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want *DecodeError (classification=%q field=%q substr=%q)", ClassificationInputInvalid, wantField, wantSubstr)
	}
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("error = %T (%v), want *DecodeError", err, err)
	}
	if decodeErr.FactKind != FactKindCloudSecurityFinding {
		t.Fatalf("DecodeError.FactKind = %q, want %q", decodeErr.FactKind, FactKindCloudSecurityFinding)
	}
	if decodeErr.Classification != ClassificationInputInvalid {
		t.Fatalf("DecodeError.Classification = %q, want %q", decodeErr.Classification, ClassificationInputInvalid)
	}
	if wantField != "" && decodeErr.Field != wantField {
		t.Fatalf("DecodeError.Field = %q, want %q", decodeErr.Field, wantField)
	}
	if wantSubstr != "" && !strings.Contains(decodeErr.Error(), wantSubstr) {
		t.Fatalf("DecodeError.Error() = %q, want substring %q", decodeErr.Error(), wantSubstr)
	}
}

func TestDecodeCloudSecurityFinding_RoundTripFullAndMinimal(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	i64Ptr := func(v int64) *int64 { return &v }
	f64Ptr := func(v float64) *float64 { return &v }
	boolPtr := func(b bool) *bool { return &b }

	t.Run("full payload direct and wire JSON", func(t *testing.T) {
		t.Parallel()
		want := securityfindingv1.CloudSecurityFinding{
			Provider:            "aws",
			SourceService:       "guardduty",
			AccountID:           "123456789012",
			Region:              "us-east-1",
			FindingID:           "finding-001",
			DedupKey:            "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/finding-001",
			FindingType:         "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS",
			SeverityLabel:       securityfindingv1.SeverityLabelCritical,
			RecordState:         securityfindingv1.RecordStateActive,
			CollectorInstanceID: strPtr("aws-cloud-prod-1"),
			ProductName:         strPtr("GuardDuty"),
			FindingARN:          strPtr("arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/finding-001"),
			DetectorID:          strPtr("det-1"),
			Category:            strPtr(securityfindingv1.CategoryThreat),
			Title:               strPtr("Instance credentials used outside AWS"),
			SeverityScore:       f64Ptr(92.5),
			WorkflowStatus:      strPtr(securityfindingv1.WorkflowStatusNotified),
			FirstSeenAt:         strPtr("2026-12-08T17:00:00Z"),
			LastSeenAt:          strPtr("2026-12-08T17:30:00.123456Z"),
			EventCount:          i64Ptr(4),
			ActionType:          strPtr("AWS_API_CALL"),
			ActionSummary: &securityfindingv1.ActionSummary{
				ServiceName: strPtr("s3"),
				Operation:   strPtr("ListBuckets"),
				Direction:   strPtr("OUTBOUND"),
				Protocol:    strPtr("TCP"),
				RemotePort:  i64Ptr(443),
				Domain:      strPtr("s3.us-east-1.amazonaws.com"),
				Blocked:     boolPtr(false),
			},
			ActorSummary: &securityfindingv1.ActorSummary{
				PrincipalARN:  strPtr("arn:aws:iam::123456789012:role/app-role"),
				PrincipalType: strPtr("AssumedRole"),
				AccessKeyID:   strPtr("ASIAEXAMPLEKEYID1234"),
				RemoteIP:      strPtr("198.51.100.42"),
				RemoteASN:     strPtr("AS64512"),
				RemoteCountry: strPtr("US"),
				UserAgent:     strPtr("aws-cli/2.15.0"),
			},
			AffectedResources: []securityfindingv1.AffectedResource{
				{
					ResourceType:       strPtr("aws_ec2_instance"),
					ResourceID:         strPtr("i-0123456789abcdef0"),
					ResourceARN:        strPtr("arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0"),
					CorrelationAnchors: []string{"i-0123456789abcdef0"},
				},
			},
			ConsoleURL: strPtr("https://console.aws.amazon.com/guardduty/home?region=us-east-1#/findings"),
		}
		assertSecurityFindingRoundTrip(t, want)
	})

	t.Run("minimal required only leaves optionals nil", func(t *testing.T) {
		t.Parallel()
		want := securityfindingv1.CloudSecurityFinding{
			Provider:      "aws",
			SourceService: "securityhub",
			AccountID:     "123456789012",
			Region:        "us-west-2",
			FindingID:     "finding-002",
			DedupKey:      "arn:aws:securityhub:us-west-2:123456789012:finding/finding-002",
			FindingType:   "Software and Configuration Checks/AWS Foundational Security Best Practices",
			SeverityLabel: securityfindingv1.SeverityLabelInformational,
			RecordState:   securityfindingv1.RecordStateArchived,
		}
		payload, err := EncodeCloudSecurityFinding(want)
		if err != nil {
			t.Fatalf("EncodeCloudSecurityFinding() error = %v", err)
		}
		for _, optKey := range []string{
			"collector_instance_id", "product_name", "finding_arn", "detector_id",
			"category", "title", "severity_score", "workflow_status",
			"first_seen_at", "last_seen_at", "event_count", "action_type",
			"action_summary", "actor_summary", "affected_resources", "console_url",
		} {
			if _, present := payload[optKey]; present {
				t.Fatalf("absent optional key %q unexpectedly encoded", optKey)
			}
		}
		got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudSecurityFinding() error = %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round-trip mismatch:\ngot:  %#v\nwant: %#v", got, want)
		}
	})

	t.Run("optional explicit zero values survive distinct from nil", func(t *testing.T) {
		t.Parallel()
		want := securityfindingv1.CloudSecurityFinding{
			Provider:      "aws",
			SourceService: "inspector2",
			AccountID:     "123456789012",
			Region:        "us-east-1",
			FindingID:     "finding-003",
			DedupKey:      "arn:aws:inspector2:us-east-1:123456789012:finding/finding-003",
			FindingType:   "PACKAGE_VULNERABILITY",
			SeverityLabel: securityfindingv1.SeverityLabelLow,
			RecordState:   securityfindingv1.RecordStateActive,
			SeverityScore: f64Ptr(0),
			EventCount:    i64Ptr(0),
			ActionSummary: &securityfindingv1.ActionSummary{
				RemotePort: i64Ptr(0),
				Blocked:    boolPtr(false),
			},
		}
		assertSecurityFindingRoundTrip(t, want)
	})

	t.Run("unknown extra keys are tolerated under open-object contract", func(t *testing.T) {
		t.Parallel()
		payload := validSecurityFindingPayload()
		payload["future_provider_extension"] = map[string]any{"extra": true}
		payload["action_summary"] = map[string]any{
			"service_name":       "sts",
			"future_action_attr": "ignored",
		}
		got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudSecurityFinding(unknown extra keys) error = %v, want nil", err)
		}
		if got.ActionSummary == nil || got.ActionSummary.ServiceName == nil || *got.ActionSummary.ServiceName != "sts" {
			t.Fatalf("ActionSummary = %#v, want ServiceName=sts", got.ActionSummary)
		}
	})
}

func TestDecodeCloudSecurityFinding_JSONNumberAndBoundaries(t *testing.T) {
	t.Parallel()

	payload := validSecurityFindingPayload()
	payload["severity_score"] = json.Number("100.0")
	payload["event_count"] = json.Number("0")
	payload["action_summary"] = map[string]any{
		"remote_port": json.Number("443"),
	}
	got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
	if err != nil {
		t.Fatalf("DecodeCloudSecurityFinding(valid json.Number bounds) error = %v", err)
	}
	if got.SeverityScore == nil || *got.SeverityScore != 100.0 {
		t.Fatalf("SeverityScore = %v, want 100.0", got.SeverityScore)
	}
	if got.EventCount == nil || *got.EventCount != 0 {
		t.Fatalf("EventCount = %v, want 0", got.EventCount)
	}
	if got.ActionSummary == nil || got.ActionSummary.RemotePort == nil || *got.ActionSummary.RemotePort != 443 {
		t.Fatalf("RemotePort = %v, want 443", got.ActionSummary)
	}
}

func TestDecodeCloudSecurityFinding_RejectsMissingNullAndBlankRequiredFields(t *testing.T) {
	t.Parallel()

	requiredFields := []string{
		"provider",
		"source_service",
		"account_id",
		"region",
		"finding_id",
		"dedup_key",
		"finding_type",
		"severity_label",
		"record_state",
	}

	for _, field := range requiredFields {
		field := field
		t.Run("missing/"+field, func(t *testing.T) {
			t.Parallel()
			payload := validSecurityFindingPayload()
			delete(payload, field)
			got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
			assertSecurityFindingInputInvalid(t, err, field, "")
			if !reflect.DeepEqual(got, securityfindingv1.CloudSecurityFinding{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})

		t.Run("null/"+field, func(t *testing.T) {
			t.Parallel()
			payload := validSecurityFindingPayload()
			payload[field] = nil
			got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
			assertSecurityFindingInputInvalid(t, err, field, "")
			if !reflect.DeepEqual(got, securityfindingv1.CloudSecurityFinding{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})

		for _, blankCase := range []struct {
			name string
			val  string
		}{
			{name: "empty", val: ""},
			{name: "whitespace", val: "   \t\n"},
		} {
			blankCase := blankCase
			t.Run(blankCase.name+"/"+field, func(t *testing.T) {
				t.Parallel()
				payload := validSecurityFindingPayload()
				payload[field] = blankCase.val
				got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
				assertSecurityFindingInputInvalid(t, err, "", field)
				if !reflect.DeepEqual(got, securityfindingv1.CloudSecurityFinding{}) {
					t.Fatalf("got non-zero struct on error: %#v", got)
				}
			})
		}
	}
}

func TestDecodeCloudSecurityFinding_ValidatesClosedEnums(t *testing.T) {
	t.Parallel()

	t.Run("all valid enum members accepted", func(t *testing.T) {
		t.Parallel()
		for _, sev := range []string{
			securityfindingv1.SeverityLabelCritical,
			securityfindingv1.SeverityLabelHigh,
			securityfindingv1.SeverityLabelMedium,
			securityfindingv1.SeverityLabelLow,
			securityfindingv1.SeverityLabelInformational,
		} {
			payload := validSecurityFindingPayload()
			payload["severity_label"] = sev
			got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
			if err != nil {
				t.Fatalf("severity_label=%q error = %v", sev, err)
			}
			if got.SeverityLabel != sev {
				t.Fatalf("SeverityLabel = %q, want %q", got.SeverityLabel, sev)
			}
		}

		for _, state := range []string{
			securityfindingv1.RecordStateActive,
			securityfindingv1.RecordStateArchived,
		} {
			payload := validSecurityFindingPayload()
			payload["record_state"] = state
			got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
			if err != nil {
				t.Fatalf("record_state=%q error = %v", state, err)
			}
			if got.RecordState != state {
				t.Fatalf("RecordState = %q, want %q", got.RecordState, state)
			}
		}

		for _, cat := range []string{
			securityfindingv1.CategoryThreat,
			securityfindingv1.CategoryPosture,
			securityfindingv1.CategoryVulnerability,
			securityfindingv1.CategoryHealth,
		} {
			payload := validSecurityFindingPayload()
			payload["category"] = cat
			got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
			if err != nil {
				t.Fatalf("category=%q error = %v", cat, err)
			}
			if got.Category == nil || *got.Category != cat {
				t.Fatalf("Category = %v, want %q", got.Category, cat)
			}
		}

		for _, wf := range []string{
			securityfindingv1.WorkflowStatusNew,
			securityfindingv1.WorkflowStatusNotified,
			securityfindingv1.WorkflowStatusSuppressed,
			securityfindingv1.WorkflowStatusResolved,
		} {
			payload := validSecurityFindingPayload()
			payload["workflow_status"] = wf
			got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
			if err != nil {
				t.Fatalf("workflow_status=%q error = %v", wf, err)
			}
			if got.WorkflowStatus == nil || *got.WorkflowStatus != wf {
				t.Fatalf("WorkflowStatus = %v, want %q", got.WorkflowStatus, wf)
			}
		}
	})

	t.Run("invalid enum members rejected", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name  string
			field string
			value any
		}{
			{name: "severity_label lowercase", field: "severity_label", value: "high"},
			{name: "severity_label unknown", field: "severity_label", value: "UNKNOWN"},
			{name: "record_state lowercase", field: "record_state", value: "active"},
			{name: "record_state unknown", field: "record_state", value: "DELETED"},
			{name: "category uppercase", field: "category", value: "THREAT"},
			{name: "category empty", field: "category", value: ""},
			{name: "category unknown", field: "category", value: "compliance"},
			{name: "workflow_status lowercase", field: "workflow_status", value: "new"},
			{name: "workflow_status empty", field: "workflow_status", value: ""},
			{name: "workflow_status unknown", field: "workflow_status", value: "DISMISSED"},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				payload := validSecurityFindingPayload()
				payload[tc.field] = tc.value
				got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
				assertSecurityFindingInputInvalid(t, err, "", tc.field)
				if !reflect.DeepEqual(got, securityfindingv1.CloudSecurityFinding{}) {
					t.Fatalf("got non-zero struct on error: %#v", got)
				}
			})
		}
	})

	t.Run("explicit null optional enum decodes to nil", func(t *testing.T) {
		t.Parallel()
		payload := validSecurityFindingPayload()
		payload["category"] = nil
		payload["workflow_status"] = nil
		got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudSecurityFinding(null optional enums) error = %v", err)
		}
		if got.Category != nil || got.WorkflowStatus != nil {
			t.Fatalf("Category=%v WorkflowStatus=%v, want both nil", got.Category, got.WorkflowStatus)
		}
	})
}

func TestDecodeCloudSecurityFinding_ValidatesNumericBoundsAndTimestamps(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		field string
		value any
	}{
		{name: "severity_score negative", field: "severity_score", value: -0.1},
		{name: "severity_score above 100", field: "severity_score", value: 100.1},
		{name: "severity_score NaN", field: "severity_score", value: math.NaN()},
		{name: "severity_score +Inf", field: "severity_score", value: math.Inf(1)},
		{name: "severity_score -Inf", field: "severity_score", value: math.Inf(-1)},
		{name: "severity_score json.Number above 100", field: "severity_score", value: json.Number("101")},
		{name: "event_count negative", field: "event_count", value: int64(-1)},
		{name: "event_count negative json.Number", field: "event_count", value: json.Number("-1")},
		{name: "event_count fractional json.Number", field: "event_count", value: json.Number("1.5")},
		{name: "first_seen_at date only", field: "first_seen_at", value: "2026-12-08"},
		{name: "first_seen_at space separator", field: "first_seen_at", value: "2026-12-08 17:00:00Z"},
		{name: "first_seen_at empty", field: "first_seen_at", value: ""},
		{name: "last_seen_at invalid", field: "last_seen_at", value: "not-rfc3339"},
		{name: "last_seen_at empty", field: "last_seen_at", value: ""},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload := validSecurityFindingPayload()
			payload[tc.field] = tc.value
			got, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
			assertSecurityFindingInputInvalid(t, err, "", tc.field)
			if !reflect.DeepEqual(got, securityfindingv1.CloudSecurityFinding{}) {
				t.Fatalf("got non-zero struct on error: %#v", got)
			}
		})
	}
}

func TestDecodeCloudSecurityFinding_UnsupportedMajorDeadLetters(t *testing.T) {
	t.Parallel()

	_, err := DecodeCloudSecurityFinding(securityFindingEnvelope("2.0.0", validSecurityFindingPayload()))
	if !errors.Is(err, ErrUnsupportedSchemaMajor) {
		t.Fatalf("error = %v, want errors.Is ErrUnsupportedSchemaMajor", err)
	}
	assertSecurityFindingInputInvalid(t, err, "", "")
}

func assertSecurityFindingRoundTrip(t *testing.T, want securityfindingv1.CloudSecurityFinding) {
	t.Helper()

	payload, err := EncodeCloudSecurityFinding(want)
	if err != nil {
		t.Fatalf("EncodeCloudSecurityFinding() error = %v, want nil", err)
	}
	gotDirect, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
	if err != nil {
		t.Fatalf("DecodeCloudSecurityFinding(direct) error = %v, want nil", err)
	}
	if !reflect.DeepEqual(gotDirect, want) {
		t.Fatalf("direct round trip mismatch:\ngot:  %+v\nwant: %+v", gotDirect, want)
	}
	wire := jsonRoundTripPayload(t, payload)
	gotWire, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", wire))
	if err != nil {
		t.Fatalf("DecodeCloudSecurityFinding(wire) error = %v, want nil", err)
	}
	if !reflect.DeepEqual(gotWire, want) {
		t.Fatalf("wire round trip mismatch:\ngot:  %+v\nwant: %+v", gotWire, want)
	}
}

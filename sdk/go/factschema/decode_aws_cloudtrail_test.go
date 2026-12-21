// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	awsv1 "github.com/eshu-hq/eshu/sdk/go/factschema/aws/v1"
)

func cloudTrailActivityEventPayload() map[string]any {
	return map[string]any{
		"event_id":           "11111111-2222-3333-4444-555555555555",
		"event_time":         "2026-12-15T11:15:00Z",
		"event_source":       "s3.amazonaws.com",
		"event_name":         "GetObject",
		"aws_region":         "us-east-1",
		"source_ip_address":  "198.51.100.42",
		"user_agent":         "aws-cli/2.15.0",
		"error_code":         "AccessDenied",
		"read_only":          true,
		"user_identity_type": "AssumedRole",
		"user_identity_arn":  "arn:aws:sts::123456789012:assumed-role/example-role/alice@example.com",
		"principal_id":       "AROAEXAMPLEPRINCIPAL:alice@example.com",
		"access_key_id":      "ASIAEXAMPLEKEYID1234",
		"resource_arns":      []any{"arn:aws:s3:::example-bucket"},
	}
}

func cloudTrailActivitySummaryPayload() map[string]any {
	return map[string]any{
		"account_id":                "123456789012",
		"region":                    "us-east-1",
		"anchor_finding_uid":        "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/finding-001",
		"anchor_finding_updated_at": "2026-12-15T12:00:00Z",
		"anchor_kind":               awsv1.CloudTrailAnchorKindAccessKeyID,
		"anchor_value":              "ASIAEXAMPLEKEYID1234",
		"window_start":              "2026-12-15T10:30:00Z",
		"window_end":                "2026-12-15T12:30:00Z",
		"events":                    []any{cloudTrailActivityEventPayload()},
		"truncated":                 false,
	}
}

func decodeCloudTrailActivitySummaryPayload(payload map[string]any) (awsv1.CloudTrailActivitySummary, error) {
	return DecodeAWSCloudTrailActivitySummary(Envelope{
		FactKind:      FactKindAWSCloudTrailActivitySummary,
		SchemaVersion: "1.0.0",
		Payload:       payload,
	})
}

func requireCloudTrailActivityRejected(t *testing.T, got awsv1.CloudTrailActivitySummary, err error) *DecodeError {
	t.Helper()
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("DecodeAWSCloudTrailActivitySummary() error = %v, want *DecodeError", err)
	}
	if decodeErr.Classification != ClassificationInputInvalid {
		t.Fatalf("Classification = %q, want %q", decodeErr.Classification, ClassificationInputInvalid)
	}
	if decodeErr.FactKind != FactKindAWSCloudTrailActivitySummary {
		t.Fatalf("FactKind = %q, want %q", decodeErr.FactKind, FactKindAWSCloudTrailActivitySummary)
	}
	if !reflect.DeepEqual(got, awsv1.CloudTrailActivitySummary{}) {
		t.Fatalf("decoded = %#v, want zero value on rejection", got)
	}
	return decodeErr
}

func TestEncodeDecodeAWSCloudTrailActivitySummaryRoundTrip(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }

	for _, anchorKind := range []string{
		awsv1.CloudTrailAnchorKindAccessKeyID,
		awsv1.CloudTrailAnchorKindPrincipalARN,
	} {
		t.Run("full_"+anchorKind, func(t *testing.T) {
			t.Parallel()

			want := awsv1.CloudTrailActivitySummary{
				AccountID:              "123456789012",
				Region:                 "us-east-1",
				AnchorFindingUID:       "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/f1",
				AnchorFindingUpdatedAt: "2026-12-15T12:00:00Z",
				AnchorKind:             anchorKind,
				AnchorValue:            "ASIAEXAMPLEKEYID1234",
				WindowStart:            "2026-12-15T10:30:00Z",
				WindowEnd:              "2026-12-15T12:30:00Z",
				Events: []awsv1.CloudTrailActivityEvent{
					{
						EventID:          "evt-1",
						EventTime:        "2026-12-15T11:15:00Z",
						EventSource:      "sts.amazonaws.com",
						EventName:        "AssumeRole",
						AWSRegion:        "us-east-1",
						SourceIPAddress:  strPtr("198.51.100.42"),
						UserAgent:        strPtr("aws-sdk-go-v2/1.30.0"),
						ErrorCode:        strPtr("AccessDenied"),
						ReadOnly:         boolPtr(false),
						UserIdentityType: strPtr("AssumedRole"),
						UserIdentityARN:  strPtr("arn:aws:sts::123456789012:assumed-role/app/alice"),
						PrincipalID:      strPtr("AROAEXAMPLE:alice"),
						AccessKeyID:      strPtr("ASIAEXAMPLEKEYID1234"),
						ResourceARNs:     []string{"arn:aws:iam::123456789012:role/admin"},
					},
				},
				Truncated:           true,
				CollectorInstanceID: strPtr("collector-aws-1"),
				SourceService:       strPtr("guardduty"),
			}

			payload, err := EncodeAWSCloudTrailActivitySummary(want)
			if err != nil {
				t.Fatalf("EncodeAWSCloudTrailActivitySummary() error = %v", err)
			}
			got, err := decodeCloudTrailActivitySummaryPayload(payload)
			if err != nil {
				t.Fatalf("DecodeAWSCloudTrailActivitySummary() error = %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("round trip mismatch:\ngot:  %#v\nwant: %#v", got, want)
			}
		})
	}

	t.Run("nil events normalized to empty slice on encode", func(t *testing.T) {
		t.Parallel()

		input := awsv1.CloudTrailActivitySummary{
			AccountID:              "123456789012",
			Region:                 "us-east-1",
			AnchorFindingUID:       "finding-1",
			AnchorFindingUpdatedAt: "2026-12-15T12:00:00Z",
			AnchorKind:             awsv1.CloudTrailAnchorKindPrincipalARN,
			AnchorValue:            "arn:aws:iam::123456789012:role/app",
			WindowStart:            "2026-12-15T10:00:00Z",
			WindowEnd:              "2026-12-15T12:00:00Z",
			Events:                 nil,
			Truncated:              false,
		}
		payload, err := EncodeAWSCloudTrailActivitySummary(input)
		if err != nil {
			t.Fatalf("EncodeAWSCloudTrailActivitySummary() error = %v", err)
		}
		if payload["events"] == nil {
			t.Fatal("payload[events] = nil, want empty slice")
		}
		if _, present := payload["collector_instance_id"]; present {
			t.Fatal("absent collector_instance_id unexpectedly encoded")
		}
		if _, present := payload["source_service"]; present {
			t.Fatal("absent source_service unexpectedly encoded")
		}
		got, err := decodeCloudTrailActivitySummaryPayload(payload)
		if err != nil {
			t.Fatalf("DecodeAWSCloudTrailActivitySummary() error = %v", err)
		}
		if got.Events == nil || len(got.Events) != 0 {
			t.Fatalf("got.Events = %#v, want non-nil empty slice", got.Events)
		}
	})
}

func TestDecodeAWSCloudTrailActivitySummaryRejectsMissingOrNullRequiredFields(t *testing.T) {
	t.Parallel()

	required := []string{
		"account_id",
		"region",
		"anchor_finding_uid",
		"anchor_finding_updated_at",
		"anchor_kind",
		"anchor_value",
		"window_start",
		"window_end",
		"events",
		"truncated",
	}
	for _, field := range required {
		for _, mode := range []string{"absent", "null"} {
			t.Run(field+"_"+mode, func(t *testing.T) {
				t.Parallel()

				payload := cloudTrailActivitySummaryPayload()
				if mode == "absent" {
					delete(payload, field)
				} else {
					payload[field] = nil
				}
				got, err := decodeCloudTrailActivitySummaryPayload(payload)
				decodeErr := requireCloudTrailActivityRejected(t, got, err)
				if decodeErr.Field != field || !strings.Contains(err.Error(), fmt.Sprintf(": missing required field %q", field)) {
					t.Fatalf("Field=%q err=%q, want missing required field %q", decodeErr.Field, err, field)
				}
			})
		}
	}
}

func TestDecodeAWSCloudTrailActivitySummaryRejectsInvalidValuesAndBounds(t *testing.T) {
	t.Parallel()

	t.Run("blank summary strings", func(t *testing.T) {
		t.Parallel()
		for _, field := range []string{
			"account_id",
			"region",
			"anchor_finding_uid",
			"anchor_finding_updated_at",
			"anchor_value",
			"window_start",
			"window_end",
		} {
			for name, val := range map[string]string{"empty": "", "whitespace": "   "} {
				t.Run(field+"_"+name, func(t *testing.T) {
					t.Parallel()
					payload := cloudTrailActivitySummaryPayload()
					payload[field] = val
					got, err := decodeCloudTrailActivitySummaryPayload(payload)
					decodeErr := requireCloudTrailActivityRejected(t, got, err)
					if decodeErr.Field != field {
						t.Fatalf("Field = %q, want %q", decodeErr.Field, field)
					}
					if want := fmt.Sprintf(`: invalid field %q: field %q: must be non-empty`, field, field); !strings.Contains(err.Error(), want) {
						t.Fatalf("error = %q, want substring %q", err, want)
					}
				})
			}
		}
	})

	t.Run("invalid anchor_kind", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name      string
			val       any
			wantField string
		}{
			{"empty", "", "anchor_kind"},
			{"unknown", "user_name", "anchor_kind"},
			{"wrong_case", "Access_Key_ID", "anchor_kind"},
			{"whitespace", " access_key_id ", "anchor_kind"},
			{"wrong_type", 42, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				payload := cloudTrailActivitySummaryPayload()
				payload["anchor_kind"] = tc.val
				got, err := decodeCloudTrailActivitySummaryPayload(payload)
				decodeErr := requireCloudTrailActivityRejected(t, got, err)
				if decodeErr.Field != tc.wantField {
					t.Fatalf("Field = %q, want %q", decodeErr.Field, tc.wantField)
				}
			})
		}
	})

	t.Run("timestamps and window order", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			mutate func(map[string]any)
			want   string
		}{
			{
				name:   "bad window_start",
				mutate: func(p map[string]any) { p["window_start"] = "not-a-timestamp" },
				want:   `field "window_start": must be RFC3339`,
			},
			{
				name:   "bad window_end",
				mutate: func(p map[string]any) { p["window_end"] = "2026-12-15" },
				want:   `field "window_end": must be RFC3339`,
			},
			{
				name: "window_end before window_start",
				mutate: func(p map[string]any) {
					p["window_start"] = "2026-12-15T12:30:00Z"
					p["window_end"] = "2026-12-15T10:30:00Z"
				},
				want: `field "window_end": must not precede window_start`,
			},
			{
				name: "bad event_time",
				mutate: func(p map[string]any) {
					ev := cloudTrailActivityEventPayload()
					ev["event_time"] = "yesterday"
					p["events"] = []any{ev}
				},
				want: `field "events[0].event_time": must be RFC3339`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				payload := cloudTrailActivitySummaryPayload()
				tc.mutate(payload)
				got, err := decodeCloudTrailActivitySummaryPayload(payload)
				_ = requireCloudTrailActivityRejected(t, got, err)
				if !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %q, want substring %q", err, tc.want)
				}
			})
		}
	})

	t.Run("blank required event fields", func(t *testing.T) {
		t.Parallel()
		for _, field := range []string{"event_id", "event_time", "event_source", "event_name", "aws_region"} {
			t.Run(field, func(t *testing.T) {
				t.Parallel()
				payload := cloudTrailActivitySummaryPayload()
				ev := cloudTrailActivityEventPayload()
				ev[field] = "  "
				payload["events"] = []any{ev}
				got, err := decodeCloudTrailActivitySummaryPayload(payload)
				_ = requireCloudTrailActivityRejected(t, got, err)
				if want := `field "events[0].` + field + `": must be non-empty`; !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %q, want substring %q", err, want)
				}
			})
		}
	})

	t.Run("events max cap 50 accepted and 51 rejected", func(t *testing.T) {
		t.Parallel()
		makeEvents := func(n int) []any {
			out := make([]any, n)
			for i := range n {
				ev := cloudTrailActivityEventPayload()
				ev["event_id"] = fmt.Sprintf("evt-%d", i)
				out[i] = ev
			}
			return out
		}

		atCap := cloudTrailActivitySummaryPayload()
		atCap["events"] = makeEvents(awsv1.CloudTrailActivityMaxEvents)
		if got, err := decodeCloudTrailActivitySummaryPayload(atCap); err != nil || len(got.Events) != awsv1.CloudTrailActivityMaxEvents {
			t.Fatalf("50 events decode = (len=%d, err=%v), want (50, nil)", len(got.Events), err)
		}

		overCap := cloudTrailActivitySummaryPayload()
		overCap["events"] = makeEvents(awsv1.CloudTrailActivityMaxEvents + 1)
		got, err := decodeCloudTrailActivitySummaryPayload(overCap)
		_ = requireCloudTrailActivityRejected(t, got, err)
		if !strings.Contains(err.Error(), `field "events": exceeds maximum of 50`) {
			t.Fatalf("error = %q, want max events error", err)
		}
	})

	t.Run("user_agent max 256 runes accepted and 257 rejected", func(t *testing.T) {
		t.Parallel()
		// Use multi-byte runes to confirm rune (not byte) counting.
		atCap := cloudTrailActivitySummaryPayload()
		evAt := cloudTrailActivityEventPayload()
		evAt["user_agent"] = strings.Repeat("é", awsv1.CloudTrailActivityMaxUserAgentRunes)
		atCap["events"] = []any{evAt}
		if _, err := decodeCloudTrailActivitySummaryPayload(atCap); err != nil {
			t.Fatalf("256-rune user_agent decode error = %v, want nil", err)
		}

		overCap := cloudTrailActivitySummaryPayload()
		evOver := cloudTrailActivityEventPayload()
		evOver["user_agent"] = strings.Repeat("é", awsv1.CloudTrailActivityMaxUserAgentRunes+1)
		overCap["events"] = []any{evOver}
		got, err := decodeCloudTrailActivitySummaryPayload(overCap)
		_ = requireCloudTrailActivityRejected(t, got, err)
		if !strings.Contains(err.Error(), `field "events[0].user_agent": exceeds maximum of 256 runes`) {
			t.Fatalf("error = %q, want max user_agent runes error", err)
		}
	})

	t.Run("resource_arns max 10 accepted and 11 rejected", func(t *testing.T) {
		t.Parallel()
		makeARNs := func(n int) []any {
			out := make([]any, n)
			for i := range n {
				out[i] = fmt.Sprintf("arn:aws:s3:::bucket-%d", i)
			}
			return out
		}

		atCap := cloudTrailActivitySummaryPayload()
		evAt := cloudTrailActivityEventPayload()
		evAt["resource_arns"] = makeARNs(awsv1.CloudTrailActivityMaxResourceARNs)
		atCap["events"] = []any{evAt}
		if _, err := decodeCloudTrailActivitySummaryPayload(atCap); err != nil {
			t.Fatalf("10 resource_arns decode error = %v, want nil", err)
		}

		overCap := cloudTrailActivitySummaryPayload()
		evOver := cloudTrailActivityEventPayload()
		evOver["resource_arns"] = makeARNs(awsv1.CloudTrailActivityMaxResourceARNs + 1)
		overCap["events"] = []any{evOver}
		got, err := decodeCloudTrailActivitySummaryPayload(overCap)
		_ = requireCloudTrailActivityRejected(t, got, err)
		if !strings.Contains(err.Error(), `field "events[0].resource_arns": exceeds maximum of 10`) {
			t.Fatalf("error = %q, want max resource_arns error", err)
		}

		blankARN := cloudTrailActivitySummaryPayload()
		evBlank := cloudTrailActivityEventPayload()
		evBlank["resource_arns"] = []any{"   "}
		blankARN["events"] = []any{evBlank}
		got, err = decodeCloudTrailActivitySummaryPayload(blankARN)
		_ = requireCloudTrailActivityRejected(t, got, err)
		if !strings.Contains(err.Error(), `field "events[0].resource_arns[0]": must be non-empty`) {
			t.Fatalf("error = %q, want blank resource_arn error", err)
		}

		nonARN := cloudTrailActivitySummaryPayload()
		evNonARN := cloudTrailActivityEventPayload()
		evNonARN["resource_arns"] = []any{"not-an-arn-secret-value"}
		nonARN["events"] = []any{evNonARN}
		got, err = decodeCloudTrailActivitySummaryPayload(nonARN)
		_ = requireCloudTrailActivityRejected(t, got, err)
		if !strings.Contains(err.Error(), `field "events[0].resource_arns[0]": must be an AWS ARN`) {
			t.Fatalf("error = %q, want non-ARN resource_arns error", err)
		}
	})

	t.Run("window max 24h accepted and over 24h rejected", func(t *testing.T) {
		t.Parallel()

		atCap := cloudTrailActivitySummaryPayload()
		atCap["window_start"] = "2026-12-14T12:00:00Z"
		atCap["window_end"] = "2026-12-15T12:00:00Z"
		if _, err := decodeCloudTrailActivitySummaryPayload(atCap); err != nil {
			t.Fatalf("24h window decode error = %v, want nil", err)
		}

		overCap := cloudTrailActivitySummaryPayload()
		overCap["window_start"] = "2026-12-14T12:00:00Z"
		overCap["window_end"] = "2026-12-15T12:00:01Z"
		got, err := decodeCloudTrailActivitySummaryPayload(overCap)
		_ = requireCloudTrailActivityRejected(t, got, err)
		if !strings.Contains(err.Error(), `field "window_end": window exceeds maximum of 24h0m0s`) {
			t.Fatalf("error = %q, want window max error", err)
		}
	})
}

func TestDecodeAWSCloudTrailActivitySummaryDropsForbiddenRawKeys(t *testing.T) {
	t.Parallel()

	payload := cloudTrailActivitySummaryPayload()
	ev := cloudTrailActivityEventPayload()
	ev["requestParameters"] = map[string]any{"secret": "CANARY_REQ"}
	ev["responseElements"] = map[string]any{"token": "CANARY_RESP"}
	ev["additionalEventData"] = map[string]any{"data": "CANARY_EXTRA"}
	ev["errorMessage"] = "CANARY_ERR_MSG"
	ev["CloudTrailEvent"] = `{"raw":"CANARY_RAW"}`
	payload["events"] = []any{ev}
	payload["cloud_trail_event"] = "CANARY_TOP_RAW"

	got, err := decodeCloudTrailActivitySummaryPayload(payload)
	if err != nil {
		t.Fatalf("DecodeAWSCloudTrailActivitySummary() error = %v, want nil", err)
	}
	reEncoded, err := EncodeAWSCloudTrailActivitySummary(got)
	if err != nil {
		t.Fatalf("EncodeAWSCloudTrailActivitySummary() error = %v", err)
	}
	raw, err := json.Marshal(reEncoded)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	for _, canary := range []string{"CANARY_REQ", "CANARY_RESP", "CANARY_EXTRA", "CANARY_ERR_MSG", "CANARY_RAW", "CANARY_TOP_RAW"} {
		if bytes.Contains(raw, []byte(canary)) {
			t.Fatalf("re-encoded payload leaked forbidden canary %q: %s", canary, raw)
		}
	}
}

func TestDecodeAWSCloudTrailActivitySummaryRejectsUnsupportedMajor(t *testing.T) {
	t.Parallel()

	_, err := DecodeAWSCloudTrailActivitySummary(Envelope{
		FactKind:      FactKindAWSCloudTrailActivitySummary,
		SchemaVersion: "2.0.0",
		Payload:       cloudTrailActivitySummaryPayload(),
	})
	if !errors.Is(err, ErrUnsupportedSchemaMajor) {
		t.Fatalf("DecodeAWSCloudTrailActivitySummary() error = %v, want ErrUnsupportedSchemaMajor", err)
	}
}

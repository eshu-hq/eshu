// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	awsv1 "github.com/eshu-hq/eshu/sdk/go/factschema/aws/v1"
)

func serviceAttemptPayload() map[string]any {
	return map[string]any{
		"account_id":   "123456789012",
		"region":       "us-east-1",
		"service_kind": "guardduty",
		"outcome":      "succeeded",
	}
}

func decodeServiceAttemptPayload(payload map[string]any) (awsv1.ServiceAttempt, error) {
	return DecodeAWSServiceAttempt(Envelope{
		FactKind:      FactKindAWSServiceAttempt,
		SchemaVersion: "1.0.0",
		Payload:       payload,
	})
}

// requireServiceAttemptRejected asserts the classified dead-letter contract:
// an input_invalid *DecodeError and no partially populated struct.
func requireServiceAttemptRejected(t *testing.T, got awsv1.ServiceAttempt, err error) {
	t.Helper()
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("DecodeAWSServiceAttempt() error = %v, want a *DecodeError", err)
	}
	if decodeErr.Classification != ClassificationInputInvalid {
		t.Fatalf("Classification = %q, want %q", decodeErr.Classification, ClassificationInputInvalid)
	}
	if decodeErr.FactKind != FactKindAWSServiceAttempt {
		t.Fatalf("FactKind = %q, want %q", decodeErr.FactKind, FactKindAWSServiceAttempt)
	}
	if got != (awsv1.ServiceAttempt{}) {
		t.Fatalf("decoded = %#v, want zero value on rejection", got)
	}
}

func TestEncodeDecodeAWSServiceAttemptRoundTrip(t *testing.T) {
	t.Parallel()

	collectorInstanceID := "collector-aws-1"
	for _, outcome := range []string{
		awsv1.AttemptOutcomeSucceeded,
		awsv1.AttemptOutcomeDegraded,
		awsv1.AttemptOutcomeFailed,
	} {
		for name, instance := range map[string]*string{"with instance": &collectorInstanceID, "without instance": nil} {
			t.Run(outcome+" "+name, func(t *testing.T) {
				t.Parallel()

				want := awsv1.ServiceAttempt{
					AccountID:           "123456789012",
					Region:              "us-east-1",
					ServiceKind:         "securityhub",
					Outcome:             outcome,
					CollectorInstanceID: instance,
				}
				payload, err := EncodeAWSServiceAttempt(want)
				if err != nil {
					t.Fatalf("EncodeAWSServiceAttempt() error = %v, want nil", err)
				}
				got, err := decodeServiceAttemptPayload(payload)
				if err != nil {
					t.Fatalf("DecodeAWSServiceAttempt() error = %v, want nil", err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("round trip = %#v, want %#v", got, want)
				}
				if _, present := payload["collector_instance_id"]; present != (instance != nil) {
					t.Fatalf("collector_instance_id present = %v, want %v", present, instance != nil)
				}
			})
		}
	}
}

func TestDecodeAWSServiceAttemptRejectsMissingRequiredField(t *testing.T) {
	t.Parallel()

	for _, field := range []string{"account_id", "region", "service_kind", "outcome"} {
		for _, mode := range []string{"absent", "null"} {
			t.Run(field+" "+mode, func(t *testing.T) {
				t.Parallel()

				payload := serviceAttemptPayload()
				if mode == "absent" {
					delete(payload, field)
				} else {
					payload[field] = nil
				}
				got, err := decodeServiceAttemptPayload(payload)
				requireServiceAttemptRejected(t, got, err)
				var decodeErr *DecodeError
				if !errors.As(err, &decodeErr) {
					t.Fatalf("error = %v, want *DecodeError", err)
				}
				if decodeErr.Field != field {
					t.Fatalf("Field = %q, want %q", decodeErr.Field, field)
				}
				if want := ": missing required field " + strconv.Quote(field); !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %q, want substring %q", err, want)
				}
			})
		}
	}
}

func TestDecodeAWSServiceAttemptRejectsUnknownOutcome(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		outcome   any
		wantField string
	}{
		{"empty", "", "outcome"},
		{"unknown", "partial", "outcome"},
		{"wrong case", "Succeeded", "outcome"},
		{"whitespace", " succeeded ", "outcome"},
		{"wrong type", 1, ""},
		{"wrong object", map[string]any{"value": "succeeded"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			payload := maps.Clone(serviceAttemptPayload())
			payload["outcome"] = tc.outcome
			got, err := decodeServiceAttemptPayload(payload)
			requireServiceAttemptRejected(t, got, err)
			var decodeErr *DecodeError
			if !errors.As(err, &decodeErr) {
				t.Fatalf("error = %v, want *DecodeError", err)
			}
			if decodeErr.Field != tc.wantField {
				t.Fatalf("Field = %q, want %q", decodeErr.Field, tc.wantField)
			}
			if tc.wantField != "" {
				wantSubstr := ": invalid field " + strconv.Quote(tc.wantField)
				if !strings.Contains(decodeErr.Error(), wantSubstr) {
					t.Fatalf("error = %q, want substring %q", decodeErr.Error(), wantSubstr)
				}
			}
			if strings.Contains(decodeErr.Error(), "missing required field") {
				t.Fatalf("error = %q, must not report missing required field", decodeErr.Error())
			}
		})
	}
}

// TestDecodeAWSServiceAttemptRejectsBlankIdentity pins the strict v1 rule: a
// blank identity field cannot scope an attempt, so it dead-letters.
func TestDecodeAWSServiceAttemptRejectsBlankIdentity(t *testing.T) {
	t.Parallel()

	for _, field := range []string{"account_id", "region", "service_kind"} {
		for name, value := range map[string]string{"empty": "", "whitespace": "   "} {
			t.Run(field+" "+name, func(t *testing.T) {
				t.Parallel()

				payload := serviceAttemptPayload()
				payload[field] = value
				got, err := decodeServiceAttemptPayload(payload)
				requireServiceAttemptRejected(t, got, err)
				if want := `field "` + field + `": must be non-empty`; !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %q, want it to contain %q", err, want)
				}
			})
		}
	}
}

func TestDecodeAWSServiceAttemptOptionalCollectorInstanceID(t *testing.T) {
	t.Parallel()

	t.Run("null decodes to nil", func(t *testing.T) {
		t.Parallel()

		payload := serviceAttemptPayload()
		payload["collector_instance_id"] = nil
		got, err := decodeServiceAttemptPayload(payload)
		if err != nil {
			t.Fatalf("DecodeAWSServiceAttempt() error = %v, want nil", err)
		}
		if got.CollectorInstanceID != nil {
			t.Fatalf("CollectorInstanceID = %q, want nil", *got.CollectorInstanceID)
		}
	})

	t.Run("wrong type is rejected", func(t *testing.T) {
		t.Parallel()

		payload := serviceAttemptPayload()
		payload["collector_instance_id"] = 123
		got, err := decodeServiceAttemptPayload(payload)
		requireServiceAttemptRejected(t, got, err)
	})
}

func TestDecodeAWSServiceAttemptIgnoresUnknownKeys(t *testing.T) {
	t.Parallel()

	payload := serviceAttemptPayload()
	payload["count"] = 0
	payload["message"] = "ok"
	got, err := decodeServiceAttemptPayload(payload)
	if err != nil {
		t.Fatalf("DecodeAWSServiceAttempt() error = %v, want nil", err)
	}
	want := awsv1.ServiceAttempt{
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "guardduty",
		Outcome:     awsv1.AttemptOutcomeSucceeded,
	}
	if got != want {
		t.Fatalf("decoded = %#v, want %#v", got, want)
	}
}

func TestDecodeAWSServiceAttemptRejectsUnsupportedMajor(t *testing.T) {
	t.Parallel()

	_, err := DecodeAWSServiceAttempt(Envelope{
		FactKind:      FactKindAWSServiceAttempt,
		SchemaVersion: "2.0.0",
		Payload:       serviceAttemptPayload(),
	})
	if !errors.Is(err, ErrUnsupportedSchemaMajor) {
		t.Fatalf("DecodeAWSServiceAttempt() error = %v, want ErrUnsupportedSchemaMajor", err)
	}
}

// TestAWSServiceAttemptSchemaPinsOutcomeAndShape locks the closed outcome enum
// to the exported constants and the property set to the minimal v1 contract: no
// counts, attributes, or message, so typed-evidence digests stay stable across
// clean empty generations.
func TestAWSServiceAttemptSchemaPinsOutcomeAndShape(t *testing.T) {
	t.Parallel()

	raw, ok := SchemaBytes(FactKindAWSServiceAttempt)
	if !ok {
		t.Fatal("SchemaBytes(aws_service_attempt) ok = false, want true")
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Enum []any `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("json.Unmarshal(schema): %v", err)
	}
	wantEnum := []any{
		awsv1.AttemptOutcomeSucceeded,
		awsv1.AttemptOutcomeDegraded,
		awsv1.AttemptOutcomeFailed,
	}
	if got := schema.Properties["outcome"].Enum; !reflect.DeepEqual(got, wantEnum) {
		t.Fatalf("outcome enum = %#v, want %#v", got, wantEnum)
	}
	wantProperties := []string{"account_id", "collector_instance_id", "outcome", "region", "service_kind"}
	if got := slices.Sorted(maps.Keys(schema.Properties)); !reflect.DeepEqual(got, wantProperties) {
		t.Fatalf("properties = %v, want %v", got, wantProperties)
	}
	wantRequired := []string{"account_id", "outcome", "region", "service_kind"}
	if got := slices.Sorted(slices.Values(schema.Required)); !reflect.DeepEqual(got, wantRequired) {
		t.Fatalf("required = %v, want %v", got, wantRequired)
	}
}

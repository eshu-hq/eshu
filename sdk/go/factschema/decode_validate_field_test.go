// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

func assertDecodeErrorField(t *testing.T, err error, wantKind, wantField string) *DecodeError {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want *DecodeError(kind=%q, field=%q, classification=%q)", wantKind, wantField, ClassificationInputInvalid)
	}
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("error = %T (%v), want *DecodeError", err, err)
	}
	if decodeErr.FactKind != wantKind {
		t.Fatalf("DecodeError.FactKind = %q, want %q", decodeErr.FactKind, wantKind)
	}
	if decodeErr.Classification != ClassificationInputInvalid {
		t.Fatalf("DecodeError.Classification = %q, want %q", decodeErr.Classification, ClassificationInputInvalid)
	}
	if decodeErr.Field != wantField {
		t.Fatalf("DecodeError.Field = %q, want %q (error: %v)", decodeErr.Field, wantField, err)
	}
	wantSubstr := ": invalid field " + strconv.Quote(wantField)
	if !strings.Contains(decodeErr.Error(), wantSubstr) {
		t.Fatalf("DecodeError.Error() = %q, want substring %q", decodeErr.Error(), wantSubstr)
	}
	return decodeErr
}

// TestObservabilityContactPointBlankField proves invalidFieldDecodeError
// populates DecodeError.Field when a required observability field is present
// but blank, so reducer dead-letter quarantine persists missing_field.
func TestObservabilityContactPointBlankField(t *testing.T) {
	t.Parallel()

	env := Envelope{
		FactKind:      FactKindObservabilityContactPoint,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"source_instance_id": "grafana:prod",
			"contact_point_uid":  "   ",
		},
	}

	_, err := DecodeObservabilityContactPoint(env)
	decodeErr := assertDecodeErrorField(t, err, FactKindObservabilityContactPoint, "contact_point_uid")
	if strings.Contains(decodeErr.Error(), "missing required field") {
		t.Fatalf("DecodeError.Error() = %q, must not report missing required field for a present blank value", decodeErr.Error())
	}
}

// TestCodegraphFileWrongTypeField proves decodePayloadFieldError populates
// DecodeError.Field when a codegraph file payload key carries the wrong type.
func TestCodegraphFileWrongTypeField(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		payload   map[string]any
		wantField string
	}{
		{
			name: "required string wrong type",
			payload: map[string]any{
				"repo_id":          "repo-1",
				"relative_path":    42,
				"parsed_file_data": map[string]any{},
			},
			wantField: "relative_path",
		},
		{
			name: "required map wrong type",
			payload: map[string]any{
				"repo_id":          "repo-1",
				"relative_path":    "main.go",
				"parsed_file_data": "not-a-map",
			},
			wantField: "parsed_file_data",
		},
		{
			name: "optional bool wrong type",
			payload: map[string]any{
				"repo_id":          "repo-1",
				"relative_path":    "main.go",
				"parsed_file_data": map[string]any{},
				"is_dependency":    "true",
			},
			wantField: "is_dependency",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := Envelope{
				FactKind:      FactKindCodegraphFile,
				SchemaVersion: "1.0.0",
				Payload:       tc.payload,
			}
			_, err := DecodeCodegraphFile(env)
			decodeErr := assertDecodeErrorField(t, err, FactKindCodegraphFile, tc.wantField)
			if strings.Contains(decodeErr.Error(), "missing required field") {
				t.Fatalf("DecodeError.Error() = %q, must not report missing required field for a type mismatch", decodeErr.Error())
			}
		})
	}
}

// TestCloudSecurityFindingInvalidField proves invalidSecurityFindingFieldError
// populates DecodeError.Field on blank required strings and invalid enums.
func TestCloudSecurityFindingInvalidField(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		mutate    func(map[string]any)
		wantField string
	}{
		{
			name:      "blank finding_id",
			mutate:    func(p map[string]any) { p["finding_id"] = "   " },
			wantField: "finding_id",
		},
		{
			name:      "invalid severity_label",
			mutate:    func(p map[string]any) { p["severity_label"] = "EXTREME" },
			wantField: "severity_label",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			payload := validSecurityFindingPayload()
			tc.mutate(payload)
			_, err := DecodeCloudSecurityFinding(securityFindingEnvelope("1.0.0", payload))
			decodeErr := assertDecodeErrorField(t, err, FactKindCloudSecurityFinding, tc.wantField)
			if strings.Contains(decodeErr.Error(), "missing required field") {
				t.Fatalf("DecodeError.Error() = %q, must not report missing required field for a value validation failure", decodeErr.Error())
			}
		})
	}
}

// TestAWSServiceAttemptInvalidOutcomeField proves DecodeAWSServiceAttempt
// populates DecodeError.Field with "outcome" when outcome is outside the
// closed enum.
func TestAWSServiceAttemptInvalidOutcomeField(t *testing.T) {
	t.Parallel()

	payload := serviceAttemptPayload()
	payload["outcome"] = "partial"

	_, err := decodeServiceAttemptPayload(payload)
	decodeErr := assertDecodeErrorField(t, err, FactKindAWSServiceAttempt, "outcome")
	if strings.Contains(decodeErr.Error(), "missing required field") {
		t.Fatalf("DecodeError.Error() = %q, must not report missing required field for an invalid outcome", decodeErr.Error())
	}
}

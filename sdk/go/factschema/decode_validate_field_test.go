// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"errors"
	"testing"
)

// TestObservabilityIncidentValidatorsNameField proves a post-decode
// validation failure from the observability/incident validators carries
// the offending payload key in DecodeError.Field, so the reducer's
// per-fact dead letter logs and persists a non-empty missing_field
// instead of an anonymous input_invalid.
func TestObservabilityIncidentValidatorsNameField(t *testing.T) {
	t.Parallel()

	env := Envelope{
		FactKind:      FactKindObservabilityContactPoint,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"source_instance_id": "graf-1",
			"contact_point_uid":  "  ",
		},
	}
	_, err := DecodeObservabilityContactPoint(env)
	if err == nil {
		t.Fatal("DecodeObservabilityContactPoint() error = nil, want validation failure")
	}
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("error = %T %v, want *DecodeError", err, err)
	}
	if decodeErr.Field != "contact_point_uid" {
		t.Fatalf("DecodeError.Field = %q, want %q", decodeErr.Field, "contact_point_uid")
	}
	if decodeErr.Classification != ClassificationInputInvalid {
		t.Fatalf("DecodeError.Classification = %q, want %q", decodeErr.Classification, ClassificationInputInvalid)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestSignatureVerificationEvidenceWireShape(t *testing.T) {
	t.Parallel()

	// false and log index 0 must survive the round trip: nil means "not checked".
	assertWireShape(t, `{"statement_id":"s","dsse_envelope_verified":false,
		"verifier_identity":"https://example.test/workflow","issuer":"https://token.actions.githubusercontent.com",
		"subject_alternative_name":"san","rekor_log_index":0,"rekor_log_id":"log",
		"rekor_integrated_time":"2026-01-02T03:04:05Z","transparency_log_verified":true}`,
		SignatureVerification{
			StatementID:             "s",
			DSSEEnvelopeVerified:    new(false),
			VerifierIdentity:        new("https://example.test/workflow"),
			Issuer:                  new("https://token.actions.githubusercontent.com"),
			SubjectAlternativeName:  new("san"),
			RekorLogIndex:           new(int64(0)),
			RekorLogID:              new("log"),
			RekorIntegratedTime:     new("2026-01-02T03:04:05Z"),
			TransparencyLogVerified: new(true),
		})
	assertEncodes(t, SignatureVerification{StatementID: "s"}, `{"statement_id":"s"}`)
}

// assertWireShape decodes wire into T, requires every field to land on the
// struct field want names, and requires want to encode back to exactly wire.
func assertWireShape[T any](t *testing.T, wire string, want T) {
	t.Helper()
	var got T
	if err := json.Unmarshal([]byte(wire), &got); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %#v, want %#v", got, want)
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var gotWire, wantWire map[string]any
	if err := json.Unmarshal(encoded, &gotWire); err != nil {
		t.Fatalf("unmarshal encoded: %v", err)
	}
	if err := json.Unmarshal([]byte(wire), &wantWire); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if !reflect.DeepEqual(gotWire, wantWire) {
		t.Fatalf("encoded = %s, want %s", encoded, wire)
	}
}

// assertEncodes requires value to encode to exactly want, which pins the
// omitempty behavior of its optional fields.
func assertEncodes(t *testing.T, value any, want string) {
	t.Helper()
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != want {
		t.Fatalf("marshal = %s, want %s", got, want)
	}
}

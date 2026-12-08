// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	sbomv1 "github.com/eshu-hq/eshu/sdk/go/factschema/sbom/v1"
)

func sbomTestEnvelope(kind string, payload map[string]any) Envelope {
	return Envelope{
		FactKind:      kind,
		SchemaVersion: "1.1.0",
		Payload:       payload,
	}
}

var sbomHostSubjectCases = []struct {
	name        string
	subjectKind string
	subjectID   string
}{
	{name: "ami", subjectKind: "ami", subjectID: "ami-0abc1234def567890"},
	{name: "host", subjectKind: "host", subjectID: "host-eu-west-1-04"},
	{name: "ec2", subjectKind: "ec2", subjectID: "i-0ec2synonym1234"},
	{name: "ec2_instance", subjectKind: "ec2_instance", subjectID: "i-0def1234567890abc"},
	{name: "vm_host", subjectKind: "vm_host", subjectID: "vm-host-prod-01"},
	{name: "container_image", subjectKind: "container_image", subjectID: "sha256:2222222222222222222222222222222222222222222222222222222222222222"},
}

type sbomSubjectCodec struct {
	kind        string
	requiredKey string
	decode      func(Envelope) (*string, *string, error)
	encodePair  func(id string, kind, subjectID *string) (map[string]any, error)
	roundTrip   func(t *testing.T, id string, kind, subjectID *string)
}

var sbomSubjectCodecs = []sbomSubjectCodec{
	{
		kind:        FactKindSBOMDocument,
		requiredKey: "document_id",
		decode: func(env Envelope) (*string, *string, error) {
			doc, err := DecodeSBOMDocument(env)
			if err != nil {
				return nil, nil, err
			}
			return doc.SubjectKind, doc.SubjectID, nil
		},
		encodePair: func(id string, kind, subjectID *string) (map[string]any, error) {
			return EncodeSBOMDocument(sbomv1.Document{
				DocumentID:  id,
				SubjectKind: kind,
				SubjectID:   subjectID,
			})
		},
		roundTrip: func(t *testing.T, id string, kind, subjectID *string) {
			t.Helper()
			want := sbomv1.Document{
				DocumentID:    id,
				SubjectDigest: stringPtr(""),
				SubjectKind:   kind,
				SubjectID:     subjectID,
				ParseStatus:   stringPtr("parsed"),
				Format:        stringPtr("cyclonedx"),
				SpecVersion:   stringPtr("1.6"),
			}
			encoded, err := EncodeSBOMDocument(want)
			if err != nil {
				t.Fatalf("EncodeSBOMDocument() error = %v", err)
			}
			assertEncodedSubjectPair(t, encoded, kind, subjectID)
			for mode, payload := range map[string]map[string]any{"direct": encoded, "wire": jsonRoundTripPayload(t, encoded)} {
				got, err := DecodeSBOMDocument(sbomTestEnvelope(FactKindSBOMDocument, payload))
				if err != nil {
					t.Fatalf("DecodeSBOMDocument(%s) error = %v", mode, err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s round trip = %+v, want %+v", mode, got, want)
				}
			}
		},
	},
	{
		kind:        FactKindAttestationStatement,
		requiredKey: "statement_id",
		decode: func(env Envelope) (*string, *string, error) {
			stmt, err := DecodeAttestationStatement(env)
			if err != nil {
				return nil, nil, err
			}
			return stmt.SubjectKind, stmt.SubjectID, nil
		},
		encodePair: func(id string, kind, subjectID *string) (map[string]any, error) {
			return EncodeAttestationStatement(sbomv1.Statement{
				StatementID: id,
				SubjectKind: kind,
				SubjectID:   subjectID,
			})
		},
		roundTrip: func(t *testing.T, id string, kind, subjectID *string) {
			t.Helper()
			want := sbomv1.Statement{
				StatementID:       id,
				SubjectDigest:     stringPtr(""),
				SubjectKind:       kind,
				SubjectID:         subjectID,
				ParseStatus:       stringPtr("parsed"),
				AttestationFormat: stringPtr("in-toto"),
			}
			encoded, err := EncodeAttestationStatement(want)
			if err != nil {
				t.Fatalf("EncodeAttestationStatement() error = %v", err)
			}
			assertEncodedSubjectPair(t, encoded, kind, subjectID)
			for mode, payload := range map[string]map[string]any{"direct": encoded, "wire": jsonRoundTripPayload(t, encoded)} {
				got, err := DecodeAttestationStatement(sbomTestEnvelope(FactKindAttestationStatement, payload))
				if err != nil {
					t.Fatalf("DecodeAttestationStatement(%s) error = %v", mode, err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s round trip = %+v, want %+v", mode, got, want)
				}
			}
		},
	},
}

func assertEncodedSubjectPair(t *testing.T, encoded map[string]any, kind, subjectID *string) {
	t.Helper()
	if kind == nil {
		if val, ok := encoded["subject_kind"]; ok {
			t.Fatalf("encoded payload unexpectedly has subject_kind = %#v", val)
		}
	} else if encoded["subject_kind"] != *kind {
		t.Fatalf("encoded subject_kind = %#v, want %q", encoded["subject_kind"], *kind)
	}
	if subjectID == nil {
		if val, ok := encoded["subject_id"]; ok {
			t.Fatalf("encoded payload unexpectedly has subject_id = %#v", val)
		}
	} else if encoded["subject_id"] != *subjectID {
		t.Fatalf("encoded subject_id = %#v, want %q", encoded["subject_id"], *subjectID)
	}
}

// TestDecodeSBOMAndAttestationSubjectFromLiteralJSON decodes literal JSON
// payloads directly to verify each struct field receives its own JSON key.
func TestDecodeSBOMAndAttestationSubjectFromLiteralJSON(t *testing.T) {
	t.Parallel()

	cases := []struct {
		codec    sbomSubjectCodec
		raw      string
		wantKind string
		wantID   string
	}{
		{
			codec: sbomSubjectCodecs[0],
			raw: `{
				"document_id": "sbom-doc-ami-1",
				"document_digest": "sha256:1111111111111111111111111111111111111111111111111111111111111111",
				"subject_digest": "",
				"subject_kind": "ami",
				"subject_id": "ami-0abc1234def567890",
				"parse_status": "parsed",
				"format": "cyclonedx",
				"spec_version": "1.6"
			}`,
			wantKind: "ami",
			wantID:   "ami-0abc1234def567890",
		},
		{
			codec: sbomSubjectCodecs[1],
			raw: `{
				"statement_id": "attest-stmt-ec2-1",
				"statement_digest": "sha256:3333333333333333333333333333333333333333333333333333333333333333",
				"subject_digest": "",
				"subject_kind": "ec2",
				"subject_id": "i-0def1234567890abc",
				"parse_status": "parsed",
				"attestation_format": "in-toto"
			}`,
			wantKind: "ec2",
			wantID:   "i-0def1234567890abc",
		},
	}

	for _, tc := range cases {
		t.Run(tc.codec.kind, func(t *testing.T) {
			t.Parallel()
			var payload map[string]any
			if err := json.Unmarshal([]byte(tc.raw), &payload); err != nil {
				t.Fatalf("json.Unmarshal() error = %v", err)
			}
			gotKind, gotID, err := tc.codec.decode(sbomTestEnvelope(tc.codec.kind, payload))
			if err != nil {
				t.Fatalf("decode(%s) error = %v", tc.codec.kind, err)
			}
			if gotKind == nil || *gotKind != tc.wantKind {
				t.Fatalf("SubjectKind = %v, want %q", gotKind, tc.wantKind)
			}
			if gotID == nil || *gotID != tc.wantID {
				t.Fatalf("SubjectID = %v, want %q", gotID, tc.wantID)
			}
		})
	}
}

// TestSBOMAndAttestationSubjectRoundTrips proves Document and Statement
// round-trip through Encode -> Decode (both in-memory and JSON wire round
// trips) with host/AMI subject fields populated.
func TestSBOMAndAttestationSubjectRoundTrips(t *testing.T) {
	t.Parallel()

	for _, codec := range sbomSubjectCodecs {
		for _, tc := range sbomHostSubjectCases {
			t.Run(codec.kind+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				codec.roundTrip(t, codec.requiredKey+"-"+tc.name, stringPtr(tc.subjectKind), stringPtr(tc.subjectID))
			})
		}
	}
}

// TestSBOMAndAttestationWithoutSubjectKindAndIDPreserveCompatibility proves
// legacy payloads omitting subject_kind/subject_id or supplying explicit JSON
// null decode with nil fields, nil pointers omit both keys on Encode, and
// non-nil pointers to empty strings round-trip faithfully.
func TestSBOMAndAttestationWithoutSubjectKindAndIDPreserveCompatibility(t *testing.T) {
	t.Parallel()

	const digest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"

	for _, codec := range sbomSubjectCodecs {
		for _, variant := range []string{"omitted", "null"} {
			t.Run(codec.kind+"/"+variant, func(t *testing.T) {
				t.Parallel()
				payload := map[string]any{
					codec.requiredKey: "legacy-" + codec.kind,
					"subject_digest":  digest,
				}
				if variant == "null" {
					payload["subject_kind"] = nil
					payload["subject_id"] = nil
				}
				gotKind, gotID, err := codec.decode(sbomTestEnvelope(codec.kind, payload))
				if err != nil {
					t.Fatalf("decode(%s) error = %v", codec.kind, err)
				}
				if gotKind != nil || gotID != nil {
					t.Fatalf("subject = (%v, %v), want (nil, nil)", gotKind, gotID)
				}
				encoded, err := codec.encodePair("legacy-"+codec.kind, gotKind, gotID)
				if err != nil {
					t.Fatalf("encode(%s) error = %v", codec.kind, err)
				}
				assertEncodedSubjectPair(t, encoded, nil, nil)
			})
		}

		t.Run(codec.kind+"/empty_string_pointers_preserved", func(t *testing.T) {
			t.Parallel()
			encoded, err := codec.encodePair("empty-"+codec.kind, stringPtr(""), stringPtr(""))
			if err != nil {
				t.Fatalf("encode(%s) error = %v", codec.kind, err)
			}
			assertEncodedSubjectPair(t, encoded, stringPtr(""), stringPtr(""))
			gotKind, gotID, err := codec.decode(sbomTestEnvelope(codec.kind, encoded))
			if err != nil {
				t.Fatalf("decode(%s) error = %v", codec.kind, err)
			}
			if gotKind == nil || *gotKind != "" || gotID == nil || *gotID != "" {
				t.Fatalf("decoded empty pointers = (%v, %v), want non-nil empty strings", gotKind, gotID)
			}
		})
	}
}

// TestSBOMAndAttestationSubjectWrongTypeFailsClosed proves non-string values
// for subject_kind or subject_id fail closed with ClassificationInputInvalid.
func TestSBOMAndAttestationSubjectWrongTypeFailsClosed(t *testing.T) {
	t.Parallel()

	badValues := map[string]any{
		"number": float64(42),
		"bool":   true,
		"array":  []any{"ami"},
		"object": map[string]any{"kind": "ami"},
	}

	for _, codec := range sbomSubjectCodecs {
		for _, key := range []string{"subject_kind", "subject_id"} {
			for typeName, badValue := range badValues {
				t.Run(codec.kind+"/"+key+"/"+typeName, func(t *testing.T) {
					t.Parallel()
					payload := map[string]any{codec.requiredKey: "bad-" + codec.kind, key: badValue}
					_, _, err := codec.decode(sbomTestEnvelope(codec.kind, payload))
					var decodeErr *DecodeError
					if !errors.As(err, &decodeErr) {
						t.Fatalf("error = %v (%T), want *DecodeError", err, err)
					}
					if decodeErr.Classification != ClassificationInputInvalid {
						t.Fatalf("Classification = %q, want %q", decodeErr.Classification, ClassificationInputInvalid)
					}
				})
			}
		}
	}
}

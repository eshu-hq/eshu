// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/sdk/go/factschema/fixturepack"
)

// TestSBOMAndAttestationSchemasDeclareSubjectKindAndID proves the canonical
// schema/, SchemaBytes(), and embedded fixturepack copies all declare
// subject_kind and subject_id as optional nullable strings without widening the
// required set or adding an enum constraint.
func TestSBOMAndAttestationSchemasDeclareSubjectKindAndID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		kind         string
		schemaFile   string
		wantRequired []string
	}{
		{kind: FactKindSBOMDocument, schemaFile: "sbom.document.v1.schema.json", wantRequired: []string{"document_id"}},
		{kind: FactKindAttestationStatement, schemaFile: "attestation.statement.v1.schema.json", wantRequired: []string{"statement_id"}},
	}

	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()

			canonical, err := os.ReadFile(filepath.Join("schema", tc.schemaFile))
			if err != nil {
				t.Fatalf("os.ReadFile(schema/%s) error = %v", tc.schemaFile, err)
			}
			embedded, ok := SchemaBytes(tc.kind)
			if !ok {
				t.Fatalf("SchemaBytes(%q) ok = false, want true", tc.kind)
			}
			packed, ok := fixturepack.SchemaFor(tc.kind)
			if !ok {
				t.Fatalf("fixturepack.SchemaFor(%q) ok = false, want true", tc.kind)
			}
			if !bytes.Equal(embedded, canonical) {
				t.Fatalf("SchemaBytes(%q) differs from canonical schema/%s", tc.kind, tc.schemaFile)
			}
			if !bytes.Equal(packed, canonical) {
				t.Fatalf("fixturepack.SchemaFor(%q) differs from canonical schema/%s", tc.kind, tc.schemaFile)
			}

			var schema struct {
				AdditionalProperties bool     `json:"additionalProperties"`
				Required             []string `json:"required"`
				Properties           map[string]struct {
					Type json.RawMessage `json:"type"`
					Enum []any           `json:"enum"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(packed, &schema); err != nil {
				t.Fatalf("json.Unmarshal(schema) error = %v", err)
			}
			if !schema.AdditionalProperties {
				t.Fatalf("additionalProperties = false, want true")
			}
			if !slices.Equal(schema.Required, tc.wantRequired) {
				t.Fatalf("required = %v, want %v", schema.Required, tc.wantRequired)
			}
			for _, field := range []string{"subject_kind", "subject_id"} {
				prop, present := schema.Properties[field]
				if !present {
					t.Fatalf("schema properties missing %q", field)
				}
				var propTypes []string
				if err := json.Unmarshal(prop.Type, &propTypes); err != nil {
					t.Fatalf("json.Unmarshal(%q type) error = %v", field, err)
				}
				if !slices.Equal(propTypes, []string{"string", "null"}) {
					t.Fatalf("property %q type = %v, want [string null]", field, propTypes)
				}
				if len(prop.Enum) > 0 {
					t.Fatalf("property %q unexpectedly declares enum = %v; keep tolerant open string", field, prop.Enum)
				}
			}
		})
	}
}

// TestSBOMAndAttestationFixturePackValidation proves both existing container-
// digest fixtures (without subject_kind/subject_id) and host/AMI payloads
// ("ami", "host", "ec2", etc.) validate against the fixturepack schemas while
// invalid fixtures and wrong-typed subject fields are rejected.
func TestSBOMAndAttestationFixturePackValidation(t *testing.T) {
	t.Parallel()

	for _, codec := range sbomSubjectCodecs {
		t.Run(codec.kind, func(t *testing.T) {
			t.Parallel()

			rawSchema, ok := fixturepack.SchemaFor(codec.kind)
			if !ok {
				t.Fatalf("fixturepack.SchemaFor(%q) ok = false", codec.kind)
			}
			validLegacy, ok := fixturepack.ValidPayload(codec.kind)
			if !ok {
				t.Fatalf("fixturepack.ValidPayload(%q) ok = false", codec.kind)
			}
			if err := validatePayloadAgainstSchemaSubset(rawSchema, validLegacy); err != nil {
				t.Fatalf("legacy valid fixture failed schema check: %v", err)
			}
			gotKind, gotID, err := codec.decode(sbomTestEnvelope(codec.kind, validLegacy))
			if err != nil {
				t.Fatalf("decode(%s legacy fixture) error = %v", codec.kind, err)
			}
			if gotKind != nil || gotID != nil {
				t.Fatalf("legacy fixture Subject = (%v, %v), want (nil, nil)", gotKind, gotID)
			}

			for _, host := range sbomHostSubjectCases {
				hostPayload := map[string]any{
					codec.requiredKey: codec.requiredKey + "-" + host.name,
					"subject_kind":    host.subjectKind,
					"subject_id":      host.subjectID,
					"parse_status":    "parsed",
				}
				if err := validatePayloadAgainstSchemaSubset(rawSchema, hostPayload); err != nil {
					t.Fatalf("host payload (%s) failed schema check: %v", host.name, err)
				}
			}

			invalid, ok := fixturepack.InvalidPayload(codec.kind)
			if !ok {
				t.Fatalf("fixturepack.InvalidPayload(%q) ok = false", codec.kind)
			}
			if err := validatePayloadAgainstSchemaSubset(rawSchema, invalid); err == nil {
				t.Fatalf("invalid fixture unexpectedly passed schema check")
			}

			badTypePayload := map[string]any{
				codec.requiredKey: "id-wrong-type",
				"subject_kind":    123,
			}
			if err := validatePayloadAgainstSchemaSubset(rawSchema, badTypePayload); err == nil {
				t.Fatalf("wrong-typed subject_kind unexpectedly passed schema check")
			}
		})
	}
}

// validatePayloadAgainstSchemaSubset checks required keys and top-level
// property types against a checked-in JSON Schema so fixturepack tests validate
// payloads against the shipped schema without importing collector/conformance.
func validatePayloadAgainstSchemaSubset(rawSchema json.RawMessage, payload map[string]any) error {
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type json.RawMessage `json:"type"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(rawSchema, &schema); err != nil {
		return err
	}
	for _, req := range schema.Required {
		val, ok := payload[req]
		if !ok || val == nil {
			return errors.New("missing required field " + req)
		}
	}
	for key, val := range payload {
		prop, ok := schema.Properties[key]
		if !ok {
			continue
		}
		var allowed []string
		if err := json.Unmarshal(prop.Type, &allowed); err != nil {
			var single string
			if err := json.Unmarshal(prop.Type, &single); err != nil {
				return err
			}
			allowed = []string{single}
		}
		actual := jsonValueType(val)
		if !slices.Contains(allowed, actual) {
			return errors.New("field " + key + " has disallowed type " + actual)
		}
	}
	return nil
}

func jsonValueType(val any) string {
	switch val.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case int, int32, int64, float64:
		return "integer"
	case []string, []any:
		return "array"
	case map[string]any, map[string]string:
		return "object"
	default:
		return "unknown"
	}
}

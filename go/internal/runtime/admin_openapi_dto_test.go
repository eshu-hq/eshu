// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	legacyworkload "github.com/eshu-hq/eshu/go/internal/graph/legacy/workload"
	"github.com/eshu-hq/eshu/go/internal/recovery"
)

type runtimeAdminOpenAPIDoc struct {
	Components struct {
		Schemas map[string]runtimeAdminOpenAPISchema `yaml:"schemas"`
	} `yaml:"components"`
}

type runtimeAdminOpenAPISchema struct {
	Ref                  string                               `yaml:"$ref"`
	Type                 any                                  `yaml:"type"`
	Enum                 []string                             `yaml:"enum"`
	Required             []string                             `yaml:"required"`
	Properties           map[string]runtimeAdminOpenAPISchema `yaml:"properties"`
	Items                *runtimeAdminOpenAPISchema           `yaml:"items"`
	AdditionalProperties any                                  `yaml:"additionalProperties"`
}

// TestRuntimeAdminOpenAPIDTOsMatchGoWireTypes pins every runtime-owned admin
// request/response DTO to its component schema in
// docs/openapi/runtime-admin-v1.yaml: property names, response requiredness,
// recursive JSON Schema types (scalars, arrays, maps, refs), per-field
// nullability, and closed enum sets all fail fast on drift.
func TestRuntimeAdminOpenAPIDTOsMatchGoWireTypes(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "openapi", "runtime-admin-v1.yaml"))
	if err != nil {
		t.Fatalf("read runtime-admin-v1.yaml: %v", err)
	}
	var doc runtimeAdminOpenAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse runtime-admin-v1.yaml: %v", err)
	}

	// nullableFields lists fields whose Go value can marshal as JSON null on
	// the wire (uninitialized slices without omitempty). Every other field
	// (including non-nil-initialized maps and slices such as relationships,
	// candidates, generation_ids, and recovery report maps) is pinned non-null.
	cases := []struct {
		schema         string
		goType         reflect.Type
		checkRequired  bool
		nullableFields map[string]bool
		enums          map[string][]string
	}{
		{
			schema: "ReplayRequest",
			goType: reflect.TypeFor[replayRequest](),
			enums: map[string][]string{
				"stage": {string(recovery.StageProjector), string(recovery.StageReducer)},
			},
		},
		{
			schema:         "ReplayResponse",
			goType:         reflect.TypeFor[replayResponse](),
			checkRequired:  true,
			nullableFields: map[string]bool{"work_item_ids": true},
			enums: map[string][]string{
				"status": {"replayed"},
				"stage":  {string(recovery.StageProjector), string(recovery.StageReducer)},
			},
		},
		{
			schema: "RefinalizeRequest",
			goType: reflect.TypeFor[refinalizeRequest](),
		},
		{
			schema:         "RefinalizeResponse",
			goType:         reflect.TypeFor[refinalizeResponse](),
			checkRequired:  true,
			nullableFields: map[string]bool{"scope_ids": true},
			enums: map[string][]string{
				"status": {"enqueued"},
			},
		},
		{
			schema: "CollectorGenerationReplayRequest",
			goType: reflect.TypeFor[collectorGenerationReplayRequest](),
		},
		{
			schema:        "CollectorGenerationReplayResponse",
			goType:        reflect.TypeFor[collectorGenerationReplayResponse](),
			checkRequired: true,
			enums: map[string][]string{
				"status": {"replay_requested"},
			},
		},
		{
			schema:        "SkippedScopesReport",
			goType:        reflect.TypeFor[recovery.SkippedScopesReport](),
			checkRequired: true,
		},
		{
			schema:        "DeltaActiveScopesReport",
			goType:        reflect.TypeFor[recovery.DeltaActiveScopesReport](),
			checkRequired: true,
		},
		{
			schema:        "ReindexRequestsWrittenReport",
			goType:        reflect.TypeFor[recovery.ReindexRequestsWrittenReport](),
			checkRequired: true,
		},
		{
			schema: "LegacyWorkloadRetirementRequest",
			goType: reflect.TypeFor[legacyWorkloadRetirementRequest](),
		},
		{
			schema:        "LegacyWorkloadRetirementCandidate",
			goType:        reflect.TypeFor[legacyworkload.RetireCandidate](),
			checkRequired: true,
			enums: map[string][]string{
				"blocked_reason": {
					legacyworkload.BlockedNone,
					legacyworkload.BlockedHasInstances,
					legacyworkload.BlockedNoTwin,
					legacyworkload.BlockedRelationships,
				},
			},
		},
		{
			schema:        "LegacyWorkloadRetirementResponse",
			goType:        reflect.TypeFor[legacyworkload.RetireResponse](),
			checkRequired: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.schema, func(t *testing.T) {
			t.Parallel()

			schema, ok := doc.Components.Schemas[tc.schema]
			if !ok {
				t.Fatalf("schema %q missing from runtime-admin-v1.yaml", tc.schema)
			}
			goFields := map[string]reflect.StructField{}
			var goRequired []string
			for i := range tc.goType.NumField() {
				field := tc.goType.Field(i)
				tag := field.Tag.Get("json")
				if tag == "" || tag == "-" {
					continue
				}
				name, opts, _ := strings.Cut(tag, ",")
				goFields[name] = field
				if !strings.Contains(opts, "omitempty") {
					goRequired = append(goRequired, name)
				}
			}
			for name, field := range goFields {
				prop, ok := schema.Properties[name]
				if !ok {
					t.Errorf("%s: Go json field %q missing from OpenAPI properties", tc.schema, name)
					continue
				}
				assertSchemaMatchesGoType(t, doc.Components.Schemas, tc.schema+"."+name, prop, field.Type, tc.nullableFields[name])
				if wantEnum, hasEnum := tc.enums[name]; hasEnum {
					assertEnumMatches(t, tc.schema+"."+name, prop.Enum, wantEnum)
				} else if len(prop.Enum) > 0 {
					t.Errorf("%s.%s: OpenAPI declares unpinned enum %v; pin it in test case", tc.schema, name, prop.Enum)
				}
			}
			for name := range schema.Properties {
				if _, ok := goFields[name]; !ok {
					t.Errorf("%s: OpenAPI property %q missing from Go struct %s", tc.schema, name, tc.goType.Name())
				}
			}
			if tc.checkRequired {
				slices.Sort(goRequired)
				specReq := slices.Clone(schema.Required)
				slices.Sort(specReq)
				if !slices.Equal(goRequired, specReq) {
					t.Errorf("%s required mismatch:\n  go:   %v\n  spec: %v", tc.schema, goRequired, specReq)
				}
			}
		})
	}
}

func assertSchemaMatchesGoType(
	t *testing.T,
	schemas map[string]runtimeAdminOpenAPISchema,
	path string,
	schema runtimeAdminOpenAPISchema,
	goType reflect.Type,
	wantNullable bool,
) {
	t.Helper()

	if schema.Ref != "" {
		const prefix = "#/components/schemas/"
		if !strings.HasPrefix(schema.Ref, prefix) {
			t.Errorf("%s: unsupported $ref %q", path, schema.Ref)
			return
		}
		targetName := strings.TrimPrefix(schema.Ref, prefix)
		target, ok := schemas[targetName]
		if !ok {
			t.Errorf("%s: dangling $ref %q", path, schema.Ref)
			return
		}
		schema = target
	}

	if goType.Kind() == reflect.Pointer {
		goType = goType.Elem()
	}

	gotTypes, gotNullable := parseSchemaTypes(schema.Type)
	if gotNullable != wantNullable {
		t.Errorf("%s: nullable=%v (type=%v), want %v", path, gotNullable, schema.Type, wantNullable)
	}

	wantType := expectedJSONSchemaType(t, path, goType)
	if len(gotTypes) != 1 || gotTypes[0] != wantType {
		t.Errorf("%s: schema type=%v, want %q for Go type %s", path, gotTypes, wantType, goType)
		return
	}

	switch goType.Kind() {
	case reflect.Slice:
		if schema.Items == nil {
			t.Errorf("%s: array schema missing items for Go type %s", path, goType)
			return
		}
		assertSchemaMatchesGoType(t, schemas, path+"[]", *schema.Items, goType.Elem(), false)
	case reflect.Map:
		if goType.Key().Kind() != reflect.String {
			t.Errorf("%s: non-string map key %s", path, goType.Key())
			return
		}
		valSchema, ok := decodeAdditionalPropertiesSchema(t, path, schema.AdditionalProperties)
		if !ok {
			t.Errorf("%s: map schema missing typed additionalProperties for Go type %s", path, goType)
			return
		}
		assertSchemaMatchesGoType(t, schemas, path+".*", valSchema, goType.Elem(), false)
	default:
		// Scalar and struct-ref fields are fully verified by type and ref checks above.
	}
}

func expectedJSONSchemaType(t *testing.T, path string, goType reflect.Type) string {
	t.Helper()
	switch goType.Kind() {
	case reflect.Bool:
		return "boolean"
	case reflect.String:
		return "string"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice:
		return "array"
	case reflect.Map, reflect.Struct:
		return "object"
	default:
		t.Fatalf("%s: unsupported Go wire type %s (%s)", path, goType, goType.Kind())
		return ""
	}
}

func parseSchemaTypes(raw any) ([]string, bool) {
	switch v := raw.(type) {
	case string:
		return []string{v}, false
	case []any:
		var nonNull []string
		nullable := false
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				continue
			}
			if s == "null" {
				nullable = true
				continue
			}
			nonNull = append(nonNull, s)
		}
		return nonNull, nullable
	default:
		return nil, false
	}
}

func decodeAdditionalPropertiesSchema(t *testing.T, path string, raw any) (runtimeAdminOpenAPISchema, bool) {
	t.Helper()
	if raw == nil {
		return runtimeAdminOpenAPISchema{}, false
	}
	if _, isBool := raw.(bool); isBool {
		return runtimeAdminOpenAPISchema{}, false
	}
	encoded, err := yaml.Marshal(raw)
	if err != nil {
		t.Fatalf("%s: marshal additionalProperties: %v", path, err)
	}
	var out runtimeAdminOpenAPISchema
	if err := yaml.Unmarshal(encoded, &out); err != nil {
		t.Fatalf("%s: decode additionalProperties: %v", path, err)
	}
	return out, true
}

func assertEnumMatches(t *testing.T, path string, got, want []string) {
	t.Helper()
	gotSorted := slices.Clone(got)
	wantSorted := slices.Clone(want)
	slices.Sort(gotSorted)
	slices.Sort(wantSorted)
	if !slices.Equal(gotSorted, wantSorted) {
		t.Errorf("%s: enum mismatch:\n  got:  %v\n  want: %v", path, got, want)
	}
}

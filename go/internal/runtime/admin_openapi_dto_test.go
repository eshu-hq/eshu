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
	Type       any                                  `yaml:"type"`
	Required   []string                             `yaml:"required"`
	Properties map[string]runtimeAdminOpenAPISchema `yaml:"properties"`
}

// TestRuntimeAdminOpenAPIDTOsMatchGoWireTypes pins the runtime-owned admin
// request/response DTOs to their component schemas in
// docs/openapi/runtime-admin-v1.yaml so property names, response requiredness,
// and nullable slice shapes fail fast on drift.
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

	// nilSliceFields lists response fields whose Go slice can marshal as JSON
	// null (not initialized to empty slice in every return path and no omitempty).
	cases := []struct {
		schema         string
		goType         reflect.Type
		checkRequired  bool
		nilSliceFields map[string]bool
	}{
		{schema: "ReplayRequest", goType: reflect.TypeFor[replayRequest]()},
		{
			schema: "ReplayResponse", goType: reflect.TypeFor[replayResponse](),
			checkRequired: true, nilSliceFields: map[string]bool{"work_item_ids": true},
		},
		{schema: "RefinalizeRequest", goType: reflect.TypeFor[refinalizeRequest]()},
		{
			schema: "RefinalizeResponse", goType: reflect.TypeFor[refinalizeResponse](),
			checkRequired: true, nilSliceFields: map[string]bool{"scope_ids": true},
		},
		{
			schema: "SkippedScopesReport", goType: reflect.TypeFor[recovery.SkippedScopesReport](),
			checkRequired: true,
		},
		{
			schema: "DeltaActiveScopesReport", goType: reflect.TypeFor[recovery.DeltaActiveScopesReport](),
			checkRequired: true,
		},
		{
			schema: "ReindexRequestsWrittenReport", goType: reflect.TypeFor[recovery.ReindexRequestsWrittenReport](),
			checkRequired: true,
		},
		{schema: "LegacyWorkloadRetirementRequest", goType: reflect.TypeFor[legacyWorkloadRetirementRequest]()},
		{
			schema: "LegacyWorkloadRetirementCandidate", goType: reflect.TypeFor[legacyworkload.RetireCandidate](),
			checkRequired: true,
		},
		{
			schema: "LegacyWorkloadRetirementResponse", goType: reflect.TypeFor[legacyworkload.RetireResponse](),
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
			for name := range goFields {
				if _, ok := schema.Properties[name]; !ok {
					t.Errorf("%s: Go json field %q missing from OpenAPI properties", tc.schema, name)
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
			for name, expectNullable := range tc.nilSliceFields {
				prop, ok := schema.Properties[name]
				if !ok {
					continue
				}
				gotNullable := schemaAllowsNull(prop.Type)
				if gotNullable != expectNullable {
					t.Errorf("%s.%s nullable=%v (type=%v), want %v", tc.schema, name, gotNullable, prop.Type, expectNullable)
				}
			}
		})
	}
}

func schemaAllowsNull(raw any) bool {
	list, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, item := range list {
		if s, ok := item.(string); ok && s == "null" {
			return true
		}
	}
	return false
}

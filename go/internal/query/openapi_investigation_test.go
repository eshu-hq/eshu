// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

func TestOpenAPISpecServiceInvestigationExposesCoverageFields(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("json.Unmarshal(OpenAPISpec()) error = %v, want nil", err)
	}
	paths := testutil.MustMapField(t, spec, "paths")
	investigationPath := testutil.MustMapField(t, paths, "/api/v0/investigations/services/{service_name}")
	investigationGet := testutil.MustMapField(t, investigationPath, "get")
	responses := testutil.MustMapField(t, investigationGet, "responses")
	okResponse := testutil.MustMapField(t, responses, "200")
	content := testutil.MustMapField(t, testutil.MustMapField(t, okResponse, "content"), "application/json")
	properties := testutil.MustMapField(t, testutil.MustMapField(t, content, "schema"), "properties")

	for _, field := range []string{
		"repositories_considered",
		"repositories_with_evidence",
		"evidence_families_found",
		"coverage_summary",
		"investigation_findings",
		"recommended_next_calls",
	} {
		if _, ok := properties[field]; !ok {
			t.Fatalf("investigation response schema missing %s", field)
		}
	}
}

func TestOpenAPISpecIncludesInvestigationPacketRoutes(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("json.Unmarshal(OpenAPISpec()) error = %v, want nil", err)
	}
	paths := testutil.MustMapField(t, spec, "paths")
	tests := []struct {
		path        string
		operationID string
		parameters  []string
	}{
		{
			path:        "/api/v0/investigations/supply-chain/impact/packet",
			operationID: "getSupplyChainImpactPacket",
			parameters:  []string{"finding_id", "repository_id", "max_source_facts"},
		},
		{
			path:        "/api/v0/investigations/deployable-unit/packet",
			operationID: "getDeployableUnitPacket",
			parameters:  []string{"scope_id", "generation_id", "repository_id", "max_source_facts"},
		},
		{
			path:        "/api/v0/investigations/drift/packet",
			operationID: "getDriftPacket",
			parameters:  []string{"scope_id", "provider", "cloud_resource_uid", "max_source_facts", "limit", "offset"},
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.operationID, func(t *testing.T) {
			t.Parallel()

			get := testutil.MustMapField(t, testutil.MustMapField(t, paths, tc.path), "get")
			if got := get["operationId"]; got != tc.operationID {
				t.Fatalf("operationId = %#v, want %#v", got, tc.operationID)
			}
			parameters := get["parameters"].([]any)
			for _, name := range tc.parameters {
				if !openAPIParametersIncludeName(parameters, name) {
					t.Fatalf("parameters missing %q: %#v", name, parameters)
				}
			}
			responses := testutil.MustMapField(t, get, "responses")
			okResponse := testutil.MustMapField(t, responses, "200")
			schema := testutil.MustMapField(
				t,
				testutil.MustMapField(
					t,
					testutil.MustMapField(t, okResponse, "content"),
					"application/json",
				),
				"schema",
			)
			if tc.operationID == "getDriftPacket" {
				allOf, ok := schema["allOf"].([]any)
				if !ok || len(allOf) != 2 {
					t.Fatalf("200 schema allOf = %#v, want 2-element InvestigationEvidencePacket + pagination", schema["allOf"])
				}
				base, _ := allOf[0].(map[string]any)
				if got := base["$ref"]; got != "#/components/schemas/InvestigationEvidencePacket" {
					t.Fatalf("200 schema allOf[0] ref = %#v, want InvestigationEvidencePacket", got)
				}
				ext := testutil.MustMapField(t, allOf[1].(map[string]any), "properties")
				for _, field := range []string{"count", "limit", "offset", "truncated", "next_offset", "pagination"} {
					if _, ok := ext[field]; !ok {
						t.Fatalf("drift packet 200 schema missing %q", field)
					}
				}
			} else if got := schema["$ref"]; got != "#/components/schemas/InvestigationEvidencePacket" {
				t.Fatalf("200 schema ref = %#v, want InvestigationEvidencePacket", got)
			}
		})
	}
}

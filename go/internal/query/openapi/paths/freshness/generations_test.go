// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGenerationsSchemaIncludesAWSWarningFields(t *testing.T) {
	t.Parallel()

	raw := "{" + strings.TrimRight(strings.TrimSpace(Generations), ",") + "}"
	var doc map[string]struct {
		Get struct {
			Responses map[string]struct {
				Content map[string]struct {
					Schema struct {
						Properties struct {
							Generations struct {
								Items struct {
									Properties map[string]struct {
										Type  string `json:"type"`
										Items *struct {
											Type string `json:"type"`
										} `json:"items"`
									} `json:"properties"`
								} `json:"items"`
							} `json:"generations"`
						} `json:"properties"`
					} `json:"schema"`
				} `json:"content"`
			} `json:"responses"`
		} `json:"get"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal Generations OpenAPI fragment: %v", err)
	}

	pathSpec, ok := doc["/api/v0/freshness/generations"]
	if !ok {
		t.Fatal("missing /api/v0/freshness/generations path in Generations fragment")
	}
	props := pathSpec.Get.Responses["200"].Content["application/json"].Schema.Properties.Generations.Items.Properties

	for _, arrayField := range []string{"denied_services", "skipped_services"} {
		prop, exists := props[arrayField]
		if !exists {
			t.Fatalf("generations item schema missing %q", arrayField)
		}
		if prop.Type != "array" || prop.Items == nil || prop.Items.Type != "string" {
			t.Fatalf("generations item schema %q = %+v, want array of string", arrayField, prop)
		}
	}

	warningCount, exists := props["warning_count"]
	if !exists {
		t.Fatal(`generations item schema missing "warning_count"`)
	}
	if warningCount.Type != "integer" {
		t.Fatalf(`generations item schema "warning_count" type = %q, want integer`, warningCount.Type)
	}
	warningsTruncated, exists := props["warnings_truncated"]
	if !exists {
		t.Fatal(`generations item schema missing "warnings_truncated"`)
	}
	if warningsTruncated.Type != "boolean" {
		t.Fatalf(`generations item schema "warnings_truncated" type = %q, want boolean`, warningsTruncated.Type)
	}
}

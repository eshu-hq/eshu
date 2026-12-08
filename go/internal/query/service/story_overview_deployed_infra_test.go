// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package service

import "testing"

func TestBuildServiceStoryResponsePreservesDeployedInfrastructureAndSection(t *testing.T) {
	t.Parallel()

	t.Run("with deployed infrastructure items", func(t *testing.T) {
		t.Parallel()
		summary := map[string]any{
			"repository_id":                  "repo-billing",
			"total_items":                    3,
			"cloud_resource_count":           1,
			"terraform_state_resource_count": 1,
			"dns_record_count":               1,
		}
		got := BuildServiceStoryResponse("billing", map[string]any{
			"id":                      "workload:billing",
			"name":                    "billing",
			"deployed_infrastructure": summary,
		})
		if _, ok := got["deployed_infrastructure"].(map[string]any); !ok {
			t.Fatalf("deployed_infrastructure missing from service story response: %#v", got["deployed_infrastructure"])
		}
		sections, ok := got["story_sections"].([]map[string]any)
		if !ok {
			t.Fatalf("story_sections type = %T, want []map[string]any", got["story_sections"])
		}
		var foundSummary string
		for _, section := range sections {
			if section["title"] == "deployed_infrastructure" {
				foundSummary, _ = section["summary"].(string)
				break
			}
		}
		wantSummary := "3 deployed infrastructure item(s) (1 cloud resource(s), 1 terraform state resource(s), 1 DNS record(s))"
		if foundSummary != wantSummary {
			t.Fatalf("deployed_infrastructure section summary = %q, want %q", foundSummary, wantSummary)
		}
	})

	t.Run("without deployed infrastructure", func(t *testing.T) {
		t.Parallel()
		got := BuildServiceStoryResponse("billing", map[string]any{
			"id":   "workload:billing",
			"name": "billing",
		})
		if _, ok := got["deployed_infrastructure"]; ok {
			t.Fatalf("unexpected deployed_infrastructure on service story response: %#v", got["deployed_infrastructure"])
		}
		sections, ok := got["story_sections"].([]map[string]any)
		if !ok {
			t.Fatalf("story_sections type = %T, want []map[string]any", got["story_sections"])
		}
		for _, section := range sections {
			if section["title"] == "deployed_infrastructure" {
				t.Fatalf("unexpected deployed_infrastructure section when summary is absent: %#v", section)
			}
		}
	})
}

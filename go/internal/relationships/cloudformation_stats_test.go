// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func cfnExporter(scope, exportName string) facts.Envelope {
	return facts.Envelope{
		ScopeID: scope,
		Payload: map[string]any{
			"relative_path": "stacks/" + exportName + ".yaml",
			"parsed_file_data": map[string]any{
				"cloudformation_cross_stack_exports": []any{map[string]any{"name": exportName}},
			},
		},
	}
}

// TestDiscoverEvidenceWithStatsTalliesCloudFormationOutcomes proves every
// CloudFormation fail-closed branch is observable in DiscoveryStats.
func TestDiscoverEvidenceWithStatsTalliesCloudFormationOutcomes(t *testing.T) {
	t.Parallel()

	importer := facts.Envelope{
		ScopeID: "repo-app",
		Payload: map[string]any{
			"relative_path": "stacks/app.yaml",
			"parsed_file_data": map[string]any{
				"cloudformation_cross_stack_imports": []any{
					map[string]any{"name": "unique-export"},
					map[string]any{"name": "shared-export"},
					map[string]any{"name": "missing-export"},
					map[string]any{"name": "self-only-export"},
				},
				"cloudformation_resources": []any{
					map[string]any{
						"name":                "Disabled",
						"resource_type":       "AWS::CloudFormation::Stack",
						"template_url":        "https://s3.amazonaws.com/b/x.yaml",
						"condition_evaluated": true,
						"condition_value":     false,
					},
					map[string]any{
						"name":                "DisabledBucket",
						"resource_type":       "AWS::S3::Bucket",
						"condition_evaluated": true,
						"condition_value":     false,
					},
				},
			},
		},
	}
	selfExporter := cfnExporter("repo-app", "self-only-export")
	envelopes := []facts.Envelope{
		importer,
		selfExporter,
		cfnExporter("repo-net", "unique-export"),
		cfnExporter("repo-net", "shared-export"),
		cfnExporter("repo-db", "shared-export"),
	}

	_, stats := discoverEvidenceWithStats(t, envelopes, nil)
	got := stats.CloudFormationCrossStack
	if got.Resolved != 1 || got.NoExporter != 2 || got.MultiExporter != 1 || got.ConditionSkipped != 1 {
		t.Fatalf("CloudFormationCrossStack = %+v, want Resolved=1 NoExporter=2 MultiExporter=1 ConditionSkipped=1", got)
	}
}

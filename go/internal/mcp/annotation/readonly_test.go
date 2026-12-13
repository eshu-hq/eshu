// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package annotation_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/annotation"
	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

func TestTitle(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"list_indexed_repositories":          "List Indexed Repositories",
		"ask":                                "Ask",
		"find_dead_iac":                      "Find Dead IaC",
		"list_ci_cd_runs":                    "List CI/CD Runs",
		"count_sbom_attestation_attachments": "Count SBOM Attestation Attachments",
		"list_dns_records":                   "List DNS Records",
		"count_ssm_host_inventory":           "Count SSM Host Inventory",
		"list_secrets_iam_posture_gaps":      "List Secrets IAM Posture Gaps",
		"search_php_configuration":           "Search PHP Configuration",
		"dispatch_cfg_summary":               "Dispatch CFG Summary",
		"dispatch_pdg_summary":               "Dispatch PDG Summary",
		"list_service_api_endpoints":         "List Service API Endpoints",
		"list_aws_runtime_drift_findings":    "List AWS Runtime Drift Findings",
		"get_oncall_schedule":                "Get On-Call Schedule",
		"list_pagerduty_services":            "List PagerDuty Services",
		"ci_status":                          "CI Status",
		"":                                   "",
	}
	for name, want := range tests {
		if got := annotation.Title(name); got != want {
			t.Errorf("Title(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestApplyReadOnly(t *testing.T) {
	t.Parallel()
	tools := annotation.ApplyReadOnly([]toolcontract.ToolDefinition{{Name: "find_code"}, {Name: "ask"}})
	if len(tools) != 2 {
		t.Fatalf("len = %d, want 2", len(tools))
	}
	for _, tool := range tools {
		got := tool.Annotations
		if got == nil {
			t.Fatalf("tool %q has no annotations", tool.Name)
		}
		if got.Title != annotation.Title(tool.Name) {
			t.Errorf("tool %q title = %q", tool.Name, got.Title)
		}
		for hint, check := range map[string]struct {
			got  *bool
			want bool
		}{
			"readOnlyHint":    {got.ReadOnlyHint, true},
			"destructiveHint": {got.DestructiveHint, false},
			"idempotentHint":  {got.IdempotentHint, true},
			"openWorldHint":   {got.OpenWorldHint, false},
		} {
			if check.got == nil || *check.got != check.want {
				t.Errorf("tool %q %s = %v, want %t", tool.Name, hint, check.got, check.want)
			}
		}
	}
	// Each definition owns its hints: mutating one cannot reach another.
	*tools[0].Annotations.ReadOnlyHint = false
	if !*tools[1].Annotations.ReadOnlyHint {
		t.Fatal("annotations are shared between tools")
	}
}

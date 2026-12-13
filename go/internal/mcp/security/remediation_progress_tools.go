// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securitytools

import toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// ToolGetRemediationProgress is the longitudinal remediation progress and Jira
// ticket verification MCP tool.
const ToolGetRemediationProgress = "get_security_remediation_progress"

func remediationProgressTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name: ToolGetRemediationProgress,
			Description: "Evaluate scan-lapse-safe longitudinal vulnerability remediation progress and automated Jira ticket verification verdicts via GET /api/v0/security/remediation/progress. " +
				"Classifies baseline-vs-current deltas into four mutually exclusive buckets (patched_on_active_resource, closed_resource_replaced_or_retired, closed_scan_stopped_unverified, newly_introduced) and surfaces scan_lapse_warnings, ticket_verdicts, unticketed_exposures, and truth.omissions.",
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"account_id": map[string]any{
						"type":        "string",
						"description": "Optional cloud account ID filter.",
					},
					"region": map[string]any{
						"type":        "string",
						"description": "Optional cloud region filter.",
					},
					"resource_type": map[string]any{
						"type":        "string",
						"description": "Optional compute resource type filter.",
					},
					"cve_id": map[string]any{
						"type":        "string",
						"description": "Optional CVE identifier filter.",
					},
					"project_key": map[string]any{
						"type":        "string",
						"description": "Optional Jira project key filter.",
					},
					"baseline_date": map[string]any{
						"type":        "string",
						"description": "Optional explicit baseline snapshot date (YYYY-MM-DD).",
					},
					"baseline_window_days": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"maximum":     365,
						"description": "Optional lookback window in days when baseline_date is omitted (1..365, default 30).",
					},
					"current_date": map[string]any{
						"type":        "string",
						"description": "Optional comparison snapshot date (YYYY-MM-DD); defaults to live current state.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"default":     100,
						"minimum":     1,
						"maximum":     500,
						"description": "Default maximum rows returned per paginated section when max_deltas or max_tickets is omitted (1..500, default 100).",
					},
					"max_deltas": map[string]any{
						"type":        "integer",
						"default":     100,
						"minimum":     1,
						"maximum":     500,
						"description": "Maximum finding delta rows returned (1..500, default 100).",
					},
					"max_tickets": map[string]any{
						"type":        "integer",
						"default":     100,
						"minimum":     1,
						"maximum":     500,
						"description": "Maximum ticket verification verdicts and unticketed exposures returned (1..500, default 100).",
					},
					"section": map[string]any{
						"type":        "string",
						"enum":        []string{"all", "deltas", "ticket_verdicts", "unticketed_exposures", "scan_lapse_warnings", "by_account"},
						"default":     "all",
						"description": "Optional target remediation progress section to paginate independently without repeating sibling slices.",
					},
					"offset": map[string]any{
						"type":        "integer",
						"default":     0,
						"minimum":     0,
						"maximum":     10000,
						"description": "Zero-based pagination offset across deltas, ticket_verdicts, unticketed_exposures, scan_lapse_warnings, and by_account.",
					},
				},
				"required": []string{},
			},
		},
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdtools

import (
	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

// ReadModelTools returns the MCP tool definitions for the indexed CI/CD runs
// and deployments current-state read models.
func ReadModelTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name:        "list_ci_cd_runs",
			Description: "List current-state CI/CD workflow runs from the indexed cicd_runs_current read model, ordered newest first by started_at then (scope_id, provider, run_id, run_attempt) with cursor pagination. Filter by repository_id, workflow_name, commit_sha, branch, environment, status, provider, or scope_id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repository_id": map[string]any{
						"type":        "string",
						"description": "Optional canonical repository ID or human repository selector.",
					},
					"workflow_name": map[string]any{
						"type":        "string",
						"description": "Optional CI/CD workflow name filter.",
					},
					"commit_sha": map[string]any{
						"type":        "string",
						"description": "Optional commit SHA filter.",
					},
					"branch": map[string]any{
						"type":        "string",
						"description": "Optional git branch filter.",
					},
					"environment": map[string]any{
						"type":        "string",
						"description": "Optional declared CI environment filter.",
					},
					"status": map[string]any{
						"type":        "string",
						"description": "Optional provider run status filter such as queued, in_progress, completed, or waiting.",
					},
					"provider": map[string]any{
						"type":        "string",
						"description": "Optional CI/CD provider filter such as github_actions or gitlab_ci.",
					},
					"scope_id": map[string]any{
						"type":        "string",
						"description": "Optional ingestion scope ID filter.",
					},
					"cursor": map[string]any{
						"type":        "string",
						"description": "Opaque pagination cursor returned as next_cursor from a previous truncated page.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum CI/CD runs to return per page.",
						"default":     50,
						"minimum":     1,
						"maximum":     200,
					},
				},
			},
		},
		{
			Name:        "list_ci_cd_deployments",
			Description: "List current-state CI/CD deployments from the indexed cicd_deployments_current read model, ordered newest first by provider_created_at then (scope_id, provider, deployment_id) with cursor pagination. Filter by repository_id, environment, commit_sha, branch, status, provider, or scope_id. Rows are provider Deployments API objects only: workflows that deploy through a CLI step without a GitHub environment never appear here, so use list_ci_cd_runs for workflow-run deploy evidence. An empty first page anchored by repository_id or scope_id carries collector_readiness, a deployment_coverage block (whether workflow runs exist and active collector warnings such as deployment_permission_denied), and a list_ci_cd_runs recommended_next_calls entry when the anchor has workflow runs.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repository_id": map[string]any{
						"type":        "string",
						"description": "Optional canonical repository ID or human repository selector.",
					},
					"environment": map[string]any{
						"type":        "string",
						"description": "Optional target deployment environment filter.",
					},
					"commit_sha": map[string]any{
						"type":        "string",
						"description": "Optional deployed commit SHA filter.",
					},
					"branch": map[string]any{
						"type":        "string",
						"description": "Optional deployed git ref/branch filter.",
					},
					"status": map[string]any{
						"type":        "string",
						"description": "Optional deployment status filter such as success, failure, in_progress, queued, error, or inactive.",
					},
					"provider": map[string]any{
						"type":        "string",
						"description": "Optional CI/CD provider filter such as github_actions (the provider token ci.deployment_event facts carry).",
					},
					"scope_id": map[string]any{
						"type":        "string",
						"description": "Optional ingestion scope ID filter.",
					},
					"cursor": map[string]any{
						"type":        "string",
						"description": "Opaque pagination cursor returned as next_cursor from a previous truncated page.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum CI/CD deployments to return per page.",
						"default":     50,
						"minimum":     1,
						"maximum":     200,
					},
				},
			},
		},
	}
}

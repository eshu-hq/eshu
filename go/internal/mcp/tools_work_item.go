// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func workItemTools() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "list_work_item_evidence",
			Description: "List bounded Jira/work-item source evidence by scope, project, work-item key, provider issue id, URL fingerprint, external URL, or observed-after window. Evidence remains source-only and does not verify pull request, commit, deployment, runtime artifact, image, version, service, or incident truth.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"scope_id": map[string]any{
						"type":        "string",
						"description": "Optional Jira collector scope id.",
					},
					"project_key": map[string]any{
						"type":        "string",
						"description": "Optional Jira project key.",
					},
					"work_item_key": map[string]any{
						"type":        "string",
						"description": "Optional Jira issue/work-item key such as OPS-123.",
					},
					"provider_work_item_id": map[string]any{
						"type":        "string",
						"description": "Optional provider-native Jira issue id.",
					},
					"external_url": map[string]any{
						"type":        "string",
						"description": "Optional external URL to fingerprint server-side after sensitive query keys are removed. Raw URL is not returned.",
					},
					"url_fingerprint": map[string]any{
						"type":        "string",
						"description": "Optional sanitized URL fingerprint.",
					},
					"observed_after": map[string]any{
						"type":        "string",
						"description": "Optional RFC3339 observation lower bound.",
					},
					"after_fact_id": map[string]any{
						"type":        "string",
						"description": "Fact id from next_cursor when continuing a truncated page.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum evidence rows to return.",
						"default":     25,
						"minimum":     1,
						"maximum":     200,
					},
				},
			},
		},
	}
}

func workItemReadModelTools() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "list_work_items",
			Description: "List bounded, cursor-paged Jira work items from the indexed work_items_current read model by project, status, issue type, priority, epic, sprint, label, component, linked repository, or full-text search query. Assignee and reporter identity are never returned.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"scope_id":             map[string]any{"type": "string", "description": "Optional Jira collector scope id."},
					"provider":             map[string]any{"type": "string", "description": "Optional work-item provider filter (for example jira)."},
					"project_key":          map[string]any{"type": "string", "description": "Optional Jira project key filter."},
					"status":               map[string]any{"type": "string", "description": "Optional workflow status filter."},
					"issue_type":           map[string]any{"type": "string", "description": "Optional issue type filter (for example Epic, Story, Bug)."},
					"priority":             map[string]any{"type": "string", "description": "Optional priority filter."},
					"epic_key":             map[string]any{"type": "string", "description": "Optional parent epic work-item key filter."},
					"sprint_name":          map[string]any{"type": "string", "description": "Optional sprint name filter."},
					"sprint_state":         map[string]any{"type": "string", "description": "Optional sprint state filter (for example active, closed)."},
					"label":                map[string]any{"type": "string", "description": "Optional exact label filter."},
					"component":            map[string]any{"type": "string", "description": "Optional exact component filter."},
					"linked_repository_id": map[string]any{"type": "string", "description": "Optional canonical linked repository id filter."},
					"q":                    map[string]any{"type": "string", "description": "Optional full-text search over summary and work_item_key."},
					"cursor":               map[string]any{"type": "string", "description": "Opaque continuation cursor from the previous page's next_cursor."},
					"limit":                map[string]any{"type": "integer", "description": "Maximum work items to return (1-200).", "default": 50, "minimum": 1, "maximum": 200},
				},
			},
		},
		{
			Name:        "get_work_item_detail",
			Description: "Get one Jira work item detail record from work_items_current by work_item_key (including linked repositories, sanitized external links, issue links, subtasks, labels, components, and epic/parent hierarchy). Assignee and reporter identity are never returned.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"work_item_key"},
				"properties": map[string]any{
					"work_item_key": map[string]any{"type": "string", "description": "Work-item key such as PLAT-101."},
					"scope_id":      map[string]any{"type": "string", "description": "Optional scope qualifier when the same key exists in multiple scopes."},
					"provider":      map[string]any{"type": "string", "description": "Optional provider qualifier (for example jira)."},
				},
			},
		},
	}
}

func workItemsListRequest(args map[string]any) *routecontract.Request {
	q := map[string]string{}
	for _, key := range []string{
		"scope_id", "provider", "project_key", "status", "issue_type", "priority",
		"epic_key", "sprint_name", "sprint_state", "label", "component",
		"linked_repository_id", "q", "cursor",
	} {
		if v := str(args, key); v != "" {
			q[key] = v
		}
	}
	q["limit"] = intString(args, "limit", 50)
	return &routecontract.Request{Method: "GET", Path: "/api/v0/work-items", Query: q}
}

func workItemDetailRequest(args map[string]any) (*routecontract.Request, error) {
	key := strings.TrimSpace(str(args, "work_item_key"))
	if key == "" || strings.EqualFold(key, "evidence") {
		return nil, fmt.Errorf("work_item_key is required and cannot be reserved route \"evidence\"")
	}
	q := map[string]string{}
	for _, k := range []string{"scope_id", "provider"} {
		if v := str(args, k); v != "" {
			q[k] = v
		}
	}
	return &routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/work-items/" + url.PathEscape(key),
		Query:  q,
	}, nil
}

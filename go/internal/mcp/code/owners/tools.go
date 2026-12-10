// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeownerstools

import (
	"github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

// Tools returns the CODEOWNERS ownership tool definition owned by this
// package. The root package splices it into ReadOnlyTools at its
// long-standing position via the codeownersTools wrapper, so the
// client-visible registration order is unchanged.
func Tools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		codeownersOwnershipTool(),
	}
}

func codeownersOwnershipTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "list_codeowners_ownership",
		Description: "List CODEOWNERS rule-to-owner declarations from Phase 3 DECLARES_CODEOWNER graph edges. When repository_id (canonical ID, repository name, or org/repo slug) is supplied, returns that repository's keyset-paged rules plus effective_owner and default_owners resolved by manifest-vs-codeowners precedence (exact/derived service-catalog manifest wins; otherwise highest-order_index catch-all '*' or '/*' rule wins over narrower path overrides with all co-owners returned; falling back to the highest-order_index path rule only when no catch-all exists). When repository_id is omitted, performs a bounded cursor-paginated bulk read across repositories (optionally filtered by repository_ids and/or owner_ref).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"repository_id": map[string]any{
					"type":        "string",
					"description": "Optional repository selector (canonical ID, repository name, or org/repo slug) for a single-repository rule listing. Omit for bounded bulk reads.",
				},
				"repository_ids": map[string]any{
					"type":        "array",
					"description": "Optional list of repository selectors (canonical IDs, names, or org/repo slugs) for a bounded bulk CODEOWNERS summary read (max 100). Cannot be combined with repository_id.",
					"items": map[string]any{
						"type": "string",
					},
					"maxItems": 100,
				},
				"owner_ref": map[string]any{
					"type":        "string",
					"description": "Optional CodeownerTeam owner ref filter (for example @org/team) anchored on the CodeownerTeam.ref index for bulk reads. Cannot be combined with repository_id.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum ownership rows (single-repository mode) or repository summaries (bulk mode) to return.",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
				},
				"after_order_index": map[string]any{
					"type":        "integer",
					"description": "Single-repository keyset cursor order_index component from a prior next_cursor. Must be sent with after_pattern and after_ref when repository_id is set.",
				},
				"after_pattern": map[string]any{
					"type":        "string",
					"description": "Single-repository keyset cursor pattern component from a prior next_cursor. Must be sent with after_order_index and after_ref when repository_id is set.",
				},
				"after_ref": map[string]any{
					"type":        "string",
					"description": "Single-repository keyset cursor owner_ref component from a prior next_cursor. Must be sent with after_order_index and after_pattern when repository_id is set.",
				},
				"after_repository_id": map[string]any{
					"type":        "string",
					"description": "Bulk-mode keyset cursor repository_id component from a prior next_cursor. Used only when repository_id is omitted.",
				},
			},
		},
	}
}

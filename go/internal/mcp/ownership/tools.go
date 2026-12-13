// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownershiptools

import (
	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

// Tools returns the batch resource ownership resolution MCP tool definition
// owned by this package. Root appends it at the end of ReadOnlyTools() so no
// earlier tool registration index moves.
func Tools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		resolveResourceOwnersTool(),
	}
}

func resolveResourceOwnersTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "resolve_resource_owners",
		Description: "Resolve 1 to 100 cloud resources (ARNs, CloudResource or OciRegistryRepository UIDs, ECR repository names, Lambda function names) or repository selectors (canonical IDs, names, or org/repo slugs) to their owning Git repositories and CODEOWNERS defaults/overrides in one bounded batch call, paged over the resources array with limit and offset (counts and results describe the returned page; pagination.next_args.offset continues the walk). Strictly prefers exact provenance (Terraform state match/backend, owning_repo_id, BUILT_FROM, exact service catalog, direct repository match) over derived ownership (DERIVED_OWNED_BY, derived service catalog), fails closed as ambiguous with sorted bounded candidates on ties, and enforces scoped repository grants without cross-tenant leakage.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"resources": map[string]any{
					"type":        "array",
					"description": "1 to 100 resource selectors (AWS ARN, CloudResource/OciRegistryRepository UID, ECR repository name, Lambda function name, or repository ID/name/org-repo slug) to resolve in input order.",
					"items": map[string]any{
						"type": "string",
					},
					"maxItems": 100,
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Page size over the resources array: how many selectors to resolve and return from offset. Defaults to 100 (all of a full batch).",
					"default":     100,
					"minimum":     1,
					"maximum":     100,
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "Zero-based index into the resources array where this page starts. Pass pagination.next_args.offset with the same resources array to fetch the next page.",
					"default":     0,
					"minimum":     0,
				},
			},
			"required": []string{"resources"},
		},
	}
}

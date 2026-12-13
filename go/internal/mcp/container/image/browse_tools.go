// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimagetools

import (
	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

// BrowseTools returns the graph-backed container-image browse tool definition
// (list_container_images -> GET /api/v0/images). Kept separate from Tools() so
// the parent mcp package's two-slot splice guard in tools_supply_chain.go stays
// intact while ReadOnlyTools appends this tool at the end.
func BrowseTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name:        "list_container_images",
			Description: "List container images (OCI) from the authoritative graph inventory, ordered deterministically by digest then uid with offset continuation. Filter optionally by digest, OCI repository_id, or source tag.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"digest": map[string]any{
						"type":        "string",
						"description": "Optional image digest filter such as sha256:...",
					},
					"repository_id": map[string]any{
						"type":        "string",
						"description": "Optional OCI repository identity such as oci-registry://registry.example/team/api.",
					},
					"tag": map[string]any{
						"type":        "string",
						"description": "Optional source image tag filter such as 1.2.3.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum container images to return per page.",
						"default":     50,
						"minimum":     1,
						"maximum":     200,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based result offset for continuation.",
						"default":     0,
						"minimum":     0,
					},
				},
			},
		},
	}
}

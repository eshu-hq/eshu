// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package doctools

import "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// Tools returns the four documentation read registrations in their canonical
// order within the parent MCP registry.
func Tools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name:        "list_documentation_findings",
			Description: "List durable documentation truth findings by bounded filters.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"scope_id":      map[string]any{"type": "string"},
					"generation_id": map[string]any{"type": "string"},
					"repo":          map[string]any{"type": "string"},
					"target_kind":   map[string]any{"type": "string"},
					"target_id":     map[string]any{"type": "string"},
					"service_id":    map[string]any{"type": "string"},
					"finding_type":  map[string]any{"type": "string"},
					"source_id":     map[string]any{"type": "string"},
					"document_id":   map[string]any{"type": "string"},
					"status":        map[string]any{"type": "string"},
					"truth_level":   map[string]any{"type": "string"},
					"freshness_state": map[string]any{
						"type":        "string",
						"description": "Freshness state filter such as fresh or stale",
					},
					"source_system": map[string]any{
						"type":        "string",
						"description": "Optional documentation source system filter (for example confluence or git).",
					},
					"space_key": map[string]any{
						"type":        "string",
						"description": "Optional Confluence space or documentation project key filter.",
					},
					"document_class": map[string]any{
						"type":        "string",
						"description": "Optional document class filter (for example runbook, adr, architecture, general).",
					},
					"updated_since": map[string]any{
						"type":        "string",
						"description": "Only return findings updated at or after this RFC3339 timestamp",
					},
					"limit": map[string]any{
						"type":    "integer",
						"default": 50,
						"minimum": 1,
						"maximum": 200,
					},
					"cursor": map[string]any{"type": "string"},
				},
				"required": []string{},
			},
		},
		{
			Name:        "list_documentation_facts",
			Description: "List collected documentation source, document, section, link, mention, or claim-candidate facts by bounded scope filters.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"fact_kind": map[string]any{
						"type":        "string",
						"description": "Collected documentation fact kind or shorthand such as source, document, section, link, entity_mention, or claim_candidate",
					},
					"scope_id": map[string]any{"type": "string"},
					"generation_id": map[string]any{
						"type":        "string",
						"description": "Optional. Omit to read the scope's active generation (each scope's active generation for anchor-only calls); superseded generations are not returned as current facts. Set to read that exact generation, even if superseded; data.generation_binding and truth.freshness label it.",
					},
					"repo":        map[string]any{"type": "string"},
					"target_kind": map[string]any{"type": "string"},
					"target_id":   map[string]any{"type": "string"},
					"service_id":  map[string]any{"type": "string"},
					"source_id":   map[string]any{"type": "string"},
					"document_id": map[string]any{"type": "string"},
					"section_id":  map[string]any{"type": "string"},
					"source_system": map[string]any{
						"type":        "string",
						"description": "Optional documentation source system filter (for example confluence or git).",
					},
					"space_key": map[string]any{
						"type":        "string",
						"description": "Optional Confluence space or documentation project key filter.",
					},
					"document_class": map[string]any{
						"type":        "string",
						"description": "Optional document class filter (for example runbook, adr, architecture, general).",
					},
					"q": map[string]any{
						"type":        "string",
						"description": "Case-insensitive search over source display name, document title, section heading, section content, and link target URI",
					},
					"updated_since": map[string]any{
						"type":        "string",
						"description": "Only return facts observed at or after this RFC3339 timestamp",
					},
					"limit": map[string]any{
						"type":    "integer",
						"default": 50,
						"minimum": 1,
						"maximum": 200,
					},
					"cursor": map[string]any{"type": "string"},
				},
				"required": []string{},
			},
		},
		{
			Name:        "get_documentation_evidence_packet",
			Description: "Return the bounded evidence packet for one documentation finding.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"finding_id": map[string]any{
						"type":        "string",
						"description": "Documentation finding identifier",
					},
				},
				"required": []string{"finding_id"},
			},
		},
		{
			Name:        "check_documentation_evidence_packet_freshness",
			Description: "Check whether a saved documentation evidence packet version is current.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"packet_id": map[string]any{
						"type":        "string",
						"description": "Documentation evidence packet identifier",
					},
					"packet_version": map[string]any{
						"type":        "string",
						"description": "Previously saved packet version",
					},
				},
				"required": []string{"packet_id"},
			},
		},
	}
}

// SearchTools returns the read-only MCP tool definition for
// GET /api/v0/documentation/search (search_documentation). Appended at the
// tail of ReadOnlyTools so earlier registration positions stay stable.
func SearchTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name:        "search_documentation",
			Description: "Search collected documentation documents and sections (Confluence runbooks, ADRs, architecture docs, git docs) with bounded pagination and optional source_system, space_key, document_class, repository, or service filters.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"q": map[string]any{
						"type":        "string",
						"description": "Case-insensitive search text over document title, section heading, section content, source display name, and target URI.",
					},
					"source_system": map[string]any{
						"type":        "string",
						"description": "Optional documentation source system filter (for example confluence or git).",
					},
					"space_key": map[string]any{
						"type":        "string",
						"description": "Optional Confluence space or documentation project key filter.",
					},
					"document_class": map[string]any{
						"type":        "string",
						"description": "Optional document class filter (for example runbook, adr, architecture, general).",
					},
					"fact_kind": map[string]any{
						"type":        "string",
						"description": "Optional documentation fact kind or shorthand (source, document, section, link, entity_mention, claim_candidate).",
					},
					"scope_id":      map[string]any{"type": "string"},
					"generation_id": map[string]any{"type": "string"},
					"repo":          map[string]any{"type": "string"},
					"target_kind":   map[string]any{"type": "string"},
					"target_id":     map[string]any{"type": "string"},
					"service_id":    map[string]any{"type": "string"},
					"source_id":     map[string]any{"type": "string"},
					"document_id":   map[string]any{"type": "string"},
					"section_id":    map[string]any{"type": "string"},
					"updated_since": map[string]any{
						"type":        "string",
						"description": "Only return documentation observed at or after this RFC3339 timestamp.",
					},
					"limit": map[string]any{
						"type":    "integer",
						"default": 50,
						"minimum": 1,
						"maximum": 200,
					},
					"cursor": map[string]any{"type": "string"},
				},
				"required": []string{},
			},
		},
	}
}

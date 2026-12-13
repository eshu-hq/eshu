// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semantictools

import "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// SearchTools returns the semantic search MCP tool definitions.
func SearchTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{{
		Name:        "search_semantic_context",
		Description: "Search curated Eshu context for a repository with explicit scope, limit, timeout, truth, and truncation metadata. The response reports corpus_state in words: results: [] with corpus_state populated means the corpus was searched and nothing matched (a real answer); with corpus_state empty means there is nothing to search, so retrying with different words is pointless.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"offset": map[string]any{
					"type":        "integer",
					"description": "Zero-based result offset for paging; use next_offset from a truncated reply. Offset plus limit stays inside the first 100 ranked results; not supported with rerank",
					"default":     0,
					"minimum":     0,
					"maximum":     99,
				},
				"repo_id": map[string]any{
					"type":        "string",
					"description": "Repository id that bounds the searchable corpus.",
				},
				"query": map[string]any{
					"type":        "string",
					"description": "Search query text.",
				},
				"mode": map[string]any{
					"type":        "string",
					"enum":        []any{"keyword", "semantic", "hybrid"},
					"description": "Retrieval mode. Hybrid may report bm25 when no local embedder is configured.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"maximum":     100,
					"description": "Explicit top-K result limit.",
				},
				"timeout_ms": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Server-side retrieval timeout in milliseconds.",
				},
				"service_id": map[string]any{
					"type":        "string",
					"description": "Optional smaller service anchor inside the repository corpus.",
				},
				"workload_id": map[string]any{
					"type":        "string",
					"description": "Optional smaller workload anchor inside the repository corpus.",
				},
				"environment": map[string]any{
					"type":        "string",
					"description": "Optional environment anchor inside the repository corpus.",
				},
				"source_kinds": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "string",
						"enum": []any{
							"code_entity",
							"repository_file",
							"runtime_summary",
							"semantic_context",
						},
					},
					"description": "Optional curated document source-kind filter.",
				},
				"languages": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "string",
					},
					"description": "Optional language filter. Documents are included only when their Labels array " +
						"contains language:<lang> for one of the listed values. " +
						"Values are lowercased; the index is the source of truth for which ones exist " +
						"(e.g. go, python, typescript). An empty array means no filter, and an unmatched " +
						"value returns an empty result set rather than an error.",
				},
				"rerank": map[string]any{
					"type": "boolean",
					"description": "Opt into graph-neighborhood reranking over the in-scope results. " +
						"When true the response reports the reranking state, per-result ranking basis, " +
						"and recommended next calls. Off by default.",
				},
			},
			"required": []any{"repo_id", "query", "mode", "limit", "timeout_ms"},
		},
	}}
}

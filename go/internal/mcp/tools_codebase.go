// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	codeinteltools "github.com/eshu-hq/eshu/go/internal/mcp/code/intel"
	iacmanagementtools "github.com/eshu-hq/eshu/go/internal/mcp/iac/management"
	replatformingtools "github.com/eshu-hq/eshu/go/internal/mcp/replatforming"
)

func codebaseTools() []ToolDefinition {
	// intel holds the nine code-intelligence definitions owned by the
	// code/intel package, spliced into this block at their long-standing
	// positions around the import-dependency and security helpers. The
	// interleaved neighbors rule out a whole-slice append, so this guard
	// makes an arity change fail fast here instead of silently dropping a
	// tenth definition or panicking on an index below.
	intel := codeinteltools.Tools()
	if len(intel) != 9 {
		panic("codeinteltools.Tools must return exactly the nine spliced definitions")
	}
	tools := []ToolDefinition{
		intel[0],
		intel[1],
		intel[2],
		importDependencyTool(),
		intel[3],
		intel[4],
		intel[5],
		securityInvestigationTool(),
	}
	tools = append(tools, codeRelationshipTools()...)
	// The three dead-code definitions owned by the code/dead package splice
	// in at this position to preserve the long-standing registration order.
	// Appending the whole family slice keeps a future arity change loud at
	// the order test instead of panicking on an index.
	tools = append(tools, deadCodeTools()...)
	// iac holds the five IaC-management definitions owned by the
	// iac/management package, spliced into this block at their long-standing
	// positions around the replatforming and drift neighbors. The interleaved
	// neighbors rule out a whole-slice append, so this guard makes an arity
	// change fail fast here instead of silently dropping a sixth definition
	// or panicking on an index below.
	iac := iacmanagementtools.Tools()
	if len(iac) != 5 {
		panic("iacmanagementtools.Tools must return exactly the five spliced definitions")
	}
	// rplat holds the two replatforming definitions owned by the
	// replatforming package, spliced into this block at their long-standing
	// positions around the drift neighbor. The interleaved neighbor rules
	// out a whole-slice append, so this guard makes an arity change fail
	// fast here instead of silently dropping a third definition or
	// panicking on an index below.
	rplat := replatformingtools.Tools()
	if len(rplat) != 2 {
		panic("replatformingtools.Tools must return exactly the two spliced definitions")
	}
	tools = append(tools, []ToolDefinition{
		{
			Name:        "find_dead_iac",
			Description: "Find unused or ambiguous Terraform modules, Helm charts, Kustomize paths, Ansible roles, and Docker Compose services across an explicit set of canonical repository identifiers. Without reducer-materialized reachability rows, a scope whose IaC content exceeds the 128 MiB analysis budget or includes a repository with more than 10,000 files returns HTTP 422 with no findings; narrow repo_ids.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repo_id": map[string]any{
						"type":        "string",
						"description": "Optional single canonical repository identifier",
					},
					"repo_ids": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Canonical repository identifiers to include in the IaC reachability scope; at most 10 selectors together with repo_id, counted after trimming and deduplication",
					},
					"families": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional IaC families to include: terraform, helm, kustomize, ansible, compose",
					},
					"include_ambiguous": map[string]any{
						"type":        "boolean",
						"description": "Whether to include dynamically referenced artifacts that need stronger evidence",
						"default":     false,
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum IaC cleanup findings to return",
						"default":     100,
						"minimum":     1,
						"maximum":     500,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based result offset for paging materialized or derived findings",
						"default":     0,
						"minimum":     0,
					},
				},
				"required": []string{},
			},
		},
		{
			Name:        "find_unmanaged_resources",
			Description: "Find AWS cloud resources from active reducer drift facts. The default page is limited to resources with no Terraform config owner or only Terraform state ownership; explicitly select image_version_drift or value_comparison_inconclusive to inspect managed value drift or degraded comparison evidence.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"scope_id": map[string]any{
						"type":        "string",
						"description": "Exact AWS collector scope, for example aws:123456789012:us-east-1:lambda",
					},
					"account_id": map[string]any{
						"type":        "string",
						"description": "AWS account ID used to bound the active finding read",
					},
					"region": map[string]any{
						"type":        "string",
						"description": "Optional AWS region when account_id is supplied",
					},
					"finding_kinds": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": iacmanagementtools.FindingKindsDescription,
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum unmanaged resource findings to return",
						"default":     100,
						"minimum":     1,
						"maximum":     500,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based result offset for paging findings",
						"default":     0,
						"minimum":     0,
					},
				},
				"required": []string{},
			},
		},
		iac[0],
		iac[1],
		iac[2],
		rplat[0],
		awsRuntimeDriftFindingsTool(),
		iac[3],
		rplat[1],
		iac[4],
	}...)
	// The three complexity/quality definitions owned by the code/quality
	// package splice in at this position to preserve the long-standing
	// registration order. Appending the whole family slice keeps a future
	// arity change loud at the order test instead of panicking here.
	tools = append(tools, codeQualityTools()...)
	tools = append(tools, codeDivergenceTools()...)
	tools = append(tools, []ToolDefinition{
		{
			Name:        "execute_cypher_query",
			Description: "Fallback tool to run a direct, read-only Cypher query against the code graph. Shared-key/all-scope callers only: the query text is caller-supplied and unbounded, so it cannot be intersected against a tenant grant. A scoped or browser-session token is rejected before this tool's request ever reaches the graph.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based row offset for paging; requires an ORDER BY with a unique tie-breaker and no LIMIT in cypher_query. Use next_offset from a truncated reply",
						"default":     0,
						"minimum":     0,
						"maximum":     10000,
					},
					"cypher_query": map[string]any{
						"type":        "string",
						"description": "Read-only Cypher query to execute",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum rows to return when the query does not already include a LIMIT",
						"default":     100,
						"minimum":     1,
						"maximum":     1000,
					},
				},
				"required": []string{"cypher_query"},
			},
		},
		{
			Name:        "visualize_graph_query",
			Description: "Executes a read-only Cypher query and returns a bounded, renderable graph visualization packet (nodes and edges) projected from the graph nodes, relationships, and paths in the result. RETURN whole graph entities (for example RETURN n, r, m) rather than scalar properties; scalar columns are not renderable and yield an explicit unsupported packet. The query is bounded with an injected LIMIT and executed against a read-only session. Shared-key/all-scope callers only: the query text is caller-supplied and unbounded, so it cannot be intersected against a tenant grant. A scoped or browser-session token is rejected before this tool's request ever reaches the graph.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based row offset for paging; requires an ORDER BY with a unique tie-breaker and no terminal LIMIT in cypher_query. Use next_offset from a truncated reply",
						"default":     0,
						"minimum":     0,
						"maximum":     10000,
					},
					"cypher_query": map[string]any{
						"type":        "string",
						"description": "Read-only Cypher query whose returned graph nodes, relationships, and paths are projected into the visualization packet",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum result rows to project when the query does not already include a LIMIT",
						"default":     100,
						"minimum":     1,
						"maximum":     1000,
					},
				},
				"required": []string{"cypher_query"},
			},
		},
		{
			Name:        "search_registry_bundles",
			Description: "Search the pre-indexed package registry catalog (package bundles) by package name, namespace, or PURL. Supply a non-empty query or ecosystem scope; unscoped requests are rejected. Scoped (personal-token) callers see only packages whose visibility is public: private packages, and packages whose fact carries no visibility, are hidden, and an empty grant returns an empty page. Results are ordered by ecosystem, name, and package id, and truncated reports whether more matches exist than the limit.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based bundle offset for paging; use next_offset from a truncated reply",
						"default":     0,
						"minimum":     0,
						"maximum":     10000,
					},
					"query": map[string]any{
						"type":        "string",
						"minLength":   1,
						"pattern":     "\\S",
						"description": "Case-insensitive substring matched against package normalized name, namespace, or PURL. Required unless ecosystem is supplied; must contain a non-whitespace character.",
					},
					"ecosystem": map[string]any{
						"type":        "string",
						"minLength":   1,
						"pattern":     "\\S",
						"description": "Ecosystem scope (e.g. npm, pypi, maven, nuget) to bound the catalog read. Required unless query is supplied; must contain a non-whitespace character.",
					},
					"unique_only": map[string]any{
						"type":        "boolean",
						"description": "Return only distinct package bundles",
						"default":     false,
					},
					"limit": map[string]any{"type": "integer", "description": "Maximum bundles to return", "default": 50, "minimum": 1, "maximum": 200},
				},
				// A non-empty query or ecosystem scope is required, but the
				// constraint lives in the descriptions above and in handler
				// validation: exported MCP tool schemas must not use top-level
				// anyOf/oneOf/allOf (OpenAI-restricted keywords).
				"required": []string{},
			},
		},
		{
			Name:        "list_indexed_repositories",
			Description: "List a bounded page of indexed repositories. Unindexed stub and empty-name placeholder nodes are excluded by default; set include_stubs=true only for diagnostic inspection. For an exact indexed-repository count, use the authoritative total field, which is independent of page size; count is only the number of rows in the current page. Omit the name and org filters for the full inventory count: with name or org present total counts the filtered set. This tool is discovery (finding candidates from a partial name or organization), not resolution: first hit is not identity, drill down with get_repository_stats. Full rows are for small limits; request compact (the default) for large pages such as limit=500. Cite list_indexed_repositories.total as the evidence source.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit":  map[string]any{"type": "integer", "description": "Maximum repositories to return", "default": 100, "minimum": 1, "maximum": 500},
					"offset": map[string]any{"type": "integer", "description": "Zero-based result offset for paging", "default": 0, "minimum": 0, "maximum": 10000},
					"name": map[string]any{
						"type":        "string",
						"description": "Optional case-insensitive substring filter matched against the repository name or repo slug before count and page. Empty or whitespace-only means absent. At most 200 characters; longer input answers an error.",
					},
					"org": map[string]any{
						"type":        "string",
						"description": "Optional case-insensitive organization/owner prefix filter matched against repo_slug (org/...) or remote_url before count and page. Empty or whitespace-only means absent. At most 200 characters.",
					},
					"include_stubs": map[string]any{
						"type":        "boolean",
						"default":     false,
						"description": "When true, include unindexed stub and empty-name placeholder Repository nodes for diagnostic callers. Defaults to false (canonically indexed and retired named repositories only).",
					},
					// No "default" is advertised on purpose. The MCP default
					// is compact when the argument is absent and the HTTP
					// default is full, which one JSON-Schema default cannot
					// say (#10603; same precedent as evidence_detail, #7174).
					"projection": map[string]any{
						"type":        "string",
						"enum":        []string{"full", "compact"},
						"description": "Row shape. Compact returns identity rows only (id, name, repo_slug, index_state) and fits large pages; it is the default for this tool. Full returns every row in full and can exceed the response budget on a large page.",
					},
				},
				"required": []string{},
			},
		},
		{
			Name:        "get_repository_stats",
			Description: "Get bounded read-model statistics about an indexed repository, scoped by repository selector. When repo_id is omitted, returns a bounded compact page of indexed repositories.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repo_id": map[string]any{
						"type":        "string",
						"description": "Optional repository selector: canonical ID, name, repo slug, or indexed path",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum repositories to return when repo_id is omitted",
						"default":     100,
						"minimum":     1,
						"maximum":     500,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based result offset when repo_id is omitted",
						"default":     0,
						"minimum":     0,
						"maximum":     10000,
					},
				},
				"required": []string{},
			},
		},
		intel[6],
		intel[7],
		intel[8],
	}...)
	return tools
}

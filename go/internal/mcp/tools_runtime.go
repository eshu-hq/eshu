// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

func runtimeTools() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "list_collectors",
			Description: "Return collector runtime status including coordinator-managed, direct-mode, disabled, and unregistered evidence categories. An instance with a failed_terminal work item updated inside its window (3 x scan_interval, 30 minute floor) and no later completed work item of the same instance for that scope reports health degraded plus a bounded last_failure_class (the per-collector-kind enum in the OpenAPI contract, extension_defined for a class an extension collector defines, or unknown), last_failure_operation, last_failure_terminal, and last_failure_at. An operator-acknowledged failure reads health at least partial (never healthy; a stale vulnerability source or a degraded failure on the same instance keeps the higher health) with an acknowledged_failure object (bounded failure_class, failure_operation, failed_at, acknowledged_at; the operator's reason is admin-only) instead of degraded. Scoped callers receive only the per-kind health aggregate; last_failure_* and acknowledged_failure are withheld from them. A later completed work item of the same instance for that scope clears a failure, or an operator acknowledgement (POST /api/v0/admin/collector-failures/acknowledge) replaces degraded with partial; a later pending or retrying item does not clear it, and a failure no later run revisits ages out after the window. Failure messages and provider status codes are never returned.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of collector rows to return (1-500).",
						"default":     100,
						"minimum":     1,
						"maximum":     500,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Number of collector rows to skip for paging.",
						"default":     0,
						"minimum":     0,
					},
				},
				"required": []string{},
			},
		},
		{
			Name:        "list_ingesters",
			Description: "Return the current status for the configured ingesters.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of ingester rows to return (1-500).",
						"default":     100,
						"minimum":     1,
						"maximum":     500,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Number of ingester rows to skip for paging.",
						"default":     0,
						"minimum":     0,
					},
				},
				"required": []string{},
			},
		},
		{
			Name:        "get_ingester_status",
			Description: "Return the current status for one ingester.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ingester": map[string]any{
						"type":        "string",
						"description": "Ingester identifier",
						"default":     "repository",
					},
				},
				"required": []string{},
			},
		},
		{
			Name:        "get_index_status",
			Description: "Return the latest checkpointed index status. Shared-key callers get the full deployment-wide report. Scoped (personal-token) callers get only repository_count, counted over their granted repositories, plus scoped=true, completeness_state=scoped_repository_count_only, and a withheld_sections list naming the deployment-wide sections they do not receive (status, reasons, queue, queue_blockages, coordinator, scope_activity, aws_materialization, semantic_extraction, terraform_state): those are process-global and cannot be attributed to a grant. A scoped caller with no granted repositories gets a count of 0. Use the shared ESHU_API_KEY for the full report.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
				"required":   []string{},
			},
		},
		{
			Name:        "get_hosted_readiness",
			Description: "Return the hosted operator readiness report across status snapshot loading, queue drain, collector completion, shared projection backlog, and API/MCP query readback.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
				"required":   []string{},
			},
		},
		{
			Name:        "get_collector_readiness",
			Description: "Return per-collector-family promotion readiness: promotion state (implemented, partial, failed, stale, gated, disabled, permission_hidden, unsupported), reducer readback status, evidence counts, last proof time, blockers, and a recommended next action. An instance with a failed_terminal work item updated inside its window (3 x scan_interval, 30 minute floor) and no later completed work item of the same instance for that scope makes the instance promotion_state failed with the blocker \"terminal fetch failure: <class> (<operation>)\" and adds a bounded last_failure_class (the per-collector-kind enum in the OpenAPI contract, extension_defined for a class an extension collector defines, or unknown), last_failure_operation, and last_failure_at. An operator-acknowledged failure reads promotion_state partial with the blocker \"terminal fetch failure acknowledged: <class> (<operation>)\" and an acknowledged_failure object (bounded failure_class, failure_operation, failed_at, acknowledged_at; the operator's reason is admin-only), never implemented. Scoped callers keep these fields and the blocker; only instance_id is withheld. A later completed work item of the same instance for that scope clears a failure, or an operator acknowledgement (POST /api/v0/admin/collector-failures/acknowledge) replaces failed with partial; a later pending or retrying item does not clear it, and a failure no later run revisits ages out after the window. Redacts credentials and raw provider payloads.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of collector readiness rows to return (1-500).",
						"default":     100,
						"minimum":     1,
						"maximum":     500,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Number of collector readiness rows to skip for paging.",
						"default":     0,
						"minimum":     0,
					},
				},
				"required": []string{},
			},
		},
		{
			Name:        "get_operator_control_plane",
			Description: "Return the unified operator read model in one call: queue depth with claim-latency and stuck-work signals, reducer-domain backlogs, collector-family promotion verdicts with the newest proof artifact (an instance with an unresolved terminal fetch failure makes its family promotion_state failed with the blocker \"terminal fetch failure: <class> (<operation>)\", the same rule as get_collector_readiness), and dead-letter state classed by reducer domain and collector-generation commit. Scoped tokens receive the same aggregate counts with raw correlation IDs and instance labels redacted.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
				"required":   []string{},
			},
		},
		{
			Name:        "list_dead_letter_work_items",
			Description: "Return a bounded, deterministic page of durable fact_work_items dead letters with filters for failure_class, domain, scope_id, collector_kind, and updated_at window. Requires limit and timeout_ms; scoped tokens only see granted component scopes.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"failure_class": map[string]any{
						"type":        "string",
						"description": "Optional failure_class filter such as projection_bug or resource_exhausted.",
					},
					"domain": map[string]any{
						"type":        "string",
						"description": "Optional reducer/domain filter.",
					},
					"scope_id": map[string]any{
						"type":        "string",
						"description": "Optional ingestion scope id filter.",
					},
					"collector_kind": map[string]any{
						"type":        "string",
						"description": "Optional collector_kind filter from ingestion_scopes.",
					},
					"updated_after": map[string]any{
						"type":        "string",
						"format":      "date-time",
						"description": "Optional inclusive updated_at lower bound, RFC3339.",
					},
					"updated_before": map[string]any{
						"type":        "string",
						"format":      "date-time",
						"description": "Optional exclusive updated_at upper bound, RFC3339.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Required maximum rows to return (1-500).",
						"minimum":     1,
						"maximum":     500,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Optional zero-based row offset for paging.",
						"default":     0,
						"minimum":     0,
					},
					"timeout_ms": map[string]any{
						"type":        "integer",
						"description": "Required query timeout in milliseconds (1-30000).",
					},
				},
				"required": []string{"limit", "timeout_ms"},
			},
		},
		{
			Name:        "list_reducer_input_invalid_facts",
			Description: "Return a bounded, deterministic page of durable reducer_input_invalid_facts rows for one ingestion scope generation (issue #4630): facts the reducer quarantined during typed-payload decode because a required field was missing or null. Requires scope_id, generation_id, limit, and timeout_ms; scoped tokens only see granted scopes.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"scope_id": map[string]any{
						"type":        "string",
						"description": "Required ingestion scope id.",
					},
					"generation_id": map[string]any{
						"type":        "string",
						"description": "Required scope generation id.",
					},
					"domain": map[string]any{
						"type":        "string",
						"description": "Optional reducer domain filter.",
					},
					"fact_kind": map[string]any{
						"type":        "string",
						"description": "Optional fact_kind filter.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Required maximum rows to return (1-500).",
						"minimum":     1,
						"maximum":     500,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Optional zero-based row offset for paging.",
						"default":     0,
						"minimum":     0,
					},
					"timeout_ms": map[string]any{
						"type":        "integer",
						"description": "Required query timeout in milliseconds (1-30000).",
					},
				},
				"required": []string{"scope_id", "generation_id", "limit", "timeout_ms"},
			},
		},
		{
			Name:        "list_changed_since_poisoned_links",
			Description: "Return a bounded, deterministic page of durable changed_since_scope_cursor rows that are poisoned (a changed-since link hit its counting-failure limit) or retrying (a counted failure is pending on the scope's head activation, backing off toward its next attempt). The changed-since link writer is a runner over its own ledger, not a fact_work_items queue domain, so this state never appears in list_dead_letter_work_items or list_reducer_input_invalid_facts (#7290, #7127 ruling 8.10). Requires limit and timeout_ms; supports optional status (poisoned or retrying), scope_id, and cursor (the last scope_id of a prior page, for forward pagination) filters. Scoped tokens only see granted component scopes.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status": map[string]any{
						"type":        "string",
						"description": "Optional status filter: poisoned or retrying. Omit to return both.",
					},
					"scope_id": map[string]any{
						"type":        "string",
						"description": "Optional ingestion scope id filter.",
					},
					"cursor": map[string]any{
						"type":        "string",
						"description": "Optional forward-pagination cursor: the last scope_id of a prior page's items.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Required maximum rows to return (1-500).",
						"minimum":     1,
						"maximum":     500,
					},
					"timeout_ms": map[string]any{
						"type":        "integer",
						"description": "Required query timeout in milliseconds (1-30000).",
					},
				},
				"required": []string{"limit", "timeout_ms"},
			},
		},
		{
			Name:        "get_freshness_causality",
			Description: "Return the freshness causality read model: why answers are stale by closed cause (pending generation, reducer backlog, dead-lettered domain, missing collector completion, plus per-answer content-coverage, unsupported-profile, and retention-expired classes), the generation lifecycle including retired generations, and pending projection work. Scoped tokens receive the same aggregate counts with raw scope/generation identifiers withheld.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
				"required":   []string{},
			},
		},
		{
			Name:        "get_hosted_governance_status",
			Description: "Return redacted hosted governance status across policy mode, shared-token posture, tenancy, egress, semantic, extension, redaction, retention, audit, and aggregate decision readbacks.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
				"required":   []string{},
			},
		},
		{
			Name:        "get_semantic_capability_status",
			Description: "Return semantic extraction capability status, including no-provider unavailable state, redacted provider profiles, queue, budget, audit readbacks, and whether deterministic paths are affected.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
				"required":   []string{},
			},
		},
		{
			Name:        "get_answer_narration_status",
			Description: "Return optional governed answer narration status, including disabled-by-default posture, deterministic fallback availability, retention posture, and validator reason codes.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
				"required":   []string{},
			},
		},
		{
			Name:        "get_capability_catalog",
			Description: "Return the reconciled Eshu capability catalog: per-capability maturity, public surfaces, owner package, known gaps, linked issues, and per-capability authorization metadata, with optional maturity and owner filters and bounded paging. Default (compact) view omits per-capability runtime profiles and proof signals and the top-level role/grant/data-class authorization catalog; pass view=full and/or include_authorization=true to opt into that detail.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"maturity": map[string]any{
						"type":        "string",
						"description": "Optional maturity filter (general_availability, experimental, preview, gated, degraded, not_implemented).",
					},
					"owner": map[string]any{
						"type":        "string",
						"description": "Optional owner_package filter (exact match).",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of capabilities to return (1-500).",
						"default":     12,
						"minimum":     1,
						"maximum":     500,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Number of capabilities to skip for paging.",
						"default":     0,
						"minimum":     0,
					},
					"view": map[string]any{
						"type":        "string",
						"description": "compact (default: no profiles or proof_signals per entry) or full (complete entry detail).",
						"enum":        []string{"compact", "full"},
					},
					"include_authorization": map[string]any{
						"type":        "boolean",
						"description": "When true, includes the full top-level role/grant/data-class authorization catalog (default false: the field is present but empty).",
						"default":     false,
					},
				},
				"required": []string{},
			},
		},
		{
			Name:        "get_surface_inventory",
			Description: "Return the generated Eshu surface inventory: every platform surface across six categories (command, collector, reducer_domain, api_route, mcp_tool, console_page) with its readiness lane (implemented, partial, gated, foundation_only, fixture_only, research_only, not_implemented, unsupported), owner, promotion proof, docs, notes, and collector-only source provenance contracts. Collector contracts map emitted fact kinds to projection/read surfaces, proof gates, fixtures, and a truth profile that distinguishes deterministic, provider-gated, and optional semantic output. Use it to summarize what surfaces exist, how production-ready each is, and which read surfaces consume collector facts. Supports optional category and readiness filters with bounded paging.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"category": map[string]any{
						"type":        "string",
						"description": "Optional surface category filter (command, collector, reducer_domain, api_route, mcp_tool, console_page).",
					},
					"readiness": map[string]any{
						"type":        "string",
						"description": "Optional readiness lane filter (implemented, partial, gated, foundation_only, fixture_only, research_only, not_implemented, unsupported).",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of surfaces to return (1-1000).",
						"default":     200,
						"minimum":     1,
						"maximum":     1000,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Number of surfaces to skip for paging.",
						"default":     0,
						"minimum":     0,
					},
				},
				"required": []string{},
			},
		},
	}
}

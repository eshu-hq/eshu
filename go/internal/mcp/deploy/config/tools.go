// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// ToolName is the read-only MCP tool owned by this subpackage.
const ToolName = "list_deployment_config_inventory"

// Tools returns the deployment configuration tool definitions.
func Tools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{listTool()}
}

func listTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name: ToolName,
		Description: "List non-secret structural metadata extracted from Java deployment XML (WEB-INF/web.xml, context.xml, server.xml, components.xml, pages.xml), Java .properties, and Jinja2 XML/.properties server templates: datasources, JNDI resources, servlet/framework declarations, and secret references. " +
			"Scope optionally with repo_id, service_id, or service_name; filter by config_kind, provider, jndi_name, or host. " +
			"Rows are ordered deterministically by (repo_id, relative_path, start_line, entity_id); pass next_cursor as cursor when truncated is true. " +
			"Literal secret values and source_cache bodies are unconditionally withheld.",
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"repo_id": map[string]any{
					"type":        "string",
					"description": "Repository id or selector (resolved within caller grants).",
				},
				"service_id": map[string]any{
					"type":        "string",
					"description": "Workload or service node id resolved via Neo4j to owning repositories.",
				},
				"service_name": map[string]any{
					"type":        "string",
					"description": "Workload or service name resolved via Neo4j to owning repositories.",
				},
				"config_kind": map[string]any{
					"type":        "string",
					"enum":        []string{"datasource", "jndi_resource", "servlet_declaration", "secret_reference"},
					"description": "Optional deployment configuration entity kind.",
				},
				"provider": map[string]any{
					"type":        "string",
					"description": "Optional secret reference provider filter (vault, ansible_vault, ssm, env, jasypt, placeholder, properties_placeholder, or future providers).",
				},
				"jndi_name": map[string]any{
					"type":        "string",
					"description": "Optional exact JNDI name filter.",
				},
				"host": map[string]any{
					"type":        "string",
					"description": "Optional exact datasource or resource hostname filter.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum entities to return (default 50, max 200).",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
				},
				"cursor": map[string]any{
					"type":        "string",
					"description": "Opaque next_cursor from a prior truncated page.",
				},
			},
		},
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassettools

import (
	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

func assetFilterProperties(assetKindDescription string, assetKindEnum []string) map[string]any {
	str := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	assetKindProp := map[string]any{
		"type":        "string",
		"description": assetKindDescription,
	}
	if len(assetKindEnum) > 0 {
		assetKindProp["enum"] = assetKindEnum
	}
	return map[string]any{
		"q":                    str("Case-insensitive substring of the asset title or name; at least 3 characters."),
		"provider":             str("Observability provider such as grafana, prometheus, mimir, loki, or tempo."),
		"state":                str("Observed asset state such as firing, pending, inactive, up, or down."),
		"severity":             str("Rule or alert severity such as critical, warning, or info."),
		"namespace":            str("Kubernetes or service namespace associated with the asset."),
		"service_name":         str("Service name associated with the asset."),
		"scope_id":             str("Ingestion scope ID owning the asset."),
		"asset_kind":           assetKindProp,
		"workload_id":          str("Workload or KubernetesWorkload ID to bind through #12236 observability topology edges."),
		"repo_id":              str("Repository ID to bind through runbook DOCUMENTED_IN, OWNED_BY_REPO, and repository workload edges."),
		"pagerduty_service_id": str("PagerDuty service ID to bind through PAGES_SERVICE edges."),
		"cursor":               str("Opaque next_cursor from a truncated page; only valid with the same filters."),
		"limit": map[string]any{
			"type":        "integer",
			"description": "Maximum observability assets to return.",
			"default":     50,
			"minimum":     1,
			"maximum":     200,
		},
	}
}

// Tools returns the fleet observability asset tool definitions owned by this
// package in deterministic registration order.
func Tools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name:        "list_observability_dashboards",
			Description: "List fleet observability dashboards from observability_assets_current, filtered by title/name substring, provider, state, severity, namespace, service, scope, workload, repository, or PagerDuty service. Pages with an opaque keyset cursor.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": assetFilterProperties("Optional asset kind narrowing; only dashboard is valid on this tool.", []string{"dashboard"}),
			},
		},
		{
			Name:        "list_observability_rules",
			Description: "List fleet observability alert rules, recording rules, and active alerts from observability_assets_current, filtered by title/name substring, provider, state, severity, namespace, service, scope, asset kind, workload, repository, or PagerDuty service. Pages with an opaque keyset cursor.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": assetFilterProperties("Optional rule kind narrowing.", []string{"alert_rule", "recording_rule", "active_alert"}),
			},
		},
		{
			Name:        "list_observability_signals",
			Description: "List fleet observability log streams, traced services, service graph edges, and scrape targets from observability_assets_current, filtered by title/name substring, provider, state, severity, namespace, service, scope, asset kind, workload, repository, or PagerDuty service. Pages with an opaque keyset cursor.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": assetFilterProperties("Optional signal kind narrowing.", []string{"log_stream", "traced_service", "service_graph_edge", "scrape_target"}),
			},
		},
	}
}

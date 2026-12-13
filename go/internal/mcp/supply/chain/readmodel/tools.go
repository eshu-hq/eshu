// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

// Tools returns the MCP tool definitions owned by this package.
func Tools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		advisoriesTool(),
		vulnerabilityDetailTool(),
		sbomComponentsTool(),
		codeScanningAlertsTool(),
		secretScanningAlertsTool(),
	}
}

func advisoriesTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "list_advisories",
		Description: "Browse the known vulnerability-intelligence catalog ordered by descending CVSS score then ascending advisory key with keyset pagination. Rows are summary-only source intelligence and do not imply repository, image, workload, or deployment impact; use list_supply_chain_impact_findings for owned impact.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"severity": map[string]any{
					"type":        "string",
					"description": "Optional canonical severity filter (case-insensitive), e.g. CRITICAL, HIGH, MEDIUM, LOW.",
				},
				"ecosystem": map[string]any{
					"type":        "string",
					"description": "Optional affected-package ecosystem filter (case-insensitive), e.g. npm, pypi, maven.",
				},
				"kev": map[string]any{
					"type":        "boolean",
					"description": "When true, limits results to advisories in the CISA KEV catalog.",
				},
				"q": map[string]any{
					"type":        "string",
					"description": "Optional prefix match against canonical advisory ID, CVE ID, GHSA ID, package ID, or PURL.",
				},
				"after_cvss": map[string]any{
					"type":        "number",
					"description": "Keyset cursor CVSS score from next_cursor; must be paired with after_advisory_key.",
				},
				"after_advisory_key": map[string]any{
					"type":        "string",
					"description": "Keyset cursor advisory key from next_cursor; must be paired with after_cvss.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum advisories to return per page.",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
				},
			},
		},
	}
}

func vulnerabilityDetailTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "get_vulnerability_detail",
		Description: "Return full source-evidence advisory detail for one canonical advisory ID, GHSA ID, or CVE ID, including CVSS, EPSS, KEV, CWE, references, and affected packages. Does not join repository, service, or workload impact.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"advisory_id": map[string]any{
					"type":        "string",
					"description": "Canonical advisory ID, GHSA ID, or CVE ID (e.g. CVE-2026-1234 or GHSA-xxxx-yyyy-zzzz). Required.",
				},
			},
			"required": []string{"advisory_id"},
		},
	}
}

func sbomComponentsTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "list_sbom_components",
		Description: "List current-state SBOM components from the indexed sbom_components_current read model with deterministic cursor pagination. Filter by PURL, ecosystem, package_name, version, subject_digest, license, repository_id, workload_id, or scope_id.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"purl": map[string]any{
					"type":        "string",
					"description": "Optional exact Package URL filter such as pkg:npm/lodash@4.17.21.",
				},
				"ecosystem": map[string]any{
					"type":        "string",
					"description": "Optional package ecosystem filter such as npm, pypi, maven, golang, or cargo.",
				},
				"package_name": map[string]any{
					"type":        "string",
					"description": "Optional exact package name filter.",
				},
				"version": map[string]any{
					"type":        "string",
					"description": "Optional exact package version filter.",
				},
				"subject_digest": map[string]any{
					"type":        "string",
					"description": "Optional image or artifact subject digest filter (sha256:...).",
				},
				"license": map[string]any{
					"type":        "string",
					"description": "Optional SPDX license identifier filter matched against component licenses.",
				},
				"repository_id": map[string]any{
					"type":        "string",
					"description": "Optional canonical repository ID or human repository selector.",
				},
				"workload_id": map[string]any{
					"type":        "string",
					"description": "Optional reducer-admitted workload ID filter.",
				},
				"scope_id": map[string]any{
					"type":        "string",
					"description": "Optional ingestion scope ID filter.",
				},
				"cursor": map[string]any{
					"type":        "string",
					"description": "Opaque pagination cursor returned as next_cursor from a previous truncated page.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum SBOM components to return per page.",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
				},
			},
		},
	}
}

func codeScanningAlertsTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "list_code_scanning_alerts",
		Description: "List metadata-only code scanning alerts from the indexed security_scanning_alerts_current read model, ordered newest first by provider_updated_at then alert_key with cursor pagination. Filter by repository_id, state, severity, rule_id, provider, or scope_id.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"repository_id": map[string]any{
					"type":        "string",
					"description": "Optional canonical repository ID or human repository selector.",
				},
				"state": map[string]any{
					"type":        "string",
					"description": "Optional alert state filter such as open, dismissed, or fixed.",
				},
				"severity": map[string]any{
					"type":        "string",
					"description": "Optional severity filter such as critical, high, medium, low, warning, or note.",
				},
				"rule_id": map[string]any{
					"type":        "string",
					"description": "Optional static analysis rule identifier filter.",
				},
				"provider": map[string]any{
					"type":        "string",
					"description": "Optional scanning provider filter such as github.",
				},
				"scope_id": map[string]any{
					"type":        "string",
					"description": "Optional ingestion scope ID filter.",
				},
				"cursor": map[string]any{
					"type":        "string",
					"description": "Opaque pagination cursor returned as next_cursor from a previous truncated page.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum code scanning alerts to return per page.",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
				},
			},
		},
	}
}

func secretScanningAlertsTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "list_secret_scanning_alerts",
		Description: "List strictly metadata-only secret scanning alerts from the indexed security_scanning_alerts_current read model, ordered newest first by provider_updated_at then alert_key with cursor pagination. Never returns raw secrets, matched snippets, SARIF messages, or free-text dismissal comments.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"repository_id": map[string]any{
					"type":        "string",
					"description": "Optional canonical repository ID or human repository selector.",
				},
				"state": map[string]any{
					"type":        "string",
					"description": "Optional alert state filter such as open or resolved.",
				},
				"secret_type": map[string]any{
					"type":        "string",
					"description": "Optional detector pattern identifier (never a raw secret value).",
				},
				"validity": map[string]any{
					"type":        "string",
					"description": "Optional provider secret validity classification such as active, inactive, or unknown.",
				},
				"resolution": map[string]any{
					"type":        "string",
					"description": "Optional structured alert resolution classification such as revoked, false_positive, wont_fix, or used_in_tests.",
				},
				"provider": map[string]any{
					"type":        "string",
					"description": "Optional scanning provider filter such as github.",
				},
				"scope_id": map[string]any{
					"type":        "string",
					"description": "Optional ingestion scope ID filter.",
				},
				"cursor": map[string]any{
					"type":        "string",
					"description": "Opaque pagination cursor returned as next_cursor from a previous truncated page.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum secret scanning alerts to return per page.",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
				},
			},
		},
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import "github.com/eshu-hq/eshu/go/internal/facts"

// l1NoStoreProbes drives every route of the catalog, contract, derivation and
// external-backend capabilities that declare exactly [status_fixed]
// (#11212 lane L1), each through its production-wired handler
// (probes_handler_wiring_l1_test.go). Every route has a probe of its 2xx
// answer; a refusal probe names its status. The harness runs each in both
// wiring states, under every grant and with the graph empty and answering a
// row (noReadVariants), and fails on any recorded read.
func l1NoStoreProbes() []noStoreProbe {
	const (
		catalog   = "capability_catalog.list"
		playbooks = "query.playbooks"
		workflows = "query.investigation_workflows"
		readiness = "/api/v0/collector-extraction-readiness"
		schemas   = "/api/v0/fact-schema-versions"
		ext       = "/api/v0/component-extensions"
	)
	return []noStoreProbe{
		{capability: catalog, variant: "compact page", target: "/api/v0/capabilities", build: capabilityCatalogBuild},
		{capability: catalog, variant: "full view with authorization", target: "/api/v0/capabilities?view=full&include_authorization=true&limit=5", build: capabilityCatalogBuild},
		{capability: catalog, variant: "maturity and owner filter", target: "/api/v0/capabilities?maturity=supported&owner=query&offset=1", build: capabilityCatalogBuild},
		{capability: "surface_inventory.list", variant: "inventory", target: "/api/v0/surface-inventory", build: surfaceInventoryBuild},
		{capability: playbooks, variant: "catalog", target: "/api/v0/query-playbooks", build: playbookBuild},
		{
			capability: playbooks, variant: "resolve", target: "/api/v0/query-playbooks/resolve", build: playbookBuild,
			body: `{"playbook_id":"service_story_citation","inputs":{"service_name":"payments-api","environment":"prod"}}`,
		},
		{
			capability: playbooks, variant: "resolve unknown playbook", target: "/api/v0/query-playbooks/resolve", build: playbookBuild,
			body: `{"playbook_id":"missing","inputs":{}}`, status: 404,
		},
		{capability: workflows, variant: "catalog", target: "/api/v0/investigation-workflows", build: investigationWorkflowBuild},
		{
			capability: workflows, variant: "resolve", target: "/api/v0/investigation-workflows/resolve", build: investigationWorkflowBuild,
			body: `{"workflow_id":"guided_incident_context","inputs":{"incident_id":"INC-1","service_id":"checkout"},"missing_evidence":["observability"]}`,
		},
		{capability: "fact_schema_version.list", variant: "registry", target: schemas, build: factSchemaVersionBuild},
		{capability: "fact_schema_version.detail", variant: "core kind", target: schemas + "/" + facts.CICDRunFactKind, build: factSchemaVersionBuild},
		{capability: "fact_schema_version.detail", variant: "core kind with candidate", target: schemas + "/" + facts.CICDRunFactKind + "?candidate=2.0.0", build: factSchemaVersionBuild},
		{capability: "fact_schema_version.detail", variant: "unknown kind", target: schemas + "/unknown-kind", build: factSchemaVersionBuild, status: 404},
		{capability: "collector_extraction_readiness.list", variant: "catalog", target: readiness, build: extractionReadinessBuild},
		{capability: "collector_extraction_readiness.family", variant: "git family", target: readiness + "/git", build: extractionReadinessBuild},
		{capability: "collector_extraction_readiness.family", variant: "unknown family", target: readiness + "/not-a-family", build: extractionReadinessBuild, status: 404},
		{capability: "component_extensions.inventory", variant: "installed component", target: ext + "?limit=5", build: componentExtensionsBuild},
		{capability: "component_extensions.diagnostics", variant: "installed component", target: ext + "/" + probeComponentID + "/diagnostics", build: componentExtensionsBuild},
		{capability: "component_extensions.diagnostics", variant: "not installed", target: ext + "/dev.eshu.collector.absent/diagnostics", build: componentExtensionsBuild, status: 404},
		{capability: "supply_chain.vulnerability_scanner.contract.read", variant: "whole contract", target: supplyRoot + "vulnerability-scanner/contract", build: supplyChainBuild},
		{capability: "supply_chain.vulnerability_scanner.contract.read", variant: "one route", target: supplyRoot + "vulnerability-scanner/contract?route=impact_findings", build: supplyChainBuild},
		{
			capability: "visualization.packet_derivation", variant: "service story", target: "/api/v0/visualizations/derive", build: visualizationBuild,
			body: `{"view":"service_story","source_response":{"service_name":"payments-api"}}`,
		},
		{capability: "platform_metrics.timeseries", variant: "ingest rate", target: "/api/v0/metrics/timeseries?metric=ingest_rate&window=1h&step=5m", build: metricsBuild},
	}
}

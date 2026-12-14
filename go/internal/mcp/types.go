// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	secretsiamtools "github.com/eshu-hq/eshu/go/internal/mcp/access/posture"
	admissiondecisionstools "github.com/eshu-hq/eshu/go/internal/mcp/admission/decisions"
	alerttools "github.com/eshu-hq/eshu/go/internal/mcp/alerts"
	"github.com/eshu-hq/eshu/go/internal/mcp/annotation"
	asktools "github.com/eshu-hq/eshu/go/internal/mcp/ask"
	cicdtools "github.com/eshu-hq/eshu/go/internal/mcp/cicd"
	cloudtools "github.com/eshu-hq/eshu/go/internal/mcp/cloud"
	deadcodetools "github.com/eshu-hq/eshu/go/internal/mcp/code/dead"
	codedivergencetools "github.com/eshu-hq/eshu/go/internal/mcp/code/divergence"
	codeflowtools "github.com/eshu-hq/eshu/go/internal/mcp/code/flow"
	codeownerstools "github.com/eshu-hq/eshu/go/internal/mcp/code/owners"
	codequalitytools "github.com/eshu-hq/eshu/go/internal/mcp/code/quality"
	containerimagetools "github.com/eshu-hq/eshu/go/internal/mcp/container/image"
	"github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
	deployconfigtools "github.com/eshu-hq/eshu/go/internal/mcp/deploy/config"
	doctools "github.com/eshu-hq/eshu/go/internal/mcp/documentation"
	ecosystemtools "github.com/eshu-hq/eshu/go/internal/mcp/ecosystem"
	mcpfields "github.com/eshu-hq/eshu/go/internal/mcp/fields"
	freshnesstools "github.com/eshu-hq/eshu/go/internal/mcp/freshness"
	impacttools "github.com/eshu-hq/eshu/go/internal/mcp/impact"
	infrainventorytools "github.com/eshu-hq/eshu/go/internal/mcp/infra/inventory"
	investigationtools "github.com/eshu-hq/eshu/go/internal/mcp/investigation"
	kubernetestools "github.com/eshu-hq/eshu/go/internal/mcp/kubernetes"
	observabilityassettools "github.com/eshu-hq/eshu/go/internal/mcp/observability/assets"
	observabilitycoveragetools "github.com/eshu-hq/eshu/go/internal/mcp/observability/coverage"
	ownershiptools "github.com/eshu-hq/eshu/go/internal/mcp/ownership"
	packageregistrytools "github.com/eshu-hq/eshu/go/internal/mcp/package/registry"
	playbooktools "github.com/eshu-hq/eshu/go/internal/mcp/playbooks"
	relationshiptools "github.com/eshu-hq/eshu/go/internal/mcp/relationships"
	repodeployedinfratools "github.com/eshu-hq/eshu/go/internal/mcp/repository/deployed/infra"
	runtimedeclarationtools "github.com/eshu-hq/eshu/go/internal/mcp/runtime/declaration"
	securitytools "github.com/eshu-hq/eshu/go/internal/mcp/security"
	semantictools "github.com/eshu-hq/eshu/go/internal/mcp/semantic"
	servicetools "github.com/eshu-hq/eshu/go/internal/mcp/service"
	supplychainreadmodeltools "github.com/eshu-hq/eshu/go/internal/mcp/supply/chain/readmodel"
	terraformtools "github.com/eshu-hq/eshu/go/internal/mcp/terraform"
	visualizationtools "github.com/eshu-hq/eshu/go/internal/mcp/visualization"
)

// ToolDefinition describes one MCP tool exposed to clients.
//
// It aliases the dependency-neutral toolcontract definition so registration
// families can move below internal/mcp without importing their parent package.
type ToolDefinition = toolcontract.ToolDefinition

// ReadOnlyTools returns all read-only MCP tool definitions, each with its
// read-only MCP annotations.
func ReadOnlyTools() []ToolDefinition {
	tools := make([]ToolDefinition, 0, 162)
	tools = append(tools, codebaseTools()...)
	tools = append(tools, codeFlowTools()...)
	tools = append(tools, repositoryLanguageTools()...)
	tools = append(tools, ecosystemTools()...)
	tools = append(tools, infraResourceAggregateTools()...)
	tools = append(tools, cloudInventoryTools()...)
	tools = append(tools, cloudRuntimeDriftTools()...)
	tools = append(tools, packageRegistryTools()...)
	tools = append(tools, admissionDecisionTools()...)
	tools = append(tools, packageRegistryAggregateTools()...)
	tools = append(tools, cicdTools()...)
	tools = append(tools, cicdRunCorrelationAggregateTools()...)
	tools = append(tools, serviceCatalogTools()...)
	tools = append(tools, codeownersTools()...)
	tools = append(tools, kubernetesTools()...)
	tools = append(tools, secretsIAMTools()...)
	tools = append(tools, observabilityCoverageTools()...)
	tools = append(tools, supplyChainTools()...)
	tools = append(tools, supplyChainImpactAggregateTools()...)
	tools = append(tools, securityAlertReconciliationAggregateTools()...)
	tools = append(tools, containerImageAggregateTools()...)
	tools = append(tools, sbomAttestationAttachmentAggregateTools()...)
	tools = append(tools, incidentContextTools()...)
	tools = append(tools, workItemTools()...)
	tools = append(tools, visualizationTools()...)
	tools = append(tools, freshnessTools()...)
	tools = append(tools, contextTools()...)
	tools = append(tools, serviceIntelligenceTools()...)
	tools = append(tools, contentTools()...)
	tools = append(tools, documentationTools()...)
	tools = append(tools, queryPlaybookTools()...)
	tools = append(tools, investigationWorkflowTools()...)
	tools = append(tools, investigationPacketTools()...)
	tools = append(tools, semanticEvidenceTools()...)
	tools = append(tools, semanticSearchTools()...)
	tools = append(tools, documentationFindingAggregateTools()...)
	tools = append(tools, componentExtensionTools()...)
	tools = append(tools, collectorExtractionReadinessTools()...)
	tools = append(tools, factSchemaVersionTools()...)
	tools = append(tools, runtimeTools()...)
	tools = append(tools, reachabilityTools()...)
	tools = append(tools, askTools()...)
	tools = append(tools, []ToolDefinition{relationshipEdgesTool(), repositoryFilesTool()}...)
	// Appended last so no earlier tool's registration position moves (the
	// codeowners, kubernetes, service and ask position pins stay valid).
	tools = append(tools, runtimeDeclarationTools()...)
	tools = append(tools, dockerfileInstallTool())
	tools = append(tools, phpConfigurationTool())
	tools = append(tools, ssmHostInventoryTools()...)
	tools = append(tools, cloudResourceTools()...)
	tools = append(tools, iacResourceTools()...)
	tools = append(tools, dnsRecordTools()...)
	tools = append(tools, terraformtools.Tools()...)
	tools = append(tools, deployConfigTools()...)
	tools = append(tools, repoDeployedInfraTools()...)
	tools = append(tools, securitytools.Tools()...)
	tools = append(tools, impacttools.HostTools()...)
	tools = append(tools, observabilityassettools.Tools()...)
	tools = append(tools, incidentFleetTools()...)
	tools = append(tools, ownershipTools()...)
	tools = append(tools, containerimagetools.BrowseTools()...)
	tools = append(tools, packageregistrytools.ParityTools()...)
	tools = append(tools, supplychainreadmodeltools.Tools()...)
	tools = append(tools, cicdtools.ReadModelTools()...)
	tools = append(tools, secretsiamtools.VaultInventoryTools()...)
	tools = append(tools, workItemReadModelTools()...)
	tools = append(tools, doctools.SearchTools()...)
	return annotation.ApplyReadOnly(mcpfields.Inject(tools))
}

// ownershipTools preserves the root constructor seam while
// internal/mcp/ownership owns resolve_resource_owners.
func ownershipTools() []ToolDefinition {
	return ownershiptools.Tools()
}

// repoDeployedInfraTools preserves the root constructor seam while
// repository/deployed/infra owns trace_repo_to_infrastructure.
func repoDeployedInfraTools() []ToolDefinition {
	return repodeployedinfratools.Tools()
}

// cloudResourceTools preserves the root package's constructor name while the
// cloud package owns the fleet resource list and summary definitions.
func cloudResourceTools() []ToolDefinition {
	return cloudtools.ResourceTools()
}

// iacResourceTools preserves the root package's constructor name while the
// infra/inventory package owns the Terraform/IaC browse definition.
func iacResourceTools() []ToolDefinition {
	return infrainventorytools.IaCResourceTools()
}

// dnsRecordTools preserves the root package's constructor name while the cloud
// package owns the DNS record readback registration definition.
func dnsRecordTools() []ToolDefinition {
	return cloudtools.DNSRecordTools()
}

// ssmHostInventoryTools preserves the root package's constructor name while
// the cloud package owns the inventory registration definition.
func ssmHostInventoryTools() []ToolDefinition {
	return cloudtools.SSMHostInventoryTools()
}

// documentationTools preserves the root package's constructor name while the
// documentation package owns the registration definitions.
func documentationTools() []ToolDefinition {
	return doctools.Tools()
}

// documentationFindingAggregateTools preserves the root package's constructor
// name while the documentation package owns the registration definitions.
func documentationFindingAggregateTools() []ToolDefinition {
	return doctools.FindingAggregateTools()
}

// ecosystemTools preserves the root package's constructor name while the
// ecosystem package owns the registration definitions.
func ecosystemTools() []ToolDefinition {
	return ecosystemtools.Tools()
}

// infraResourceAggregateTools preserves the root package's constructor name
// while the infra/inventory package owns the aggregate registration
// definitions.
func infraResourceAggregateTools() []ToolDefinition {
	return infrainventorytools.Tools()
}

// cloudInventoryTools preserves the root package's constructor name while the
// cloud package owns the inventory registration definition.
func cloudInventoryTools() []ToolDefinition {
	return cloudtools.InventoryTools()
}

// cloudRuntimeDriftTools preserves the root package's constructor name while
// the cloud package owns the runtime-drift registration definition.
func cloudRuntimeDriftTools() []ToolDefinition {
	return cloudtools.RuntimeDriftTools()
}

// queryPlaybookTools preserves the root package's constructor name while the
// playbooks package owns the registration definitions.
func queryPlaybookTools() []ToolDefinition {
	return playbooktools.Tools()
}

// investigationWorkflowTools preserves the root package's constructor name
// while the investigation package owns the workflow registration definitions.
func investigationWorkflowTools() []ToolDefinition {
	return investigationtools.WorkflowTools()
}

// investigationPacketTools preserves the root package's constructor name
// while the investigation package owns the evidence-packet definitions.
func investigationPacketTools() []ToolDefinition {
	return investigationtools.PacketTools()
}

// visualizationTools preserves the root package's constructor name while the
// visualization package owns the registration definition.
func visualizationTools() []ToolDefinition {
	return visualizationtools.Tools()
}

// freshnessTools preserves the root package's constructor name while the
// freshness package owns the registration definitions.
func freshnessTools() []ToolDefinition {
	return freshnesstools.Tools()
}

// serviceCatalogTools preserves the root package's constructor name while the
// service package owns the catalog registration definition.
func serviceCatalogTools() []ToolDefinition {
	return servicetools.CatalogTools()
}

// securityAlertReconciliationAggregateTools preserves the root package's
// constructor name while the alerts package owns the aggregate
// registration definitions.
func securityAlertReconciliationAggregateTools() []ToolDefinition {
	return alerttools.ReconciliationAggregateTools()
}

// admissionDecisionTools preserves the root package's constructor name while
// the admission/decisions package owns the registration definition.
func admissionDecisionTools() []ToolDefinition {
	return admissiondecisionstools.Tools()
}

// secretsIAMTools preserves the root package's constructor name while the
// access/posture package owns the registration definitions.
func secretsIAMTools() []ToolDefinition {
	return secretsiamtools.Tools()
}

// codeFlowTools preserves the root package's constructor name while the
// code/flow package owns the registration definitions.
func codeFlowTools() []ToolDefinition {
	return codeflowtools.Tools()
}

// deadCodeTools preserves the root package's constructor name while the
// code/dead package owns the registration definitions. The codebase group
// splices the whole family slice at its long-standing position, so a future
// arity change registers automatically instead of panicking on an index.
func deadCodeTools() []ToolDefinition {
	return deadcodetools.Tools()
}

// codeownersTools preserves the root package's constructor name while the
// code/owners package owns the registration definition.
func codeownersTools() []ToolDefinition {
	return codeownerstools.Tools()
}

// runtimeDeclarationTools preserves the root package's constructor naming
// while the runtime/declaration package owns the registration definition.
func runtimeDeclarationTools() []ToolDefinition {
	return runtimedeclarationtools.Tools()
}

func deployConfigTools() []ToolDefinition {
	return deployconfigtools.Tools()
}

// kubernetesTools preserves the root package's constructor name while the
// kubernetes package owns the registration definition.
func kubernetesTools() []ToolDefinition {
	return kubernetestools.Tools()
}

// containerImageTools preserves the root package's constructor name while the
// container/image package owns the identity registration definitions.
func containerImageTools() []ToolDefinition {
	return containerimagetools.Tools()
}

// containerImageAggregateTools preserves the root package's constructor name
// while the container/image package owns the aggregate registration
// definitions.
func containerImageAggregateTools() []ToolDefinition {
	return containerimagetools.AggregateTools()
}

// observabilityCoverageTools preserves the root package's constructor name
// while the observability/coverage package owns the registration definition.
func observabilityCoverageTools() []ToolDefinition {
	return observabilitycoveragetools.Tools()
}

// codeQualityTools preserves the root package's constructor name while the
// code/quality package owns the registration definitions. The codebase
// group splices the whole family slice at its long-standing position, so a
// future arity change registers automatically instead of panicking on an
// index.
func codeQualityTools() []ToolDefinition {
	return codequalitytools.Tools()
}

// codeDivergenceTools preserves the root package's constructor name while the
// code/divergence package owns the registration definitions. The codebase
// group splices the whole family slice at its long-standing position, so a
// future arity change registers automatically instead of panicking on an
// index.
func codeDivergenceTools() []ToolDefinition {
	return codedivergencetools.Tools()
}

// contextTools preserves the root package's constructor name while composing
// root-owned entity/workload definitions with service-owned definitions.
func contextTools() []ToolDefinition {
	tools := entityWorkloadContextTools()
	return append(tools, servicetools.ContextTools()...)
}

// serviceIntelligenceTools preserves the root package's constructor name while
// the service package owns the intelligence-report registration definition.
func serviceIntelligenceTools() []ToolDefinition {
	return servicetools.IntelligenceTools()
}

// semanticEvidenceTools preserves the root package's constructor name while
// the semantic package owns the evidence registration definitions.
func semanticEvidenceTools() []ToolDefinition {
	return semantictools.EvidenceTools()
}

// semanticSearchTools preserves the root package's constructor name while the
// semantic package owns the search registration definition.
func semanticSearchTools() []ToolDefinition {
	return semantictools.SearchTools()
}

// askTools preserves the root package's constructor name while the ask
// package owns the registration definition.
func askTools() []ToolDefinition {
	return asktools.Tools()
}

// codeRelationshipTools preserves the root package's constructor name while
// the relationships package owns the code-relationship definitions.
func codeRelationshipTools() []ToolDefinition {
	return relationshiptools.CodeTools()
}

// codeRelationshipStoryTool preserves the former root helper for tests and
// callers that need the story definition in isolation.
func codeRelationshipStoryTool() ToolDefinition {
	return codeRelationshipTools()[0]
}

// analyzeCodeRelationshipsSchema preserves the former root helper while the
// relationships package owns and freshly constructs the analysis schema.
func analyzeCodeRelationshipsSchema() map[string]any {
	return relationshiptools.AnalyzeCodeRelationshipsSchema()
}

// relationshipEdgesTool preserves the root package's constructor name while
// the relationships package owns the registration definition.
func relationshipEdgesTool() ToolDefinition {
	return relationshiptools.Tool()
}

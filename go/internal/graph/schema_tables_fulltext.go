// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

// schemaFulltextIndexes lists full-text index creation statements using Neo4j's
// modern CREATE FULLTEXT INDEX syntax (#7675).
var schemaFulltextIndexes = []string{
	"CREATE FULLTEXT INDEX code_search_index IF NOT EXISTS " +
		"FOR (n:Function|Class|Variable) ON EACH [n.name, n.source, n.docstring]",
	// TerraformStateResource joins the infra_search_index label set
	// (#5443 P1 review finding): it is already in allInfraLabels
	// (internal/query/infra.go) and infraCategoryLabels["terraform"].
	"CREATE FULLTEXT INDEX infra_search_index IF NOT EXISTS " +
		"FOR (n:K8sResource|TerraformResource|TerraformStateResource|" +
		"ArgoCDApplication|" +
		"ArgoCDApplicationSet|AtlantisProject|AtlantisWorkflow|GitlabPipeline|GitlabJob|CrossplaneXRD|CrossplaneComposition|" +
		"CrossplaneClaim|KustomizeOverlay|HelmChart|HelmValues|" +
		"TerraformVariable|TerraformOutput|TerraformModule|" +
		"TerraformDataSource|TerraformProvider|TerraformLocal|" +
		"TerraformBackend|TerraformImport|TerraformMovedBlock|" +
		"TerraformRemovedBlock|TerraformCheck|TerraformLockProvider|" +
		"TerragruntConfig|CloudFormationResource|" +
		"CloudFormationParameter|CloudFormationOutput) " +
		"ON EACH [n.name, n.kind, n.resource_type]",
}

// DocumentationReferencedWorkItemKeysIndexName is the synchronous keyword
// FULLTEXT index over DocumentationDocument.referenced_work_item_keys
// (#12263). WorkItemSourceMergeCypher queries it via
// db.index.fulltext.queryNodes so reverse WorkItem -> DocumentationDocument
// convergence never scans every DocumentationDocument node.
const DocumentationReferencedWorkItemKeysIndexName = "documentation_document_referenced_work_item_keys_ft"

// neo4jDocumentationWorkItemKeyIndexes holds the FULLTEXT index backing
// reverse WorkItem -> DocumentationDocument lookups (#12263).
var neo4jDocumentationWorkItemKeyIndexes = []string{
	"CREATE FULLTEXT INDEX " + DocumentationReferencedWorkItemKeysIndexName + " IF NOT EXISTS " +
		"FOR (n:DocumentationDocument) " +
		"ON EACH [n.referenced_work_item_keys] " +
		"OPTIONS {indexConfig: {`fulltext.analyzer`: 'keyword', `fulltext.eventually_consistent`: false}}",
}

// neo4jRetirementLookupIndexes are single-property RANGE indexes applied
// for the #8659 graph retraction. parameter_path backs the G5p root-prefix
// Parameter seek: the composite Parameter uniqueness constraint leads with
// name, so a path-only predicate cannot seek it, and live Neo4j EXPLAIN moved
// the prefix match from NodeByLabelScan to NodeIndexSeekByRange on this index.
var neo4jRetirementLookupIndexes = []string{
	"CREATE INDEX parameter_path IF NOT EXISTS FOR (p:Parameter) ON (p.path)",
}

// neo4jUIDLookupIndexes are uid RANGE indexes for labels that are MERGEd on
// uid without a uid uniqueness constraint. Rationale is MERGEd on uid
// (canonical/node/rationale_edges.go) and its uids reach API callers as the
// source_id of EXPLAINS neighbours on the relationships row; the Neo4j
// entity-id anchor (codemodel.Neo4jEntityIDAnchor) seeks them through this
// index instead of scanning every node (#7057). DocumentationSection carried a
// sibling documentation_section_uid index until #12263 gave it a uid
// uniqueness constraint (uidConstraintLabels), whose backing index replaces it.
var neo4jUIDLookupIndexes = []string{
	"CREATE INDEX rationale_uid IF NOT EXISTS FOR (r:Rationale) ON (r.uid)",
}

// neo4jInfraSearchKeyIndexes is the #7245 FULLTEXT index over the infra search
// key and overflow flag (neo4jInfraSearchKeyIndex). It is kept separate from
// infra_search_index, which has a different label set and no reader.
var neo4jInfraSearchKeyIndexes = []string{neo4jInfraSearchKeyIndex()}

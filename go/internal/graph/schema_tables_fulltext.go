// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

// schemaFulltextIndexes lists full-text index creation statements in both
// syntaxes. Each dialect executes one form (#7675): Neo4j runs the modern
// CREATE FULLTEXT INDEX form (the procedure API was removed in Neo4j 5.0);
// NornicDB runs the procedure form. Both forms must carry the same labels
// and properties.
var schemaFulltextIndexes = []fulltextIndex{
	{
		primary: "CALL db.index.fulltext.createNodeIndex('code_search_index', " +
			"['Function', 'Class', 'Variable'], ['name', 'source', 'docstring'])",
		fallback: "CREATE FULLTEXT INDEX code_search_index IF NOT EXISTS " +
			"FOR (n:Function|Class|Variable) ON EACH [n.name, n.source, n.docstring]",
	},
	{
		primary: "CALL db.index.fulltext.createNodeIndex('infra_search_index', " +
			"['K8sResource', 'TerraformResource', 'TerraformStateResource', " +
			"'ArgoCDApplication', " +
			"'ArgoCDApplicationSet', 'AtlantisProject', 'AtlantisWorkflow', 'GitlabPipeline', 'GitlabJob', 'CrossplaneXRD', 'CrossplaneComposition', " +
			"'CrossplaneClaim', 'KustomizeOverlay', 'HelmChart', 'HelmValues', " +
			"'TerraformVariable', 'TerraformOutput', 'TerraformModule', " +
			"'TerraformDataSource', 'TerraformProvider', 'TerraformLocal', " +
			"'TerraformBackend', 'TerraformImport', 'TerraformMovedBlock', " +
			"'TerraformRemovedBlock', 'TerraformCheck', 'TerraformLockProvider', " +
			"'TerragruntConfig', 'CloudFormationResource', " +
			"'CloudFormationParameter', 'CloudFormationOutput'], " +
			"['name', 'kind', 'resource_type'])",
		// TerraformStateResource joins the infra_search_index label set
		// (#5443 P1 review finding): it is already in allInfraLabels
		// (internal/query/infra.go) and infraCategoryLabels["terraform"], but
		// this fulltext label set previously listed every other Terraform*
		// label and omitted it, so a fulltext infra search silently never
		// surfaced state-observed Terraform resources. It carries the same
		// `name` and `resource_type` properties every other label in this
		// index carries (canonicalTerraformStateResourceUpsertCypher,
		// tfstate_canonical_writer.go), so no property-list change is needed.
		fallback: "CREATE FULLTEXT INDEX infra_search_index IF NOT EXISTS " +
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
	},
}

// DocumentationReferencedWorkItemKeysIndexName is the Neo4j-only synchronous
// keyword FULLTEXT index over DocumentationDocument.referenced_work_item_keys
// (#12263). WorkItemSourceMergeCypher queries it via
// db.index.fulltext.queryNodes so reverse WorkItem -> DocumentationDocument
// convergence never scans every DocumentationDocument node.
const DocumentationReferencedWorkItemKeysIndexName = "documentation_document_referenced_work_item_keys_ft"

// neo4jDocumentationWorkItemKeyIndexes holds the Neo4j-only FULLTEXT index
// backing reverse WorkItem -> DocumentationDocument lookups (#12263). It stays
// outside schemaFulltextIndexes so NornicDB receives no form of it and its
// schema fingerprint stays unchanged.
var neo4jDocumentationWorkItemKeyIndexes = []string{
	"CREATE FULLTEXT INDEX " + DocumentationReferencedWorkItemKeysIndexName + " IF NOT EXISTS " +
		"FOR (n:DocumentationDocument) " +
		"ON EACH [n.referenced_work_item_keys] " +
		"OPTIONS {indexConfig: {`fulltext.analyzer`: 'keyword', `fulltext.eventually_consistent`: false}}",
}

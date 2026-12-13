// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

// routeServesDataRegistryPart2 holds the second half of the #5584 route
// registry (split for the 500-line file cap). See
// route_serves_data_registry_routes.go for the derivation contract and
// route_serves_data_registry.go for the merge.
var routeServesDataRegistryPart2 = map[string]routeServesDataSource{
	"GET /api/v0/images": {
		RegistrationFile: "go/internal/query/images.go",
		HandlerStruct:    "ImageHandler",
		StructFile:       "go/internal/query/images.go",
		Method:           "listImages",
		MethodFile:       "go/internal/query/images.go",
		ScanFiles: []string{
			"go/internal/query/images.go",
		},
		Served: []routeServedDomain{{
			Domain: "container_image_identity",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/images.go", Marker: "MATCH (img:ContainerImage)"},
			},
		}},
		Disclosed: []routeDisclosure{{
			Domain: "code_graph_projection",
			Reason: "scoped-token grant filter only: imageListScopedCypher checks EXISTS against :Repository.id solely to intersect caller repository grants via BUILT_FROM/PRODUCES_IMAGE; no repository rows are returned",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/images.go", Marker: ":Repository"},
			},
		}},
	},

	// registry.Handler.listPackages is a graph read anchored on the
	// Package label (go/internal/query/package/registry/cypher.go,
	// packageRegistryPackagesCypher),
	// projected by the package_source_correlation domain
	// (projector/package_registry_canonical.go, projector/canonical.go:263).
	"GET /api/v0/package-registry/packages": {
		RegistrationFile: "go/internal/query/package/registry/handler.go",
		HandlerStruct:    "Handler",
		StructFile:       "go/internal/query/package/registry/handler.go",
		Method:           "listPackages",
		MethodFile:       "go/internal/query/package/registry/handler.go",
		ScanFiles: []string{
			"go/internal/query/package/registry/handler.go",
			"go/internal/query/package/registry/cypher.go",
		},
		Served: []routeServedDomain{{
			Domain: "package_source_correlation",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/package/registry/cypher.go", Marker: "MATCH (p:Package"},
			},
		}},
	},

	// secrets.Handler.summary reads TWO stores: h.Summary
	// (secrets.PostgresIAMPostureSummaryStore) buckets exactly four
	// reducer-owned kinds (secrets/summary.go, SummarizeSecretsIAMPosture):
	// reducer_secrets_iam_{identity_trust_chain,privilege_posture_observation,
	// secret_access_path,posture_gap} — all written under
	// secrets_iam_trust_chain (reducer/secrets_iam_trust_chain_writer.go:18-21)
	// — and h.GrantPosture (secrets.GraphIAMGrantPostureStore, #5643) reads the
	// s3_external_principal_grant_materialization domain's canonical
	// (:CloudResource)-[:GRANTS_ACCESS_TO]->(:ExternalPrincipal) edges
	// (secrets/grant_posture.go), closing the former MapOnly gap: the
	// family's declared read_surface (specs/fact-kind-registry.v1.yaml)
	// now genuinely serves the domain's grant-posture counts.
	"GET /api/v0/secrets-iam/posture-summary": {
		RegistrationFile: "go/internal/query/secrets/handler.go",
		HandlerStruct:    "Handler",
		StructFile:       "go/internal/query/secrets/handler.go",
		Method:           "summary",
		MethodFile:       "go/internal/query/secrets/summary.go",
		ScanFiles: []string{
			"go/internal/query/secrets/summary.go",
			"go/internal/query/secrets/trust_chain.go",
			"go/internal/query/secrets/posture_stores.go",
			"go/internal/query/secrets/grant_posture.go",
		},
		Served: []routeServedDomain{
			{
				Domain:     "secrets_iam_trust_chain",
				StoreField: "Summary",
				StoreType:  "IAMPostureSummaryStore",
				Evidence: []routeReadEvidence{
					{File: "go/internal/query/secrets/trust_chain.go", Marker: "reducer_secrets_iam_identity_trust_chain"},
					{File: "go/internal/query/secrets/posture_stores.go", Marker: "reducer_secrets_iam_posture_gap"},
				},
			},
			{
				Domain:     "s3_external_principal_grant_materialization",
				StoreField: "GrantPosture",
				StoreType:  "IAMGrantPostureStore",
				Evidence: []routeReadEvidence{
					{File: "go/internal/query/secrets/grant_posture.go", Marker: "MATCH (:CloudResource)-[rel:GRANTS_ACCESS_TO]->(:ExternalPrincipal)"},
					{File: "go/internal/storage/cypher/cloud/aws/s3/external_principal_grant_writer.go", Marker: "GRANTS_ACCESS_TO"},
				},
			},
		},
		Disclosed: []routeDisclosure{
			// The grant-posture Cypher anchors its traversal on the
			// CloudResource source-node label to reach GRANTS_ACCESS_TO
			// edges; no CloudResource rows are returned. The label is the
			// shared signature marker for the three cloud-resource
			// materialization domains, so each needs the anchor-only
			// disclosure (the codeowners :Repository precedent).
			{
				Domain: "ec2_instance_node_materialization",
				Reason: "anchor only: the grant-posture Cypher anchors on the CloudResource source node to reach GRANTS_ACCESS_TO edges; no CloudResource rows are returned. CloudResource rows are served by GET /api/v0/cloud/resources",
				Evidence: []routeReadEvidence{
					{File: "go/internal/query/secrets/grant_posture.go", Marker: ":CloudResource"},
				},
			},
			{
				Domain: "rds_posture_materialization",
				Reason: "anchor only: the grant-posture Cypher anchors on the CloudResource source node to reach GRANTS_ACCESS_TO edges; no CloudResource rows are returned. CloudResource rows are served by GET /api/v0/cloud/resources",
				Evidence: []routeReadEvidence{
					{File: "go/internal/query/secrets/grant_posture.go", Marker: ":CloudResource"},
				},
			},
			{
				Domain: "s3_internet_exposure_materialization",
				Reason: "anchor only: the grant-posture Cypher anchors on the CloudResource source node to reach GRANTS_ACCESS_TO edges; no CloudResource rows are returned. CloudResource rows are served by GET /api/v0/cloud/resources",
				Evidence: []routeReadEvidence{
					{File: "go/internal/query/secrets/grant_posture.go", Marker: ":CloudResource"},
				},
			},
		},
	},

	// Handler.listSBOMAttachments -> h.SBOMAttachments
	// (PostgresSBOMAttestationAttachmentStore): fact_kind = $1 bound to
	// "reducer_sbom_attestation_attachment"
	// (sbomAttestationAttachmentFactKind in
	// go/internal/query/sbom_attestation_attachments.go). The
	// missing-evidence CTE also touches the effective container-image-identity
	// support view — disclosed, not served.
	"GET /api/v0/supply-chain/sbom-attestations/attachments": {
		RegistrationFile: "go/internal/query/supply/chain/handler.go",
		HandlerStruct:    "Handler",
		StructFile:       "go/internal/query/supply/chain/handler.go",
		Method:           "listSBOMAttachments",
		MethodFile:       "go/internal/query/supply/chain/sbom_attachments.go",
		ScanFiles: []string{
			"go/internal/query/supply/chain/sbom_attachments.go",
			"go/internal/query/sbom_attestation_attachments.go",
		},
		Served: []routeServedDomain{{
			Domain:     "sbom_attestation_attachment",
			StoreField: "SBOMAttachments",
			StoreType:  "SBOMAttestationAttachmentStore",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/sbom_attestation_attachments.go", Marker: "reducer_sbom_attestation_attachment"},
			},
		}},
		Disclosed: []routeDisclosure{{
			Domain: "container_image_identity",
			Reason: "missing-evidence signal only: the store's CTE reads container_image_identity_current_supports to compute the missing_evidence flag; no image identity rows are returned. The kind's own read surface is GET /api/v0/images",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/sbom_attestation_attachments.go", Marker: "container_image_identity_current_supports"},
			},
		}},
	},

	// Handler.listSecurityAlertReconciliations ->
	// h.SecurityAlerts (PostgresSecurityAlertReconciliationStore):
	// fact_kind = $1 bound to "reducer_security_alert_reconciliation"
	// (the factKind const in go/internal/query/supply/chain/alerts/store.go,
	// used by queries.go's listQuery).
	"GET /api/v0/supply-chain/security-alerts/reconciliations": {
		RegistrationFile: "go/internal/query/supply/chain/handler.go",
		HandlerStruct:    "Handler",
		StructFile:       "go/internal/query/supply/chain/handler.go",
		Method:           "listSecurityAlertReconciliations",
		MethodFile:       "go/internal/query/supply/chain/security_alerts.go",
		ScanFiles: []string{
			"go/internal/query/supply/chain/security_alerts.go",
			"go/internal/query/supply/chain/alerts/store.go",
			"go/internal/query/supply/chain/alerts/queries.go",
		},
		Served: []routeServedDomain{{
			Domain:     "security_alert_reconciliation",
			StoreField: "SecurityAlerts",
			StoreType:  "SecurityAlertReconciliationStore",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/supply/chain/alerts/store.go", Marker: "reducer_security_alert_reconciliation"},
			},
		}},
	},

	// SemanticEvidenceHandler.listDocumentationObservations reads the
	// SOURCE kind semantic.documentation_observation directly: the SQL is
	// built from semantic.SemanticDocumentationObservationFactKind
	// (semantic_evidence.go:91, semantic_evidence_read_model.go:16-18,265).
	// The handler's Content field is deliberately `any` (wired to
	// *query.ContentReader in cmd/api), so the claim is marker-based.
	"GET /api/v0/semantic/documentation-observations": {
		RegistrationFile: "go/internal/query/semantic_evidence.go",
		HandlerStruct:    "SemanticEvidenceHandler",
		StructFile:       "go/internal/query/semantic_evidence.go",
		Method:           "listDocumentationObservations",
		MethodFile:       "go/internal/query/semantic_evidence.go",
		ScanFiles: []string{
			"go/internal/query/semantic_evidence.go",
			"go/internal/query/semantic_evidence_read_model.go",
		},
		Served: []routeServedDomain{{
			Domain: "semantic_entity_materialization",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/semantic_evidence.go", Marker: "semantic.SemanticDocumentationObservationFactKind"},
				{File: "go/internal/query/semantic_evidence_read_model.go", Marker: "fact_records.fact_kind"},
			},
		}},
	},

	// CatalogHandler.listCorrelations -> h.Correlations
	// (PostgresServiceCatalogCorrelationStore): fact_kind = $1 bound to
	// "reducer_service_catalog_correlation"
	// (CatalogCorrelationFactKind and ListServiceCatalogCorrelationsQuery in
	// go/internal/query/service/catalog_correlations.go).
	"GET /api/v0/service-catalog/correlations": {
		RegistrationFile: "go/internal/query/service/catalog.go",
		HandlerStruct:    "CatalogHandler",
		StructFile:       "go/internal/query/service/catalog.go",
		Method:           "listCorrelations",
		MethodFile:       "go/internal/query/service/catalog.go",
		ScanFiles: []string{
			"go/internal/query/service/catalog.go",
			"go/internal/query/service/catalog_correlations.go",
		},
		Served: []routeServedDomain{{
			Domain:     "service_catalog_correlation",
			StoreField: "Correlations",
			StoreType:  "CatalogCorrelationStore",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/service/catalog_correlations.go", Marker: "reducer_service_catalog_correlation"},
			},
		}},
	},

	// Handler.ListOwnership (root's CodeownersOwnershipHandler alias) reads
	// (repo:Repository)-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)
	// (codeownersOwnershipMatch in
	// go/internal/query/codeowners/ownership_cypher.go), written by
	// storage/cypher/canonical/node/codeowners_edges.go. The handler's
	// Correlations field (ServiceCatalogCorrelationStore) and the Repository
	// anchor are enrichment/anchor touches — disclosed, not served.
	"GET /api/v0/codeowners/ownership": {
		RegistrationFile: "go/internal/query/codeowners/ownership.go",
		HandlerStruct:    "Handler",
		StructFile:       "go/internal/query/codeowners/ownership.go",
		Method:           "ListOwnership",
		MethodFile:       "go/internal/query/codeowners/ownership.go",
		ScanFiles: []string{
			"go/internal/query/codeowners/ownership.go",
			"go/internal/query/codeowners/ownership_bulk.go",
			"go/internal/query/codeowners/ownership_cypher.go",
			"go/internal/query/codeowners/ownership_rows.go",
			"go/internal/query/codeowners/ownership_precedence.go",
			"go/internal/query/codeowners/ownership_summary.go",
		},
		Served: []routeServedDomain{{
			Domain: "codeowners_ownership",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/codeowners/ownership_cypher.go", Marker: "DECLARES_CODEOWNER"},
				{File: "go/internal/storage/cypher/canonical/node/codeowners_edges.go", Marker: "DECLARES_CODEOWNER"},
			},
		}},
		Disclosed: []routeDisclosure{
			{
				Domain: "service_catalog_correlation",
				Reason: "effective-owner enrichment only: resolveEffectiveRepositoryOwner consults reducer_service_catalog_correlation rows (via h.Correlations) to arbitrate manifest-vs-codeowners owner precedence; no correlation rows are returned. The correlations' own read surface is GET /api/v0/service-catalog/correlations",
				Evidence: []routeReadEvidence{
					{File: "go/internal/query/codeowners/ownership.go", Marker: "h.Correlations"},
				},
			},
			{
				Domain: "code_graph_projection",
				Reason: "anchor only: the ownership Cypher anchors on the Repository node (repo:Repository {id: $repo_id}) to reach DECLARES_CODEOWNER edges; Repository rows themselves are served by GET /api/v0/repositories",
				Evidence: []routeReadEvidence{
					{File: "go/internal/query/codeowners/ownership_cypher.go", Marker: ":Repository"},
				},
			},
		},
	},

	// IaCHandler.listResources selects candidate uids from active
	// content_entity facts — CONFIG-side parser entities only
	// (iac/inventory_postgres.go:66-72) — and hydrates only nodes whose uid
	// is IN those candidates (iac/resources.go:169-172,308-322). The
	// config_state_drift STATE projection writes its own state-uid keyspace
	// (TerraformStateResource nodes, MATCHES_STATE edges, tf_attr_*
	// properties; state-created TerraformModule rows carry state uids), so
	// this endpoint never reads or returns state-projection data — the
	// earlier served-domain claim rested on the shared, non-discriminative
	// TerraformModule label and was withdrawn (PR #5641 codex P1). The map
	// row is therefore a MapOnly claim: the state-specific signature is
	// genuinely absent from this read path.
	"GET /api/v0/iac/resources": {
		RegistrationFile: "go/internal/query/iac/handler.go",
		HandlerStruct:    "Handler",
		StructFile:       "go/internal/query/iac/handler.go",
		Method:           "listResources",
		MethodFile:       "go/internal/query/iac/resources.go",
		ScanFiles: []string{
			"go/internal/query/iac/resources.go",
			"go/internal/query/iac/inventory_postgres.go",
			"go/internal/query/iac/inventory_extended.go",
		},
		Served: []routeServedDomain{{
			Domain: "config_state_drift",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/iac/resources.go", Marker: ":TerraformStateResource"},
				{File: "go/internal/query/iac/inventory_extended.go", Marker: "terraform_state_resource"},
			},
		}},
	},

	// workitem.Handler.listWorkItemEvidence -> h.Evidence
	// (workitem.PostgresEvidenceStore): fact_kind = ANY($1) bound to
	// facts.WorkItemFactKinds() — the work_item.* source family
	// (workitem/read_kinds.go, EvidenceFactKinds; workitem/sql.go, the
	// fact.fact_kind = ANY($1::text[]) predicate),
	// whose registry family declares reducer_domain
	// incident_repository_correlation (specs/fact-kind-registry.v1.yaml:543).
	"GET /api/v0/work-items/evidence": {
		RegistrationFile: "go/internal/query/workitem/handler.go",
		HandlerStruct:    "Handler",
		StructFile:       "go/internal/query/workitem/handler.go",
		Method:           "listWorkItemEvidence",
		MethodFile:       "go/internal/query/workitem/handler.go",
		ScanFiles: []string{
			"go/internal/query/workitem/handler.go",
			"go/internal/query/workitem/sql.go",
			"go/internal/query/workitem/read_kinds.go",
			"go/internal/query/workitem/store.go",
		},
		Served: []routeServedDomain{{
			Domain:     "incident_repository_correlation",
			StoreField: "Evidence",
			StoreType:  "EvidenceStore",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/workitem/read_kinds.go", Marker: "facts.WorkItemFactKinds()"},
				{File: "go/internal/facts/work_item.go", Marker: `"work_item.record"`},
			},
		}},
	},

	// Handler.listDeclarations reads the RuntimeDeclaration nodes the
	// runtime_declaration_projection reducer domain writes (#8816) two ways:
	// the page statement matches (d:RuntimeDeclaration) with the
	// version-below filter (query/runtime/declaration/cypher.go), and the
	// get_repo_context section expands (repo:Repository)-[:DECLARES_RUNTIME]->
	// (d:RuntimeDeclaration) (query/runtime/declaration/section.go). The
	// Repository anchor is a traversal start, not served rows — disclosed,
	// not served.
	"POST /api/v0/runtime-declarations/query": {
		RegistrationFile: "go/internal/query/runtime/declaration/handler.go",
		HandlerStruct:    "Handler",
		StructFile:       "go/internal/query/runtime/declaration/handler.go",
		Method:           "listDeclarations",
		MethodFile:       "go/internal/query/runtime/declaration/handler.go",
		ScanFiles: []string{
			"go/internal/query/runtime/declaration/handler.go",
			"go/internal/query/runtime/declaration/cypher.go",
			"go/internal/query/runtime/declaration/section.go",
		},
		Served: []routeServedDomain{{
			Domain: "runtime_declaration_projection",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/runtime/declaration/cypher.go", Marker: ":RuntimeDeclaration"},
				{File: "go/internal/storage/cypher/edge/writer/runtime_declaration.go", Marker: "DECLARES_RUNTIME"},
			},
		}},
		Disclosed: []routeDisclosure{{
			Domain: "code_graph_projection",
			Reason: "anchor only: the section Cypher anchors on the Repository node (repo:Repository {id: $repo_id}) to reach DECLARES_RUNTIME edges; Repository rows themselves are served by GET /api/v0/repositories",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/runtime/declaration/section.go", Marker: ":Repository"},
			},
		}},
	},

	"GET /api/v0/security/findings": {
		RegistrationFile: "go/internal/query/security/handler.go",
		HandlerStruct:    "Handler",
		StructFile:       "go/internal/query/security/handler.go",
		Method:           "listCloudSecurityFindings",
		MethodFile:       "go/internal/query/security/findings.go",
		ScanFiles: []string{
			"go/internal/query/security/findings.go",
			"go/internal/query/security/findings_cypher.go",
		},
		Served: []routeServedDomain{{
			Domain: "cloud_security_finding_materialization",
			Evidence: []routeReadEvidence{
				{File: "go/internal/query/security/findings_cypher.go", Marker: ":CloudSecurityFinding"},
				{File: "go/internal/storage/cypher/cloud/security/finding/graph_writer.go", Marker: "AFFECTS"},
			},
		}},
		Disclosed: []routeDisclosure{
			{
				Domain: "ec2_instance_node_materialization",
				Reason: "anchor only: the findings Cypher hydrates AFFECTS target identifiers on CloudResource nodes; CloudResource posture rows are served by GET /api/v0/cloud/resources",
				Evidence: []routeReadEvidence{
					{File: "go/internal/query/security/findings_cypher.go", Marker: ":CloudResource"},
				},
			},
			{
				Domain: "rds_posture_materialization",
				Reason: "anchor only: the findings Cypher hydrates AFFECTS target identifiers on CloudResource nodes; CloudResource posture rows are served by GET /api/v0/cloud/resources",
				Evidence: []routeReadEvidence{
					{File: "go/internal/query/security/findings_cypher.go", Marker: ":CloudResource"},
				},
			},
			{
				Domain: "s3_internet_exposure_materialization",
				Reason: "anchor only: the findings Cypher hydrates AFFECTS target identifiers on CloudResource nodes; CloudResource posture rows are served by GET /api/v0/cloud/resources",
				Evidence: []routeReadEvidence{
					{File: "go/internal/query/security/findings_cypher.go", Marker: ":CloudResource"},
				},
			},
		},
	},
}

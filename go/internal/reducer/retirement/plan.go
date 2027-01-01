// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"slices"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedworker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
)

// RetireDomainClass names how step 2c retracts one reducer domain's graph
// state for a retired repository.
type RetireDomainClass string

const (
	// RetireDomainRetractByRepo marks a domain the runner retracts through
	// the domain's own repo-keyed (or tombstone-scope-keyed) retract path:
	// an EdgeWriter RetractEdges branch, a dedicated runner retract, a
	// scope-keyed evidence retract over the tombstone's captured scope ids,
	// or the G5s scope-owned node cascade over those scope ids.
	RetireDomainRetractByRepo RetireDomainClass = "retract_by_repo"
	// RetireDomainRemovedByNodeRetract marks a domain whose graph edges are
	// only incident to nodes the G5/G5w node retracts delete: File,
	// Directory, code-entity, Workload, and WorkloadInstance nodes of the
	// retired repository. Their DETACH DELETEs remove these edges with the
	// nodes, so the runner issues no per-domain retract for them.
	RetireDomainRemovedByNodeRetract RetireDomainClass = "removed_by_node_retract"
	// RetireDomainNotRepositoryScoped marks a domain with no repo-keyed
	// graph state to retract. The reason names the identity its graph (if
	// any) is keyed by instead.
	RetireDomainNotRepositoryScoped RetireDomainClass = "not_repository_scoped"
)

// RetireDomainPlan is one domain's 2c classification.
type RetireDomainPlan struct {
	// Class is the retraction mechanism.
	Class RetireDomainClass
	// Reason cites the retract path or the non-repo identity. It is
	// required on every row: the test pins presence, and review pins
	// truth against the cited source.
	Reason string
}

// retirementDomainPlans is the closed per-domain table the 2c runner reads.
// Coverage is enforced by TestRetirementRetractPlanClassifiesEveryDomain,
// which iterates the reducer domain registry in both directions: a domain
// added later fails the test until someone classifies it here.
var retirementDomainPlans = map[reducercontract.Domain]RetireDomainPlan{
	// Shared-projection edge domains: every one has an EdgeWriter write
	// and retract branch (storage/cypher/edge/writer/writer.go and
	// retract.go), driven repo-keyed through shared intents (2b deletes
	// them) and the dedicated code_calls and repo_dependency runners.
	reducercontract.DomainRepoDependency:           {Class: RetireDomainRetractByRepo, Reason: "repo-dependency projection runner retract and write, repo-keyed (repo_dependency_projection_runner.go), G1/G4"},
	reducercontract.DomainWorkloadDependency:       {Class: RetireDomainRetractByRepo, Reason: "EdgeWriter workload-dependency retract branch (edge/writer/retract.go), G1"},
	reducercontract.DomainCodeCalls:                {Class: RetireDomainRetractByRepo, Reason: "code-call projection runner retract and write, repo-keyed (code/call/projection/runner.go), G1"},
	reducercontract.DomainSQLRelationships:         {Class: RetireDomainRetractByRepo, Reason: "repo-keyed delta scope (sqlrelationship/sql_relationship_delta_scope.go RepositoryIDs), G1"},
	reducercontract.DomainShellExec:                {Class: RetireDomainRetractByRepo, Reason: "repo-keyed whole-scope retract (code/shell/intents.go), G1"},
	reducercontract.DomainInheritanceEdges:         {Class: RetireDomainRetractByRepo, Reason: "repo-keyed delta scope (inheritance/delta_scope.go RepositoryIDs), G1"},
	reducercontract.DomainDocumentationEdges:       {Class: RetireDomainRetractByRepo, Reason: "scope-keyed DOCUMENTS and DOCUMENTS_REPO retract over the tombstone scopes (documentation_edge_delta_scope.go buildDocumentationScopeRetractRows), G3"},
	reducercontract.DomainRationaleEdges:           {Class: RetireDomainRetractByRepo, Reason: "repo-keyed rationale retract (rationale_delta_scope.go buildRationaleRepoRetractRows), G2"},
	reducercontract.DomainDeployableUnitEdges:      {Class: RetireDomainRetractByRepo, Reason: "repo-keyed deployable-unit edge retract (deployable_unit_correlation_edges.go retractDeployableUnitEdges), G1"},
	reducercontract.DomainHandlesRoute:             {Class: RetireDomainRetractByRepo, Reason: "EdgeWriter handles-route retract branch (edge/writer/retract.go), G1"},
	reducercontract.DomainRunsIn:                   {Class: RetireDomainRetractByRepo, Reason: "EdgeWriter runs-in retract branch (edge/writer/retract.go), G1"},
	reducercontract.DomainInvokesCloudAction:       {Class: RetireDomainRetractByRepo, Reason: "EdgeWriter invokes-cloud-action retract branch (edge/writer/retract.go), G1"},
	reducercontract.DomainCodeownersOwnershipEdges: {Class: RetireDomainRetractByRepo, Reason: "EdgeWriter codeowners retract branch (edge/writer/retract.go), G1"},
	reducercontract.DomainSubmodulePinEdges:        {Class: RetireDomainRetractByRepo, Reason: "EdgeWriter submodule-pin retract branch (edge/writer/retract.go), G1"},
	// Materialization halves: each drives its repo-keyed retract and write
	// through its edges domain above.
	reducercontract.DomainCodeownersOwnership:            {Class: RetireDomainRetractByRepo, Reason: "repo-keyed retract via codeowners_ownership rule pack (rulepack/apply.go DeltaRetractionCandidatePathsWholeRepo) and retirement codeowners_ownership_edges step (retirement/runner/graph_plan.go, edge/writer/retract.go), G1"},
	reducercontract.DomainSubmodulePin:                   {Class: RetireDomainRetractByRepo, Reason: "repo-keyed retract rows through submodule_pin_edges (submodule_pin_materialization.go submodulePinRepositoryIDs)"},
	reducercontract.DomainSQLRelationshipMaterialization: {Class: RetireDomainRetractByRepo, Reason: "repo-keyed delta scope through sql_relationships (sqlrelationship/sql_relationship_delta_scope.go RepositoryIDs)"},
	reducercontract.DomainShellExecMaterialization:       {Class: RetireDomainRetractByRepo, Reason: "repo-keyed whole-scope retract through shell_exec (code/shell/intents.go)"},
	reducercontract.DomainInheritanceMaterialization:     {Class: RetireDomainRetractByRepo, Reason: "repo-keyed delta scope through inheritance_edges (inheritance/delta_scope.go RepositoryIDs)"},
	reducercontract.DomainDocumentationMaterialization:   {Class: RetireDomainRetractByRepo, Reason: "scope-keyed DOCUMENTS and DOCUMENTS_REPO retract through documentation_edges over the tombstone scopes, G3; the #12263 DocumentationDocument nodes carry the owning scope_id and the G5s scope-owned cascade DETACH DELETEs them per tombstone scope with their DOCUMENTED_IN edges (storage/cypher/retractable_node_labels.go BuildRetirementScopeNodeRetractStatements, documentation_document_scope_id index); the document writer's NodeSweepCypher needs a later complete generation, which a purged scope never gets"},
	reducercontract.DomainRationaleMaterialization:       {Class: RetireDomainRetractByRepo, Reason: "repo-keyed rationale retract through rationale_edges (rationale_delta_scope.go), G2"},
	// Dedicated repo-keyed writers outside the shared worker.
	reducercontract.DomainCodeImportRepoEdge:             {Class: RetireDomainRetractByRepo, Reason: "repo-keyed projection/code-imports DEPENDS_ON edges per consumer repo, retracted through the repo-dependency lane refresh-first reconstruction (code_import_repo_edge_retract.go)"},
	reducercontract.DomainWorkloadMaterialization:        {Class: RetireDomainRetractByRepo, Reason: "repo-anchored Workload/Instance/Endpoint node and DEFINES edge retracts (workload/retract/retract.go, workload_materializer_retract_instances.go), G5w"},
	reducercontract.DomainSemanticEntityMaterialization:  {Class: RetireDomainRetractByRepo, Reason: "repo-scoped entity retract and write through the semantic EntityWriter (code/semantic/materialization.go ExtractEntityRowsForRepo)"},
	reducercontract.DomainCodeTaintEvidence:              {Class: RetireDomainRetractByRepo, Reason: "scope-keyed taint-node retract over the tombstone scopes, uids enumerated from the 2e ledger (code/taint/evidence_materialization.go RetractCodeTaintEvidenceByUIDs); nodes carry reducer/code-taint, so G5 misses them"},
	reducercontract.DomainRuntimeDeclarationProjection:   {Class: RetireDomainRetractByRepo, Reason: "repo-anchored DECLARES_RUNTIME edge DELETE and RuntimeDeclaration DETACH DELETE via GenericEdgeWriter.RetractEdgesByRepoIDs and GenericNodeWriter.RetractNodesByRepoIDs (retirement/graphadapter/adapter.go StepRuntimeDeclaration, #8816); nodes carry reducer/runtime_declaration, so G5 misses them"},
	reducercontract.DomainIncidentRoutingMaterialization: {Class: RetireDomainRetractByRepo, Reason: "scope-keyed incident-routing evidence retract (incident/routing_materialization.go RetractIncidentRoutingEvidence)"},
	reducercontract.DomainCICDRunCorrelation:             {Class: RetireDomainRetractByRepo, Reason: "repo-anchored BUILT_FROM provenance edges with a scope-keyed retract (contract/provenance_edges.go RetractBuiltFromEdges); correlation rows themselves are Postgres; the #12258 CIRun and CIDeployment nodes carry the owning repository_id and the G5w repo-anchored cascade DETACH DELETEs them with their RUNS_PIPELINE, PRODUCES_IMAGE, and DEPLOYED_TO_ENVIRONMENT edges (storage/cypher/retirement_retract.go BuildRetirementWorkloadRetractStatements, ci_run_repository_id and ci_deployment_repository_id indexes)"},
	reducercontract.DomainContainerImageIdentity:         {Class: RetireDomainRetractByRepo, Reason: "repo-anchored BUILT_FROM provenance edges with a scope-keyed retract (contract/provenance_edges.go RetractBuiltFromEdges); image nodes stay digest-keyed"},
	reducercontract.DomainPlatformInfraMaterialization:   {Class: RetireDomainRetractByRepo, Reason: "repo-keyed PROVISIONS_PLATFORM edge retract (infrastructure_platform_materializer.go RetractStale); Platform nodes stay id-keyed for other repos"},
	// Edges only incident to G5/G5w nodes: the node DETACH DELETEs remove
	// them, so 2c issues no per-domain retract.
	reducercontract.DomainCodeInterprocEvidence:                    {Class: RetireDomainRemovedByNodeRetract, Reason: "TAINT_FLOWS_TO edges run only between Function nodes; G5 DETACH DELETE removes them with the endpoints"},
	reducercontract.DomainCodeValueFlowRefresh:                     {Class: RetireDomainRemovedByNodeRetract, Reason: "global dataflow edges run only between code-entity nodes (Function, Variable); G5 DETACH DELETE removes them with the endpoints"},
	reducercontract.DomainWorkloadCloudRelationshipMaterialization: {Class: RetireDomainRemovedByNodeRetract, Reason: "USES edges run only from WorkloadInstances; G5w DETACH DELETE removes them with the instances (writer never fabricates endpoints)"},
	reducercontract.DomainAdvisoryGroupProjection:                  {Class: RetireDomainRetractByRepo, Reason: "AFFECTED_BY edges run from Repository nodes to group-keyed AdvisoryGroup anchors (#10411); G6 demotes rather than deletes the Repository, so g5r_repository_outgoing_edges retracts them via BuildRetirementRepositoryOutgoingEdgeRetractStatements (storage/cypher/retirement_retract.go); the cross-repo AdvisoryGroup node itself is reconciled by advisory_group_projection against the winners read model, never by repo retirement"},
	reducercontract.DomainCloudResourceOwnershipCorrelation:        {Class: RetireDomainRemovedByNodeRetract, Reason: "DERIVED_OWNED_BY edges run from ARN/uid-keyed CloudResource and OciRegistryRepository nodes to Repository nodes (#12462); G5 DETACH DELETE of the retired Repository removes its incoming DERIVED_OWNED_BY edges, while AWS scope re-ingestion retracts stale edges unconditionally per scope_id and evidence_source"},
	// No repo-keyed graph state. Cloud and infra nodes are keyed by cloud
	// or cluster identity and shared cross-scope; findings, decisions, and
	// index rows live in Postgres under the purge and census.
	//
	// Supply-chain ownership is bounded by anchor (#12258). A node that
	// carries a repository_id (CIRun, CIDeployment, SecurityAlert) belongs
	// to that one repository, and the G5w cascade retracts it when the
	// repository retires. A node anchored only on a digest-keyed
	// ContainerImage (SBOMDocument, Attestation) is a cross-repository
	// artifact no single repository owns, so repository retirement never
	// touches it; its own tombstone fact retracts it. A new supply-chain
	// label must take one side of that line before it ships.
	reducercontract.DomainAWSCloudImageMaterialization:             {Class: RetireDomainNotRepositoryScoped, Reason: "image-relationship edges between ARN-keyed CloudResource nodes (MERGE on uid); cross-scope, no repo key"},
	reducercontract.DomainTerraformCatalogProjection:               {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres terraform_provider_declarations and terraform_module_declarations rows only (scope_id ON DELETE CASCADE via ingestion_scopes; PruneSupersededGenerations deletes superseded generations explicitly via *_generation_idx); no graph writes"},
	reducercontract.DomainTerraformStateCloudMaterialization:       {Class: RetireDomainNotRepositoryScoped, Reason: "APPLIED_AS edges from TerraformStateResource to ARN-keyed CloudResource nodes (MERGE on uid); cross-scope, no repo key"},
	reducercontract.DomainAWSCloudRuntimeDrift:                     {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres drift finding rows only (reducer_aws_cloud_runtime_drift_finding); no graph writes"},
	reducercontract.DomainAWSRelationshipMaterialization:           {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed CloudResource nodes, idempotent by (source uid, type, target uid) (aws_relationship_materialization.go CloudResourceEdgeWriter); cross-scope"},
	reducercontract.DomainAWSResourceMaterialization:               {Class: RetireDomainNotRepositoryScoped, Reason: "ARN-keyed CloudResource nodes (MERGE on uid, cloud/resource/node_writer.go); cross-scope"},
	reducercontract.DomainAzureRelationshipMaterialization:         {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed CloudResource nodes (shared CloudResourceEdgeWriter contract); cross-scope"},
	reducercontract.DomainAzureResourceMaterialization:             {Class: RetireDomainNotRepositoryScoped, Reason: "ARN-keyed CloudResource nodes (MERGE on uid); cross-scope"},
	reducercontract.DomainCloudAssetResolution:                     {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres resolution rows only (PostgresCloudAssetResolutionWriter); no graph writes"},
	reducercontract.DomainCloudInventoryAdmission:                  {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres admission rows only (PostgresCloudInventoryAdmissionWriter); no graph writes"},
	reducercontract.DomainCloudSecurityFindingMaterialization:      {Class: RetireDomainNotRepositoryScoped, Reason: "normalized :CloudSecurityFinding nodes keyed by account/scope partition + dedup_key and verified :AFFECTS edges to :CloudResource; cross-scope, no repo key"},
	reducercontract.DomainCloudflareResourceMaterialization:        {Class: RetireDomainNotRepositoryScoped, Reason: "Cloudflare resources keyed by cloud identity on :CloudResource nodes and FRONTED_BY / ROUTES_TO origin edges (MERGE on uid); cross-scope, no repo key"},
	reducercontract.DomainCodeCallMaterialization:                  {Class: RetireDomainNotRepositoryScoped, Reason: "call-materialization decisions feed the code_calls projection domain; graph edges are written and retracted under code_calls"},
	reducercontract.DomainCodeDrifted:                              {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres drifted-pair findings only (PostgresCodeDriftedWriter); no graph writes"},
	reducercontract.DomainCodeFunctionSummary:                      {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres summary/source/graph-id rows only (function_summaries, function_sources, function_graph_ids); 2e deletes them by repo"},
	reducercontract.DomainConfigStateDrift:                         {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres drift finding rows only (PostgresTerraformConfigStateDriftWriter); no graph writes"},
	reducercontract.DomainCrossplaneSatisfiedByMaterialization:     {Class: RetireDomainNotRepositoryScoped, Reason: "SATISFIED_BY edges between k8s-keyed Claim and XRD nodes (crossplane/satisfied_by_materialization.go); no repo keying"},
	reducercontract.DomainDataLineage:                              {Class: RetireDomainNotRepositoryScoped, Reason: "reserved identifier; no writer reduces it (no handler outside the registry)"},
	reducercontract.DomainDeployableUnitCorrelation:                {Class: RetireDomainNotRepositoryScoped, Reason: "graph edges are written and retracted under deployable_unit_edges; the correlation domain itself writes Postgres rows and repo-keyed intents (2b)"},
	reducercontract.DomainDeploymentMapping:                        {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres platform rows only (PostgresPlatformMaterializationWriter); no graph writes"},
	reducercontract.DomainDNSRecordMaterialization:                 {Class: RetireDomainNotRepositoryScoped, Reason: "multi-cloud DNS records keyed by cloud identity in dns_records_current and :DNSRecord / IN_ZONE / ROUTES_TO edges (MERGE on uid); cross-scope, no repo key"},
	reducercontract.DomainEC2BlockDeviceKMSPostureMaterialization:  {Class: RetireDomainNotRepositoryScoped, Reason: "ARN-keyed CloudResource posture; cross-scope, no repo key"},
	reducercontract.DomainEC2InstanceIdentityMaterialization:       {Class: RetireDomainNotRepositoryScoped, Reason: "ARN-keyed CloudResource nodes (MERGE on uid); cross-scope"},
	reducercontract.DomainEC2InstanceNodeMaterialization:           {Class: RetireDomainNotRepositoryScoped, Reason: "ARN-keyed CloudResource nodes (MERGE on uid); cross-scope"},
	reducercontract.DomainEC2InternetExposureMaterialization:       {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed CloudResource nodes; cross-scope"},
	reducercontract.DomainEC2UsesProfileMaterialization:            {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed CloudResource nodes; cross-scope"},
	reducercontract.DomainEshuSearchDocument:                       {Class: RetireDomainNotRepositoryScoped, Reason: "search-document projection rows only (SearchDocumentWriter); no graph writes"},
	reducercontract.DomainGCPRelationshipMaterialization:           {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed CloudResource nodes (shared CloudResourceEdgeWriter contract); cross-scope"},
	reducercontract.DomainGCPResourceMaterialization:               {Class: RetireDomainNotRepositoryScoped, Reason: "ARN-keyed CloudResource nodes (MERGE on uid); cross-scope"},
	reducercontract.DomainGovernance:                               {Class: RetireDomainNotRepositoryScoped, Reason: "reserved identifier; no writer reduces it (no handler outside the registry)"},
	reducercontract.DomainIAMCanAssumeMaterialization:              {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed role nodes; cross-scope, no repo key"},
	reducercontract.DomainIAMCanPerformMaterialization:             {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed role nodes; cross-scope, no repo key"},
	reducercontract.DomainIAMEscalationMaterialization:             {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed role nodes; cross-scope, no repo key"},
	reducercontract.DomainIAMInstanceProfileRoleMaterialization:    {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed role nodes; cross-scope, no repo key"},
	reducercontract.DomainIncidentRepositoryCorrelation:            {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres correlation fact rows only (PostgresIncidentRepositoryCorrelationWriter); no graph writes"},
	reducercontract.DomainWorkItemReadModel:                        {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres work_items_current rows (scope FK cascade, migration 501) plus #12263 WorkItem nodes keyed by a (scope, provider, provider_work_item_id) uid and stamped with their Jira site scope_id; that scope's partition_key is jira:<scope> (collector/extensionhost commit admission, the jira planner fairness key), so it never matches retirementScopesOfRepoSQL and a repository tombstone never captures it; the G5s scope-owned cascade still names WorkItem per tombstone scope (storage/cypher/retractable_node_labels.go BuildRetirementScopeNodeRetractStatements, work_item_scope_id index) so no WorkItem can outlive a purged scope; inside its live Jira scope each WorkItem goes with its own fenced tombstone (storage/cypher/edge/writer/workitem NodeDeleteCypher), and its LINKED_TO_REPO edges into a Repository are retracted only by the WorkItem's own evidence_source-scoped keep-list retract; no repo key"},
	reducercontract.DomainGCPIAMBindingReadModel:                   {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres gcp_iam_bindings_current rows only (scope FK cascade, migration 502); no graph writes"},
	reducercontract.DomainKubernetesCorrelation:                    {Class: RetireDomainNotRepositoryScoped, Reason: "cluster-keyed Kubernetes nodes; cross-scope, no repo key"},
	reducercontract.DomainKubernetesCorrelationMaterialization:     {Class: RetireDomainNotRepositoryScoped, Reason: "cluster-keyed Kubernetes nodes and edges; cross-scope, no repo key"},
	reducercontract.DomainKubernetesNamespaceMaterialization:       {Class: RetireDomainNotRepositoryScoped, Reason: "(cluster_id, namespace)-keyed MERGE nodes plus kubernetes_live_objects_current rows keyed by (cluster_id, object_id) that cascade with the scope at phase 3; cross-scope, no repo key"},
	reducercontract.DomainKubernetesTopologyMaterialization:        {Class: RetireDomainNotRepositoryScoped, Reason: "(cluster_id, object_id)-keyed live topology MERGE nodes and intra-cluster edges stamped scope_id plus evidence_source; complete snapshots retract them cluster-wide; cross-scope, no repo key"},
	reducercontract.DomainKubernetesWorkloadMaterialization:        {Class: RetireDomainNotRepositoryScoped, Reason: "uid-keyed KubernetesWorkload nodes (w.id = row.uid); cross-scope, no repo key"},
	reducercontract.DomainMultiCloudRuntimeDrift:                   {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres drift finding rows only; no graph writes"},
	reducercontract.DomainObservabilityCoverageCorrelation:         {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres coverage rows only (PostgresObservabilityCoverageCorrelationWriter); no graph writes"},
	reducercontract.DomainObservabilityCoverageMaterialization:     {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres coverage rows only; no graph writes"},
	reducercontract.DomainOwnership:                                {Class: RetireDomainNotRepositoryScoped, Reason: "reserved identifier; no writer reduces it (no handler outside the registry)"},
	reducercontract.DomainPackageSourceCorrelation:                 {Class: RetireDomainRetractByRepo, Reason: "PUBLISHES edges run from Repository nodes to Package/PackageVersion under package-registry scopes (ProvenanceEdgeWriter); G6 demotes rather than deletes the Repository, so g5r_repository_outgoing_edges retracts them via BuildRetirementRepositoryOutgoingEdgeRetractStatements (storage/cypher/retirement_retract.go); admission-decision rows stay Postgres"},
	reducercontract.DomainRDSPostureMaterialization:                {Class: RetireDomainNotRepositoryScoped, Reason: "ARN-keyed CloudResource posture; cross-scope, no repo key"},
	reducercontract.DomainS3ExternalPrincipalGrantMaterialization:  {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed nodes; cross-scope, no repo key"},
	reducercontract.DomainS3InternetExposureMaterialization:        {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed nodes; cross-scope, no repo key"},
	reducercontract.DomainS3LogsToMaterialization:                  {Class: RetireDomainNotRepositoryScoped, Reason: "edges between ARN-keyed nodes; cross-scope, no repo key"},
	reducercontract.DomainSBOMAttestationAttachment:                {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres attachment facts (PostgresSBOMAttestationAttachmentWriter) plus the #12258 SBOMDocument and Attestation nodes, keyed by document id and anchored only on digest-keyed ContainerImage nodes that several repositories can share; no node carries a repository id, so repository retirement owns none of them: each is DETACH DELETEd only by its own SBOM or attestation tombstone fact (graphmodel sbom.go tombstone path, then supplychain NodeDeleteCypherTemplate with ComponentDeleteCypher for its CONTAINS_COMPONENT edges)"},
	reducercontract.DomainSearchVectorBuild:                        {Class: RetireDomainNotRepositoryScoped, Reason: "search-vector build rows only (searchvector runner); no graph writes"},
	reducercontract.DomainSecretsIAMGraphProjection:                {Class: RetireDomainNotRepositoryScoped, Reason: "uid-only SecretsIAM* node identity with cross-scope matched endpoints, never fabricated (secretsiam/secrets_iam_graph_projection.go); no repo key"},
	reducercontract.DomainSecretsIAMTrustChain:                     {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres trust-chain state rows only; graph projection (if wired) is under secrets_iam_graph_projection"},
	reducercontract.DomainSecurityAlertReconciliation:              {Class: RetireDomainRetractByRepo, Reason: "alert-correlation decision rows are Postgres; the #12258 SecurityAlert nodes carry the owning repository_id and the G5w repo-anchored cascade DETACH DELETEs them with their FLAGS_REPOSITORY and REFERENCES_ADVISORY edges (storage/cypher/retirement_retract.go BuildRetirementWorkloadRetractStatements, security_alert_repository_id index)"},
	reducercontract.DomainSecurityGroupCidrMaterialization:         {Class: RetireDomainNotRepositoryScoped, Reason: "security-group endpoint nodes keyed by cloud identity; cross-scope, no repo key"},
	reducercontract.DomainSecurityGroupReachabilityMaterialization: {Class: RetireDomainNotRepositoryScoped, Reason: "edges between cloud-keyed security-group rule nodes (SecurityGroupReachabilityWriter); cross-scope, no repo key"},
	reducercontract.DomainSecurityGroupRuleMaterialization:         {Class: RetireDomainNotRepositoryScoped, Reason: "security-group rule nodes keyed by cloud identity; cross-scope, no repo key"},
	reducercontract.DomainServiceCatalogCorrelation:                {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres correlation rows only (PostgresServiceCatalogCorrelationWriter); no graph writes"},
	reducercontract.DomainSSMHostInventoryMaterialization:          {Class: RetireDomainNotRepositoryScoped, Reason: "host-keyed SSMHostApplication/SSMHostPlatform nodes and REPORTED_WITH edges (MERGE on uid, host-tuple/uid-listed DETACH retracts in ssm/host_writer.go); account/region/instance scope, no repo key"},
	reducercontract.DomainSupplyChainImpact:                        {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres impact findings and winner rows only (PostgresSupplyChainImpactWriter); no graph writes"},
	reducercontract.DomainWorkloadIdentity:                         {Class: RetireDomainNotRepositoryScoped, Reason: "Postgres workload-identity facts only (PostgresWorkloadIdentityWriter); graph nodes are written under workload_materialization"},
}

// RetirementDomainPlanFor returns the 2c classification for one domain, or
// false when the domain is not classified (a bug the completeness test
// turns into a build-time failure, never a silent skip at runtime).
func RetirementDomainPlanFor(domain reducercontract.Domain) (RetireDomainPlan, bool) {
	plan, ok := retirementDomainPlans[domain]
	return plan, ok
}

// RetirementLeaseClass names why a partition-lease domain appears in the
// 2b' wait: either its writer holds the lease while writing repo-keyed
// graph edges, or it holds a lease for maintenance that never writes this
// repository's edges.
type RetirementLeaseClass string

const (
	// RetirementLeaseRepoGraphWriter marks a domain whose writer holds a
	// shared_projection_partition_leases row from before it reads intents
	// until after its last graph write (concurrency contract I1). A live
	// pre-barrier lease in one of these domains holds 2b'.
	RetirementLeaseRepoGraphWriter RetirementLeaseClass = "repo_graph_writer"
	// RetirementLeaseMaintenance marks a lease that never writes this
	// repository's edges (orphan sweep, evidence summary, value-flow
	// cleanup, winners rebuild). 2b' skips these domains so a maintenance
	// lease that never touches the repository cannot hold the barrier.
	RetirementLeaseMaintenance RetirementLeaseClass = "maintenance_lease"
)

// RetirementLeaseDomain is one classified partition-lease domain.
type RetirementLeaseDomain struct {
	// Class is the wait behavior.
	Class RetirementLeaseClass
	// Reason cites the claim site (and, for maintenance, why it cannot
	// write this repository's edges).
	Reason string
}

// retirementLeaseDomains classifies every projection_domain value a
// ClaimPartitionLease caller can pass. The shared worker's domain travels
// in cfg.Domain, so the worker range is derived from worker.Domains()
// instead of listed here; the test pins that every one of those is a
// repo_graph_writer below. A new lease writer fails
// TestRetirementLeaseDomainsMatchLeaseWriters until someone classifies it.
var retirementLeaseDomains = map[string]RetirementLeaseDomain{
	// Dedicated repo-keyed graph writers with their own lease claim.
	string(reducercontract.DomainCodeCalls):      {Class: RetirementLeaseRepoGraphWriter, Reason: "code-call projection runner claim and heartbeat (code/call/projection/runner.go, lease.go)"},
	string(reducercontract.DomainRepoDependency): {Class: RetirementLeaseRepoGraphWriter, Reason: "repo-dependency projection runner claim and heartbeat (repo_dependency_projection_runner.go, repo_dependency_projection_telemetry.go)"},
	// Maintenance leases: named so 2b' can skip them.
	"graph_orphan_sweep":                {Class: RetirementLeaseMaintenance, Reason: "orphan sweep maintenance runner (maintenance/orphan/runner.go); sweeps disconnected nodes, never writes repo edges"},
	"collector_evidence_summary":        {Class: RetirementLeaseMaintenance, Reason: "collector evidence summary maintainer (maintenance/evidence/maintainer.go); reaps summary rows, never writes repo edges"},
	"code_value_flow_stale_cleanup":     {Class: RetirementLeaseMaintenance, Reason: "value-flow stale cleanup runner (code/value/cleanup/runner.go); deletes stale rows, never writes repo edges"},
	"supply_chain_impact_winners":       {Class: RetirementLeaseMaintenance, Reason: "supply-chain winners maintainer (supplychain/core/winners_maintainer.go); reconciles winner rows, never writes repo edges"},
	"supply_chain_impact_winners_audit": {Class: RetirementLeaseMaintenance, Reason: "supply-chain winners keyed-resweep audit (supplychain/core/winners_keyed_maintainer.go); re-queues drifted winner keys on a bounded cadence, never writes repo edges (#9805)"},
	"advisory_catalog_rollup":           {Class: RetirementLeaseMaintenance, Reason: "advisory catalog rollup maintainer (advisory/rollup/maintainer.go); reconciles Postgres advisory_catalog_rollup rows from vulnerability intelligence facts, never writes repo edges (#11492)"},
	"generation_retention":              {Class: RetirementLeaseMaintenance, Reason: "generation retention maintenance runner (maintenance/retention/lease.go); prunes superseded Postgres generations, never writes repo edges (#10792)"},
	"relationship_maintenance_backstop": {Class: RetirementLeaseMaintenance, Reason: "stateless sharded relationship maintenance backstop (maintenance/backstop/runner.go); writes backward evidence and reopens stale correlation items safely under rebuilds (#11942 Stage 2B)"},
}

// RetirementLeaseDomainFor returns the 2b' classification for one
// projection_domain lease value, or false when it is not classified.
func RetirementLeaseDomainFor(domain string) (RetirementLeaseDomain, bool) {
	entry, ok := retirementLeaseDomains[domain]
	return entry, ok
}

// RetirementSharedWorkerLeaseDomains returns the lease domains the shared
// projection worker can hold: exactly the domains its partition worker
// drains (intents/shared/worker/runner.go Domains). Every one is a
// repo_graph_writer: the worker claims the lease before it reads intents
// and holds it through the edge write and MarkIntentsCompleted
// (worker/process.go claim, write, mark, release; concurrency contract
// I1), so a live pre-barrier lease in any of them holds 2b'.
func RetirementSharedWorkerLeaseDomains() []string {
	return sharedworker.Domains()
}

// RetirementBarrierLeaseDomains returns the sorted, deduplicated 2b' wait
// set (#10822 S2): every shared-worker lease domain plus every classified
// repo_graph_writer domain. Maintenance leases are excluded, so a lease
// that never writes this repository's edges cannot hold the barrier.
func RetirementBarrierLeaseDomains() []string {
	seen := map[string]struct{}{}
	domains := make([]string, 0, len(retirementLeaseDomains))
	add := func(domain string) {
		if _, ok := seen[domain]; ok {
			return
		}
		seen[domain] = struct{}{}
		domains = append(domains, domain)
	}
	for _, domain := range RetirementSharedWorkerLeaseDomains() {
		add(domain)
	}
	for domain, entry := range retirementLeaseDomains {
		if entry.Class == RetirementLeaseRepoGraphWriter {
			add(domain)
		}
	}
	slices.Sort(domains)
	return domains
}

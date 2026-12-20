// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

// graphSchemaNeo4jPreInfraEvidenceSourceIndexFingerprint and its NornicDB peer
// are the digests immediately before the #6793 tf_module_evidence_source and
// tf_output_evidence_source indexes were added (the #6541 directory_repo_id
// index tip). The bump is additive and lists them as compatible: the indexes
// back the infra resource aggregate's graph read of the Terraform state
// projector's TerraformModule / TerraformOutput nodes, and change no MERGE or
// MATCH identity, so a writer on the previous schema writes exactly the same
// graph. It merely leaves that read a label scan instead of a seek.
const (
	graphSchemaNeo4jPreInfraEvidenceSourceIndexFingerprint    = "5483f897a164b79bae02246b237351a3924481b86a3bb35ddaee5b0d673cc5f0"
	graphSchemaNornicDBPreInfraEvidenceSourceIndexFingerprint = "5ca5fcafda58ff9bc825e5bbf4196834282cff318919fabdd18eb625ebeaea0d"
)

// graphSchemaNeo4jPreUnconstrainedUIDIndexFingerprint is the Neo4j digest
// immediately before the #7057 rationale_uid and documentation_section_uid
// indexes were added (the #6793 tip above). The bump is additive and lists it
// as compatible: the indexes change no MERGE or MATCH identity, so a writer on
// the previous schema writes exactly the same graph; they let the Neo4j
// entity-id anchor seek those uids. The indexes are Neo4j-only
// (neo4jUIDLookupIndexes), so the NornicDB fingerprint does not move and needs
// no predecessor.
const graphSchemaNeo4jPreUnconstrainedUIDIndexFingerprint = "9041fb74aae9f09afe78b4dacbd7b4b64a619e172ac0a107ec45dcea8f566717"

// graphSchemaNeo4jPreRetiredNarrowConstraintsFingerprint is the Neo4j digest
// immediately before #7095 retired the uniqueness constraints narrower than the
// canonical uid identity (the #7057 tip above). The bump lists it as
// compatible: it drops constraints and adds three non-unique path indexes, and
// changes no MERGE or MATCH identity, so a writer on the previous schema writes
// exactly the same graph against the new one -- and no longer dead-letters a
// moved block. The Neo4j change is Neo4j-only (neo4jRetiredUniqueConstraints);
// NornicDB's own retirement (#7097) has its predecessor below.
const graphSchemaNeo4jPreRetiredNarrowConstraintsFingerprint = "dc9d1cfb57e5cc89f89f6af0cdd8b39842241badf6856742c4b290dbeb986b74"

// graphSchemaNornicDBPreRetiredNarrowConstraintsFingerprint is the NornicDB
// digest immediately before #7097 retired the single-property uniqueness
// constraints narrower than the canonical uid identity (kustomize_unique,
// helm_values_unique, tg_config_unique; the NornicDB tip after #6793). The bump
// lists it as compatible: it only drops constraints and adds no statement that
// changes a MERGE or MATCH identity, so a writer on the previous schema writes
// exactly the same graph against the new one -- and no longer retries a moved
// block on a UNIQUE violation. It adds no path index, because the retract's
// path IN $file_paths filter, combined with the repo, evidence-source and
// generation predicates, does not seek one on NornicDB.
const graphSchemaNornicDBPreRetiredNarrowConstraintsFingerprint = "f957752df4f6114440959c6a48162d7a192e98c724918abfde897b8fd67ecef4"

// graphSchemaNeo4jPreFulltextModernFormFingerprint is the Neo4j digest
// immediately before #7675 made the Neo4j dialect execute the modern CREATE
// FULLTEXT INDEX form instead of the db.index.fulltext.createNodeIndex
// procedure Neo4j removed in 5.0 (the #7095 retirement tip). The bump is
// additive and lists it as compatible: the two indexes keep their names,
// labels, and properties, so a writer on the previous schema writes exactly
// the same graph and readers query the same index names; the change only
// stops attempting a procedure call the pinned backend always rejects.
// NornicDB still executes the procedure form, so its fingerprint does not
// move and needs no predecessor.
const graphSchemaNeo4jPreFulltextModernFormFingerprint = "675dafc901ff633999440f0e02cbefa7c3ff80231832f5a67330aafe565f8d54"

// graphSchemaNeo4jPreInfraSearchKeyIndexesFingerprint is the Neo4j digest
// immediately before #7245 added the infra_search_key_ft FULLTEXT index over
// infra_search_key and infra_search_ovf (the #7675 tip above). The bump is
// additive and lists it as compatible: the index changes no MERGE or MATCH
// identity, and in this release nothing reads the key, so a writer on the
// previous schema writes a graph every reader still answers correctly. Such a
// writer does not maintain the key, so the read cutover (#7245 PR-2) must not
// rely on keys written while it ran: it re-runs the key backfill, which
// rewrites any key that disagrees with the node's current fields, before it
// trusts them. NornicDB gets no such index, so its fingerprint does not move.
// A writer on the previous schema never writes the key, so it can never write
// a key past the index term limit either.
const graphSchemaNeo4jPreInfraSearchKeyIndexesFingerprint = "ac31ec4947f1586093c5518a8b2edb31ddc0e2e462e2091e551af776aeee9c3e"

// graphSchemaNeo4jPreModuleImportKeyFingerprint and its NornicDB peer are the
// digests immediately before #8168 moved the canonical Module identity from
// (name, lang) to import_key and added the module_import_key constraint (the
// #7245 infra_search_key_ft tip). The bump is a write-identity cutover, so the
// current fingerprint lists neither of them, nor anything they admitted: a
// writer on that schema MERGEs Module on (name, lang) and never sets
// import_key, so after the bootstrap migration keys every canonical node it
// would create a second node beside each one. Their own compatibility entries
// below are kept, keyed by these values, as the record of what they admitted.
//
// The #5385 T4 endpoint_repo_id index needs no predecessor entry of its own:
// it is additive on top of the cutover schema, and the digests it would have
// named already exist under their proper names (the Neo4j #7245 tip as
// graphSchemaNeo4jPreInfraSearchKeyIndexesFingerprint, the NornicDB #7097 tip
// as graphSchemaNornicDBPreModuleImportKeyFingerprint).
const (
	graphSchemaNeo4jPreModuleImportKeyFingerprint    = "3e957407c08d6cf2d6cc28c47ab4272b60044d87de7abd47860f2ffc2fb039b9"
	graphSchemaNornicDBPreModuleImportKeyFingerprint = "8dfe89b1768205432074d1bf45730f897f11515391a80968178d4956b8103944"
)

// graphSchemaCompatibleFingerprints lists additive predecessor schema
// fingerprints that older graph writers may safely use after bootstrap records
// the current marker. The key is the schema fingerprint that was applied; the
// value lists predecessor fingerprints whose writers stay compatible with it.
// Destructive schema changes, schema changes coupled to new reducer domains,
// and write-identity cutovers must not list predecessors.
//
// The current fingerprint lists only the additive index bumps made since the
// #6102 Module (name, lang) cutover; the chain stops at that cutover, because
// it changed what a writer MERGEs on and a writer on any earlier release
// resolves an import-edge target by module name alone. The pre-cutover entry
// below is retained, keyed by that schema's own fingerprint rather than the
// current one, so it can never be reached by the current lookup. It records
// what that schema admitted, and the fence tests drive the real admission
// decision with it.
// The pre-SSMHost fingerprints are the previous current schema. The new uid
// constraints are additive: old writers emit no SSM host observation nodes,
// so they can write safely against the expanded schema.

// graphSchemaNeo4jPreWorkloadInstanceEvidenceSourceIndexFingerprint and its
// NornicDB peer are the digests immediately before #12221 added the
// workload_instance_evidence_source index (the #10411 Neo4j / #11535 NornicDB
// tips). The bump is additive and index-only: it changes no MERGE or MATCH
// identity, so a writer on the previous schema writes the identical graph,
// leaving only FindRetractCandidateInstanceIDs without the secondary seek until
// schema bootstrap catches up.
// graphSchemaNeo4jPreCloudResourceNameIndexFingerprint and its NornicDB peer
// are the digests immediately before #12315 added the cloud_resource_name
// index (#12224 DNSRecord tips). The bump is additive and index-only: it changes no
// MERGE or MATCH identity, so a writer on the previous schema writes the
// identical graph, leaving only resolve_entity CloudResource name lookups
// without the secondary seek until schema bootstrap catches up.
//
// graphSchemaNeo4jPreCloudAndDNSLookupIndexesFingerprint and its NornicDB peer
// are the digests immediately before #12222 added cloud_resource_owning_repo_id
// and the DNSRecord lookup secondary indexes (the #12305 IAMWildcardScope tips).
// The bump is additive and index-only: it changes no MERGE or MATCH identity,
// so a writer on the previous schema writes the identical graph until schema
// bootstrap catches up.
const (
	graphSchemaNeo4jPreCloudAndDNSLookupIndexesFingerprint               = "62abfa0d5e0cf901267c0a9a6d22ff7edb48547052f8457cabd9e4944d5a7f76"
	graphSchemaNornicDBPreCloudAndDNSLookupIndexesFingerprint            = "ce60a5c740afcd5a1872cd9f0fdb34e5e54d70af96516724b2e19c07e2b424c1"
	graphSchemaNeo4jPreCloudResourceNameIndexFingerprint                 = "931407794c319fc7aabf9b3cf928d8fbf529986daf3c67b9b0c1fbc69c42ebb6"
	graphSchemaNornicDBPreCloudResourceNameIndexFingerprint              = "4070d25853a16e57999e8d7f11695b9ac824dffa482f5036f9ac69a4c7fab13c"
	graphSchemaNeo4jPreWorkloadInstanceEvidenceSourceIndexFingerprint    = "dbdb3f94defd391d7a4f313c3e43d30305a4a72de89c6e9434cc13391da14237"
	graphSchemaNornicDBPreWorkloadInstanceEvidenceSourceIndexFingerprint = "7bcdb6018406641e7b423acf483d6750a8df00839ed56da5b9cf2d5758dc06bc"

	// #12224: immediate pre-DNSRecord tips (with the #12221
	// workload_instance_evidence_source index). Adding DNSRecord uid
	// constraint and dns_record_scope_id index is additive: older writers emit
	// no DNSRecord nodes.
	graphSchemaNeo4jPreDNSRecordFingerprint    = "e7bae1d1b9faef92c51af7002c6826703e3637c46fdbae92d6d485830f15afdd"
	graphSchemaNornicDBPreDNSRecordFingerprint = "c598cac5a35ac3aefcb2b0bdf179fc57f2fd24a530497191052f2e973e85b178"

	// #12305: immediate pre-IAMWildcardScope tips (with the #12224 DNSRecord
	// schema). Adding IAMWildcardScope uid constraint and
	// iam_wildcard_scope_scope_id index is additive on top of #12315: older
	// writers emit no IAMWildcardScope nodes.
	graphSchemaNeo4jPreIAMWildcardScopeFingerprint    = "7495134d8dd7e89aac883b7098342fa81a95d83e644ea19a30f4887a88bede07"
	graphSchemaNornicDBPreIAMWildcardScopeFingerprint = "0750fd4de57dc0f98ff1b7050681590ac16740958faff1026ba6c8db3c4c5e31"

	// #12306: immediate pre-ToxicCombinationFinding tips (with the #12222
	// cloud_resource_owning_repo_id and DNSRecord lookup indexes). Adding
	// ToxicCombinationFinding uid constraint and lookup/retract indexes plus
	// SSMHost* instance_id indexes is additive: older writers emit no
	// ToxicCombinationFinding nodes.
	graphSchemaNeo4jPreToxicCombinationFingerprint    = "a48e30e9e8669ca5dcaff26c7dd46f4ce46f53e274ca971e96c06606b5756a5d"
	graphSchemaNornicDBPreToxicCombinationFingerprint = "cd773a57ef1163b8a9aedcb140c5b919a433f1669ca8ccf9366939143e2201c0"

	// #12405: immediate pre-CloudSecurityFinding tips (with #12306
	// ToxicCombinationFinding + SSMHost instance_id indexes). Adding
	// CloudSecurityFinding uid constraint and lookup/retract indexes is additive:
	// older writers emit no CloudSecurityFinding nodes.
	graphSchemaNeo4jPreCloudSecurityFindingFingerprint    = "fc2ca837eb336b5d821fd6f99f20816ad6143282faf9d3e6ac62398ed7084b65"
	graphSchemaNornicDBPreCloudSecurityFindingFingerprint = "0fba85594e3ac468a1a92e26137471b5bc17a5d6a96fb03c9917fa6c79a4e42b"

	// #12231: immediate pre-KubernetesTopology tips (the #12405 tip). Adding
	// the eight live Kubernetes topology uid constraints and cluster_id
	// indexes is additive: older writers emit none of those labels and no
	// existing MERGE or MATCH identity changes.
	graphSchemaNeo4jPreKubernetesTopologyFingerprint    = "2e10cf50ad81d966335ad6ceb5f3934059554d7a8766a6d45b32754873733d71"
	graphSchemaNornicDBPreKubernetesTopologyFingerprint = "ae27229a2d57e1bb96738033138ee475b1df77d5b9c66f046fb7ee0bf3b199d3"

	// #12417: immediate pre-finding_type/cve_id index tips (#12231 tip).
	// Adding CloudSecurityFinding finding_type and cve_id secondary indexes is
	// additive and index-only: it changes no MERGE or MATCH identity.
	graphSchemaNeo4jPreCloudSecurityFindingTypeIndexFingerprint    = "1655f8686a6021e885209f86427b01a11bb47ef0237898bd6b537337ed9b6d19"
	graphSchemaNornicDBPreCloudSecurityFindingTypeIndexFingerprint = "121a8c73d9f15328d6661b24af2cbd687a8a5e996539fa27556b54c90d33f1f3"

	// #12236: immediate pre-observability/PagerDuty topology tips (#12417
	// tip). Adding the nine topology uid constraints is additive: older
	// writers emit none of those labels and no existing MERGE or MATCH
	// identity changes.
	graphSchemaNeo4jPreObservabilityTopologyFingerprint    = "a86306fde0297badb1c77e941a31d03c995533859e936d44fade301f878481b3"
	graphSchemaNornicDBPreObservabilityTopologyFingerprint = "b34364d56790ee84befacd26af7a99f51cf0899d00ce5a7e6af394d0e96330fa"

	// #12236 review follow-up: immediate pre-bridge-index tips (the #12236
	// topology-constraint tip). Adding the repository_remote_url,
	// pagerduty_service_provider_id, and alert_rule_name secondary indexes
	// is additive and index-only: it changes no MERGE or MATCH identity.
	graphSchemaNeo4jPreObservabilityBridgeIndexesFingerprint    = "24c35a9f8bb73c6820d739b71269ef79de13d4ef5f46d62da00d7989095d0bde"
	graphSchemaNornicDBPreObservabilityBridgeIndexesFingerprint = "fcd8d52143fe223bf3a7da7ebfa5cf666b59993f93f9964e94962ff9b4850ab1"

	// #12462: immediate pre-container_image_repository_id / cf_resource_name
	// index tips (the #12236 bridge-index tip). Adding both indexes is
	// additive and index-only: it changes no MERGE or MATCH identity.
	graphSchemaNeo4jPreContainerImageRepositoryIDIndexFingerprint    = "da9f8ffa73392feb38bd95448dcf4981433aa49f2c7b5eb77ca35bd153dde8ac"
	graphSchemaNornicDBPreContainerImageRepositoryIDIndexFingerprint = "4d5079d095cb804baf7d58cb85328b6171a9c1479ceedd8890d89890ac6de813"

	// #12455: immediate pre-ResourceVulnerabilityPosture/TrustedAdvisorCheck
	// tips (the #12462 container_image_repository_id index tip). Adding the two
	// uid constraints and six secondary lookup/retract indexes is additive:
	// older writers emit neither label and no existing MERGE or MATCH identity changes.
	graphSchemaNeo4jPreCloudPostureBridgesFingerprint    = "ca5b2e2a64138e1fd037eb3a0f332d3b7ec9587d6382a008e548fb2e687dd007"
	graphSchemaNornicDBPreCloudPostureBridgesFingerprint = "77bfd2e09f085576855219fbc547e0f6b11ed423669b802ffcbab3dba4fa66c8"

	// #12550: immediate pre-cloud_resource_running_image_digest index tips (the
	// #12455 tip). Adding the CloudResource.running_image_digest secondary index
	// is additive and index-only: it changes no MERGE or MATCH identity.
	graphSchemaNeo4jPreCloudResourceRunningImageDigestIndexFingerprint    = "b0a63f30081a7a97b85fcbc509c789700e0e39ba1776b210f1fd335f9449c84a"
	graphSchemaNornicDBPreCloudResourceRunningImageDigestIndexFingerprint = "25110cf62da258d4c66966fec283ed0339746f71441f954ee5f9080886feea64"

	// #12258: immediate pre-supply-chain-graph tips (the #12550 tip). Adding
	// the SBOMDocument, Attestation, CIRun, CIDeployment, and SecurityAlert id
	// constraints, plus the CIRun, CIDeployment, and SecurityAlert
	// repository_id retirement indexes, is additive: older writers emit none
	// of those labels and no existing MERGE or MATCH identity changes.
	graphSchemaNeo4jPreSupplyChainGraphFingerprint    = "2508a6b44ac9cfcfc0f6efa77edf8f5bf966ec15d798b0c78b9799072eef6865"
	graphSchemaNornicDBPreSupplyChainGraphFingerprint = "967397d15ffe2acad2b8f6cc476d13025a06c66c7fbf8837683be6f906070d9c"

	// #12263: immediate pre-work-item/documentation-graph tips (the #12258
	// tip). The WorkItem, DocumentationDocument, and DocumentationSection uid
	// constraints, the work item, document, AlertRule runbook_url, and
	// Repository normalized_remote_url indexes, and the Neo4j drop of the
	// documentation_section_uid RANGE index the new constraint replaces are
	// additive: an older writer emits no WorkItem or DocumentationDocument
	// nodes and already MERGEs DocumentationSection on uid, so no existing
	// MERGE or MATCH identity changes. An older projector leaves
	// normalized_remote_url unset. On Neo4j, bootstrap-data-plane backfills
	// Repository.normalized_remote_url after the graph DDL and before the
	// schema marker. Run it to completion before rolling reducers. A reducer
	// that runs a complete observability generation before the backfill
	// deletes AlertRule to Repository DOCUMENTED_IN edges; they return on the
	// first observability generation after the backfill. A Repository written
	// by a pre-#12263 projector during rollout has no normalized_remote_url
	// until a #12263 projector projects it or bootstrap-data-plane runs again
	// with ESHU_GRAPH_SCHEMA_FORCE_REAPPLY=true (a run that finds the current
	// marker skips the graph phase, the backfill included).
	graphSchemaNeo4jPreWorkItemDocumentationGraphFingerprint    = "8b27a615de6e6b7d516bfa9cdb6fccf4140f9ef547a247b1245b55750b152050"
	graphSchemaNornicDBPreWorkItemDocumentationGraphFingerprint = "eb9fae8f8d7d0da905b780d24541629047fd864fc82f9f4a03307319a49d6090"

	// #12855: immediate pre-CloudSecurityFinding time/actor/sample index tips
	// (the #12263 tip). Adding the seven secondary range indexes on
	// CloudSecurityFinding (last_seen_at, first_seen_at, actor_remote_ip,
	// actor_principal_arn, actor_access_key_id, actor_role_session_name,
	// is_sample) is additive and index-only: no existing MERGE or MATCH
	// identity changes.
	graphSchemaNeo4jPreCloudSecurityFindingActorSampleIndexesFingerprint    = "1511b6ce7ea2f9de3b2d34e2ea63fad71cbfe152512c853ba9a405d38741bc0a"
	graphSchemaNornicDBPreCloudSecurityFindingActorSampleIndexesFingerprint = "4cb3a85548be9ade594476f72e8a5157aebfcb204298770488eea7a0bbd72bdc"

	// #12857: immediate pre-incident-finding-indexes tips (the #12855 tip).
	// Adding CloudSecurityFinding finding_arn and finding_id secondary indexes
	// is additive and index-only: it changes no MERGE or MATCH identity.
	graphSchemaNeo4jPreIncidentFindingIndexesFingerprint    = "ecb1d6127e44eaf8df08d34ea0675a09c7ebdfa1322e0d41188bf958719e54fb"
	graphSchemaNornicDBPreIncidentFindingIndexesFingerprint = "af186bb3c875d4c51307e1fcc2f97ee17aad83266d019fc459497bf721279551"

	// #12770: immediate pre-standalone-scope-retirement-indexes tips (the #12857 tip).
	// Adding secondary scope_id indexes on Package, PackageVersion,
	// PackageDependency, PackageArtifact, RegistryEvent, ContainerImage,
	// ContainerImageIndex, ContainerImageDescriptor, ContainerImageTagObservation,
	// OciRegistryRepository, OciImageReferrer, SBOMDocument, Attestation, and
	// SecurityAlert is additive and index-only.
	graphSchemaNeo4jPreScopeRetirementIndexesFingerprint    = "51c910f12aaa0efcd38e58bcbac9e3908d28032ce4ca380593dcd909d0e3b40f"
	graphSchemaNornicDBPreScopeRetirementIndexesFingerprint = "fc1f79240e5a5adafa4d3060851c97d3d8c41f16df6222f0a7eac8d56beaa22b"
)

var graphSchemaCompatibleFingerprints = map[SchemaBackend]map[string][]string{
	SchemaBackendNeo4j: {
		// #12770: additive standalone scope retirement scope_id indexes on top of #12857.
		graphSchemaNeo4jFingerprint:                          {graphSchemaNeo4jPreScopeRetirementIndexesFingerprint},
		graphSchemaNeo4jPreScopeRetirementIndexesFingerprint: {graphSchemaNeo4jPreIncidentFindingIndexesFingerprint},
		// #12857: additive CloudSecurityFinding finding_arn and finding_id indexes on top of #12855.
		graphSchemaNeo4jPreIncidentFindingIndexesFingerprint: {graphSchemaNeo4jPreCloudSecurityFindingActorSampleIndexesFingerprint},
		// #12855: additive CloudSecurityFinding time/actor/sample secondary indexes on top of #12263.
		graphSchemaNeo4jPreCloudSecurityFindingActorSampleIndexesFingerprint: {graphSchemaNeo4jPreWorkItemDocumentationGraphFingerprint},
		// #12263: additive work item and documentation graph constraints and indexes on top of #12258.
		graphSchemaNeo4jPreWorkItemDocumentationGraphFingerprint: {graphSchemaNeo4jPreSupplyChainGraphFingerprint},
		// #12258: additive supply-chain graph id constraints and repository_id indexes on top of #12550.
		graphSchemaNeo4jPreSupplyChainGraphFingerprint: {graphSchemaNeo4jPreCloudResourceRunningImageDigestIndexFingerprint},
		// #12550: additive cloud_resource_running_image_digest secondary index on top of #12455.
		graphSchemaNeo4jPreCloudResourceRunningImageDigestIndexFingerprint: {graphSchemaNeo4jPreCloudPostureBridgesFingerprint},
		// #12455: additive ResourceVulnerabilityPosture and TrustedAdvisorCheck
		// uid constraints and lookup/retract indexes on top of #12462.
		graphSchemaNeo4jPreCloudPostureBridgesFingerprint:                 {graphSchemaNeo4jPreContainerImageRepositoryIDIndexFingerprint},
		graphSchemaNeo4jPreContainerImageRepositoryIDIndexFingerprint:     {graphSchemaNeo4jPreObservabilityBridgeIndexesFingerprint},
		graphSchemaNeo4jPreObservabilityBridgeIndexesFingerprint:          {graphSchemaNeo4jPreObservabilityTopologyFingerprint},
		graphSchemaNeo4jPreObservabilityTopologyFingerprint:               {graphSchemaNeo4jPreCloudSecurityFindingTypeIndexFingerprint},
		graphSchemaNeo4jPreCloudSecurityFindingTypeIndexFingerprint:       {graphSchemaNeo4jPreKubernetesTopologyFingerprint},
		graphSchemaNeo4jPreKubernetesTopologyFingerprint:                  {graphSchemaNeo4jPreCloudSecurityFindingFingerprint},
		graphSchemaNeo4jPreCloudSecurityFindingFingerprint:                {graphSchemaNeo4jPreToxicCombinationFingerprint},
		graphSchemaNeo4jPreToxicCombinationFingerprint:                    {graphSchemaNeo4jPreCloudAndDNSLookupIndexesFingerprint},
		graphSchemaNeo4jPreCloudAndDNSLookupIndexesFingerprint:            {graphSchemaNeo4jPreIAMWildcardScopeFingerprint},
		graphSchemaNeo4jPreIAMWildcardScopeFingerprint:                    {graphSchemaNeo4jPreCloudResourceNameIndexFingerprint},
		graphSchemaNeo4jPreCloudResourceNameIndexFingerprint:              {graphSchemaNeo4jPreDNSRecordFingerprint},
		graphSchemaNeo4jPreDNSRecordFingerprint:                           {graphSchemaNeo4jPreWorkloadInstanceEvidenceSourceIndexFingerprint},
		graphSchemaNeo4jPreWorkloadInstanceEvidenceSourceIndexFingerprint: {graphSchemaNeo4jPreAdvisoryGroupFingerprint},
		graphSchemaNeo4jPreAdvisoryGroupFingerprint:                       {graphSchemaNeo4jPreSSMHostFingerprint},
		graphSchemaNeo4jPreModuleImportKeyFingerprint: {
			graphSchemaNeo4jPreInfraSearchKeyIndexesFingerprint,
			graphSchemaNeo4jPreFulltextModernFormFingerprint,
			graphSchemaNeo4jPreRetiredNarrowConstraintsFingerprint,
			graphSchemaNeo4jPreUnconstrainedUIDIndexFingerprint,
			graphSchemaNeo4jPreInfraEvidenceSourceIndexFingerprint,
			graphSchemaNeo4jPreDirectoryRepoIDIndexFingerprint,
		},
		graphSchemaNeo4jPreModuleIdentityFingerprint: {
			graphSchemaNeo4jPreRegistryEventFingerprint,
			graphSchemaNeo4jPreArtifactFingerprint,
			graphSchemaNeo4jPreKubernetesNamespaceIndexesFingerprint,
			graphSchemaNeo4jPreKustomizeOverlayRepoIDIndexFingerprint,
			graphSchemaNeo4jPreTerraformStateResourceAddressIndexFingerprint,
			graphSchemaNeo4jPreTerraformStateResourceIndexesFingerprint,
			graphSchemaNeo4jPreTerraformStateResourceSplitFingerprint,
			graphSchemaNeo4jPreCodeownersOwnershipFingerprint,
			graphSchemaNeo4jPreFluxHelmEntitiesFingerprint,
			graphSchemaNeo4jPreFluxTypedEntitiesFingerprint,
			graphSchemaNeo4jPreSqlMigrationFingerprint,
			graphSchemaNeo4jPreShellExecRetractIndexesFingerprint,
			graphSchemaNeo4jPreInheritanceRetractIndexesFingerprint,
			graphSchemaNeo4jPreFunctionRetractIndexesFingerprint,
			graphSchemaNeo4jPreHelmTemplateValuesFingerprint,
			graphSchemaNeo4jPreGitlabFingerprint,
			graphSchemaNeo4jPreContentEntityGraphFingerprint,
		},
	},
	SchemaBackendNornicDB: {
		// #12770: additive standalone scope retirement scope_id indexes on top of #12857.
		graphSchemaNornicDBFingerprint:                          {graphSchemaNornicDBPreScopeRetirementIndexesFingerprint},
		graphSchemaNornicDBPreScopeRetirementIndexesFingerprint: {graphSchemaNornicDBPreIncidentFindingIndexesFingerprint},
		// #12857: additive CloudSecurityFinding finding_arn and finding_id indexes on top of #12855.
		graphSchemaNornicDBPreIncidentFindingIndexesFingerprint: {graphSchemaNornicDBPreCloudSecurityFindingActorSampleIndexesFingerprint},
		// #12855: additive CloudSecurityFinding time/actor/sample secondary indexes on top of #12263.
		graphSchemaNornicDBPreCloudSecurityFindingActorSampleIndexesFingerprint: {graphSchemaNornicDBPreWorkItemDocumentationGraphFingerprint},
		// #12258: additive supply-chain graph id constraints and repository_id indexes on top of #12550.
		graphSchemaNornicDBPreWorkItemDocumentationGraphFingerprint: {graphSchemaNornicDBPreSupplyChainGraphFingerprint},
		graphSchemaNornicDBPreSupplyChainGraphFingerprint:           {graphSchemaNornicDBPreCloudResourceRunningImageDigestIndexFingerprint},
		// #12550: additive cloud_resource_running_image_digest secondary index on top of #12455.
		graphSchemaNornicDBPreCloudResourceRunningImageDigestIndexFingerprint: {graphSchemaNornicDBPreCloudPostureBridgesFingerprint},
		// #12455: additive ResourceVulnerabilityPosture and TrustedAdvisorCheck
		// uid constraints and lookup/retract indexes on top of #12462.
		graphSchemaNornicDBPreCloudPostureBridgesFingerprint:                 {graphSchemaNornicDBPreContainerImageRepositoryIDIndexFingerprint},
		graphSchemaNornicDBPreContainerImageRepositoryIDIndexFingerprint:     {graphSchemaNornicDBPreObservabilityBridgeIndexesFingerprint},
		graphSchemaNornicDBPreObservabilityBridgeIndexesFingerprint:          {graphSchemaNornicDBPreObservabilityTopologyFingerprint},
		graphSchemaNornicDBPreObservabilityTopologyFingerprint:               {graphSchemaNornicDBPreCloudSecurityFindingTypeIndexFingerprint},
		graphSchemaNornicDBPreCloudSecurityFindingTypeIndexFingerprint:       {graphSchemaNornicDBPreKubernetesTopologyFingerprint},
		graphSchemaNornicDBPreKubernetesTopologyFingerprint:                  {graphSchemaNornicDBPreCloudSecurityFindingFingerprint},
		graphSchemaNornicDBPreCloudSecurityFindingFingerprint:                {graphSchemaNornicDBPreToxicCombinationFingerprint},
		graphSchemaNornicDBPreToxicCombinationFingerprint:                    {graphSchemaNornicDBPreCloudAndDNSLookupIndexesFingerprint},
		graphSchemaNornicDBPreCloudAndDNSLookupIndexesFingerprint:            {graphSchemaNornicDBPreIAMWildcardScopeFingerprint},
		graphSchemaNornicDBPreIAMWildcardScopeFingerprint:                    {graphSchemaNornicDBPreCloudResourceNameIndexFingerprint},
		graphSchemaNornicDBPreCloudResourceNameIndexFingerprint:              {graphSchemaNornicDBPreDNSRecordFingerprint},
		graphSchemaNornicDBPreDNSRecordFingerprint:                           {graphSchemaNornicDBPreWorkloadInstanceEvidenceSourceIndexFingerprint},
		graphSchemaNornicDBPreWorkloadInstanceEvidenceSourceIndexFingerprint: {graphSchemaNornicDBPre11535Fingerprint},
		graphSchemaNornicDBPre11535Fingerprint:                               {graphSchemaNornicDBPreAdvisoryGroupFingerprint},
		graphSchemaNornicDBPreAdvisoryGroupFingerprint:                       {graphSchemaNornicDBPreSSMHostFingerprint},
		graphSchemaNornicDBPreModuleImportKeyFingerprint: {
			graphSchemaNornicDBPreRetiredNarrowConstraintsFingerprint,
			graphSchemaNornicDBPreInfraEvidenceSourceIndexFingerprint,
			graphSchemaNornicDBPreDirectoryRepoIDIndexFingerprint,
		},
		graphSchemaNornicDBPreModuleIdentityFingerprint: {
			graphSchemaNornicDBPreRegistryEventFingerprint,
			graphSchemaNornicDBPreArtifactFingerprint,
			graphSchemaNornicDBPreKubernetesNamespaceIndexesFingerprint,
			graphSchemaNornicDBPreKustomizeOverlayRepoIDIndexFingerprint,
			graphSchemaNornicDBPreTerraformStateResourceAddressIndexFingerprint,
			graphSchemaNornicDBPreTerraformStateResourceIndexesFingerprint,
			graphSchemaNornicDBPreTerraformStateResourceSplitFingerprint,
			graphSchemaNornicDBPreCodeownersOwnershipFingerprint,
			graphSchemaNornicDBPreKubernetesWorkloadIDLookupFingerprint,
			graphSchemaNornicDBPreFluxHelmEntitiesFingerprint,
			graphSchemaNornicDBPreFluxTypedEntitiesFingerprint,
			graphSchemaNornicDBPreSqlMigrationFingerprint,
			graphSchemaNornicDBPreFunctionLegacyIDLookupFingerprint,
			graphSchemaNornicDBPreShellExecRetractIndexesFingerprint,
			graphSchemaNornicDBPreInheritanceRetractIndexesFingerprint,
			graphSchemaNornicDBPreFunctionRetractIndexesFingerprint,
			graphSchemaNornicDBPreHelmTemplateValuesFingerprint,
			graphSchemaNornicDBPreGitlabFingerprint,
			graphSchemaNornicDBPreContentEntityGraphFingerprint,
		},
	},
}

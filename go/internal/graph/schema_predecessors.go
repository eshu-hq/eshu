// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

// graphSchemaNeo4jPreInfraEvidenceSourceIndexFingerprint is the digest
// immediately before the #6793 tf_module_evidence_source and
// tf_output_evidence_source indexes were added (the #6541 directory_repo_id
// index tip).
const (
	graphSchemaNeo4jPreInfraEvidenceSourceIndexFingerprint = "5483f897a164b79bae02246b237351a3924481b86a3bb35ddaee5b0d673cc5f0"
)

// graphSchemaNeo4jPreUnconstrainedUIDIndexFingerprint is the Neo4j digest
// immediately before the #7057 rationale_uid and documentation_section_uid
// indexes were added (the #6793 tip above).
const graphSchemaNeo4jPreUnconstrainedUIDIndexFingerprint = "9041fb74aae9f09afe78b4dacbd7b4b64a619e172ac0a107ec45dcea8f566717"

// graphSchemaNeo4jPreRetiredNarrowConstraintsFingerprint is the Neo4j digest
// immediately before #7095 retired the uniqueness constraints narrower than the
// canonical uid identity (the #7057 tip above).
const graphSchemaNeo4jPreRetiredNarrowConstraintsFingerprint = "dc9d1cfb57e5cc89f89f6af0cdd8b39842241badf6856742c4b290dbeb986b74"

// graphSchemaNeo4jPreFulltextModernFormFingerprint is the Neo4j digest
// immediately before #7675 made the Neo4j dialect execute the modern CREATE
// FULLTEXT INDEX form (the #7095 retirement tip).
const graphSchemaNeo4jPreFulltextModernFormFingerprint = "675dafc901ff633999440f0e02cbefa7c3ff80231832f5a67330aafe565f8d54"

// graphSchemaNeo4jPreInfraSearchKeyIndexesFingerprint is the Neo4j digest
// immediately before #7245 added the infra_search_key_ft FULLTEXT index over
// infra_search_key and infra_search_ovf (the #7675 tip above).
const graphSchemaNeo4jPreInfraSearchKeyIndexesFingerprint = "ac31ec4947f1586093c5518a8b2edb31ddc0e2e462e2091e551af776aeee9c3e"

// graphSchemaNeo4jPreModuleImportKeyFingerprint is the digest immediately
// before #8168 moved the canonical Module identity from (name, lang) to
// import_key and added the module_import_key constraint (the #7245
// infra_search_key_ft tip). The bump is a write-identity cutover, so the
// current fingerprint does not list it or anything it admitted.
const (
	graphSchemaNeo4jPreModuleImportKeyFingerprint = "3e957407c08d6cf2d6cc28c47ab4272b60044d87de7abd47860f2ffc2fb039b9"
)

const (
	graphSchemaNeo4jPreCloudAndDNSLookupIndexesFingerprint            = "62abfa0d5e0cf901267c0a9a6d22ff7edb48547052f8457cabd9e4944d5a7f76"
	graphSchemaNeo4jPreCloudResourceNameIndexFingerprint              = "931407794c319fc7aabf9b3cf928d8fbf529986daf3c67b9b0c1fbc69c42ebb6"
	graphSchemaNeo4jPreWorkloadInstanceEvidenceSourceIndexFingerprint = "dbdb3f94defd391d7a4f313c3e43d30305a4a72de89c6e9434cc13391da14237"

	// #12224: immediate pre-DNSRecord tip (with the #12221
	// workload_instance_evidence_source index).
	graphSchemaNeo4jPreDNSRecordFingerprint = "e7bae1d1b9faef92c51af7002c6826703e3637c46fdbae92d6d485830f15afdd"

	// #12305: immediate pre-IAMWildcardScope tip (with the #12224 DNSRecord
	// schema).
	graphSchemaNeo4jPreIAMWildcardScopeFingerprint = "7495134d8dd7e89aac883b7098342fa81a95d83e644ea19a30f4887a88bede07"

	// #12306: immediate pre-ToxicCombinationFinding tip (with the #12222
	// cloud_resource_owning_repo_id and DNSRecord lookup indexes).
	graphSchemaNeo4jPreToxicCombinationFingerprint = "a48e30e9e8669ca5dcaff26c7dd46f4ce46f53e274ca971e96c06606b5756a5d"

	// #12405: immediate pre-CloudSecurityFinding tip (with #12306
	// ToxicCombinationFinding + SSMHost instance_id indexes).
	graphSchemaNeo4jPreCloudSecurityFindingFingerprint = "fc2ca837eb336b5d821fd6f99f20816ad6143282faf9d3e6ac62398ed7084b65"

	// #12231: immediate pre-KubernetesTopology tip (the #12405 tip).
	graphSchemaNeo4jPreKubernetesTopologyFingerprint = "2e10cf50ad81d966335ad6ceb5f3934059554d7a8766a6d45b32754873733d71"

	// #12417: immediate pre-finding_type/cve_id index tip (#12231 tip).
	graphSchemaNeo4jPreCloudSecurityFindingTypeIndexFingerprint = "1655f8686a6021e885209f86427b01a11bb47ef0237898bd6b537337ed9b6d19"

	// #12236: immediate pre-observability/PagerDuty topology tip (#12417 tip).
	graphSchemaNeo4jPreObservabilityTopologyFingerprint = "a86306fde0297badb1c77e941a31d03c995533859e936d44fade301f878481b3"

	// #12236 review follow-up: immediate pre-bridge-index tip.
	graphSchemaNeo4jPreObservabilityBridgeIndexesFingerprint = "24c35a9f8bb73c6820d739b71269ef79de13d4ef5f46d62da00d7989095d0bde"

	// #12462: immediate pre-container_image_repository_id / cf_resource_name
	// index tip.
	graphSchemaNeo4jPreContainerImageRepositoryIDIndexFingerprint = "da9f8ffa73392feb38bd95448dcf4981433aa49f2c7b5eb77ca35bd153dde8ac"

	// #12455: immediate pre-ResourceVulnerabilityPosture/TrustedAdvisorCheck
	// tip.
	graphSchemaNeo4jPreCloudPostureBridgesFingerprint = "ca5b2e2a64138e1fd037eb3a0f332d3b7ec9587d6382a008e548fb2e687dd007"

	// #12550: immediate pre-cloud_resource_running_image_digest index tip.
	graphSchemaNeo4jPreCloudResourceRunningImageDigestIndexFingerprint = "b0a63f30081a7a97b85fcbc509c789700e0e39ba1776b210f1fd335f9449c84a"

	// #12258: immediate pre-supply-chain-graph tip (the #12550 tip).
	graphSchemaNeo4jPreSupplyChainGraphFingerprint = "2508a6b44ac9cfcfc0f6efa77edf8f5bf966ec15d798b0c78b9799072eef6865"

	// #12263: immediate pre-work-item/documentation-graph tip (the #12258 tip).
	graphSchemaNeo4jPreWorkItemDocumentationGraphFingerprint = "8b27a615de6e6b7d516bfa9cdb6fccf4140f9ef547a247b1245b55750b152050"

	// #12855: immediate pre-CloudSecurityFinding time/actor/sample index tip
	// (the #12263 tip).
	graphSchemaNeo4jPreCloudSecurityFindingActorSampleIndexesFingerprint = "1511b6ce7ea2f9de3b2d34e2ea63fad71cbfe152512c853ba9a405d38741bc0a"

	// #12857: immediate pre-incident-finding-indexes tip (the #12855 tip).
	graphSchemaNeo4jPreIncidentFindingIndexesFingerprint = "ecb1d6127e44eaf8df08d34ea0675a09c7ebdfa1322e0d41188bf958719e54fb"

	// #12770: immediate pre-standalone-scope-retirement-indexes tip (the #12857 tip).
	graphSchemaNeo4jPreScopeRetirementIndexesFingerprint = "51c910f12aaa0efcd38e58bcbac9e3908d28032ce4ca380593dcd909d0e3b40f"

	// #13457: immediate pre-tf_module_repo_name-index tip (the #12770 tip).
	graphSchemaNeo4jPreTerraformModuleRepoNameIndexFingerprint = "1f5a65d4c9276ab09861e523da6fe3c23d0954288ea957c467e8c774f89cb009"

	// #13461: immediate pre-KubernetesCrossplaneResource tip (the #13457 tip).
	graphSchemaNeo4jPreCrossplaneResourceFingerprint = "b32676fb4bc282b5ca5ffd4c6517ab781c3a98f2e3350e06c8118ae892549850"

	// #13587: immediate pre-SECRETS_IAM_* relationship scope_id index tip (the #13461 tip).
	// #nosec G101 -- Neo4j schema SHA-256 fingerprint; const name contains "Secrets" for the SecretsIAM index set, not a credential
	graphSchemaNeo4jPreSecretsIAMRelScopeIndexesFingerprint = "3359b7c935de0ae77853a9c3fcd1dac5c34a9eb7fe482ea8480f81fc769a0781"
)

// graphSchemaCompatibleFingerprints lists additive predecessor schema
// fingerprints that older graph writers may safely use after bootstrap records
// the current marker. The key is the schema fingerprint that was applied; the
// value lists predecessor fingerprints whose writers stay compatible with it.
// Destructive schema changes, schema changes coupled to new reducer domains,
// and write-identity cutovers must not list predecessors.
var graphSchemaCompatibleFingerprints = map[SchemaBackend]map[string][]string{
	SchemaBackendNeo4j: {
		// #13587: additive SECRETS_IAM_* relationship scope_id indexes on top of #13461.
		graphSchemaNeo4jFingerprint: {
			graphSchemaNeo4jPreSecretsIAMRelScopeIndexesFingerprint,
			graphSchemaNeo4jPreCrossplaneResourceFingerprint,
		},
		// #13461: additive KubernetesCrossplaneResource uid constraint and cluster_id index on top of #13457.
		graphSchemaNeo4jPreSecretsIAMRelScopeIndexesFingerprint: {
			graphSchemaNeo4jPreCrossplaneResourceFingerprint,
			graphSchemaNeo4jPreTerraformModuleRepoNameIndexFingerprint,
		},
		// #13457: additive tf_module_repo_name composite index on top of #12770.
		graphSchemaNeo4jPreCrossplaneResourceFingerprint:           {graphSchemaNeo4jPreTerraformModuleRepoNameIndexFingerprint},
		graphSchemaNeo4jPreTerraformModuleRepoNameIndexFingerprint: {graphSchemaNeo4jPreScopeRetirementIndexesFingerprint},
		// #12770: additive standalone scope retirement scope_id indexes on top of #12857.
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
}

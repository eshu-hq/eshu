// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"

	pgownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
)

// GraphQueryRunner executes read-only graph queries for graph evidence lookup.
// Declared locally so this package never imports storage/cypher directly.
type GraphQueryRunner interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

// EdgeMetricKey identifies one (resource_type, match_basis) telemetry bucket
// for exact written and endpoint_missing accounting.
type EdgeMetricKey struct {
	ResourceType string
	MatchBasis   string
}

// DerivedOwnershipWriteResult reports exact written and endpoint_missing edge
// counts broken down by (resource_type, match_basis) alongside totals.
type DerivedOwnershipWriteResult struct {
	Admitted        int
	EndpointMissing int
	AdmittedByKey   map[EdgeMetricKey]int
	MissingByKey    map[EdgeMetricKey]int
}

// EdgeWriter persists and retracts DERIVED_OWNED_BY edges for CloudResource
// and OciRegistryRepository endpoints. Implemented by
// storage/cypher/cloud/ownership.EdgeWriter.
type EdgeWriter interface {
	WriteDerivedOwnershipEdges(
		ctx context.Context,
		rows []map[string]any,
		scopeID string,
		generationID string,
		evidenceSource string,
	) (DerivedOwnershipWriteResult, error)
	RetractDerivedOwnershipEdges(
		ctx context.Context,
		scopeIDs []string,
		generationID string,
		evidenceSource string,
	) (deleted int, err error)
}

// WorkflowImageLookup loads bounded active ci.workflow_image_evidence facts
// matching the scope's private ECR registry hosts and target ECR repository
// keys. Implemented by storage/postgres/cloud/ownership.WorkflowImageStore.
type WorkflowImageLookup interface {
	ListActiveWorkflowImageEvidence(
		ctx context.Context,
		registryHosts []string,
		ecrRepoKeys []string,
	) ([]pgownership.WorkflowImageRecord, bool, error)
}

// WorkflowDeployTargetLookup loads bounded active resolved Lambda
// deploy-target rows (`aws lambda update-function-code`) from
// ci.workflow_image_evidence for the scope's observed Lambda function names.
// Implemented by storage/postgres/cloud/ownership.WorkflowImageStore.
type WorkflowDeployTargetLookup interface {
	ListActiveWorkflowLambdaDeployTargets(
		ctx context.Context,
		functionNames []string,
	) ([]pgownership.WorkflowDeployTargetRecord, bool, error)
}

// GraphEvidenceRequest collects the bounded lookup keys extracted from one
// scope generation's ECR and Lambda resources.
type GraphEvidenceRequest struct {
	OCIRepoUIDs         []string
	LambdaUIDs          []string
	ResourceUIDs        []string
	ECRIaCMatchNames    []string
	LambdaIaCMatchNames []string
}

// IaCMatchKey namespaces IaC name declarations by canonical CloudResource
// resource_type so ECR and Lambda namespaces can never cross-contaminate.
type IaCMatchKey struct {
	ResourceType string
	MatchName    string
}

// LambdaImageBuiltFrom captures one exact
// (:CloudResource)-[:AWS_lambda_function_uses_image]->(:ContainerImage)-[:BUILT_FROM]->(:Repository)
// path observed in Neo4j.
type LambdaImageBuiltFrom struct {
	LambdaUID         string
	RepositoryID      string
	ImageDigest       string
	ImageUID          string
	ImageRepositoryID string
}

// IaCDeclaration captures one repository declaration referencing an ECR
// repository or Lambda function by exact resource type + name or state-match
// link.
type IaCDeclaration struct {
	ResourceUID  string // populated for state-matched links
	ResourceType string // canonical resource type (aws_ecr_repository / aws_lambda_function)
	MatchName    string // populated for exact typed resource/function name matches
	RepositoryID string
	MatchKey     string
	SourceKind   string
}

// GitOpsImageBridge captures one KubernetesGitOpsApplication deploying an image
// from an OCI repository UID while synced from a Repository via DEPLOYS_FROM.
type GitOpsImageBridge struct {
	OCIRepoUID   string
	AppUID       string
	RepositoryID string
}

// GitOpsRepoProfile aggregates the distinct GitOps applications and deployed
// image/app diversity for one Repository so shared control repos are detected
// and rejected fail-closed.
type GitOpsRepoProfile struct {
	RepositoryID     string
	AppUIDs          map[string]struct{}
	PrivateECRKeys   map[string]struct{}
	BuiltFromRepoIDs map[string]struct{}
	Truncated        bool
}

// IsSharedControlRepo reports whether this Repository is targeted by
// DEPLOYS_FROM from >= 2 distinct KubernetesGitOpsApplications deploying
// images from >= 2 distinct private ECR repos or >= 2 distinct BUILT_FROM app
// repos.
func (p GitOpsRepoProfile) IsSharedControlRepo() bool {
	return len(p.AppUIDs) >= 2 && (len(p.PrivateECRKeys) >= 2 || len(p.BuiltFromRepoIDs) >= 2)
}

// GraphEvidenceTruncation flags which bounded evidence lookups hit their safety
// cap so correlation fails closed instead of admitting partial winners.
type GraphEvidenceTruncation struct {
	WorkflowLookup   bool
	OCIRepoBuiltFrom bool
	LambdaBuiltFrom  bool
	IaCStateMatched  bool
	IaCByMatchName   bool
	GitOpsECRBridges bool
	WorkloadUses     bool
	// LambdaDeployTargets flags a truncated workflow deploy-target lookup.
	LambdaDeployTargets bool
}

// GraphEvidenceSnapshot holds all bounded graph evidence loaded for one
// scope generation's derived ownership correlation pass.
type GraphEvidenceSnapshot struct {
	// ExistingOCIRepoUIDs marks which OciRegistryRepository {uid} nodes exist
	// in Neo4j so admitted ECR decisions mirror cleanly.
	ExistingOCIRepoUIDs map[string]struct{}
	// OCIRepoBuiltFrom maps OciRegistryRepository.uid -> distinct exact BUILT_FROM Repository IDs.
	OCIRepoBuiltFrom map[string][]string
	// LambdaBuiltFrom maps Lambda CloudResource.uid -> exact BUILT_FROM graph links.
	LambdaBuiltFrom map[string][]LambdaImageBuiltFrom
	// IaCByResourceUID maps CloudResource.uid -> IaC declarations linked via APPLIED_AS + MATCHES_STATE.
	IaCByResourceUID map[string][]IaCDeclaration
	// IaCByMatchName maps (resource_type, match_name) -> IaC declarations.
	IaCByMatchName map[IaCMatchKey][]IaCDeclaration
	// GitOpsECRBridges maps OciRegistryRepository.uid -> GitOps image bridge rows.
	GitOpsECRBridges map[string][]GitOpsImageBridge
	// WorkloadUsesByResourceUID maps CloudResource.uid -> Repository IDs via WorkloadInstance-[:USES]->CloudResource.
	WorkloadUsesByResourceUID map[string][]string
	// GitOpsRepoProfiles maps Repository.id -> shared control repo census profile.
	GitOpsRepoProfiles map[string]GitOpsRepoProfile
	// LambdaDeployTargets maps a Lambda function name -> resolved workflow
	// deploy-target rows (Postgres-sourced; filled by Handler, not the graph
	// reader).
	LambdaDeployTargets map[string][]pgownership.WorkflowDeployTargetRecord
	// Truncated flags any lookup leg that exceeded its bounded row cap.
	Truncated GraphEvidenceTruncation
}

// GraphEvidenceReader loads bounded graph evidence for one scope generation.
type GraphEvidenceReader interface {
	LoadEvidence(ctx context.Context, req GraphEvidenceRequest) (GraphEvidenceSnapshot, error)
}

const lookupExistingOCIReposCypher = `UNWIND $oci_repo_uids AS requested_oci_uid
MATCH (oci:OciRegistryRepository {uid: requested_oci_uid})
RETURN oci.uid AS oci_repo_uid`

const lookupOCIRepoBuiltFromCypher = `UNWIND $oci_repo_uids AS requested_oci_uid
MATCH (img:ContainerImage {repository_id: requested_oci_uid})
MATCH (img)-[:BUILT_FROM]->(r:Repository)
RETURN DISTINCT img.repository_id AS oci_repo_uid,
       r.id AS repo_id
LIMIT $limit`

const lookupLambdaImageBuiltFromCypher = `UNWIND $lambda_uids AS requested_lambda_uid
MATCH (cr:CloudResource {uid: requested_lambda_uid})-[:AWS_lambda_function_uses_image]->(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)
RETURN DISTINCT cr.uid AS lambda_uid,
       r.id AS repo_id,
       coalesce(img.digest, '') AS image_digest,
       coalesce(img.uid, '') AS image_uid,
       coalesce(img.repository_id, '') AS image_repository_id
LIMIT $limit`

const lookupIaCStateMatchedCypher = `UNWIND $resource_uids AS requested_resource_uid
MATCH (cr:CloudResource {uid: requested_resource_uid})<-[:APPLIED_AS]-(tsr:TerraformStateResource)<-[:MATCHES_STATE]-(tr:TerraformResource)
WHERE coalesce(tr.repo_id, '') <> ''
RETURN DISTINCT cr.uid AS resource_uid,
       tr.repo_id AS repo_id,
       coalesce(cr.arn, cr.name, '') AS match_key
LIMIT $limit`

// lookupTerraformResourceByAddressCypher matches HCL config-declared
// TerraformResource nodes by their canonical "<resource_type>.<label>" address
// (indexed by tf_resource_name) and strictly filters tr.resource_type so
// unrelated resource types (e.g. aws_s3_bucket.orders) can never match.
const lookupTerraformResourceByAddressCypher = `UNWIND $match_addresses AS requested_address
MATCH (tr:TerraformResource {name: requested_address})
WHERE tr.resource_type = $resource_type
  AND coalesce(tr.repo_id, '') <> ''
RETURN DISTINCT tr.name AS match_address,
       tr.repo_id AS repo_id
LIMIT $limit`

// lookupCloudFormationResourceByNameCypher matches CloudFormationResource nodes
// by template resource name (indexed by cf_resource_name) and strictly
// filters cf.resource_type against the target AWS/SAM resource type allowlist.
const lookupCloudFormationResourceByNameCypher = `UNWIND $match_names AS requested_name
MATCH (cf:CloudFormationResource {name: requested_name})
WHERE cf.resource_type IN $cfn_resource_types
  AND coalesce(cf.repo_id, '') <> ''
RETURN DISTINCT cf.name AS match_name,
       cf.repo_id AS repo_id
LIMIT $limit`

const lookupGitOpsECRBridgesCypher = `UNWIND $oci_repo_uids AS requested_oci_uid
MATCH (img:ContainerImage {repository_id: requested_oci_uid})
MATCH (kw:KubernetesWorkload)-[:RUNS_IMAGE]->(img)
MATCH (app:KubernetesGitOpsApplication)-[:SYNCS_RESOURCE]->(kw)
MATCH (app)-[:DEPLOYS_FROM]->(r:Repository)
RETURN DISTINCT requested_oci_uid AS oci_repo_uid,
       coalesce(app.uid, '') AS app_uid,
       r.id AS repo_id
LIMIT $limit`

const lookupWorkloadUsesCypher = `UNWIND $resource_uids AS requested_resource_uid
MATCH (cr:CloudResource {uid: requested_resource_uid})<-[:USES]-(wi:WorkloadInstance)-[:INSTANCE_OF]->(w:Workload)<-[:DEFINES]-(r:Repository)
RETURN DISTINCT cr.uid AS resource_uid,
       r.id AS repo_id
LIMIT $limit`

// lookupGitOpsRepoProfilesCypher aggregates shared-control-repo census signals
// independently per requested_repo_id inside a bounded CALL subquery so one
// noisy repository can never starve or truncate sibling repositories, and sets
// truncated = true whenever a repository exceeds $per_repo_limit rows.
const lookupGitOpsRepoProfilesCypher = `UNWIND $repo_ids AS requested_repo_id
CALL {
  WITH requested_repo_id
  OPTIONAL MATCH (r:Repository {id: requested_repo_id})<-[:DEPLOYS_FROM]-(app:KubernetesGitOpsApplication)
  OPTIONAL MATCH (app)-[:SYNCS_RESOURCE]->(kw:KubernetesWorkload)-[:RUNS_IMAGE]->(img:ContainerImage)
  OPTIONAL MATCH (img)-[:BUILT_FROM]->(br:Repository)
  WITH app.uid AS app_uid,
       img.repository_id AS image_repository_id,
       br.id AS built_from_repo_id
  LIMIT $per_repo_limit_plus_one
  RETURN collect(DISTINCT app_uid) AS app_uids,
         collect(DISTINCT image_repository_id) AS image_repository_ids,
         collect(DISTINCT built_from_repo_id) AS built_from_repo_ids,
         count(*) > $per_repo_limit AS truncated
}
RETURN requested_repo_id AS repo_id,
       app_uids,
       image_repository_ids,
       built_from_repo_ids,
       truncated`

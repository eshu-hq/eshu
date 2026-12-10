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
	) (admitted int, endpointMissing int, err error)
	RetractDerivedOwnershipEdges(
		ctx context.Context,
		scopeIDs []string,
		generationID string,
		evidenceSource string,
	) (deleted int, err error)
}

// WorkflowImageLookup loads bounded active ci.workflow_image_evidence facts
// matching the scope's private ECR registry hosts. Implemented by
// storage/postgres/cloud/ownership.WorkflowImageStore.
type WorkflowImageLookup interface {
	ListActiveWorkflowImageEvidence(
		ctx context.Context,
		registryHosts []string,
	) ([]pgownership.WorkflowImageRecord, bool, error)
}

// GraphEvidenceRequest collects the bounded lookup keys extracted from one
// scope generation's ECR and Lambda resources.
type GraphEvidenceRequest struct {
	OCIRepoUIDs       []string
	LambdaUIDs        []string
	ResourceUIDs      []string
	IaCMatchNames     []string
	ExpectedAccountID string
	ExpectedRegion    string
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
// repository or Lambda function by exact ARN/name or state-match link.
type IaCDeclaration struct {
	ResourceUID  string // populated for state-matched links
	MatchName    string // populated for exact resource/function name or ARN matches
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
}

// IsSharedControlRepo reports whether this Repository is targeted by
// DEPLOYS_FROM from >= 2 distinct KubernetesGitOpsApplications deploying
// images from >= 2 distinct private ECR repos or >= 2 distinct BUILT_FROM app
// repos.
func (p GitOpsRepoProfile) IsSharedControlRepo() bool {
	return len(p.AppUIDs) >= 2 && (len(p.PrivateECRKeys) >= 2 || len(p.BuiltFromRepoIDs) >= 2)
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
	// IaCByMatchName maps exact ARN or resource/function name -> IaC declarations.
	IaCByMatchName map[string][]IaCDeclaration
	// GitOpsECRBridges maps OciRegistryRepository.uid -> GitOps image bridge rows.
	GitOpsECRBridges map[string][]GitOpsImageBridge
	// WorkloadUsesByResourceUID maps CloudResource.uid -> Repository IDs via WorkloadInstance-[:USES]->CloudResource.
	WorkloadUsesByResourceUID map[string][]string
	// GitOpsRepoProfiles maps Repository.id -> shared control repo census profile.
	GitOpsRepoProfiles map[string]GitOpsRepoProfile
}

// GraphEvidenceReader loads bounded graph evidence for one scope generation.
type GraphEvidenceReader interface {
	LoadEvidence(ctx context.Context, req GraphEvidenceRequest) (GraphEvidenceSnapshot, error)
}

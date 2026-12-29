// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import "github.com/eshu-hq/eshu/go/internal/contract/readiness"

// EvidenceSource stamps DERIVED_OWNED_BY edges owned by this domain so
// scoped retractions never touch other writers' assertions.
const EvidenceSource = "reducer/cloud-resource-ownership"

// SourceConfidenceDerived marks every DERIVED_OWNED_BY edge as derived so
// exact-only query surfaces can fence it reliably.
const SourceConfidenceDerived = "derived"

// ProvenanceTierDerivedOwnership names the provenance tier stamped on
// DERIVED_OWNED_BY edges.
const ProvenanceTierDerivedOwnership = "derived_ownership"

// Resource types targeted by this correlation domain.
const (
	ResourceTypeECRRepository  = "aws_ecr_repository"
	ResourceTypeLambdaFunction = "aws_lambda_function"
)

// Source node labels targeted by DERIVED_OWNED_BY writes.
const (
	SourceLabelCloudResource         = "CloudResource"
	SourceLabelOCIRegistryRepository = "OciRegistryRepository"
)

// CloudResourceOwnershipNodesNotReadyFailureClass marks an in-handler
// readiness-gate deferral when the scope's canonical CloudResource nodes have
// not yet published canonical_nodes_committed. Enrolled as a non-counting
// retry class so readiness races never erode the retry budget.
const CloudResourceOwnershipNodesNotReadyFailureClass = readiness.CloudResourceOwnershipNodesNotReadyFailureClass

// MatchBasis is the closed enum naming which deterministic correlation tier
// proved a DERIVED_OWNED_BY relationship.
type MatchBasis string

// Supported MatchBasis values naming each deterministic correlation tier.
const (
	MatchBasisWorkflowECRBuildPushTarget  MatchBasis = "workflow_ecr_build_push_target"
	MatchBasisOCIRepoExactBuiltFrom       MatchBasis = "oci_repo_exact_built_from"
	MatchBasisLambdaImageExactBuiltFrom   MatchBasis = "lambda_image_exact_built_from"
	MatchBasisLambdaECRImageRepoOwner     MatchBasis = "lambda_ecr_image_repo_owner"
	MatchBasisWorkflowLambdaDeployTarget  MatchBasis = "workflow_lambda_deploy_target"
	MatchBasisIaCResourceDeclarationExact MatchBasis = "iac_resource_declaration_exact"
	MatchBasisGitOpsWorkloadImageBridge   MatchBasis = "gitops_workload_image_bridge"
)

var matchBasisConfidence = map[MatchBasis]float64{
	MatchBasisWorkflowECRBuildPushTarget:  0.85,
	MatchBasisOCIRepoExactBuiltFrom:       0.85,
	MatchBasisLambdaImageExactBuiltFrom:   0.90,
	MatchBasisLambdaECRImageRepoOwner:     0.80,
	MatchBasisWorkflowLambdaDeployTarget:  0.80,
	MatchBasisIaCResourceDeclarationExact: 0.75,
	MatchBasisGitOpsWorkloadImageBridge:   0.70,
}

// Valid reports whether b is a member of the closed MatchBasis vocabulary.
func (b MatchBasis) Valid() bool {
	_, ok := matchBasisConfidence[b]
	return ok
}

// Confidence returns the deterministic confidence score for b (0 when invalid).
func (b MatchBasis) Confidence() float64 {
	return matchBasisConfidence[b]
}

// OwnershipOutcome is the closed enum recording per-resource correlation and
// write outcomes for telemetry and structured diagnostics.
type OwnershipOutcome string

// Supported OwnershipOutcome values recorded per evaluated resource.
const (
	OutcomeEvaluated        OwnershipOutcome = "evaluated"
	OutcomeAdmitted         OwnershipOutcome = "admitted"
	OutcomeAmbiguous        OwnershipOutcome = "ambiguous"
	OutcomeUnresolved       OwnershipOutcome = "unresolved"
	OutcomeRejectedNegative OwnershipOutcome = "rejected_negative"
	OutcomeEndpointMissing  OwnershipOutcome = "endpoint_missing"
	OutcomeRetracted        OwnershipOutcome = "retracted"
)

// NegativeRejectionReason names why a negative guard rejected a resource.
type NegativeRejectionReason string

// Supported NegativeRejectionReason values identifying which negative guard rejected a resource.
const (
	RejectionReasonThirdPartyOrCrossAccountImage NegativeRejectionReason = "third_party_or_cross_account_image"
	RejectionReasonSharedGitOpsRepo              NegativeRejectionReason = "shared_gitops_repo"
	RejectionReasonLookupTruncated               NegativeRejectionReason = "lookup_truncated"
)

// TargetResource is one extracted AWS ECR repository or Lambda function fact
// eligible for derived ownership correlation.
type TargetResource struct {
	UID              string
	AccountID        string
	Region           string
	ResourceType     string // canonical: aws_ecr_repository or aws_lambda_function
	ARN              string
	ResourceID       string
	Name             string
	RegistryHost     string // <account_id>.dkr.ecr.<region>.amazonaws.com
	ECRRepoName      string // repository name for ECR targets
	ECRRepoKey       string // <registry_host>/<ecr_repo_name>
	OCIRepoUID       string // oci-registry://<registry_host>/<ecr_repo_name>
	ImageURI         string // Lambda running image_uri (if container-packaged)
	ResolvedImageURI string // Lambda resolved_image_uri (if container-packaged)
	ParsedLambdaECR  *ParsedImageRef
	ImageRejected    bool // true when Lambda image ref violates third-party/cross-account guard
}

// Decision records the deterministic correlation verdict for one TargetResource.
type Decision struct {
	Resource      TargetResource
	Outcome       OwnershipOutcome
	MatchBasis    MatchBasis
	MatchKey      string
	Confidence    float64
	RepositoryID  string
	EvidenceKinds []string
	Reason        string
	MirrorOCIUID  string // non-empty when an admitted ECR decision also mirrors to OciRegistryRepository
	// EvidenceRefs are sorted, bounded public-safe source locations behind the
	// decision (for example "<workflow_path>:<line>" for workflow deploy
	// targets). Empty for tiers whose evidence is a graph path.
	EvidenceRefs []string
}

// EdgeRows renders one Decision (for CloudResource and, when set, mirrored
// OciRegistryRepository) into the map rows expected by EdgeWriter.
func (d Decision) EdgeRows() []map[string]any {
	if d.Outcome != OutcomeAdmitted || d.RepositoryID == "" || !d.MatchBasis.Valid() {
		return nil
	}
	kinds := append([]string(nil), d.EvidenceKinds...)
	if len(kinds) == 0 {
		kinds = []string{string(d.MatchBasis)}
	}
	rows := []map[string]any{
		{
			"source_label":      SourceLabelCloudResource,
			"source_uid":        d.Resource.UID,
			"repository_id":     d.RepositoryID,
			"match_basis":       string(d.MatchBasis),
			"match_key":         d.MatchKey,
			"confidence":        d.Confidence,
			"evidence_kinds":    kinds,
			"resource_type":     d.Resource.ResourceType,
			"source_confidence": SourceConfidenceDerived,
			"provenance_tier":   ProvenanceTierDerivedOwnership,
		},
	}
	if len(d.EvidenceRefs) > 0 {
		rows[0]["evidence_refs"] = append([]string(nil), d.EvidenceRefs...)
	}
	if d.MirrorOCIUID != "" {
		rows = append(rows, map[string]any{
			"source_label":      SourceLabelOCIRegistryRepository,
			"source_uid":        d.MirrorOCIUID,
			"repository_id":     d.RepositoryID,
			"match_basis":       string(d.MatchBasis),
			"match_key":         d.MatchKey,
			"confidence":        d.Confidence,
			"evidence_kinds":    kinds,
			"resource_type":     d.Resource.ResourceType,
			"source_confidence": SourceConfidenceDerived,
			"provenance_tier":   ProvenanceTierDerivedOwnership,
		})
	}
	return rows
}

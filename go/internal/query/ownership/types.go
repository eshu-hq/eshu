// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/codeowners"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// MaxResources is the maximum number of resource selectors accepted in one
	// POST /api/v0/ownership/resolve request.
	MaxResources = 100
	// DefaultLimit is the page size applied when a request omits limit; it
	// equals MaxResources so an unpaged call returns every validated selector.
	DefaultLimit = MaxResources
	// MaxLimit is the largest page size one request may ask for.
	MaxLimit = MaxResources
	// MaxCandidates caps the deterministic candidate list returned for an
	// ambiguous resolution result.
	MaxCandidates = 10
)

// Resolution status values returned per selector in ResolveResponse.
const (
	StatusResolved   = "resolved"
	StatusAmbiguous  = "ambiguous"
	StatusUnresolved = "unresolved"
)

// Confidence tiers returned per resolved or ambiguous selector.
const (
	ConfidenceExact   = "exact"
	ConfidenceDerived = "derived"
)

// Canonical match_basis values across the strict precedence ladder.
const (
	MatchBasisTerraformStateMatch      = "terraform_state_match"
	MatchBasisTerraformStateBackend    = "terraform_state_backend"
	MatchBasisTerraformStateARN        = "terraform_state_arn"
	MatchBasisOwningRepoID             = "owning_repo_id"
	MatchBasisBuiltFrom                = "built_from"
	MatchBasisServiceCatalog           = "service_catalog"
	MatchBasisRepositorySelector       = "repository_selector"
	MatchBasisDerivedOwnedBy           = "derived_owned_by"
	MatchBasisServiceCatalogDerived    = "service_catalog_derived"
	MatchBasisEC2LaunchTemplateOwner   = "ec2_launch_template_owner"
	MatchBasisEC2AutoScalingGroupOwner = "ec2_autoscaling_group_owner"
)

// Closed reason codes returned on unresolved or ambiguous results.
const (
	ReasonNotFound                     = "not_found"
	ReasonNoRepositoryOwner            = "no_repository_owner"
	ReasonAmbiguousResourceSelector    = "ambiguous_resource_selector"
	ReasonAmbiguousRepositoryOwnership = "ambiguous_repository_ownership"
	ReasonAmbiguousRepositorySelector  = "ambiguous_repository_selector"
)

// Precedence tier ranks (lower rank strictly wins; exact always beats derived).
const (
	tierTerraformStateMatch       = 10
	tierTerraformStateBackend     = 15
	tierTerraformStateARN         = 16
	tierOwningRepoID              = 20
	tierBuiltFrom                 = 30
	tierServiceCatalogExact       = 40
	tierRepositorySelector        = 50
	tierDerived                   = 60
	tierDerivedParentStateMatch   = 65
	tierDerivedParentStateBackend = 66
	tierDerivedParentOwningRepoID = 67
)

// ResolveRequest is the JSON request payload for POST /api/v0/ownership/resolve.
//
// Resources is validated in full (1..MaxResources, every selector non-empty)
// before the page window is applied. Limit and Offset are pointers so an
// explicit zero or negative value is rejected instead of being mistaken for
// "omitted": Limit defaults to DefaultLimit and must be 1..MaxLimit, Offset
// defaults to 0 and must be >= 0. Only resources[Offset:Offset+Limit] is
// resolved and returned, in input order.
type ResolveRequest struct {
	Resources []string `json:"resources"`
	Limit     *int     `json:"limit,omitempty"`
	Offset    *int     `json:"offset,omitempty"`
}

// ResourceMetadata describes a matched CloudResource or OciRegistryRepository
// node. It is strictly omitted for ungranted resources so scoped callers never
// receive a cross-tenant existence oracle.
type ResourceMetadata struct {
	UID          string `json:"uid"`
	Label        string `json:"label"`
	ResourceType string `json:"resource_type,omitempty"`
	Name         string `json:"name,omitempty"`
	ARN          string `json:"arn,omitempty"`
	ResourceID   string `json:"resource_id,omitempty"`
	AccountID    string `json:"account_id,omitempty"`
	Region       string `json:"region,omitempty"`
}

// Candidate is one deterministically sorted candidate surfaced when a selector
// resolves ambiguously at its winning precedence tier.
type Candidate struct {
	RepositoryID   string            `json:"repository_id,omitempty"`
	RepoSlug       string            `json:"repo_slug,omitempty"`
	RepositoryName string            `json:"repository_name,omitempty"`
	MatchBasis     string            `json:"match_basis,omitempty"`
	Confidence     string            `json:"confidence,omitempty"`
	EvidenceKinds  []string          `json:"evidence_kinds,omitempty"`
	Resource       *ResourceMetadata `json:"resource,omitempty"`
}

// ResolutionResult is the per-selector outcome in input order.
type ResolutionResult struct {
	Selector            string                               `json:"selector"`
	Status              string                               `json:"status"`
	MatchBasis          string                               `json:"match_basis,omitempty"`
	Confidence          string                               `json:"confidence,omitempty"`
	Reason              string                               `json:"reason,omitempty"`
	EvidenceKinds       []string                             `json:"evidence_kinds,omitempty"`
	Resource            *ResourceMetadata                    `json:"resource,omitempty"`
	RepositoryID        string                               `json:"repository_id,omitempty"`
	RepoSlug            string                               `json:"repo_slug,omitempty"`
	RepositoryName      string                               `json:"repository_name,omitempty"`
	DefaultCodeowners   []string                             `json:"default_codeowners"`
	PathOverrideOwners  []codeowners.PathOverrideRow         `json:"path_override_owners"`
	HasCodeowners       bool                                 `json:"has_codeowners"`
	CodeownersTruncated bool                                 `json:"codeowners_truncated,omitempty"`
	EffectiveOwner      *codeowners.EffectiveRepositoryOwner `json:"effective_owner,omitempty"`
	Candidates          []Candidate                          `json:"candidates,omitempty"`
	CandidatesTruncated bool                                 `json:"candidates_truncated,omitempty"`
}

// ResolveResponse is the JSON response payload for POST /api/v0/ownership/resolve.
// Results and every count describe the requested page only; Pagination reports
// the page window against the full validated selector list.
type ResolveResponse struct {
	Results         []ResolutionResult  `json:"results"`
	Count           int                 `json:"count"`
	ResolvedCount   int                 `json:"resolved_count"`
	AmbiguousCount  int                 `json:"ambiguous_count"`
	UnresolvedCount int                 `json:"unresolved_count"`
	Pagination      pagination.Metadata `json:"pagination"`
}

// ServiceCatalogBatchReader is an optional batched read port implemented by
// service.PostgresServiceCatalogCorrelationStore so Leg 5 executes as one
// bounded Postgres query across selectors and repository IDs.
type ServiceCatalogBatchReader interface {
	ListServiceCatalogCorrelationsBatch(
		ctx context.Context,
		entityKeys []string,
		repositoryIDs []string,
		allowedRepositoryIDs []string,
		allowedScopeIDs []string,
		limit int,
	) ([]querycontract.ServiceCatalogCorrelationRow, error)
}

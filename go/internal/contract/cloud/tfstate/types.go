// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import "context"

// TerraformStateCloudNodesNotReadyFailureClass marks readiness deferral as
// non-counting retryable so intents wait cleanly until target CloudResource
// nodes commit.
const TerraformStateCloudNodesNotReadyFailureClass = "terraform_state_cloud_nodes_not_ready"

// ActiveStateARNMatch carries one active, non-tombstone Terraform state
// resource that reported a normalized AWS ARN in its state attributes.
type ActiveStateARNMatch struct {
	ARN               string
	StateScopeID      string
	StateGenerationID string
	Lineage           string
	Address           string
	ResourceType      string
}

// CrossStackQuery carries the live cloud candidates and Phase 1 touched state
// scope IDs to Postgres for bounded Phase 2 cross-stack and tag loading.
type CrossStackQuery struct {
	CloudARNs              []string
	CloudResourceIDs       []string
	PhysicalAnchorHashes   []string
	TagSearchEnabled       bool
	CandidateResourceTypes []string
	TouchedStateScopeIDs   []string
}

// DataCloudStateMatch describes one active mode='data' (non-remote_state)
// terraform_state_resource matching a physical ARN, ID, or anchor.
type DataCloudStateMatch struct {
	StateScopeID     string
	Lineage          string
	Address          string
	ModuleAddress    string
	DataSourceType   string
	StateResourceUID string
	ARN              string
	ResourceID       string
	Name             string
	AnchorHashes     []string
}

// ManagedAnchorStateMatch describes one active mode='managed' module-prefixed
// terraform_state_resource matching a physical ARN, ID, or anchor.
type ManagedAnchorStateMatch struct {
	StateScopeID     string
	Lineage          string
	Address          string
	ModuleAddress    string
	ResourceType     string
	StateResourceUID string
	ARN              string
	ResourceID       string
	Name             string
	AnchorHashes     []string
}

// ExternalModuleCallMeta captures preserved external module call metadata.
type ExternalModuleCallMeta struct {
	ModuleAddress  string
	ModuleSource   string
	Classification string
	OwningRepoID   string
	ModuleUID      string
	StateModuleUID string
	ResolutionMode string
	Ambiguous      bool
}

// RemoteStateReadEvidence captures one active data.terraform_remote_state.*
// resource and its resolved target TerraformBackend (when unambiguous).
type RemoteStateReadEvidence struct {
	StateScopeID     string
	Lineage          string
	Address          string
	ModuleAddress    string
	StateResourceUID string
	BackendKind      string
	LocatorHash      string
	OutputNames      []string
	TargetBackendUID string
	Ambiguous        bool
	ResolutionMode   string
}

// TagStateCandidateEvidence carries merged unredacted state tags/metadata for
// one active mode='managed' terraform_state_resource.
type TagStateCandidateEvidence struct {
	StateResourceUID string
	StateScopeID     string
	Lineage          string
	Address          string
	ModuleAddress    string
	ResourceType     string
	RawTags          map[string]any
}

// CrossStackEvidence holds all Postgres-resolved Phase 2 evidence for one AWS
// scope pass.
type CrossStackEvidence struct {
	DataCloudMatches            []DataCloudStateMatch
	ManagedAnchorMatches        []ManagedAnchorStateMatch
	ExternalModulesByStateScope map[string]map[string]ExternalModuleCallMeta
	RemoteStateReads            []RemoteStateReadEvidence
	TagStateCandidates          []TagStateCandidateEvidence
	Truncated                   bool
}

// CrossStackLookup reads Phase 2 cross-stack and tag evidence from Postgres.
type CrossStackLookup interface {
	LoadCrossStackEvidence(ctx context.Context, query CrossStackQuery) (CrossStackEvidence, error)
}

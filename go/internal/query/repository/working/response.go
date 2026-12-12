// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

// Directions an Item can report relative to the anchor repository.
const (
	// DirectionOutgoing means every edge runs from the anchor to the item.
	DirectionOutgoing = "outgoing"
	// DirectionIncoming means every edge runs from the item to the anchor.
	DirectionIncoming = "incoming"
	// DirectionBoth means edges run both ways between the anchor and the item.
	DirectionBoth = "both"
)

// Roles a platform_providers Item can hold.
const (
	// RoleProvider marks a repository whose CrossplaneXRDs satisfy claims the
	// anchor repository declares.
	RoleProvider = "provider"
	// RoleConsumer marks a repository whose claims are satisfied by
	// CrossplaneXRDs the anchor repository declares.
	RoleConsumer = "consumer"
)

// Response is the data payload of GET
// /api/v0/repositories/{repo_id}/working-context. Every field is a struct or a
// bounded slice so the serialized key order is fixed and the byte budget can
// be enforced on the exact bytes the route writes.
type Response struct {
	Repo                    RepoIdentity       `json:"repo"`
	Filters                 Filters            `json:"filters"`
	GitOpsControllers       Section            `json:"gitops_controllers"`
	PlatformProviders       Section            `json:"platform_providers"`
	CICDDependencies        Section            `json:"ci_cd_dependencies"`
	PackageAndTFDeps        Section            `json:"package_and_tf_deps"`
	OtherRelationshipsCount int                `json:"other_relationships_count"`
	Environments            EnvironmentSection `json:"environments"`
	ReverseDependentsCount  int                `json:"reverse_dependents_count"`
	ReverseDependentsSample []RepoHandle       `json:"reverse_dependents_sample"`
	RiskTier                string             `json:"risk_tier"`
	RiskSignals             RiskSignals        `json:"risk_signals"`
	Budget                  Budget             `json:"budget"`
}

// RepoIdentity is the compact identity of the anchor repository.
type RepoIdentity struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	RepoSlug  string `json:"repo_slug,omitempty"`
	RemoteURL string `json:"remote_url,omitempty"`
}

// Filters echoes the validated request filters.
type Filters struct {
	// Environment is the canonical environment the environments section was
	// narrowed to; empty when the caller passed none.
	Environment string `json:"environment,omitempty"`
}

// Section is one capped, deterministically ordered list of related
// repositories. Total counts every related repository the section matched
// before the cap; TotalExact is false only when the relationship scan limit
// fired, making Total a lower bound.
type Section struct {
	Total      int    `json:"total"`
	TotalExact bool   `json:"total_exact"`
	Cap        int    `json:"cap"`
	Truncated  bool   `json:"truncated"`
	Items      []Item `json:"items"`
}

// Item is one related repository inside a Section.
type Item struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Direction         string   `json:"direction"`
	Role              string   `json:"role,omitempty"`
	RelationshipTypes []string `json:"relationship_types"`
	EvidenceTypes     []string `json:"evidence_types,omitempty"`
	XRDCount          int      `json:"xrd_count,omitempty"`
	ClaimCount        int      `json:"claim_count,omitempty"`
}

// RepoHandle is a compact repository reference.
type RepoHandle struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// EnvironmentSection lists the environments the repository deploys to.
type EnvironmentSection struct {
	Total     int           `json:"total"`
	Cap       int           `json:"cap"`
	Truncated bool          `json:"truncated"`
	Items     []Environment `json:"items"`
}

// Environment is one canonical environment with its graph-backed counts.
type Environment struct {
	Name          string `json:"name"`
	WorkloadCount int    `json:"workload_count"`
	InstanceCount int    `json:"instance_count"`
	EvidenceCount int    `json:"evidence_count"`
}

// RiskSignals are the inputs riskTier reads, echoed so callers can see why a
// tier was chosen.
type RiskSignals struct {
	ReverseDependents int `json:"reverse_dependents"`
	GitOpsTargets     int `json:"gitops_targets"`
	PlatformConsumers int `json:"platform_consumers"`
	Environments      int `json:"environments"`
}

// Budget reports the bounds the response was built under.
type Budget struct {
	MaxBytes                  int  `json:"max_bytes"`
	RelationshipScanLimit     int  `json:"relationship_scan_limit"`
	RelationshipScanTruncated bool `json:"relationship_scan_truncated"`
	ByteBudgetTrimmed         bool `json:"byte_budget_trimmed"`
	StringsTruncated          bool `json:"strings_truncated"`
}

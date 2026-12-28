// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import "time"

// TerraformStateResourceRow carries one Terraform state resource instance for
// canonical graph projection.
type TerraformStateResourceRow struct {
	UID             string
	Address         string
	Mode            string
	ResourceType    string
	Name            string
	ModuleAddress   string
	ProviderAddress string
	Lineage         string
	Serial          int64
	BackendKind     string
	LocatorHash     string
	// ScopeLocatorHash is the version-agnostic backend locator hash extracted
	// from canonical state_snapshot:<backend>:<hash> scopes (falling back to
	// LocatorHash for synthetic test scopes). ResolveTerraformStateOwnership
	// passes this hash to tfstatebackend.Resolver.ResolveOwningRepoID so state
	// snapshots (whose snapshot payload LocatorHash embeds VersionID when
	// present or carries a trailing NUL when empty) match Postgres
	// tf_state_backends rows keyed on ScopeLocatorHash byte-for-byte (#12217).
	ScopeLocatorHash   string
	StatePath          string
	SourceFactID       string
	StableFactKey      string
	SourceSystem       string
	SourceRecordID     string
	SourceConfidence   string
	CollectorKind      string
	CorrelationAnchors []string
	TagKeyHashes       []string
	// Attributes is the collector's classified Terraform resource-attribute
	// object, carried unmodified from tfstatev1.Resource.Attributes (#5441).
	// It is untyped provider-specific pass-through, exactly as documented on
	// that field; the canonical graph writer
	// (go/internal/storage/cypher/canonical/terraform/attribute_promotion.go) is
	// responsible for reducing it to a bounded, redaction-safe, allowlisted
	// subset before any value reaches a graph node. Nothing in this package
	// filters or persists it directly.
	Attributes map[string]any
	ObservedAt time.Time
	// Provider is the provider type (for example "aws") this resource
	// instance is bound to in state, threaded from the
	// terraform_state_provider_binding fact joined by ResourceAddress (#5446,
	// terraformStateProviderBindingsByResource in tfstate_canonical.go).
	// Empty when no binding fact was observed for this resource. This is
	// deliberately NOT a duplicate of ProviderAddress: ProviderAddress is the
	// raw provider["registry.terraform.io/hashicorp/aws"] configuration
	// reference the resource fact itself already carries (Resource.Provider);
	// Provider is the short, query-friendly type parsed from the separate
	// binding fact's ProviderType.
	Provider string
	// ProviderSourceAddress is the provider's registry source address (for
	// example "registry.terraform.io/hashicorp/aws"), parsed from the same
	// provider binding fact. Empty when no binding fact was observed.
	ProviderSourceAddress string
	// ProviderAlias is the provider configuration alias (for example
	// "us_west_2" for provider.aws.us_west_2), when the binding uses an
	// aliased provider configuration. Empty when absent or no binding fact
	// was observed.
	ProviderAlias string
	// OwningRepoID is the config repository resolved to own this resource's
	// Terraform backend (#5443), matched by (BackendKind, LocatorHash) the
	// same way tfstatebackend.Resolver.ResolveConfigCommitForBackend already
	// resolves ownership for drift correlation. Empty when ownership could
	// not be resolved (no config repo has emitted a matching
	// terraform_backends fact, or more than one repo claims the same
	// backend). Populated by an enrichment pass the graph writer runs before
	// projection — ExtractTerraformStateRows itself stays pure and has no
	// database access, so this field is always empty immediately after
	// extraction and is filled in later, outside this package. WHY it is
	// empty is recorded separately in OwnershipOutcome (#5623 P1 review,
	// second finding): an empty OwningRepoID alone no longer tells a
	// downstream retract decision whether resolution was merely transient
	// (preserve any existing MATCHES_STATE edge) or authoritatively found no
	// unique owner (retract it).
	OwningRepoID string
	// OwningBackendUID identifies the uniquely resolved canonical
	// TerraformBackend node UID whose config produces the state backend, or
	// "" when ownership is unresolved or duplicate backend blocks within the
	// same repo share the locator key.
	OwningBackendUID string
	// OwnershipOutcome classifies WHY OwningRepoID is (or is not) populated
	// this cycle -- see TerraformStateOwnershipOutcome's own doc comment for
	// the full rationale. Populated by the SAME enrichment pass that fills
	// OwningRepoID (CanonicalNodeWriter.resolveTerraformStateOwnership), so
	// it carries the same "empty immediately after extraction" caveat. The
	// zero value, TerraformStateOwnershipTransientFailure, is the correct
	// default for a row that never reaches a resolver at all (no resolver
	// wired, or blank backend identity): terraformStateMatchesConfigEdgeRetractStatements
	// treats that identically to a genuine resolver error -- preserve any
	// existing edge, never retract on missing information.
	OwnershipOutcome TerraformStateOwnershipOutcome
	// ConfigMatchAmbiguous is true when the MATCHES_STATE config-edge lookup
	// (repo_id: OwningRepoID, name: Address) matches more than one
	// TerraformResource node (#5443 P1 review finding): no uniqueness
	// constraint backs (repo_id, name) -- tf_resource_unique is (name, path,
	// line_number) -- so two Terraform roots in one monorepo can both
	// declare the same address (e.g. two "aws_instance.web" resources under
	// different environments). Like OwningRepoID, this stays false
	// immediately after extraction (ExtractTerraformStateRows has no
	// database access) and is filled in later by an enrichment pass the
	// graph writer runs before projection
	// (CanonicalNodeWriter.resolveTerraformStateConfigMatchAmbiguity). The
	// writer MUST NOT write a MATCHES_STATE edge for a row with this set:
	// silently picking one candidate would mislink state to the wrong
	// config declaration, and this repository's own precedent is to record
	// ambiguity honestly rather than force a guess.
	ConfigMatchAmbiguous bool
	// ConfigMatchNoCandidate is true when ResolveTerraformStateConfigMatchAmbiguity
	// verified that 0 TerraformResource nodes match the normalized address (or the
	// state address could not be normalized cleanly). Kept distinct from
	// ConfigMatchAmbiguous (count > 1 or resolver failure) so callers still fail
	// closed and emit zero MATCHES_STATE edges whenever candidate count != 1.
	ConfigMatchNoCandidate bool
	// ConfigMatchTargetKind identifies the resolved MATCHES_STATE source node
	// label when matched through an external module ("TerraformResource" for an
	// indexed cross-repo module resource, or "TerraformModule" for the owning
	// stack's module declaration). Empty for standard same-repo resource matches.
	ConfigMatchTargetKind string
	// ConfigMatchTargetUID is the unique node uid of the resolved external
	// module TerraformResource or TerraformModule target.
	ConfigMatchTargetUID string
	// ConfigMatchResolutionMethod overrides the default exact_address /
	// resolved_module_address value stamped on MATCHES_STATE when set by
	// external module resolution.
	ConfigMatchResolutionMethod string
}

// TerraformStateModuleRow carries one Terraform module observed in state.
type TerraformStateModuleRow struct {
	UID              string
	ModuleAddress    string
	ResourceCount    int64
	Lineage          string
	Serial           int64
	BackendKind      string
	LocatorHash      string
	StatePath        string
	SourceFactID     string
	StableFactKey    string
	SourceSystem     string
	SourceRecordID   string
	SourceConfidence string
	CollectorKind    string
	ObservedAt       time.Time
}

// TerraformStateOutputRow carries one Terraform output observed in state.
type TerraformStateOutputRow struct {
	UID              string
	Name             string
	Sensitive        bool
	ValueShape       string
	Lineage          string
	Serial           int64
	BackendKind      string
	LocatorHash      string
	StatePath        string
	SourceFactID     string
	StableFactKey    string
	SourceSystem     string
	SourceRecordID   string
	SourceConfidence string
	CollectorKind    string
	ObservedAt       time.Time
}

// terraformStateSnapshotContext carries the lineage/serial/backend identity
// of the most recent terraform_state_snapshot fact in a materialization
// batch, threaded through the resource/module/output row builders in
// tfstate_canonical.go so every row from one state file shares the same
// snapshot-level fields.
type terraformStateSnapshotContext struct {
	Lineage          string
	Serial           int64
	BackendKind      string
	LocatorHash      string
	ScopeLocatorHash string
	StatePath        string
}

// terraformStateProviderBindingInfo carries the parsed provider-binding
// fields terraformStateProviderBindingsByResource joins onto a resource row
// by ResourceAddress (#5446). Only the three fields the graph writer
// promotes onto TerraformStateResource are carried here (ProviderHostname
// and ProviderNamespace, also present on the decoded tfstatev1.ProviderBinding,
// are substrings of ProviderSourceAddress and are not separately persisted).
type terraformStateProviderBindingInfo struct {
	Provider              string
	ProviderSourceAddress string
	ProviderAlias         string
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import "time"

// Closed provider source_kind values matching migration 449 CHECK constraints.
const (
	ProviderSourceKindLockfile          = "lockfile"
	ProviderSourceKindRequiredProviders = "required_providers"
	ProviderSourceKindProviderBlock     = "provider_block"
	ProviderSourceKindAppliedState      = "applied_state"
)

// Closed module source_kind values matching migration 449 CHECK constraints.
const (
	ModuleSourceKindRegistry = "registry"
	ModuleSourceKindGit      = "git"
	ModuleSourceKindLocal    = "local"
)

// Closed semver spec_kind values matching migration 449 CHECK constraints.
const (
	SpecKindExact      = "exact"
	SpecKindPartial    = "partial"
	SpecKindRange      = "range"
	SpecKindUnresolved = "unresolved"
)

// Closed group_by modes for providers and modules queries.
const (
	GroupByNone           = "none"
	GroupByProviderSource = "provider_source"
	GroupByVersion        = "version"
	GroupByRepo           = "repo"
	GroupBySource         = "source"
	GroupBySourceVersion  = "source_version"
)

// ProviderDeclarationRow is one persisted row in terraform_provider_declarations.
type ProviderDeclarationRow struct {
	ScopeID        string    `json:"scope_id"`
	GenerationID   string    `json:"generation_id"`
	RepoID         string    `json:"repo_id"`
	RelativePath   string    `json:"relative_path"`
	LineNumber     int       `json:"line_number"`
	ProviderName   string    `json:"provider_name"`
	ProviderSource string    `json:"provider_source"`
	SourceKind     string    `json:"source_kind"`
	RawVersion     string    `json:"raw_version"`
	Constraints    string    `json:"constraints"`
	SpecKind       string    `json:"spec_kind"`
	VersionMajor   *int      `json:"version_major"`
	VersionMinor   *int      `json:"version_minor"`
	VersionPatch   *int      `json:"version_patch"`
	HashCount      int       `json:"hash_count"`
	ProviderAlias  string    `json:"provider_alias,omitempty"`
	UpdatedAt      time.Time `json:"updated_at,omitempty"`
}

// ModuleDeclarationRow is one persisted row in terraform_module_declarations.
type ModuleDeclarationRow struct {
	ScopeID          string    `json:"scope_id"`
	GenerationID     string    `json:"generation_id"`
	RepoID           string    `json:"repo_id"`
	RelativePath     string    `json:"relative_path"`
	LineNumber       int       `json:"line_number"`
	ModuleName       string    `json:"module_name"`
	Source           string    `json:"source"`
	NormalizedSource string    `json:"normalized_source"`
	SourceKind       string    `json:"source_kind"`
	RawVersion       string    `json:"raw_version"`
	SpecKind         string    `json:"spec_kind"`
	VersionMajor     *int      `json:"version_major"`
	VersionMinor     *int      `json:"version_minor"`
	VersionPatch     *int      `json:"version_patch"`
	ResolvedRepoID   string    `json:"resolved_repo_id,omitempty"`
	ConsumerCount    int       `json:"consumer_count"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`
}

// ProviderCursor encodes the keyset position for deterministic provider paging.
type ProviderCursor struct {
	GroupBy        string `json:"gb,omitempty"`
	ProviderSource string `json:"ps,omitempty"`
	RepoID         string `json:"r,omitempty"`
	SourceKind     string `json:"sk,omitempty"`
	RelativePath   string `json:"p,omitempty"`
	LineNumber     int    `json:"l,omitempty"`
	ProviderName   string `json:"pn,omitempty"`
	ProviderAlias  string `json:"pa,omitempty"`
	ScopeID        string `json:"s,omitempty"`
	VersionMajor   int    `json:"vmaj,omitempty"`
	VersionMinor   int    `json:"vmin,omitempty"`
	VersionPatch   int    `json:"vpat,omitempty"`
	RawVersion     string `json:"rv,omitempty"`
	SpecKind       string `json:"sp,omitempty"`
}

// ProviderFilter carries validated query filters and tenant grants for providers.
type ProviderFilter struct {
	ProviderSource  string
	RepoID          string
	SourceKind      string
	VersionBounds   []int
	GroupBy         string
	Limit           int
	Cursor          *ProviderCursor
	Scoped          bool
	AllowedRepoIDs  []string
	AllowedScopeIDs []string
}

// ProviderGroupRow is one aggregated rollup row for grouped provider queries.
type ProviderGroupRow struct {
	ProviderSource   string   `json:"provider_source,omitempty"`
	RepoID           string   `json:"repo_id,omitempty"`
	RawVersion       string   `json:"raw_version,omitempty"`
	SpecKind         string   `json:"spec_kind,omitempty"`
	VersionMajor     *int     `json:"version_major,omitempty"`
	VersionMinor     *int     `json:"version_minor,omitempty"`
	VersionPatch     *int     `json:"version_patch,omitempty"`
	DeclarationCount int      `json:"declaration_count"`
	RepoCount        int      `json:"repo_count,omitempty"`
	ExactCount       int      `json:"exact_count,omitempty"`
	SourceKinds      []string `json:"source_kinds,omitempty"`
	MinVersion       string   `json:"min_version,omitempty"`
	MaxVersion       string   `json:"max_version,omitempty"`
}

// ProviderPage holds one bounded page of raw or grouped provider declarations.
type ProviderPage struct {
	Rows       []ProviderDeclarationRow
	Groups     []ProviderGroupRow
	Truncated  bool
	NextCursor *ProviderCursor
}

// ModuleCursor encodes the keyset position for deterministic module paging.
type ModuleCursor struct {
	GroupBy          string `json:"gb,omitempty"`
	NormalizedSource string `json:"ns,omitempty"`
	SourceKind       string `json:"sk,omitempty"`
	RepoID           string `json:"r,omitempty"`
	RelativePath     string `json:"p,omitempty"`
	LineNumber       int    `json:"l,omitempty"`
	ModuleName       string `json:"m,omitempty"`
	ScopeID          string `json:"s,omitempty"`
	VersionMajor     int    `json:"vmaj,omitempty"`
	VersionMinor     int    `json:"vmin,omitempty"`
	VersionPatch     int    `json:"vpat,omitempty"`
	RawVersion       string `json:"rv,omitempty"`
	SpecKind         string `json:"sp,omitempty"`
}

// ModuleFilter carries validated query filters and tenant grants for modules.
type ModuleFilter struct {
	Source          string
	SourceKind      string
	VersionBounds   []int
	RepoID          string
	GroupBy         string
	Limit           int
	Cursor          *ModuleCursor
	Scoped          bool
	AllowedRepoIDs  []string
	AllowedScopeIDs []string
}

// ModuleGroupRow is one aggregated rollup row for grouped module queries.
type ModuleGroupRow struct {
	NormalizedSource string   `json:"normalized_source,omitempty"`
	SourceKind       string   `json:"source_kind,omitempty"`
	RepoID           string   `json:"repo_id,omitempty"`
	RawVersion       string   `json:"raw_version,omitempty"`
	SpecKind         string   `json:"spec_kind,omitempty"`
	VersionMajor     *int     `json:"version_major,omitempty"`
	VersionMinor     *int     `json:"version_minor,omitempty"`
	VersionPatch     *int     `json:"version_patch,omitempty"`
	DeclarationCount int      `json:"declaration_count"`
	ConsumerCount    int      `json:"consumer_count"`
	ResolvedRepoID   string   `json:"resolved_repo_id,omitempty"`
	ConsumerRepoIDs  []string `json:"-"`
}

// ModulePage holds one bounded page of raw or grouped module declarations.
type ModulePage struct {
	Rows       []ModuleDeclarationRow
	Groups     []ModuleGroupRow
	Truncated  bool
	NextCursor *ModuleCursor
}

// ExcludedSummary counts declarations excluded from a version_below/major_below
// comparison by closed spec_kind.
type ExcludedSummary struct {
	Total      int            `json:"total"`
	BySpecKind map[string]int `json:"by_spec_kind"`
}

// ModuleRelationshipEdge is one active USES_MODULE resolved_relationships row
// used to enrich module declarations with resolved internal repository IDs.
type ModuleRelationshipEdge struct {
	SourceRepoID string
	TargetRepoID string
	DetailsJSON  []byte
}

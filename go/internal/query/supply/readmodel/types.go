// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// DefaultLimit is the default page size for supply-chain read-model list
	// routes when the caller omits limit.
	DefaultLimit = 50
	// MaxLimit is the hard upper page size for supply-chain read-model list
	// routes. Callers requesting more receive HTTP 400.
	MaxLimit = 200

	// AlertKindCodeScanning selects code-scanning alerts in
	// security_scanning_alerts_current.
	AlertKindCodeScanning = "code_scanning"
	// AlertKindSecretScanning selects secret-scanning alerts in
	// security_scanning_alerts_current.
	AlertKindSecretScanning = "secret_scanning"
)

// Grant scopes read-model queries to the caller's authorized repositories and
// scopes. AllScopes=true permits unscoped access; otherwise at least one
// repository or scope ID must be present.
type Grant struct {
	AllScopes            bool
	AllowedRepositoryIDs []string
	AllowedScopeIDs      []string
}

// GrantFromAccess converts the request's repository access filter into a
// read-model Grant.
func GrantFromAccess(access querycontract.RepositoryAccessFilter) Grant {
	if !access.Scoped() {
		return Grant{AllScopes: true}
	}
	return Grant{
		AllowedRepositoryIDs: append([]string(nil), access.AllowedRepositoryIDs...),
		AllowedScopeIDs:      append([]string(nil), access.AllowedScopeIDs...),
	}
}

// Empty reports whether a scoped caller holds no repository or scope grants.
func (g Grant) Empty() bool {
	return !g.AllScopes && len(g.AllowedRepositoryIDs) == 0 && len(g.AllowedScopeIDs) == 0
}

// SBOMComponentMatch holds caller-supplied equality/containment filters for
// sbom_components_current.
type SBOMComponentMatch struct {
	PURL          string
	Ecosystem     string
	PackageName   string
	Version       string
	SubjectDigest string
	License       string
	RepositoryID  string
	WorkloadID    string
	ScopeID       string
}

// SBOMComponentKeyset is the deterministic primary-key cursor position on
// sbom_components_current.
type SBOMComponentKeyset struct {
	ScopeID      string
	DocumentID   string
	ComponentKey string
}

// SBOMComponentFilter bundles filters, caller grant, cursor, and row bound.
type SBOMComponentFilter struct {
	Match SBOMComponentMatch
	Grant Grant
	After *SBOMComponentKeyset
	Limit int
}

// SBOMComponentRow is one projected sbom_components_current row.
type SBOMComponentRow struct {
	ScopeID         string    `json:"scope_id"`
	DocumentID      string    `json:"document_id"`
	ComponentKey    string    `json:"component_key"`
	FactID          string    `json:"fact_id,omitempty"`
	ComponentID     string    `json:"component_id,omitempty"`
	PURL            string    `json:"purl,omitempty"`
	PackageName     string    `json:"package_name,omitempty"`
	Ecosystem       string    `json:"ecosystem,omitempty"`
	Version         string    `json:"version,omitempty"`
	Licenses        []string  `json:"licenses,omitempty"`
	PackageID       string    `json:"package_id,omitempty"`
	CPE             string    `json:"cpe,omitempty"`
	ComponentType   string    `json:"component_type,omitempty"`
	DependencyScope string    `json:"dependency_scope,omitempty"`
	SupplierName    string    `json:"supplier_name,omitempty"`
	SubjectDigest   string    `json:"subject_digest,omitempty"`
	RepositoryIDs   []string  `json:"repository_ids,omitempty"`
	WorkloadIDs     []string  `json:"workload_ids,omitempty"`
	ObservedAt      time.Time `json:"observed_at"`
}

// ScanningAlertMatch holds caller-supplied filters for
// security_scanning_alerts_current.
type ScanningAlertMatch struct {
	AlertKind    string
	RepositoryID string
	State        string
	Severity     string
	RuleID       string
	SecretType   string
	Validity     string
	Resolution   string
	Provider     string
	ScopeID      string
}

// ScanningAlertKeyset is the deterministic cursor position for
// security_scanning_alerts_current ordered by
// (provider_updated_at DESC, alert_key ASC, scope_id ASC, provider ASC, repository_id ASC).
type ScanningAlertKeyset struct {
	ProviderUpdatedAt *time.Time
	AlertKey          string
	ScopeID           string
	Provider          string
	RepositoryID      string
}

// ScanningAlertFilter bundles filters, caller grant, cursor, and row bound.
type ScanningAlertFilter struct {
	Match ScanningAlertMatch
	Grant Grant
	After *ScanningAlertKeyset
	Limit int
}

// CodeScanningAlertRow is one metadata-only code scanning alert projected from
// security_scanning_alerts_current.
type CodeScanningAlertRow struct {
	ScopeID              string     `json:"scope_id"`
	Provider             string     `json:"provider"`
	RepositoryID         string     `json:"repository_id"`
	RepositoryName       string     `json:"repository_name,omitempty"`
	AlertKey             string     `json:"alert_key"`
	FactID               string     `json:"fact_id,omitempty"`
	ProviderRepositoryID string     `json:"provider_repository_id,omitempty"`
	ProviderAlertID      string     `json:"provider_alert_id,omitempty"`
	ProviderAlertNumber  *int64     `json:"provider_alert_number,omitempty"`
	State                string     `json:"state,omitempty"`
	Severity             string     `json:"severity,omitempty"`
	RuleID               string     `json:"rule_id,omitempty"`
	RuleName             string     `json:"rule_name,omitempty"`
	RuleSeverity         string     `json:"rule_severity,omitempty"`
	CWEs                 []string   `json:"cwes,omitempty"`
	ToolName             string     `json:"tool_name,omitempty"`
	ToolVersion          string     `json:"tool_version,omitempty"`
	Category             string     `json:"category,omitempty"`
	DismissedReason      string     `json:"dismissed_reason,omitempty"`
	FilePath             string     `json:"file_path,omitempty"`
	StartLine            *int64     `json:"start_line,omitempty"`
	EndLine              *int64     `json:"end_line,omitempty"`
	CommitSHA            string     `json:"commit_sha,omitempty"`
	Ref                  string     `json:"ref,omitempty"`
	SourceURL            string     `json:"source_url,omitempty"`
	ProviderCreatedAt    *time.Time `json:"provider_created_at,omitempty"`
	ProviderUpdatedAt    *time.Time `json:"provider_updated_at,omitempty"`
	ClosedAt             *time.Time `json:"closed_at,omitempty"`
	ObservedAt           time.Time  `json:"observed_at"`
}

// SecretScanningAlertRow is one strictly metadata-only secret scanning alert
// projected from security_scanning_alerts_current.
//
// Security invariant: no field holds a raw secret, matched snippet, SARIF
// message, or free-text dismissal comment.
type SecretScanningAlertRow struct {
	ScopeID                string     `json:"scope_id"`
	Provider               string     `json:"provider"`
	RepositoryID           string     `json:"repository_id"`
	RepositoryName         string     `json:"repository_name,omitempty"`
	AlertKey               string     `json:"alert_key"`
	FactID                 string     `json:"fact_id,omitempty"`
	ProviderRepositoryID   string     `json:"provider_repository_id,omitempty"`
	ProviderAlertID        string     `json:"provider_alert_id,omitempty"`
	ProviderAlertNumber    *int64     `json:"provider_alert_number,omitempty"`
	State                  string     `json:"state,omitempty"`
	SecretType             string     `json:"secret_type,omitempty"`
	SecretTypeDisplayName  string     `json:"secret_type_display_name,omitempty"`
	Validity               string     `json:"validity,omitempty"`
	Resolution             string     `json:"resolution,omitempty"`
	PushProtectionBypassed *bool      `json:"push_protection_bypassed,omitempty"`
	PubliclyLeaked         *bool      `json:"publicly_leaked,omitempty"`
	MultiRepo              *bool      `json:"multi_repo,omitempty"`
	LocationType           string     `json:"location_type,omitempty"`
	FilePath               string     `json:"file_path,omitempty"`
	StartLine              *int64     `json:"start_line,omitempty"`
	EndLine                *int64     `json:"end_line,omitempty"`
	CommitSHA              string     `json:"commit_sha,omitempty"`
	Ref                    string     `json:"ref,omitempty"`
	SourceURL              string     `json:"source_url,omitempty"`
	ProviderCreatedAt      *time.Time `json:"provider_created_at,omitempty"`
	ProviderUpdatedAt      *time.Time `json:"provider_updated_at,omitempty"`
	ClosedAt               *time.Time `json:"closed_at,omitempty"`
	ObservedAt             time.Time  `json:"observed_at"`
}

// ScanningAlertCoverageRow is one scope's latest collection-coverage
// verdict from security_scanning_alert_coverage_current (#12785). Only
// incomplete verdicts are listed: they name the scopes whose current
// generation was page-capped or otherwise bounded, so list and story
// surfaces can disclose that the alert set may be out of window.
type ScanningAlertCoverageRow struct {
	ScopeID           string
	AlertKind         string
	Provider          string
	GenerationID      string
	CoverageState     string
	Truncated         bool
	IncompleteReasons []string
	ObservedAt        time.Time
}

// CoverageStore is the optional Store extension that lists incomplete
// scanning alert coverage verdicts. Handlers type-assert for it so a Store
// without coverage support keeps serving lists without the omission.
type CoverageStore interface {
	ListIncompleteScanningAlertCoverage(ctx context.Context, filter ScanningAlertFilter) ([]ScanningAlertCoverageRow, error)
}

// Store serves read-only queries against sbom_components_current and
// security_scanning_alerts_current.
type Store interface {
	ListSBOMComponents(ctx context.Context, filter SBOMComponentFilter) ([]SBOMComponentRow, error)
	ListCodeScanningAlerts(ctx context.Context, filter ScanningAlertFilter) ([]CodeScanningAlertRow, error)
	ListSecretScanningAlerts(ctx context.Context, filter ScanningAlertFilter) ([]SecretScanningAlertRow, error)
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"context"
)

import (
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

// IsNonDerivedScannerWorkerScope reports whether scopeID names a non-derived
// scanner-worker or image scope eligible for asset-owned OS package evaluation.
func IsNonDerivedScannerWorkerScope(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	if s == "" || strings.HasPrefix(s, DerivedImageScopePrefix) {
		return false
	}
	return strings.HasPrefix(s, ImageScopePrefix) ||
		strings.HasPrefix(s, ScannerWorkerDashPrefix) ||
		strings.HasPrefix(s, ScannerWorkerScopePrefix)
}

// CatalogAssetInvalidationResult summarizes one set-based catalog-to-asset
// invalidation join into supply_chain_impact_asset_dirty_triggers.
type CatalogAssetInvalidationResult struct {
	PackageTargets int64
	CPETargets     int64
	WinnersTargets int64
	TotalTargets   int64
	Inserted       int64
	Coalesced      int64
}

// AssetDependencyKey is one normalized active asset package/dependency lookup
// row stored in asset_dependency_keys (#11943 Stage 2B-1).
type AssetDependencyKey struct {
	KeyKind   string
	Ecosystem string
	LookupKey string
}

// VulnCatalogCPEKey is one normalized advisory CPE 2.3 lookup row stored in
// vuln_catalog_cpe_index (#11943 Stage 2B-1).
type VulnCatalogCPEKey struct {
	FactID            string
	CVEID             string
	AdvisoryID        string
	CPEProductKey     string
	Criteria          string
	UnboundedWildcard bool
}

// VulnCatalogPackageKey is one normalized advisory package lookup row stored
// in vuln_catalog_package_index (#11943 Stage 2B-1).
type VulnCatalogPackageKey struct {
	FactID     string
	CVEID      string
	AdvisoryID string
	KeyKind    string
	Ecosystem  string
	LookupKey  string
	Source     string
}

// IsAssetDirtyTriggerScope reports whether scopeID is an owned asset scope
// eligible for per-asset owner attribution and coalesced dirty triggers.
// Shared vulnerability-intelligence, operator suppression, and derived image
// scopes return false.
func IsAssetDirtyTriggerScope(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	if s == "" || strings.HasPrefix(s, DerivedImageScopePrefix) {
		return false
	}
	return strings.HasPrefix(s, scope.GitRepositoryScopePrefix) ||
		strings.HasPrefix(s, SbomScopePrefix) ||
		strings.HasPrefix(s, SbomAttestationScopePrefix) ||
		strings.HasPrefix(s, SbomAttestationDashPrefix) ||
		strings.HasPrefix(s, OciRegistryScopePrefix) ||
		strings.HasPrefix(s, OciRegistryDashPrefix) ||
		strings.HasPrefix(s, OciURIScopePrefix) ||
		strings.HasPrefix(s, PkgRegistryScopePrefix) ||
		strings.HasPrefix(s, PkgRegistryDashPrefix) ||
		strings.HasPrefix(s, SecurityAlertScopePrefix) ||
		strings.HasPrefix(s, SecurityAlertDashPrefix) ||
		strings.HasPrefix(s, ScannerWorkerDashPrefix) ||
		strings.HasPrefix(s, ScannerWorkerScopePrefix) ||
		strings.HasPrefix(s, ImageScopePrefix) ||
		strings.HasPrefix(s, "aws-ssm://")
}

// AssetDirtyTriggerRow is one pending row in
// supply_chain_impact_asset_dirty_triggers.
type AssetDirtyTriggerRow struct {
	AssetScopeID   string
	DirtyVersion   int64
	TriggerReason  string
	SourceScopeID  string
	EnqueuedAt     time.Time
	UpdatedAt      time.Time
	CoalescedCount int64
}

// SbomScopePrefix is the scope-ID prefix for SBOM documents scopes.
// SbomScopePrefix is the scope-ID prefix for SBOM documents scopes.
// SbomScopePrefix is the scope-ID prefix for SBOM documents scopes.
const SbomScopePrefix = "sbom://"

// DerivedImageScopePrefix is the scope-ID prefix for derived images scopes.
// DerivedImageScopePrefix is the scope-ID prefix for derived images scopes.
// DerivedImageScopePrefix is the scope-ID prefix for derived images scopes.
const DerivedImageScopePrefix = "image://derived/"

// VulnIntelScopePrefix is the scope-ID prefix for vulnerability-intelligence feeds scopes.
// VulnIntelScopePrefix is the scope-ID prefix for vulnerability-intelligence feeds scopes.
// VulnIntelScopePrefix is the scope-ID prefix for vulnerability-intelligence feeds scopes.
const VulnIntelScopePrefix = "vuln-intel://"

// ImageScopePrefix is the scope-ID prefix for container images scopes.
const ImageScopePrefix = "image:"

// ScannerWorkerScopePrefix is the scope-ID prefix for scanner workers scopes.
const ScannerWorkerScopePrefix = "scanner_worker:"

// ScannerWorkerDashPrefix is the scope-ID prefix for scanner workers (dash spelling) scopes.
const ScannerWorkerDashPrefix = "scanner-worker:"

// SecurityAlertDashPrefix is the scope-ID prefix for security alerts (dash spelling) scopes.
const SecurityAlertDashPrefix = "security-alert"

// SecurityAlertScopePrefix is the scope-ID prefix for security alerts scopes.
const SecurityAlertScopePrefix = "security_alert"

// PkgRegistryDashPrefix is the scope-ID prefix for package registries (dash spelling) scopes.
const PkgRegistryDashPrefix = "package-registry"

// PkgRegistryScopePrefix is the scope-ID prefix for package registries scopes.
const PkgRegistryScopePrefix = "package_registry"

// OciURIScopePrefix is the scope-ID prefix for OCI reference URIs scopes.
const OciURIScopePrefix = "oci://"

// OciRegistryDashPrefix is the scope-ID prefix for OCI registries (dash spelling) scopes.
const OciRegistryDashPrefix = "oci-registry"

// OciRegistryScopePrefix is the scope-ID prefix for OCI registries scopes.
const OciRegistryScopePrefix = "oci_registry"

// SbomAttestationDashPrefix is the scope-ID prefix for SBOM attestations (dash spelling) scopes.
const SbomAttestationDashPrefix = "sbom-attestation:"

// SbomAttestationScopePrefix is the scope-ID prefix for SBOM attestations scopes.
const SbomAttestationScopePrefix = "sbom_attestation:"

// AssetCPEKey is one normalized active asset CPE 2.3 lookup row stored in
// asset_cpe_keys (#11943 Stage 2B-1).
type AssetCPEKey struct {
	CPEProductKey string
	CPE           string
	Version       string
}

// ScopedFindingPackage is one (CVE, package) identity a scope's active
// finding rows carry for a stamped CVE (#9779). The scoped pass seeds its
// evidence filters from these rows instead of from everything the scope
// holds, so the manifest name list and the cross-scope evidence filter
// follow the stamped change. AdvisoryID is the finding's deciding advisory:
// the distro record id for an OS finding, the CVE itself for a native one.
// The scoped pass seeds its advisory arm from these rows because their
// advisories may live cross-scope, the way their packages may.
type ScopedFindingPackage struct {
	CVEID       string
	AdvisoryID  string
	PackageID   string
	PURL        string
	PackageName string
	Ecosystem   string
}

// SupplyChainImpactAssetDirtyTriggerEnqueuer records dark/shadow asset dirty
// triggers from a vuln-intel:// impact pass (#11943 Stage 1).
type SupplyChainImpactAssetDirtyTriggerEnqueuer interface {
	EnqueueAssetDirtyTriggers(ctx context.Context, triggers []AssetDirtyTrigger) (inserted, coalesced int64, err error)
}

// AssetDirtyTrigger requests a coalesced re-evaluation wake for one asset
// scope (#11943 Stage 1).
type AssetDirtyTrigger struct {
	AssetScopeID  string
	TriggerReason string
	SourceScopeID string
}

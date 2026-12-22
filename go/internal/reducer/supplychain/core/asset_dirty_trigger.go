// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/packageidentity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

const (
	vulnIntelScopePrefix       = "vuln-intel://"
	derivedImageScopePrefix    = "image://derived/"
	sbomScopePrefix            = "sbom://"
	sbomAttestationScopePrefix = "sbom_attestation:"
	sbomAttestationDashPrefix  = "sbom-attestation:"
	ociRegistryScopePrefix     = "oci_registry"
	ociRegistryDashPrefix      = "oci-registry"
	ociURIScopePrefix          = "oci://"
	pkgRegistryScopePrefix     = "package_registry"
	pkgRegistryDashPrefix      = "package-registry"
	securityAlertScopePrefix   = "security_alert"
	securityAlertDashPrefix    = "security-alert"
	scannerWorkerDashPrefix    = "scanner-worker:"
	scannerWorkerScopePrefix   = "scanner_worker:"
	imageScopePrefix           = "image:"
	// TriggerReasonSuppression marks dirty triggers emitted when an operator
	// suppression pass mutates suppression state for one or more CVEs.
	TriggerReasonSuppression = "suppression"
)

// AssetDirtyTrigger requests a coalesced re-evaluation wake for one asset
// scope (#11943 Stage 1).
type AssetDirtyTrigger struct {
	AssetScopeID  string
	TriggerReason string
	SourceScopeID string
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

// SupplyChainImpactAssetDirtyTriggerEnqueuer records dark/shadow asset dirty
// triggers from a vuln-intel:// impact pass (#11943 Stage 1).
type SupplyChainImpactAssetDirtyTriggerEnqueuer interface {
	EnqueueAssetDirtyTriggers(ctx context.Context, triggers []AssetDirtyTrigger) (inserted, coalesced int64, err error)
}

// IsAssetDirtyTriggerScope reports whether scopeID is an owned asset scope
// eligible for per-asset owner attribution and coalesced dirty triggers.
// Shared vulnerability-intelligence, operator suppression, and derived image
// scopes return false.
func IsAssetDirtyTriggerScope(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	if s == "" || strings.HasPrefix(s, derivedImageScopePrefix) {
		return false
	}
	return strings.HasPrefix(s, scope.GitRepositoryScopePrefix) ||
		strings.HasPrefix(s, sbomScopePrefix) ||
		strings.HasPrefix(s, sbomAttestationScopePrefix) ||
		strings.HasPrefix(s, sbomAttestationDashPrefix) ||
		strings.HasPrefix(s, ociRegistryScopePrefix) ||
		strings.HasPrefix(s, ociRegistryDashPrefix) ||
		strings.HasPrefix(s, ociURIScopePrefix) ||
		strings.HasPrefix(s, pkgRegistryScopePrefix) ||
		strings.HasPrefix(s, pkgRegistryDashPrefix) ||
		strings.HasPrefix(s, securityAlertScopePrefix) ||
		strings.HasPrefix(s, securityAlertDashPrefix) ||
		strings.HasPrefix(s, scannerWorkerDashPrefix) ||
		strings.HasPrefix(s, scannerWorkerScopePrefix) ||
		strings.HasPrefix(s, imageScopePrefix) ||
		strings.HasPrefix(s, "aws-ssm://")
}

// IsSuppressionInvalidationScope reports whether scopeID may be reopened by an
// operator suppression pass. Every owned asset scope qualifies, along with
// non-asset non-catalog scopes (such as legacy or fixture
// vulnerability_intelligence:* scopes) that hold finding supports; shared
// vuln-intel:// feeds, derived images, and operator scopes remain excluded.
func IsSuppressionInvalidationScope(scopeID string) bool {
	if IsAssetDirtyTriggerScope(scopeID) {
		return true
	}
	s := strings.TrimSpace(scopeID)
	if s == "" ||
		strings.HasPrefix(s, vulnIntelScopePrefix) ||
		strings.HasPrefix(s, derivedImageScopePrefix) ||
		strings.HasPrefix(s, "operator:") {
		return false
	}
	return true
}

// ResolveAssetOwnerScopeID mirrors the SQL owner_scope_id attribution rule
// (#11943 Stage 1): asset scopes attribute to themselves; vuln-intel:// scopes
// resolve unambiguously to git-repository-scope:<repository_id> when
// repository_id is non-empty; unresolved legacy vuln-intel:// rows and
// non-asset scopes return "" so zero cross-tenant leakage occurs.
func ResolveAssetOwnerScopeID(scopeID, repositoryID string) string {
	s := strings.TrimSpace(scopeID)
	if IsAssetDirtyTriggerScope(s) {
		return s
	}
	if strings.HasPrefix(s, vulnIntelScopePrefix) {
		repo := strings.TrimSpace(repositoryID)
		if repo == "" {
			return ""
		}
		if strings.HasPrefix(repo, scope.GitRepositoryScopePrefix) {
			return repo
		}
		return scope.GitRepositoryScopePrefix + repo
	}
	return ""
}

// emitShadowAssetDirtyTriggers records dark/shadow coalesced dirty triggers
// for asset-scoped holders when a vuln-intel:// impact pass fans out (#11943
// Stage 1). It is strictly non-blocking: errors are logged and counted without
// affecting existing supports writes or holder fan-out.
func (h SupplyChainImpactHandler) emitShadowAssetDirtyTriggers(
	ctx context.Context,
	intent reducercontract.Intent,
	holders []string,
	cause string,
) {
	if h.AssetDirtyTriggers == nil || !strings.HasPrefix(strings.TrimSpace(intent.ScopeID), vulnIntelScopePrefix) {
		return
	}
	if len(holders) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(holders))
	assets := make([]string, 0, len(holders))
	for _, holder := range holders {
		trimmed := strings.TrimSpace(holder)
		if !IsAssetDirtyTriggerScope(trimmed) {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		assets = append(assets, trimmed)
	}
	if len(assets) == 0 {
		return
	}
	sort.Strings(assets)
	triggers := make([]AssetDirtyTrigger, len(assets))
	for i, asset := range assets {
		triggers[i] = AssetDirtyTrigger{
			AssetScopeID:  asset,
			TriggerReason: cause,
			SourceScopeID: intent.ScopeID,
		}
	}
	// SupplyChainImpactAssetDirtyTriggerStore owns enqueue/coalesced/error OTel
	// counters; the shadow handler only logs on failure so errors are not double-counted.
	if _, _, err := h.AssetDirtyTriggers.EnqueueAssetDirtyTriggers(ctx, triggers); err != nil {
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "supply chain impact shadow asset dirty trigger enqueue failed",
				"source_scope_id", intent.ScopeID,
				"trigger_count", len(triggers),
				"cause", cause,
				"error", err,
			)
		}
	}
}

// Closed key_kind vocabulary shared across vuln_catalog_package_index and
// asset_dependency_keys (#11943 Stage 2B-1).
const (
	CatalogAssetKeyKindManifestName = "manifest_name"
	CatalogAssetKeyKindPackageID    = "package_id"
	CatalogAssetKeyKindPURLKey      = "purl_key"
	CatalogAssetKeyKindOSLookup     = "os_lookup"
)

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

// AssetDependencyKey is one normalized active asset package/dependency lookup
// row stored in asset_dependency_keys (#11943 Stage 2B-1).
type AssetDependencyKey struct {
	KeyKind   string
	Ecosystem string
	LookupKey string
}

// AssetCPEKey is one normalized active asset CPE 2.3 lookup row stored in
// asset_cpe_keys (#11943 Stage 2B-1).
type AssetCPEKey struct {
	CPEProductKey string
	CPE           string
	Version       string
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

// SupplyChainImpactCatalogAssetIndexPort is the Postgres boundary backing
// #11943 Stage 2B-1 normalized catalog/asset indexes, effective delta-overlaid
// manifest loading, set-based dirty invalidation, and readiness gates.
type SupplyChainImpactCatalogAssetIndexPort interface {
	IsAssetOwnedEvalReady(ctx context.Context) (bool, error)
	IsCutoverReady(ctx context.Context) (bool, error)
	SnapshotPriorCatalogKeys(ctx context.Context, sourceScopeID, generationID string) ([]VulnCatalogPackageKey, []VulnCatalogCPEKey, []string, error)
	SyncVulnCatalogIndex(ctx context.Context, scopeID, generationID string, pkgKeys []VulnCatalogPackageKey, cpeKeys []VulnCatalogCPEKey) (written, deleted int64, err error)
	SyncAssetKeys(ctx context.Context, assetScopeID, generationID string, depKeys []AssetDependencyKey, cpeKeys []AssetCPEKey) (written, deleted int64, err error)
	LoadEffectiveAssetManifestEnvelopes(ctx context.Context, scopeID, generationID string) ([]facts.Envelope, bool, error)
	LoadMatchingCatalogEnvelopes(ctx context.Context, depKeys []AssetDependencyKey, cpeKeys []AssetCPEKey) ([]facts.Envelope, error)
	InvalidateImpactedAssets(ctx context.Context, sourceScopeID, generationID, cause string, cveIDs []string, pkgKeys []VulnCatalogPackageKey, cpeKeys []VulnCatalogCPEKey) (CatalogAssetInvalidationResult, error)
}

// IsNonDerivedScannerWorkerScope reports whether scopeID names a non-derived
// scanner-worker or image scope eligible for asset-owned OS package evaluation.
func IsNonDerivedScannerWorkerScope(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	if s == "" || strings.HasPrefix(s, derivedImageScopePrefix) {
		return false
	}
	return strings.HasPrefix(s, imageScopePrefix) ||
		strings.HasPrefix(s, scannerWorkerDashPrefix) ||
		strings.HasPrefix(s, scannerWorkerScopePrefix)
}

// normalizeManifestLookupKey converts the in-memory NUL-delimited
// correlation.PackageConsumptionKeys form ("<eco>\x00<name>") into a
// PostgreSQL UTF-8-safe string ("<eco>:<name>") because PG TEXT rejects 0x00.
func normalizeManifestLookupKey(key string) string {
	return strings.ReplaceAll(key, "\x00", ":")
}

// ExtractVulnCatalogKeys derives normalized vuln_catalog_package_index rows,
// vuln_catalog_cpe_index rows, and distinct CVE IDs from a vulnerability-intel
// generation's envelopes using the exact matcher key helpers (#11943 Stage 2B-1).
func ExtractVulnCatalogKeys(envelopes []facts.Envelope) ([]VulnCatalogPackageKey, []VulnCatalogCPEKey, []string) {
	type pkgDedupKey struct{ factID, kind, eco, key string }
	pkgSeen := make(map[pkgDedupKey]struct{})
	var pkgKeys []VulnCatalogPackageKey
	addPkg := func(k VulnCatalogPackageKey) {
		if k.FactID == "" || k.KeyKind == "" || k.LookupKey == "" {
			return
		}
		dk := pkgDedupKey{k.FactID, k.KeyKind, k.Ecosystem, k.LookupKey}
		if _, dup := pkgSeen[dk]; dup {
			return
		}
		pkgSeen[dk] = struct{}{}
		pkgKeys = append(pkgKeys, k)
	}
	type cpeDedupKey struct{ factID, productKey string }
	cpeSeen := make(map[cpeDedupKey]struct{})
	var cpeKeys []VulnCatalogCPEKey
	var cveIDs []string
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		switch env.FactKind {
		case chain.VulnerabilityCVEFactKind, chain.VulnerabilityEPSSScoreFactKind, chain.VulnerabilityKnownExploitedFactKind, chain.VulnerabilitySuppressionFactKind:
			cveIDs = extractEnvelopeCVEIDs(env, cveIDs)
		case chain.VulnerabilityAffectedPackageFactKind:
			pkg, err := supplyChainAffectedPackageFromEnvelope(env)
			if err != nil {
				continue
			}
			if pkg.CVEID != "" {
				cveIDs = append(cveIDs, pkg.CVEID)
			}
			eco := string(packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(pkg.Ecosystem)))
			src := classifyAffectedPackageAdvisorySource(pkg)
			for _, key := range affectedPackageConsumptionKeys(pkg) {
				addPkg(VulnCatalogPackageKey{FactID: env.FactID, CVEID: pkg.CVEID, AdvisoryID: pkg.AdvisoryID, KeyKind: CatalogAssetKeyKindManifestName, Ecosystem: eco, LookupKey: normalizeManifestLookupKey(key), Source: src})
			}
			if canon := canonicalSupplyChainAffectedPackageID(pkg.PackageID, pkg.PURL); canon != "" {
				addPkg(VulnCatalogPackageKey{FactID: env.FactID, CVEID: pkg.CVEID, AdvisoryID: pkg.AdvisoryID, KeyKind: CatalogAssetKeyKindPackageID, LookupKey: canon, Source: src})
			}
			if raw := strings.TrimSpace(pkg.PackageID); raw != "" {
				addPkg(VulnCatalogPackageKey{FactID: env.FactID, CVEID: pkg.CVEID, AdvisoryID: pkg.AdvisoryID, KeyKind: CatalogAssetKeyKindPackageID, LookupKey: raw, Source: src})
			}
			if pk := purlPackageKey(pkg.PURL); pk != "" {
				addPkg(VulnCatalogPackageKey{FactID: env.FactID, CVEID: pkg.CVEID, AdvisoryID: pkg.AdvisoryID, KeyKind: CatalogAssetKeyKindPURLKey, LookupKey: pk, Source: src})
			}
			if src != "" && isOSAffectedPackage(pkg.Ecosystem, pkg.PURL) {
				for _, key := range affectedOSPackageLookupKeys(pkg) {
					addPkg(VulnCatalogPackageKey{FactID: env.FactID, CVEID: pkg.CVEID, AdvisoryID: pkg.AdvisoryID, KeyKind: CatalogAssetKeyKindOSLookup, Ecosystem: src, LookupKey: key, Source: src})
				}
			}
		case chain.VulnerabilityAffectedProductFactKind:
			product, err := supplyChainAffectedProductFromEnvelope(env)
			if err != nil {
				continue
			}
			if product.CVEID != "" {
				cveIDs = append(cveIDs, product.CVEID)
			}
			if !product.Vulnerable || product.Negated() || product.Criteria == "" {
				continue
			}
			parsed, ok := parseCPE23(product.Criteria)
			if !ok {
				continue
			}
			pKey := cpe23ProductKey(parsed)
			dk := cpeDedupKey{env.FactID, pKey}
			if _, dup := cpeSeen[dk]; dup {
				continue
			}
			cpeSeen[dk] = struct{}{}
			cpeKeys = append(cpeKeys, VulnCatalogCPEKey{
				FactID:            env.FactID,
				CVEID:             product.CVEID,
				AdvisoryID:        payloadcore.PayloadStr(env.Payload, "advisory_id"),
				CPEProductKey:     pKey,
				Criteria:          strings.ToLower(strings.TrimSpace(product.Criteria)),
				UnboundedWildcard: isCPEWildcard(parsed.version) && !affectedProductHasVersionBounds(product),
			})
		}
	}
	slices.SortFunc(pkgKeys, func(a, b VulnCatalogPackageKey) int {
		return cmp.Or(cmp.Compare(a.FactID, b.FactID), cmp.Compare(a.KeyKind, b.KeyKind), cmp.Compare(a.Ecosystem, b.Ecosystem), cmp.Compare(a.LookupKey, b.LookupKey))
	})
	slices.SortFunc(cpeKeys, func(a, b VulnCatalogCPEKey) int {
		return cmp.Or(cmp.Compare(a.FactID, b.FactID), cmp.Compare(a.CPEProductKey, b.CPEProductKey))
	})
	return pkgKeys, cpeKeys, payloadcore.UniqueSortedStrings(cveIDs)
}

// ExtractAssetKeys derives normalized asset_dependency_keys and asset_cpe_keys
// rows from an owned asset scope's effective envelopes (#11943 Stage 2B-1).
func ExtractAssetKeys(envelopes []facts.Envelope) ([]AssetDependencyKey, []AssetCPEKey) {
	depSeen := make(map[AssetDependencyKey]struct{})
	var depKeys []AssetDependencyKey
	addDep := func(kind, eco, key string) {
		key = strings.TrimSpace(key)
		if kind == "" || key == "" {
			return
		}
		k := AssetDependencyKey{KeyKind: kind, Ecosystem: eco, LookupKey: key}
		if _, dup := depSeen[k]; dup {
			return
		}
		depSeen[k] = struct{}{}
		depKeys = append(depKeys, k)
	}
	cpeSeen := make(map[[2]string]struct{})
	var cpeKeys []AssetCPEKey
	addCPE := func(rawCPE, ver string) {
		appendAssetCPEKeyRaw(&cpeKeys, cpeSeen, rawCPE, ver)
	}
	appendManifestAndHostAssetKeys(envelopes, addDep, addCPE)
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		switch env.FactKind {
		case correlation.PackageConsumptionFactKind, chain.VulnerabilityGoModuleEvidenceFactKind, chain.PackageRegistryPackageFactKind:
			rawPkg := payloadcore.PayloadStr(env.Payload, "package_id")
			rawPURL := payloadcore.PayloadStr(env.Payload, "purl")
			if canon := canonicalSupplyChainAffectedPackageID(rawPkg, rawPURL); canon != "" {
				addDep(CatalogAssetKeyKindPackageID, "", canon)
			}
			addDep(CatalogAssetKeyKindPackageID, "", rawPkg)
			if pk := purlPackageKey(rawPURL); pk != "" {
				addDep(CatalogAssetKeyKindPURLKey, "", pk)
			}
		case chain.SBOMComponentFactKind:
			comp, err := supplyChainSBOMComponentFromEnvelope(env)
			if err != nil {
				continue
			}
			if canon := canonicalSupplyChainAffectedPackageID(comp.PackageID, comp.PURL); canon != "" {
				addDep(CatalogAssetKeyKindPackageID, "", canon)
			}
			addDep(CatalogAssetKeyKindPackageID, "", comp.PackageID)
			if pk := purlPackageKey(comp.PURL); pk != "" {
				addDep(CatalogAssetKeyKindPURLKey, "", pk)
			}
			if comp.CPE != "" {
				ver, _ := sbomComponentEffectiveVersion(comp)
				addCPE(comp.CPE, ver)
			}
		case chain.VulnerabilityOSPackageFactKind:
			osPkg, err := supplyChainOSPackageFromEnvelope(env)
			if err != nil || osPkg.PackageID == "" || osPkg.VendorAdvisorySource == "" || osPkg.RepositoryClass != "vendor" {
				continue
			}
			vendor := osPkg.VendorAdvisorySource
			addDep(CatalogAssetKeyKindOSLookup, vendor, osPkg.PackageID)
			if pk := purlPackageKey(osPkg.PURL); pk != "" {
				addDep(CatalogAssetKeyKindOSLookup, vendor, pk)
			}
			if src := InstalledOSPackageSourceKey(osPkg.PURL, osPkg.SourcePackage); src != "" {
				addDep(CatalogAssetKeyKindOSLookup, vendor, src)
			}
		case facts.SecurityAlertRepositoryAlertFactKind:
			addDep(CatalogAssetKeyKindPackageID, "", payloadcore.PayloadStr(env.Payload, "package_id"))
			if pkg, ok := supplyChainImpactManifestDependencyPackage(env); ok {
				eco := string(packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(pkg.Ecosystem)))
				for _, key := range affectedPackageConsumptionKeys(pkg) {
					addDep(CatalogAssetKeyKindManifestName, eco, normalizeManifestLookupKey(key))
				}
			}
		}
	}
	slices.SortFunc(depKeys, func(a, b AssetDependencyKey) int {
		return cmp.Or(cmp.Compare(a.KeyKind, b.KeyKind), cmp.Compare(a.Ecosystem, b.Ecosystem), cmp.Compare(a.LookupKey, b.LookupKey))
	})
	slices.SortFunc(cpeKeys, func(a, b AssetCPEKey) int {
		return cmp.Or(cmp.Compare(a.CPEProductKey, b.CPEProductKey), cmp.Compare(a.CPE, b.CPE))
	})
	return depKeys, cpeKeys
}

func extractEnvelopeCVEIDs(env facts.Envelope, out []string) []string {
	switch env.FactKind {
	case chain.VulnerabilityCVEFactKind:
		if id := supplyChainCVEID(env.Payload); id != "" {
			out = append(out, id)
		}
		out = appendUpstreamCVEKeys(out, env.Payload)
		out = appendAliasIDs(out, env.Payload)
	case chain.VulnerabilityEPSSScoreFactKind, chain.VulnerabilityKnownExploitedFactKind:
		if id := payloadcore.FirstNonBlank(supplyChainCVEID(env.Payload), payloadcore.PayloadStr(env.Payload, "cve")); id != "" {
			out = append(out, id)
		}
	case chain.VulnerabilitySuppressionFactKind:
		if scopeMap := payloadcore.PayloadMap(env.Payload, "scope"); scopeMap != nil {
			if id := payloadcore.PayloadStr(scopeMap, "cve_id"); id != "" {
				out = append(out, id)
			}
		}
	case chain.VulnerabilityAffectedPackageFactKind, chain.VulnerabilityAffectedProductFactKind:
		if id := supplyChainCVEID(env.Payload); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// ExtractVulnInvalidationCVEIDs returns CVE/advisory IDs referenced by both
// live and tombstoned vulnerability, EPSS, KEV, and suppression envelopes so
// retractions trigger asset invalidation.
func ExtractVulnInvalidationCVEIDs(envelopes []facts.Envelope) []string {
	var cveIDs []string
	for _, env := range envelopes {
		cveIDs = extractEnvelopeCVEIDs(env, cveIDs)
	}
	return payloadcore.UniqueSortedStrings(cveIDs)
}

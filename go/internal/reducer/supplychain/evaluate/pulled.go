// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"strings"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
	"golang.org/x/mod/module"
)

// Cpe23ProductKey executes supply-chain reducer logic in the evaluate package.
func Cpe23ProductKey(p version.ParsedCPE23) string {
	return strings.ToLower(p.Part) + ":" + strings.ToLower(p.Vendor) + ":" + strings.ToLower(p.Product)
}

// OrderedStrings forwards to [payloadcore.OrderedStrings].
func OrderedStrings(values []string) []string {
	return payloadcore.OrderedStrings(values)
}

// NormalizeManifestLookupKey converts the in-memory NUL-delimited
// correlation.PackageConsumptionKeys form ("<eco>\x00<name>") into a
// PostgreSQL UTF-8-safe string ("<eco>:<name>") because PG TEXT rejects 0x00.
func NormalizeManifestLookupKey(key string) string {
	return strings.ReplaceAll(key, "\x00", ":")
}

// SupplyChainImpactLogicalIdentity executes supply-chain reducer logic in the evaluate package.
func SupplyChainImpactLogicalIdentity(finding scfinding.SupplyChainImpactFinding) map[string]any {
	identity := map[string]any{
		"cve_id":            strings.TrimSpace(finding.CVEID),
		"advisory_id":       strings.TrimSpace(finding.AdvisoryID),
		"package_id":        strings.TrimSpace(finding.PackageID),
		"purl":              strings.TrimSpace(finding.PURL),
		"product_criteria":  strings.TrimSpace(finding.ProductCriteria),
		"match_criteria_id": strings.TrimSpace(finding.MatchCriteriaID),
		"observed_version":  strings.TrimSpace(finding.ObservedVersion),
		"requested_range":   strings.TrimSpace(finding.RequestedRange),
		"impact_status":     strings.TrimSpace(string(finding.Status)),
		"subject_digest":    strings.TrimSpace(finding.SubjectDigest),
		"repository_id":     strings.TrimSpace(finding.RepositoryID),
	}
	if finding.ScanTargetID != "" {
		identity["scan_target_id"] = strings.TrimSpace(finding.ScanTargetID)
	}
	if strings.TrimSpace(finding.SubjectDigest) == "" {
		if strings.TrimSpace(finding.SubjectID) != "" {
			identity["subject_id"] = strings.TrimSpace(finding.SubjectID)
		}
		if strings.TrimSpace(finding.HostInstanceID) != "" {
			identity["host_instance_id"] = strings.TrimSpace(finding.HostInstanceID)
		}
	}
	return identity
}

// SecurityAlertIsClosedProviderState executes supply-chain reducer logic in the evaluate package.
func SecurityAlertIsClosedProviderState(providerState string) bool {
	switch strings.ToLower(strings.TrimSpace(providerState)) {
	case "dismissed", "auto_dismissed", "fixed":
		return true
	default:
		return false
	}
}

// CatalogAssetKeyKindManifestName defines a supply-chain domain constant in the evaluate package.
const

// Closed key_kind vocabulary shared across vuln_catalog_package_index and
// asset_dependency_keys (#11943 Stage 2B-1).

CatalogAssetKeyKindManifestName = "manifest_name"

// CanonicalGoManifestPackageIdentity projects one manifest dependency onto
// the canonical go package identity the vulnerability.affected_package rows
// carry (eshu-hq/eshu#10032 shape A): gomod://proxy.golang.org/<module> and
// the versionless pkg:golang/<module> purl. Only the go ecosystem seeds the
// package arms; every other ecosystem keeps the repository-only behavior,
// and an unparseable name seeds nothing (fail closed). The identity is
// versionless on purpose: advisory rows carry no @version, so a versioned
// purl would never match the exact-match key probes.
func CanonicalGoManifestPackageIdentity(dependency correlation.PackageManifestDependency) (string, string) {
	if packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(dependency.PackageManager)) != packageidentity.EcosystemGoModule {
		return "", ""
	}
	name := strings.TrimSpace(dependency.DependencyName)
	// module.CheckPath is the go tool's own module-path rule: it accepts
	// every real module shape (dotted hosts, uppercase orgs, /vN suffixes)
	// and rejects garbage Normalize would otherwise pass through, so an
	// unparseable name seeds nothing (fail closed).
	if err := module.CheckPath(name); err != nil {
		return "", ""
	}
	identity, err := packageidentity.Normalize(packageidentity.RawIdentity{
		Ecosystem: packageidentity.EcosystemGoModule,
		Registry:  packageidentity.DefaultRegistry(packageidentity.EcosystemGoModule),
		RawName:   name,
	})
	if err != nil || identity.PackageID == "" || identity.PURL == "" {
		return "", ""
	}
	return identity.PackageID, identity.PURL
}

// CatalogAssetKeyKindPackageID defines a supply-chain domain constant in the evaluate package.
const CatalogAssetKeyKindPackageID = "package_id"

// AssetCPEKey is one normalized active asset CPE 2.3 lookup row stored in
// asset_cpe_keys (#11943 Stage 2B-1).
type AssetCPEKey = contractsupply.AssetCPEKey

// SupplyChainAffectedPackageNameCandidates executes supply-chain reducer logic in the evaluate package.
func SupplyChainAffectedPackageNameCandidates(pkg supplychainmodel.AffectedPackage) []string {
	candidates := []string{pkg.Name}
	candidates = append(candidates, reach.PackageNameFromPURL(pkg.PURL))
	candidates = append(candidates, reach.PackageNameFromPackageID(pkg.PackageID))
	return payloadcore.UniqueSortedStrings(candidates)
}

// CatalogAssetKeyKindPURLKey defines a supply-chain domain constant in the evaluate package.
const CatalogAssetKeyKindPURLKey = "purl_key"

// OrderedUniqueStrings executes supply-chain reducer logic in the evaluate package.
func OrderedUniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

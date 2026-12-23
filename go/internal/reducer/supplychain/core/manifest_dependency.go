// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/packageidentity"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/cpe"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// supplyChainManifestDependencyBucket pairs one normalized ecosystem with its
// deduplicated, sorted manifest dependency name candidates (#11904).
type supplyChainManifestDependencyBucket struct {
	ecosystem    string
	packageNames []string
}

// loadActivePackageManifestDependencyFacts loads the manifest dependencies
// one pass matches against, and whether the read refused a reached
// delta-active scope's base (#10109). This handler retracts superseded
// findings before it writes, so it reads refusal-aware: a refusal is
// incomplete evidence, not a failed load — the caller marks the pass partial
// (upsert only, retract nothing) and proceeds with no manifest rows. A
// retryable probe failure stays an error so the queue retries it. A loader
// without the seam is a forgotten wire, not an empty manifest set: fail
// closed.
//
// Reads are grouped by normalized ecosystem (#11904) so multi-ecosystem passes
// do not expand into a cross-ecosystem Cartesian probe product or force
// non-Maven package names onto the Maven+SBT query path.
func (h SupplyChainImpactHandler) loadActivePackageManifestDependencyFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
) ([]facts.Envelope, bool, error) {
	buckets := sortedManifestDependencyBuckets(
		supplyChainImpactManifestDependencyNamesByEcosystem(envelopes),
	)
	return h.loadManifestDependencyBuckets(ctx, buckets)
}

// loadScopedPackageManifestDependencyFacts is the #9779 scoped manifest
// stage: the name list derives from the stamped envelopes, unioned with the
// finding-row seeds whose advisories may live cross-scope. Unscoped (nil
// scope) it is the plain stage.
func (h SupplyChainImpactHandler) loadScopedPackageManifestDependencyFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
	filterEnvelopes []facts.Envelope,
	scoped *scopedSupplyChainImpactScope,
) ([]facts.Envelope, bool, error) {
	if scoped == nil {
		return h.loadActivePackageManifestDependencyFacts(ctx, envelopes)
	}
	buckets := sortedManifestDependencyBuckets(
		restrictManifestFilterToScope(
			supplyChainImpactManifestDependencyNamesByEcosystem(filterEnvelopes),
			scoped,
		),
	)
	return h.loadManifestDependencyBuckets(ctx, buckets)
}

// loadManifestDependencyBuckets queries each sorted normalized ecosystem bucket
// sequentially over the shared loader handle (#11904). A refusal or error on
// any bucket aborts immediately; multi-bucket results are deduplicated by
// FactID in deterministic bucket order.
func (h SupplyChainImpactHandler) loadManifestDependencyBuckets(
	ctx context.Context,
	buckets []supplyChainManifestDependencyBucket,
) ([]facts.Envelope, bool, error) {
	if len(buckets) == 0 {
		return nil, false, nil
	}
	loader, ok := h.FactLoader.(correlation.ManifestDependencyRefusingLoader)
	if !ok {
		return nil, false, fmt.Errorf("supply chain impact manifest dependency refusing loader is required")
	}
	if len(buckets) == 1 {
		dependencies, refused, err := loader.ListActivePackageManifestDependencyFactsWithRefusals(
			ctx,
			[]string{buckets[0].ecosystem},
			buckets[0].packageNames,
		)
		if refused {
			return nil, true, nil
		}
		if err != nil {
			return nil, false, factload.ClassifyFactLoadError(err)
		}
		return dependencies, false, nil
	}

	var combined []facts.Envelope
	seenFactIDs := make(map[string]struct{})
	for _, bucket := range buckets {
		dependencies, refused, err := loader.ListActivePackageManifestDependencyFactsWithRefusals(
			ctx,
			[]string{bucket.ecosystem},
			bucket.packageNames,
		)
		if refused {
			return nil, true, nil
		}
		if err != nil {
			return nil, false, factload.ClassifyFactLoadError(err)
		}
		for _, dep := range dependencies {
			if dep.FactID != "" {
				if _, exists := seenFactIDs[dep.FactID]; exists {
					continue
				}
				seenFactIDs[dep.FactID] = struct{}{}
			}
			combined = append(combined, dep)
		}
	}
	return combined, false, nil
}

func supplyChainImpactManifestDependencyNamesByEcosystem(envelopes []facts.Envelope) map[string]map[string]struct{} {
	byEcosystem, _ := supplyChainImpactManifestDependencyParts(envelopes)
	return byEcosystem
}

func supplyChainImpactManifestDependencyParts(envelopes []facts.Envelope) (map[string]map[string]struct{}, []string) {
	byEcosystem := map[string]map[string]struct{}{}
	var packageIDs []string
	var affectedProducts []supplychainmodel.AffectedProduct
	for _, envelope := range envelopes {
		if envelope.IsTombstone {
			continue
		}
		if envelope.FactKind == chain.VulnerabilityAffectedProductFactKind {
			if prod, err := supplyChainAffectedProductFromEnvelope(envelope); err == nil {
				affectedProducts = append(affectedProducts, prod)
			}
			continue
		}
		pkg, ok := supplyChainImpactManifestDependencyPackage(envelope)
		if !ok {
			continue
		}
		ecosystem := packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(pkg.Ecosystem))
		if ecosystem == "" {
			continue
		}
		eco := string(ecosystem)
		names := byEcosystem[eco]
		if names == nil {
			names = map[string]struct{}{}
			byEcosystem[eco] = names
		}
		packageIDs = append(packageIDs, pkg.PackageID)
		for _, name := range supplyChainAffectedPackageNameCandidates(pkg) {
			for _, candidate := range correlation.PackageConsumptionNameCandidates(ecosystem, name) {
				if trimmed := strings.TrimSpace(candidate); trimmed != "" {
					names[trimmed] = struct{}{}
				}
			}
		}
	}
	if len(affectedProducts) > 0 {
		if coords := cpe.CandidateMavenCoordinates(affectedProducts); len(coords) > 0 {
			names := byEcosystem["maven"]
			if names == nil {
				names = map[string]struct{}{}
				byEcosystem["maven"] = names
			}
			for _, coord := range coords {
				if trimmed := strings.TrimSpace(coord); trimmed != "" {
					names[trimmed] = struct{}{}
				}
			}
		}
	}
	return byEcosystem, packageIDs
}

func sortedManifestDependencyBuckets(byEcosystem map[string]map[string]struct{}) []supplyChainManifestDependencyBucket {
	if len(byEcosystem) == 0 {
		return nil
	}
	ecosystems := make([]string, 0, len(byEcosystem))
	for eco, names := range byEcosystem {
		if eco == "" || len(names) == 0 {
			continue
		}
		ecosystems = append(ecosystems, eco)
	}
	slices.Sort(ecosystems)
	buckets := make([]supplyChainManifestDependencyBucket, 0, len(ecosystems))
	for _, eco := range ecosystems {
		names := setKeys(byEcosystem[eco])
		if len(names) == 0 {
			continue
		}
		buckets = append(buckets, supplyChainManifestDependencyBucket{
			ecosystem:    eco,
			packageNames: names,
		})
	}
	return buckets
}

func supplyChainImpactManifestDependencyFilter(envelopes []facts.Envelope) correlation.PackageManifestDependencyFactFilter {
	byEcosystem, packageIDs := supplyChainImpactManifestDependencyParts(envelopes)
	ecosystems := make([]string, 0, len(byEcosystem))
	var names []string
	for eco, ecoNames := range byEcosystem {
		ecosystems = append(ecosystems, eco)
		for name := range ecoNames {
			names = append(names, name)
		}
	}
	return correlation.PackageManifestDependencyFactFilter{
		Ecosystems:   payloadcore.UniqueSortedStrings(ecosystems),
		PackageNames: payloadcore.UniqueSortedStrings(names),
		PackageIDs:   payloadcore.UniqueSortedStrings(packageIDs),
	}
}

// supplyChainImpactManifestDependencyPackage is a best-effort filter-hint
// helper (feeding the follow-up manifest-dependency query filter), not the
// authoritative decode path — buildSupplyChainImpactIndex is. A
// vulnerability.affected_package fact that fails typed decode here reports
// "not usable as a filter hint" (ok=false) rather than quarantining; the
// authoritative index build still quarantines and reports it as an
// input_invalid dead-letter.
func supplyChainImpactManifestDependencyPackage(envelope facts.Envelope) (supplychainmodel.AffectedPackage, bool) {
	switch envelope.FactKind {
	case chain.VulnerabilityAffectedPackageFactKind:
		pkg, err := supplyChainAffectedPackageFromEnvelope(envelope)
		if err != nil {
			return supplychainmodel.AffectedPackage{}, false
		}
		return pkg, true
	case facts.SecurityAlertRepositoryAlertFactKind:
		providerState := strings.ToLower(payloadcore.PayloadStr(envelope.Payload, "provider_state"))
		if securityAlertIsClosedProviderState(providerState) {
			return supplychainmodel.AffectedPackage{}, false
		}
		return supplyChainAffectedPackageFromSecurityAlert(securityalert.ProviderSecurityAlert{
			SecurityAlertReconciliationDecision: securityalert.SecurityAlertReconciliationDecision{
				ProviderAlertFactID: envelope.FactID,
				Provider:            payloadcore.PayloadStr(envelope.Payload, "provider"),
				ProviderAlertID:     payloadcore.PayloadStr(envelope.Payload, "provider_alert_id"),
				ProviderState:       providerState,
				RepositoryID:        payloadcore.PayloadStr(envelope.Payload, "repository_id"),
				PackageID:           payloadcore.PayloadStr(envelope.Payload, "package_id"),
				Ecosystem:           payloadcore.PayloadStr(envelope.Payload, "ecosystem"),
				PackageName:         payloadcore.PayloadStr(envelope.Payload, "package_name"),
				GHSAIDs:             payloadcore.PayloadStrings(envelope.Payload, "ghsa_id", "ghsa_ids"),
				CVEIDs:              payloadcore.PayloadStrings(envelope.Payload, "cve_id", "cve_ids"),
				VulnerableRange:     payloadcore.PayloadStr(envelope.Payload, "vulnerable_range"),
				PatchedVersion:      payloadcore.PayloadStr(envelope.Payload, "patched_version"),
			},
		}), true
	default:
		return supplychainmodel.AffectedPackage{}, false
	}
}

func supplyChainAffectedPackageNameCandidates(pkg supplychainmodel.AffectedPackage) []string {
	candidates := []string{pkg.Name}
	candidates = append(candidates, packageNameFromPURL(pkg.PURL))
	candidates = append(candidates, packageNameFromPackageID(pkg.PackageID))
	return payloadcore.UniqueSortedStrings(candidates)
}

// packageNameFromPURL forwards to [payloadcore.PackageNameFromPURL].
func packageNameFromPURL(raw string) string {
	return payloadcore.PackageNameFromPURL(raw)
}

// packageNameFromPackageID forwards to [payloadcore.PackageNameFromPackageID].
func packageNameFromPackageID(raw string) string {
	return payloadcore.PackageNameFromPackageID(raw)
}

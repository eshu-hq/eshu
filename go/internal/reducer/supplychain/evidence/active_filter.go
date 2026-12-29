// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// AppendUniqueSupplyChainImpactFacts executes supply-chain reducer logic in the evidence package.
func AppendUniqueSupplyChainImpactFacts(envelopes []facts.Envelope, active ...facts.Envelope) []facts.Envelope {
	if len(active) == 0 {
		return envelopes
	}
	seen := make(map[string]struct{}, len(envelopes)+len(active))
	for _, envelope := range envelopes {
		// A fold's files left the pass as decoded envelopes but are still
		// present: a later stage must not append one of them again (#9781).
		if fold := reach.FileReachabilityFoldFromDigest(envelope); fold != nil {
			for factID := range fold.Seen {
				seen[factID] = struct{}{}
			}
		}
		if envelope.FactID == "" {
			continue
		}
		seen[envelope.FactID] = struct{}{}
	}
	for _, envelope := range active {
		if envelope.FactID == "" {
			envelopes = append(envelopes, envelope)
			continue
		}
		if _, ok := seen[envelope.FactID]; ok {
			continue
		}
		seen[envelope.FactID] = struct{}{}
		envelopes = append(envelopes, envelope)
	}
	return envelopes
}

// SupplyChainImpactFollowUpFilter executes supply-chain reducer logic in the evidence package.
func SupplyChainImpactFollowUpFilter(
	requested SupplyChainImpactFactFilter,
	current SupplyChainImpactFactFilter,
) SupplyChainImpactFactFilter {
	return SupplyChainImpactFactFilter{
		PackageIDs:          missingStringValues(current.PackageIDs, requested.PackageIDs),
		SeedPackageIDs:      missingStringValues(current.SeedPackageIDs, requested.SeedPackageIDs),
		PURLs:               missingStringValues(current.PURLs, requested.PURLs),
		SeedPURLs:           missingStringValues(current.SeedPURLs, requested.SeedPURLs),
		CVEIDs:              missingStringValues(current.CVEIDs, requested.CVEIDs),
		UpstreamCVEIDs:      missingStringValues(current.UpstreamCVEIDs, requested.UpstreamCVEIDs),
		AliasIDs:            missingStringValues(current.AliasIDs, requested.AliasIDs),
		AdvisoryIDs:         missingStringValues(current.AdvisoryIDs, requested.AdvisoryIDs),
		SubjectDigests:      missingStringValues(current.SubjectDigests, requested.SubjectDigests),
		DocumentIDs:         missingStringValues(current.DocumentIDs, requested.DocumentIDs),
		ProductCriteria:     missingStringValues(current.ProductCriteria, requested.ProductCriteria),
		SeedProductCriteria: missingStringValues(current.SeedProductCriteria, requested.SeedProductCriteria),
		RepositoryIDs:       missingStringValues(current.RepositoryIDs, requested.RepositoryIDs),
		FileRepositoryIDs:   missingStringValues(current.FileRepositoryIDs, requested.FileRepositoryIDs),
		ImageRefs:           missingStringValues(current.ImageRefs, requested.ImageRefs),
		AssetOwnedOnly:      requested.AssetOwnedOnly || current.AssetOwnedOnly,
		OwnerScopeID:        payloadcore.FirstNonBlank(requested.OwnerScopeID, current.OwnerScopeID),
	}
}

// MergeSupplyChainImpactFactFilters executes supply-chain reducer logic in the evidence package.
func MergeSupplyChainImpactFactFilters(filters ...SupplyChainImpactFactFilter) SupplyChainImpactFactFilter {
	var merged SupplyChainImpactFactFilter
	for _, filter := range filters {
		merged.PackageIDs = append(merged.PackageIDs, filter.PackageIDs...)
		merged.SeedPackageIDs = append(merged.SeedPackageIDs, filter.SeedPackageIDs...)
		merged.PURLs = append(merged.PURLs, filter.PURLs...)
		merged.SeedPURLs = append(merged.SeedPURLs, filter.SeedPURLs...)
		merged.CVEIDs = append(merged.CVEIDs, filter.CVEIDs...)
		merged.UpstreamCVEIDs = append(merged.UpstreamCVEIDs, filter.UpstreamCVEIDs...)
		merged.AliasIDs = append(merged.AliasIDs, filter.AliasIDs...)
		merged.AdvisoryIDs = append(merged.AdvisoryIDs, filter.AdvisoryIDs...)
		merged.SubjectDigests = append(merged.SubjectDigests, filter.SubjectDigests...)
		merged.DocumentIDs = append(merged.DocumentIDs, filter.DocumentIDs...)
		merged.ProductCriteria = append(merged.ProductCriteria, filter.ProductCriteria...)
		merged.SeedProductCriteria = append(merged.SeedProductCriteria, filter.SeedProductCriteria...)
		merged.RepositoryIDs = append(merged.RepositoryIDs, filter.RepositoryIDs...)
		merged.FileRepositoryIDs = append(merged.FileRepositoryIDs, filter.FileRepositoryIDs...)
		merged.ImageRefs = append(merged.ImageRefs, filter.ImageRefs...)
		if filter.AssetOwnedOnly {
			merged.AssetOwnedOnly = true
		}
		if merged.OwnerScopeID == "" && strings.TrimSpace(filter.OwnerScopeID) != "" {
			merged.OwnerScopeID = strings.TrimSpace(filter.OwnerScopeID)
		}
	}
	return SupplyChainImpactFactFilter{
		PackageIDs:          payloadcore.UniqueSortedStrings(merged.PackageIDs),
		SeedPackageIDs:      payloadcore.UniqueSortedStrings(merged.SeedPackageIDs),
		PURLs:               payloadcore.UniqueSortedStrings(merged.PURLs),
		SeedPURLs:           payloadcore.UniqueSortedStrings(merged.SeedPURLs),
		CVEIDs:              payloadcore.UniqueSortedStrings(merged.CVEIDs),
		UpstreamCVEIDs:      payloadcore.UniqueSortedStrings(merged.UpstreamCVEIDs),
		AliasIDs:            payloadcore.UniqueSortedStrings(merged.AliasIDs),
		AdvisoryIDs:         payloadcore.UniqueSortedStrings(merged.AdvisoryIDs),
		SubjectDigests:      payloadcore.UniqueSortedStrings(merged.SubjectDigests),
		DocumentIDs:         payloadcore.UniqueSortedStrings(merged.DocumentIDs),
		ProductCriteria:     payloadcore.UniqueSortedStrings(merged.ProductCriteria),
		SeedProductCriteria: payloadcore.UniqueSortedStrings(merged.SeedProductCriteria),
		RepositoryIDs:       payloadcore.UniqueSortedStrings(merged.RepositoryIDs),
		FileRepositoryIDs:   payloadcore.UniqueSortedStrings(merged.FileRepositoryIDs),
		ImageRefs:           payloadcore.UniqueSortedStrings(merged.ImageRefs),
		AssetOwnedOnly:      merged.AssetOwnedOnly,
		OwnerScopeID:        merged.OwnerScopeID,
	}
}

// missingStringValues forwards to [payloadcore.MissingStrings].
func missingStringValues(current []string, initial []string) []string {
	return payloadcore.MissingStrings(current, initial)
}

// SupplyChainImpactFilter executes supply-chain reducer logic in the evidence package.
func SupplyChainImpactFilter(envelopes []facts.Envelope) SupplyChainImpactFactFilter {
	return SupplyChainImpactFilterForProductRange(envelopes, "", nil, nil, false)
}

// SupplyChainImpactFilterForProductRange executes supply-chain reducer logic in the evidence package.
func SupplyChainImpactFilterForProductRange(
	envelopes []facts.Envelope,
	ownScopeID string,
	initialIDs map[string]struct{},
	rangeStats *ProductRangeFilterStats,
	boundEnabled bool,
) SupplyChainImpactFactFilter {
	var packageIDs, purls, cveIDs, digests, documentIDs, productCriteria, repositoryIDs, imageRefs []string
	// advisoryIDs is collected separately from cveIDs because
	// supplyChainCVEID prefers cve_id over advisory_id when both are
	// present. The storage reader uses this independent list for both
	// top-level exact matching and normalized suppression-scope matching.
	var advisoryIDs []string
	// aliasIDs collects the typed aliases lists of loaded vulnerability.cve
	// records: the alias arm the until-stable loop iterates to an
	// alias-closed fixed point (#10407).
	var aliasIDs []string
	// signalCVEIDs is the CVE ids of facts that only describe a CVE. They reach
	// cveIDs after the loop, unless a record's upstream list is why they are here.
	var upstreamKeys, signalCVEIDs []string
	var wildcardProducts []facts.Envelope
	var manifestDeps []correlation.PackageManifestDependency
	hasContentEntity := false
	for _, envelope := range envelopes {
		switch envelope.FactKind {
		case chain.VulnerabilityCVEFactKind:
			cveIDs = append(cveIDs, suppress.SupplyChainCVEID(envelope.Payload))
			advisoryIDs = append(advisoryIDs, payloadcore.PayloadStr(envelope.Payload, "advisory_id"))
			upstreamKeys = appendUpstreamCVEKeys(upstreamKeys, envelope.Payload)
			aliasIDs = appendAliasIDs(aliasIDs, envelope.Payload)
		case chain.VulnerabilityAffectedPackageFactKind:
			purl := payloadcore.PayloadStr(envelope.Payload, "purl")
			packageIDs = append(packageIDs, advisory.CanonicalSupplyChainAffectedPackageID(payloadcore.PayloadStr(envelope.Payload, "package_id"), purl))
			purls = append(purls, purl)
			cveIDs = append(cveIDs, suppress.SupplyChainCVEID(envelope.Payload))
			advisoryIDs = append(advisoryIDs, payloadcore.PayloadStr(envelope.Payload, "advisory_id"))
		case chain.VulnerabilityAffectedProductFactKind:
			criteria := payloadcore.PayloadStr(envelope.Payload, "criteria")
			if version.IsWildcardVersionCPE23(criteria) {
				wildcardProducts = append(wildcardProducts, envelope)
				continue
			}
			cveIDs = append(cveIDs, suppress.SupplyChainCVEID(envelope.Payload))
			advisoryIDs = append(advisoryIDs, payloadcore.PayloadStr(envelope.Payload, "advisory_id"))
			if finding.PayloadBool(envelope.Payload, "vulnerable") {
				productCriteria = append(productCriteria, criteria)
			}
		case chain.VulnerabilityEPSSScoreFactKind, chain.VulnerabilityKnownExploitedFactKind:
			signalCVEIDs = append(signalCVEIDs, suppress.SupplyChainCVEID(envelope.Payload))
		case chain.VulnerabilitySuppressionFactKind:
			if scope := payloadcore.PayloadMap(envelope.Payload, "scope"); scope != nil {
				signalCVEIDs = append(signalCVEIDs, payloadcore.PayloadStr(scope, "cve_id"))
				advisoryIDs = append(advisoryIDs, payloadcore.PayloadStr(scope, "advisory_id"))
				packageIDs = append(packageIDs, payloadcore.PayloadStr(scope, "package_id"))
				purls = append(purls, payloadcore.PayloadStr(scope, "purl"))
				digests = append(digests, payloadcore.PayloadStr(scope, "subject_digest"))
				repositoryIDs = append(repositoryIDs, payloadcore.PayloadStr(scope, "repository_id"))
			}
		case chain.VulnerabilityGoModuleEvidenceFactKind:
			packageIDs = append(packageIDs, payloadcore.PayloadStr(envelope.Payload, "package_id"))
			repositoryIDs = append(repositoryIDs, payloadcore.PayloadStr(envelope.Payload, "repository_id"))
		case chain.VulnerabilityGoCallReachabilityFactKind:
			cveIDs = append(cveIDs, payloadcore.PayloadStr(envelope.Payload, "osv_id"))
			repositoryIDs = append(repositoryIDs, payloadcore.PayloadStr(envelope.Payload, "repository_id"))
		case facts.SecurityAlertRepositoryAlertFactKind:
			if evaluate.SecurityAlertIsClosedProviderState(payloadcore.PayloadStr(envelope.Payload, "provider_state")) {
				continue
			}
			packageIDs = append(packageIDs, payloadcore.PayloadStr(envelope.Payload, "package_id"))
			cveIDs = append(cveIDs, payloadcore.PayloadStrings(envelope.Payload, "cve_id", "cve_ids")...)
			repositoryIDs = append(repositoryIDs, payloadcore.PayloadStr(envelope.Payload, "repository_id"))
		case chain.PackageRegistryPackageFactKind:
			packageIDs = append(packageIDs, payloadcore.PayloadStr(envelope.Payload, "package_id"))
		case correlation.PackageConsumptionFactKind:
			packageIDs = append(packageIDs, payloadcore.PayloadStr(envelope.Payload, "package_id"))
			repositoryIDs = append(repositoryIDs, payloadcore.PayloadStr(envelope.Payload, "repository_id"))
		case factload.FactKindContentEntity:
			hasContentEntity = true
		case "aws_ssm_host_application":
			productCriteria = append(productCriteria, evaluate.HostAndManifestWildcardProbes(envelope)...)
		case chain.SBOMComponentFactKind:
			packageIDs = append(packageIDs, payloadcore.PayloadStr(envelope.Payload, "package_id"))
			purls = append(purls, payloadcore.PayloadStr(envelope.Payload, "purl"))
			documentIDs = append(documentIDs, payloadcore.PayloadStr(envelope.Payload, "document_id"))
			productCriteria = append(productCriteria, payloadcore.PayloadStr(envelope.Payload, "cpe"))
			productCriteria = append(productCriteria, evaluate.SbomComponentWildcardProductCriteria(envelope)...)
		case reducercontract.SBOMAttestationAttachmentFactKind:
			digests = append(digests, payloadcore.PayloadStr(envelope.Payload, "subject_digest"))
			documentIDs = append(documentIDs, payloadcore.PayloadStr(envelope.Payload, "document_id"))
		case reducercontract.ContainerImageIdentityFactKind:
			digests = append(digests, payloadcore.PayloadStr(envelope.Payload, "digest"))
			repositoryIDs = append(repositoryIDs, payloadcore.PayloadStr(envelope.Payload, "repository_id"))
			imageRefs = append(imageRefs, payloadcore.PayloadStr(envelope.Payload, "image_ref"))
		case facts.ScannerWorkerAnalysisFactKind:
			// Feeds loadSupplyChainImpactResolvedDigestEvidenceFacts (issue
			// #5464): the scanner-analysis-scope stage only learns an
			// os_package's real scanned digest after the original
			// active-evidence stage already ran, so that digest/image_ref
			// must be re-derived from the analysis envelope itself here,
			// rather than from a case this switch already has for some
			// other fact kind.
			digests = append(digests, payloadcore.PayloadStr(envelope.Payload, "image_digest"))
			imageRefs = append(imageRefs, payloadcore.PayloadStr(envelope.Payload, "image_reference"))
		case chain.OCIImageManifestFactKind, chain.OCIImageIndexFactKind:
			digests = append(digests, payloadcore.PayloadStr(envelope.Payload, "digest"))
			repositoryIDs = append(repositoryIDs, payloadcore.OCIRepositoryID(envelope.Payload))
			imageRefs = append(imageRefs, ociRegistryImageRef(envelope.Payload, payloadcore.PayloadStr(envelope.Payload, "source_tag")))
		case chain.OCIImageTagObservationFactKind:
			digests = append(
				digests,
				payloadcore.PayloadStr(envelope.Payload, "resolved_digest"),
				payloadcore.PayloadStr(envelope.Payload, "digest"),
			)
			repositoryIDs = append(repositoryIDs, payloadcore.OCIRepositoryID(envelope.Payload))
			imageRefs = append(
				imageRefs,
				payloadcore.PayloadStr(envelope.Payload, "image_ref"),
				ociRegistryImageRef(envelope.Payload, payloadcore.PayloadStr(envelope.Payload, "tag")),
			)
		case chain.OCIImageReferrerFactKind:
			digests = append(
				digests,
				payloadcore.PayloadStr(envelope.Payload, "subject_digest"),
				payloadcore.PayloadStr(envelope.Payload, "referrer_digest"),
			)
			repositoryIDs = append(repositoryIDs, payloadcore.OCIRepositoryID(envelope.Payload))
		case cicdrun.CICDRunCorrelationFactKind:
			digests = append(digests, payloadcore.PayloadStr(envelope.Payload, "artifact_digest"))
			repositoryIDs = append(repositoryIDs, payloadcore.PayloadStr(envelope.Payload, "repository_id"))
			imageRefs = append(imageRefs, payloadcore.PayloadStr(envelope.Payload, "image_ref"))
		case kubernetescorrelation.KubernetesCorrelationFactKind:
			if kubernetesRuntimeDecisionProvesRuntime(envelope.Payload) {
				digests = append(digests, payloadcore.PayloadStr(envelope.Payload, "source_digest"))
				imageRefs = append(imageRefs, payloadcore.PayloadStr(envelope.Payload, "image_ref"))
			}
		case reducercontract.PlatformMaterializationFactKind, reducercontract.WorkloadIdentityFactKind:
			repositoryIDs = append(repositoryIDs, finding.SupplyChainWorkloadRepositoryID(envelope))
		case reducercontract.ServiceCatalogCorrelationFactKind:
			repositoryIDs = append(repositoryIDs, evaluate.SupplyChainServiceRepositoryID(envelope))
		}
	}
	manifestDeps, repositoryIDs, packageIDs, purls, productCriteria = evaluate.CollectManifestDependencyFilterKeys(
		envelopes, hasContentEntity, repositoryIDs, packageIDs, purls, productCriteria,
	)
	upstreamKeys = payloadcore.UniqueSortedStrings(upstreamKeys)
	cveIDs = appendSignalCVEIDs(cveIDs, signalCVEIDs, upstreamKeys)
	if len(wildcardProducts) > 0 || rangeStats != nil {
		cveIDs, advisoryIDs, productCriteria = ApplyWildcardAffectedProductFilter(
			envelopes, wildcardProducts, ownScopeID, initialIDs, cveIDs, advisoryIDs, aliasIDs, upstreamKeys, productCriteria, rangeStats, boundEnabled,
		)
	}
	sortedCVEIDs := payloadcore.UniqueSortedStrings(cveIDs)
	return SupplyChainImpactFactFilter{
		PackageIDs:        payloadcore.UniqueSortedStrings(packageIDs),
		PURLs:             payloadcore.UniqueSortedStrings(purls),
		CVEIDs:            sortedCVEIDs,
		UpstreamCVEIDs:    missingStringValues(upstreamKeys, sortedCVEIDs),
		AliasIDs:          payloadcore.UniqueSortedStrings(aliasIDs),
		AdvisoryIDs:       payloadcore.UniqueSortedStrings(advisoryIDs),
		SubjectDigests:    payloadcore.UniqueSortedStrings(digests),
		DocumentIDs:       payloadcore.UniqueSortedStrings(documentIDs),
		ProductCriteria:   payloadcore.UniqueSortedStrings(productCriteria),
		RepositoryIDs:     supplyChainImpactRepositoryFilterIDs(repositoryIDs),
		FileRepositoryIDs: SupplyChainImpactParserFileRepositoryIDsFromDeps(envelopes, manifestDeps),
		ImageRefs:         payloadcore.UniqueSortedStrings(imageRefs),
	}
}

// kubernetesRuntimeDecisionProvesRuntime reports whether a
// reducer_kubernetes_correlation decision can prove a digest runs: exact, not
// provenance-only, and resolved by a join mode the RUNS_IMAGE edge promotes.
// Only such a decision widens the load; evaluate.matchingKubernetesRuntime
// applies the same gate, so any other decision could never change a finding.
func kubernetesRuntimeDecisionProvesRuntime(payload map[string]any) bool {
	return payloadcore.PayloadStr(payload, "outcome") == string(kubernetescorrelation.KubernetesCorrelationExact) &&
		!finding.PayloadBool(payload, "provenance_only") &&
		kubernetescorrelation.IsPromotableImageJoinMode(payloadcore.PayloadStr(payload, "join_mode"))
}

// appendAliasIDs adds the advisory ids a record's aliases list names. The
// filter reads the raw payload because it runs before the typed decode;
// blank entries are dropped so the reader never binds an empty probe value.
func appendAliasIDs(ids []string, payload map[string]any) []string {
	for _, entry := range payloadcore.PayloadStrings(payload, "", "aliases") {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			ids = append(ids, trimmed)
		}
	}
	return ids
}

// appendUpstreamCVEKeys adds the group keys a record's upstream list forms, under
// the same rule the grouping pass reads them. The filter reads the raw payload
// because it runs before the typed decode.
func appendUpstreamCVEKeys(keys []string, payload map[string]any) []string {
	if _, ok := payload["upstream"]; !ok {
		return keys
	}
	for _, entry := range payloadcore.PayloadStrings(payload, "", "upstream") {
		if key, ok := advisory.UpstreamCVEKey(entry); ok {
			keys = append(keys, key)
		}
	}
	return keys
}

// appendSignalCVEIDs adds the CVE ids of KEV, EPSS and suppression facts to the
// full CVE arm, except those a loaded record's upstream list names. Those facts
// reached the pass through the upstream arm, and promoting their CVE here would
// load its NVD record and product rows on the next round, the widening the #9914
// shim failed. A signal for any other CVE keeps the full arm, because an EPSS or
// KEV intent re-reads the findings for its CVE through it. upstreamKeys is sorted.
func appendSignalCVEIDs(cveIDs, signalCVEIDs, upstreamKeys []string) []string {
	if len(upstreamKeys) == 0 {
		return append(cveIDs, signalCVEIDs...)
	}
	for _, id := range signalCVEIDs {
		if key, ok := advisory.UpstreamCVEKey(id); ok {
			if _, named := slices.BinarySearch(upstreamKeys, key); named {
				continue
			}
		}
		cveIDs = append(cveIDs, id)
	}
	return cveIDs
}

func supplyChainImpactRepositoryFilterIDs(repositoryIDs []string) []string {
	ids := payloadcore.UniqueSortedStrings(repositoryIDs)
	out := append([]string(nil), ids...)
	for _, repositoryID := range ids {
		repositoryID = strings.TrimSpace(repositoryID)
		if repositoryID != "" && !strings.HasPrefix(repositoryID, scope.GitRepositoryScopePrefix) {
			out = append(out, scope.GitRepositoryScopePrefix+repositoryID)
		}
	}
	return payloadcore.UniqueSortedStrings(out)
}

// Empty handles this operation in the evidence package.
func (f SupplyChainImpactFactFilter) Empty() bool {
	return len(f.PackageIDs) == 0 && len(f.SeedPackageIDs) == 0 && len(f.PURLs) == 0 && len(f.SeedPURLs) == 0 &&
		len(f.CVEIDs) == 0 && len(f.UpstreamCVEIDs) == 0 && len(f.AliasIDs) == 0 && len(f.AdvisoryIDs) == 0 &&
		len(f.SubjectDigests) == 0 && len(f.DocumentIDs) == 0 && len(f.ProductCriteria) == 0 && len(f.SeedProductCriteria) == 0 &&
		len(f.RepositoryIDs) == 0 && len(f.FileRepositoryIDs) == 0 && len(f.ImageRefs) == 0
}

// SupplyChainImpactParserFileRepositoryIDsFromDeps executes supply-chain reducer logic in the evidence package.
func SupplyChainImpactParserFileRepositoryIDsFromDeps(envelopes []facts.Envelope, manifestDeps []correlation.PackageManifestDependency) []string {
	affectedByPackageID, affectedGroups := npmAffectedPackages(envelopes)
	if len(affectedByPackageID) == 0 {
		return nil
	}

	var repositoryIDs []string
	for _, envelope := range envelopes {
		if envelope.FactKind != correlation.PackageConsumptionFactKind {
			continue
		}
		consumption, err := evaluate.SupplyChainConsumptionFromEnvelope(envelope)
		if err != nil {
			continue
		}
		if consumption.RepositoryID == "" {
			continue
		}
		if _, ok := affectedByPackageID[consumption.PackageID]; ok {
			repositoryIDs = append(repositoryIDs, consumption.RepositoryID)
		}
	}

	// affectedGroups is fixed for this call (built once above and never
	// mutated), and manifestAffectedPackageMatches is pure, so the match
	// list is loop-invariant: build it once instead of once per manifest
	// dependency (issue #10972). The inner loop below only tests membership
	// and the result is UniqueSortedStrings-sorted, so per-call map order in
	// the builder cannot change the output.
	matches := evaluate.ManifestAffectedPackageMatches(affectedGroups)
	for _, dependency := range manifestDeps {
		if dependency.RepositoryID == "" {
			continue
		}
		dependencyKeys := evaluate.ManifestDependencyKeySet(dependency)
		if len(dependencyKeys) == 0 {
			continue
		}
		for _, affected := range matches {
			if evaluate.ManifestDependencyMatchesAffectedPackage(dependencyKeys, affected.Keys) {
				repositoryIDs = append(repositoryIDs, dependency.RepositoryID)
				break
			}
		}
	}

	return payloadcore.UniqueSortedStrings(repositoryIDs)
}

func ociRegistryImageRef(payload map[string]any, tag string) string {
	repositoryID := strings.TrimPrefix(payloadcore.OCIRepositoryID(payload), "oci-registry://")
	tag = strings.TrimSpace(tag)
	if repositoryID == "" || tag == "" {
		return ""
	}
	return repositoryID + ":" + tag
}

// npmAffectedPackages is a best-effort filter-hint builder (feeding the
// follow-up manifest-dependency query filter), not the authoritative decode
// path — buildSupplyChainImpactIndex is. A fact that fails typed decode here
// is silently skipped rather than quarantined; the authoritative index build
// still quarantines and reports it as an input_invalid dead-letter.
func npmAffectedPackages(envelopes []facts.Envelope) (map[string]struct{}, map[string][]supplychainmodel.AffectedPackage) {
	byPackageID := map[string]struct{}{}
	groups := map[string][]supplychainmodel.AffectedPackage{}
	for _, envelope := range envelopes {
		if envelope.FactKind != chain.VulnerabilityAffectedPackageFactKind {
			continue
		}
		pkg, err := advisory.SupplyChainAffectedPackageFromEnvelope(envelope)
		if err != nil {
			continue
		}
		if version.NormalizedSupplyChainVersionEcosystem(pkg.Ecosystem) != "npm" {
			continue
		}
		if pkg.PackageID != "" {
			byPackageID[pkg.PackageID] = struct{}{}
		}
		if pkg.CVEID != "" {
			groups[pkg.CVEID] = append(groups[pkg.CVEID], pkg)
		}
	}
	return byPackageID, groups
}

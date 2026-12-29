// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

// SupplyChainImpactFactFilter bounds active evidence loading for one impact
// reducer intent.
type SupplyChainImpactFactFilter struct {
	PackageIDs []string
	// SeedPackageIDs carries the affected_package package_ids of seed
	// vulnerabilities only (#11097). The storage reader binds it to consumer,
	// anchor, and suppression probes alongside PackageIDs, while
	// affected_package_package_id and foreign_key_guard bind PackageIDs alone,
	// so a seeded vulnerability discovers its consumers without pulling
	// unrelated vulnerabilities sharing the package. Nil/empty keeps the prior
	// semantics.
	SeedPackageIDs []string
	PURLs          []string
	// SeedPURLs is the PURL twin of SeedPackageIDs (#11097): bound alongside
	// PURLs for consumer, SBOM, version, and suppression probes, excluded from
	// affected_package_purl and foreign_key_guard.
	SeedPURLs []string
	CVEIDs    []string
	// UpstreamCVEIDs is the CVE ids loaded distro records name in their upstream
	// lists (#9914). They load only the KEV and EPSS facts and the suppressions for
	// those CVEs, never their cve, affected_package or affected_product facts, so
	// an OS finding takes severity only from the record that decided it until the
	// full widening is measured. The arm a CVE takes depends on the loaded set, not
	// on arrival order or the fact that triggered the pass: a CVE with any loaded
	// CVE-keyed fact is in CVEIDs, and one named only by an upstream list is here.
	UpstreamCVEIDs []string
	// AliasIDs is the advisory ids loaded vulnerability.cve records name in
	// their typed aliases lists (#10407). Unlike the upstream arm, alias ids
	// load the full vulnerability.cve facts (identity, status, and edges)
	// for those ids: the until-stable loop iterates them to a fixed point so
	// the grouping pass computes over a closed alias graph. The aliased
	// record's affected_package facts load through the existing package and
	// CVE arms when its CVE key enters the filter on the next round,
	// mirroring the upstream signal arm's discipline (#9994).
	AliasIDs []string
	// AdvisoryIDs binds both the top-level exact-match predicate and the
	// normalized suppression-scope predicate. It is populated alongside
	// CVEIDs because supplyChainCVEID prefers cve_id over advisory_id when
	// both are present.
	AdvisoryIDs     []string
	SubjectDigests  []string
	DocumentIDs     []string
	ProductCriteria []string
	// SeedProductCriteria carries the affected_product criteria of seed-CVE
	// rows only (#11087). The storage reader binds it to the
	// sbom_component_cpe probe alongside ProductCriteria, while the
	// affected_product_criteria probe binds ProductCriteria alone, so a
	// seeded CVE's criteria still discover in-scope components (hop B)
	// without letting a transitive row's criteria pull another CVE's
	// product rows (hop >= 2). Nil/empty keeps the production semantic:
	// ProductCriteria drives both probes, exactly as derived.
	SeedProductCriteria []string
	RepositoryIDs       []string
	FileRepositoryIDs   []string
	ImageRefs           []string
	// FileFold, when set, asks the loader to fold the parser file envelopes it
	// resolves into the fold instead of returning them, so their decoded
	// payloads are not retained for the pass (#9781). A loader that ignores it
	// returns the envelopes and the pass reads them as before. The fold is
	// pass-local state, set per load by the handler and never part of the
	// filter's identity.
	FileFold FileFoldSnapshot
	// PayloadBytesLimit, when positive, is how many raw payload bytes this call
	// may keep decoded before the loader stops fetching more payload pages. The
	// handler sets it to what is left of the pass's byte budget, so the first
	// round, which carries the heaviest branches, is bounded page by page rather
	// than after the load returns (#9781). The page that crosses the limit is
	// kept and the loader returns what it has; the pass is then partial under
	// the evidence_budget cause. Zero means unlimited.
	PayloadBytesLimit int64
	// AssetOwnedOnly restricts active evidence loading to own/attached asset
	// evidence so fleet-wide foreign consumer branches do not consume budget
	// during asset-owned evaluation (#11943 Stage 2B-1).
	AssetOwnedOnly bool
	// OwnerScopeID identifies the owning asset scope when AssetOwnedOnly is set.
	OwnerScopeID string
}

// Empty handles this operation in the evidence package.
func (f SupplyChainImpactFactFilter) Empty() bool {
	return len(f.PackageIDs) == 0 && len(f.SeedPackageIDs) == 0 && len(f.PURLs) == 0 && len(f.SeedPURLs) == 0 &&
		len(f.CVEIDs) == 0 && len(f.UpstreamCVEIDs) == 0 && len(f.AliasIDs) == 0 && len(f.AdvisoryIDs) == 0 &&
		len(f.SubjectDigests) == 0 && len(f.DocumentIDs) == 0 && len(f.ProductCriteria) == 0 && len(f.SeedProductCriteria) == 0 &&
		len(f.RepositoryIDs) == 0 && len(f.FileRepositoryIDs) == 0 && len(f.ImageRefs) == 0
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// OsPackageAdvisoryFactLoader loads active installed OS package advisory
// evidence cross-scope, already reconstructed as vulnerability.os_package fact
// envelopes, so loadSupplyChainImpactOSPackageAdvisoryFacts can feed them
// through the same decode/index/match path a natively-loaded os_package fact
// takes.
//
// This interface is declared with only leaf types (context.Context,
// []string, int, []facts.Envelope) rather than
// internal/workflow's OSPackageAdvisoryTarget/OSPackageAdvisoryTargetFilter,
// because internal/reducer cannot import internal/workflow: internal/workflow
// itself imports internal/reducer (for GraphProjectionKeyspace/Phase
// constants — see internal/workflow/collector_contract.go, progress.go,
// store.go), so the reverse import would be a compile-time cycle. The
// production postgres.FactStore.ListOSPackageAdvisoryFactEnvelopes method
// (internal/storage/postgres/installed_advisory_targets_os_package_envelope.go)
// satisfies this signature, and a compile-time assertion in the core_test
// package pins that (os_package_advisory_loader_binding_test.go): the handler
// reaches the reader through a runtime type assertion, and a drifted signature
// would skip the stage silently and let the pass retract every OS-package
// finding.
//
// The reader is narrowed to packageIDs (the intent's affected-package lookup
// keys) and ecosystems (their vendor sources), and drains every matching
// installed package inside one snapshot. It stops once the envelopes it holds
// exceed limit, keeps the page that crossed it, and reports truncated. The int
// return counts targets skipped for missing required fields.
type OsPackageAdvisoryFactLoader interface {
	ListOSPackageAdvisoryFactEnvelopes(
		ctx context.Context,
		ecosystems []string,
		packageIDs []string,
		limit int,
	) (envelopes []facts.Envelope, skipped int, truncated bool, err error)
}

// SupplyChainImpactOSPackageAdvisoryTargets derives the OS-package read from
// every loaded vulnerability.affected_package fact: the distinct vendor
// advisory sources (for example "debian", "alpine") and the distinct lookup
// keys the matcher compares installed package ids against.
//
// The sources are the SAME values classifyAffectedPackageAdvisorySource derives
// for firstOSPackageImpactPath's own matching (match.go), which is also what the
// SQL reader's ecosystem column computes. The keys are affectedOSPackageLookupKeys
// (os_package_identity.go), the exact strings osPackageMatchesAffectedPackage
// compares to an installed package's id, so a read over these keys is complete
// for the finding set. A raw affected_package "ecosystem" field value (for
// example "deb", "npm") would never match that column, so the derivation goes
// through the same classifier the matcher uses. Only affected packages with a
// vendor source contribute: the matcher returns no OS match without one. Only
// affected_package is consulted: an os_package match always requires a
// co-present affected_package (classifySupplyChainImpactPackage only calls
// firstOSPackageImpactPath when index.affectedPackages[cveID] is non-empty), so
// a CVE fact with no affected_package sibling could never produce an
// os_package finding regardless of what ecosystem it implies.
func SupplyChainImpactOSPackageAdvisoryTargets(envelopes []facts.Envelope) (ecosystems []string, packageIDs []string) {
	sources := make(map[string]struct{})
	keys := make(map[string]struct{})
	for _, envelope := range envelopes {
		if envelope.FactKind != chain.VulnerabilityAffectedPackageFactKind {
			continue
		}
		pkg, err := advisory.SupplyChainAffectedPackageFromEnvelope(envelope)
		if err != nil {
			// A malformed affected_package fact is quarantined by the real
			// index build later; this derivation simply cannot use it.
			continue
		}
		vendorSource := version.ClassifyAffectedPackageAdvisorySource(pkg)
		if vendorSource == "" {
			continue
		}
		sources[vendorSource] = struct{}{}
		for _, key := range version.AffectedOSPackageLookupKeys(pkg) {
			keys[key] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(sources)), slices.Sorted(maps.Keys(keys))
}

// OsAdvisoryJoinOutcomeJoined defines a supply-chain domain constant in the evaluate package.
const

// OS advisory join outcome label values for
// eshu_dp_supply_chain_impact_os_advisory_joins_total. They are the closed set
// of the outcome label.

OsAdvisoryJoinOutcomeJoined = "joined"

// OsAdvisoryJoinOutcomeNotJoined defines a supply-chain domain constant in the evaluate package.
const OsAdvisoryJoinOutcomeNotJoined = "not_joined"

// OsAdvisoryJoinKey is one (vendor, outcome, release) cell. vendor is the
// closed set debian, ubuntu, alpine, alma, rocky, other. release is the
// strongest osAdvisoryRelease* result over every row a joined fact joins
// (#10056) and empty for a not-joined one.
type OsAdvisoryJoinKey struct {
	Vendor  string
	Outcome string
	Release string
}

// SupplyChainImpactBuildStats carries the counts the findings builder
// reports beside its findings.
type SupplyChainImpactBuildStats struct {
	// negatedProductsExcluded counts NVD CPE matches left out as negated.
	NegatedProductsExcluded int
	// productsDroppedByNewestCopy counts NVD CPE matches the product path's
	// newest-copy admission dropped: a product whose own scope and
	// generation holds no admitted NVD copy forms no finding (#10735).
	ProductsDroppedByNewestCopy int
	// osAdvisoryJoins counts the OS advisory facts the pass loaded, by
	// vendor and by whether any installed os_package row joined them. A
	// vendor with loaded advisories and zero joins is the #9848 failure
	// shape: facts present, findings silently absent.
	OsAdvisoryJoins map[OsAdvisoryJoinKey]int
	// osAdvisoriesJoinedViaSource counts the final findings that joined
	// through the installed row's source package name rather than the
	// binary name (#9859). It is a finding-level count beside the
	// advisory-level osAdvisoryJoins cells: one advisory can join several
	// rows, and only the source-joined ones count here.
	OsAdvisoriesJoinedViaSource int
	// osReleaseNotInAdvisory counts the final findings whose advisory
	// carries release tags but none for the installed release, by vendor.
	OsReleaseNotInAdvisory map[string]int
	// multiVersionRepositoryGroups counts the (repository, CVE, advisory,
	// package) groups whose final findings hold two or more versions (#11113).
	MultiVersionRepositoryGroups int
	// osUpstreamGroups counts the vulnerability.cve records the OS advisory
	// grouping pass examined, by source and result (#9914).
	OsUpstreamGroups map[OsUpstreamGroupKey]int
	// osRepresentativeOutcomes counts the OS-shaped package groups the pass
	// classified, by the fact that named them and by what it joined (#9990).
	OsRepresentativeOutcomes map[OsRepresentativeOutcomeKey]int
	// aliasGroups counts the vulnerability.cve records the alias-connected
	// grouping pass examined, by result (#10407).
	AliasGroups map[SupplyChainAliasGroupKey]int
	// aliasGroupCount counts the grouped alias components the pass formed.
	aliasGroupCount int
	// aliasGroupSizes holds one member count per grouped component for the
	// group-size histogram.
	AliasGroupSizes []int
	// aliasGroupCompute is the grouping pass wall time.
	AliasGroupCompute time.Duration
	// cpeConsumptionMatches counts the CPE product matches the pass anchored
	// to Maven consumption or SSM host application evidence instead of
	// dropping as unanchored weak_product rows (#12310). Counted before the
	// coalesce so merged same-key rows still report their matches.
	CpeConsumptionMatches int
}

// AliasGroupsQuarantined counts the examined records the alias grouping pass
// quarantined (record cap, group cap, or deny), for the
// advisory_groups_quarantined success-log sub-signal.
func (s SupplyChainImpactBuildStats) AliasGroupsQuarantined() int {
	total := 0
	for key, count := range s.AliasGroups {
		switch key.Result {
		case AliasGroupResultRecordCap, aliasGroupResultGroupCap, aliasGroupResultDenied:
			total += count
		}
	}
	return total
}

// AliasGroupsGrouped counts the examined records the alias grouping pass
// filed under a group id, for the advisory_groups success-log sub-signal.
func (s SupplyChainImpactBuildStats) AliasGroupsGrouped() int {
	total := 0
	for key, count := range s.AliasGroups {
		if key.Result == AliasGroupResultGrouped {
			total += count
		}
	}
	return total
}

// CountOSAdvisoriesJoinedViaSource counts the final findings that joined
// through an installed row's source package name (#9859).
func CountOSAdvisoriesJoinedViaSource(findings []scfinding.SupplyChainImpactFinding) int {
	total := 0
	for _, finding := range findings {
		if finding.OSPackageMatchDerivation == OsPackageMatchDerivationSource {
			total++
		}
	}
	return total
}

// CountOSReleaseNotInAdvisory counts the final findings whose advisory
// carries release tags but none for the installed release, by vendor. Only
// the reducer's own OS selection emits the reason, so the count is the
// operator-visible unmatched-release verdict set (#9806).
func CountOSReleaseNotInAdvisory(findings []scfinding.SupplyChainImpactFinding) map[string]int {
	var out map[string]int
	for _, finding := range findings {
		if finding.MatchReason != version.SupplyChainVersionReasonOSReleaseNotInAdvisory {
			continue
		}
		vendor := "other"
		if rest, ok := strings.CutPrefix(finding.PackageID, "os://"); ok {
			if name, _, _ := strings.Cut(rest, "/"); name != "" {
				vendor = name
			}
		}
		if out == nil {
			out = make(map[string]int)
		}
		out[osAdvisoryJoinVendorLabel(vendor)]++
	}
	return out
}

// OsReleaseNotInAdvisoryTotal sums the per-vendor unmatched-release verdicts.
func (s SupplyChainImpactBuildStats) OsReleaseNotInAdvisoryTotal() int {
	total := 0
	for _, count := range s.OsReleaseNotInAdvisory {
		total += count
	}
	return total
}

// OsAdvisoriesConsidered returns how many OS advisory facts the pass loaded.
func (s SupplyChainImpactBuildStats) OsAdvisoriesConsidered() int {
	total := 0
	for _, count := range s.OsAdvisoryJoins {
		total += count
	}
	return total
}

// OsAdvisoriesJoined returns how many loaded OS advisory facts joined an
// installed row.
func (s SupplyChainImpactBuildStats) OsAdvisoriesJoined() int {
	total := 0
	for key, count := range s.OsAdvisoryJoins {
		if key.Outcome == OsAdvisoryJoinOutcomeJoined {
			total += count
		}
	}
	return total
}

// countOSAdvisoryJoins counts every OS affected fact in the index (ecosystem
// os, or a deb/apk/rpm purl) that has an advisory source, by vendor and by
// whether an installed row joins it. It runs the same join the classifier
// runs, so a join defect shows as not_joined. A joined fact also carries its
// strongest release result over every joined row (#9806 PR-2b, #10056), so the
// label never depends on which row the index meets first.
func countOSAdvisoryJoins(index SupplyChainImpactIndex) map[OsAdvisoryJoinKey]int {
	var out map[OsAdvisoryJoinKey]int
	// The upstream grouping pass (#9914) files one OS fact under every CVE its
	// record names; the census counts each fact once, as before.
	var counted map[string]struct{}
	if index.OsUpstream.Rekeyed {
		counted = make(map[string]struct{})
	}
	for _, pkgs := range index.AffectedPackages {
		for _, pkg := range pkgs {
			if !IsOSAffectedPackage(pkg.Ecosystem, pkg.PURL) {
				continue
			}
			if counted != nil {
				if _, seen := counted[pkg.FactID]; seen {
					continue
				}
				counted[pkg.FactID] = struct{}{}
			}
			vendor := version.ClassifyAffectedPackageAdvisorySource(pkg)
			if vendor == "" {
				continue
			}
			key := OsAdvisoryJoinKey{Vendor: osAdvisoryJoinVendorLabel(vendor), Outcome: OsAdvisoryJoinOutcomeNotJoined}
			if release, ok := strongestOSAdvisoryReleaseResult(pkg, index); ok {
				key.Outcome = OsAdvisoryJoinOutcomeJoined
				key.Release = release
			}
			if out == nil {
				out = make(map[OsAdvisoryJoinKey]int, 2)
			}
			out[key]++
		}
	}
	return out
}

// addOSAdvisoryJoins adds every cell of src into dst. The authorized pass
// uses it to fold each scan target's index counts into the pass total, so the
// signal counts one point per OS advisory fact per index the pass evaluated.
func addOSAdvisoryJoins(dst, src map[OsAdvisoryJoinKey]int) {
	for key, count := range src {
		dst[key] += count
	}
}

// IsOSAffectedPackage executes supply-chain reducer logic in the evaluate package.
func IsOSAffectedPackage(ecosystem string, purl string) bool {
	if packageidentity.LowerASCII(strings.TrimSpace(ecosystem)) == string(packageidentity.EcosystemOS) {
		return true
	}
	return version.OsPackageFamilyFromPURL(purl) != ""
}

// osAdvisoryJoinVendorLabel bounds the vendor label to a closed set.
func osAdvisoryJoinVendorLabel(vendor string) string {
	switch vendor {
	case "debian", "ubuntu", "alpine", "alma", "rocky":
		return vendor
	default:
		return "other"
	}
}

// OsAdvisoriesConsideredSubSignal defines a supply-chain domain constant in the evaluate package.
const

// osAdvisoriesConsideredSubSignal and osAdvisoriesJoinedSubSignal are the
// Result.SubSignals keys for the OS advisory join counts; both are 0 on a
// pass with no OS advisory so a clean pass is visible (#9848).
//
// osReleaseNotInAdvisorySubSignal carries the unmatched-release verdict
// count; 0 on a pass with no such verdict so a clean pass is visible (#9806).

OsAdvisoriesConsideredSubSignal = "os_advisories_considered"

// OsAdvisoriesJoinedSubSignal defines a supply-chain domain constant in the evaluate package.
const OsAdvisoriesJoinedSubSignal = "os_advisories_joined"

// OsAdvisoriesJoinedViaSourceSubSignal defines a supply-chain domain constant in the evaluate package.
const OsAdvisoriesJoinedViaSourceSubSignal = "os_advisories_joined_via_source"

// OsReleaseNotInAdvisorySubSignal defines a supply-chain domain constant in the evaluate package.
const OsReleaseNotInAdvisorySubSignal = "os_release_not_in_advisory"

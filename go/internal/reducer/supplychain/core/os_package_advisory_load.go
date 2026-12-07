// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/packageidentity"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// osPackageAdvisoryFactLoader loads active installed OS package advisory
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
type osPackageAdvisoryFactLoader interface {
	ListOSPackageAdvisoryFactEnvelopes(
		ctx context.Context,
		ecosystems []string,
		packageIDs []string,
		limit int,
	) (envelopes []facts.Envelope, skipped int, truncated bool, err error)
}

// loadSupplyChainImpactOSPackageAdvisoryFacts loads vulnerability.os_package
// evidence for one supply-chain-impact intent through the cross-scope
// advisory-target reader, narrowed to the installed packages the intent's
// already-loaded vulnerability.affected_package facts could match
// (supplyChainImpactOSPackageAdvisoryTargets). Before this stage existed,
// loadSupplyChainImpactEvidence never loaded vulnerability.os_package facts
// at all — supplyChainImpactFactKinds intentionally omits that kind (it lives
// cross-scope, not in the intent's own vulnerability-intelligence scope), and
// no other load stage populated it either — so every os_package
// supply-chain-impact finding was inert end-to-end (issue #5463/#5705). This
// stage MUST run before loadSupplyChainImpactScannerAnalysisScopeFacts, which
// keys its own sibling scanner_worker.analysis load off the os_package
// envelopes this stage adds (supplyChainImpactOSPackageScopeGenerationPairs).
//
// An intent with no OS affected package, or none with a usable lookup key,
// reads nothing and is not partial: the finding set depends only on installed
// rows matching one of those keys. The reader drains to completion inside one
// snapshot unless the per-intent evidence budget is spent first; the caller
// reads that through budget.exhausted(). The returned int counts rows the
// reader skipped for missing fields.
func (h SupplyChainImpactHandler) loadSupplyChainImpactOSPackageAdvisoryFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
	budget *supplyChainImpactEvidenceBudget,
) ([]facts.Envelope, int, error) {
	loader, ok := h.FactLoader.(osPackageAdvisoryFactLoader)
	if !ok {
		return nil, 0, nil
	}
	ecosystems, packageIDs := supplyChainImpactOSPackageAdvisoryTargets(envelopes)
	if len(ecosystems) == 0 || len(packageIDs) == 0 {
		return nil, 0, nil
	}
	loaded, skipped, _, err := loader.ListOSPackageAdvisoryFactEnvelopes(
		ctx, ecosystems, packageIDs, budget.remaining(),
	)
	if err != nil {
		return nil, 0, factload.ClassifyFactLoadError(err)
	}
	budget.charge(len(loaded))
	// A truncated drain always spent the budget: the limit above was
	// budget.remaining(), and the reader reports truncated only when it loaded
	// more than that limit, so the charge has already overflowed.
	return loaded, skipped, nil
}

// supplyChainImpactOSPackageAdvisoryTargets derives the OS-package read from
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
func supplyChainImpactOSPackageAdvisoryTargets(envelopes []facts.Envelope) (ecosystems []string, packageIDs []string) {
	sources := make(map[string]struct{})
	keys := make(map[string]struct{})
	for _, envelope := range envelopes {
		if envelope.FactKind != chain.VulnerabilityAffectedPackageFactKind {
			continue
		}
		pkg, err := supplyChainAffectedPackageFromEnvelope(envelope)
		if err != nil {
			// A malformed affected_package fact is quarantined by the real
			// index build later; this derivation simply cannot use it.
			continue
		}
		vendorSource := classifyAffectedPackageAdvisorySource(pkg)
		if vendorSource == "" {
			continue
		}
		sources[vendorSource] = struct{}{}
		for _, key := range affectedOSPackageLookupKeys(pkg) {
			keys[key] = struct{}{}
		}
	}
	return sortedKeys(sources), sortedKeys(keys)
}

// sortedKeys returns the map's keys in sorted order, nil for an empty map.
func sortedKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// OS advisory join outcome label values for
// eshu_dp_supply_chain_impact_os_advisory_joins_total. They are the closed set
// of the outcome label.
const (
	osAdvisoryJoinOutcomeJoined    = "joined"
	osAdvisoryJoinOutcomeNotJoined = "not_joined"
)

// osAdvisoryJoinKey is one (vendor, outcome, release) cell. vendor is the
// closed set debian, ubuntu, alpine, alma, rocky, other. release is the
// strongest osAdvisoryRelease* result over every row a joined fact joins
// (#10056) and empty for a not-joined one.
type osAdvisoryJoinKey struct {
	vendor  string
	outcome string
	release string
}

// supplyChainImpactBuildStats carries the counts the findings builder
// reports beside its findings.
type supplyChainImpactBuildStats struct {
	// negatedProductsExcluded counts NVD CPE matches left out as negated.
	negatedProductsExcluded int
	// productsDroppedByNewestCopy counts NVD CPE matches the product path's
	// newest-copy admission dropped: a product whose own scope and
	// generation holds no admitted NVD copy forms no finding (#10735).
	productsDroppedByNewestCopy int
	// osAdvisoryJoins counts the OS advisory facts the pass loaded, by
	// vendor and by whether any installed os_package row joined them. A
	// vendor with loaded advisories and zero joins is the #9848 failure
	// shape: facts present, findings silently absent.
	osAdvisoryJoins map[osAdvisoryJoinKey]int
	// osAdvisoriesJoinedViaSource counts the final findings that joined
	// through the installed row's source package name rather than the
	// binary name (#9859). It is a finding-level count beside the
	// advisory-level osAdvisoryJoins cells: one advisory can join several
	// rows, and only the source-joined ones count here.
	osAdvisoriesJoinedViaSource int
	// osReleaseNotInAdvisory counts the final findings whose advisory
	// carries release tags but none for the installed release, by vendor.
	osReleaseNotInAdvisory map[string]int
	// multiVersionRepositoryGroups counts the (repository, CVE, advisory,
	// package) groups whose final findings hold two or more versions (#11113).
	multiVersionRepositoryGroups int
	// osUpstreamGroups counts the vulnerability.cve records the OS advisory
	// grouping pass examined, by source and result (#9914).
	osUpstreamGroups map[osUpstreamGroupKey]int
	// osRepresentativeOutcomes counts the OS-shaped package groups the pass
	// classified, by the fact that named them and by what it joined (#9990).
	osRepresentativeOutcomes map[osRepresentativeOutcomeKey]int
	// aliasGroups counts the vulnerability.cve records the alias-connected
	// grouping pass examined, by result (#10407).
	aliasGroups map[supplyChainAliasGroupKey]int
	// aliasGroupCount counts the grouped alias components the pass formed.
	aliasGroupCount int
	// aliasGroupSizes holds one member count per grouped component for the
	// group-size histogram.
	aliasGroupSizes []int
	// aliasGroupCompute is the grouping pass wall time.
	aliasGroupCompute time.Duration
	// cpeConsumptionMatches counts the CPE product matches the pass anchored
	// to Maven consumption or SSM host application evidence instead of
	// dropping as unanchored weak_product rows (#12310). Counted before the
	// coalesce so merged same-key rows still report their matches.
	cpeConsumptionMatches int
}

// aliasGroupsQuarantined counts the examined records the alias grouping pass
// quarantined (record cap, group cap, or deny), for the
// advisory_groups_quarantined success-log sub-signal.
func (s supplyChainImpactBuildStats) aliasGroupsQuarantined() int {
	total := 0
	for key, count := range s.aliasGroups {
		switch key.result {
		case aliasGroupResultRecordCap, aliasGroupResultGroupCap, aliasGroupResultDenied:
			total += count
		}
	}
	return total
}

// aliasGroupsGrouped counts the examined records the alias grouping pass
// filed under a group id, for the advisory_groups success-log sub-signal.
func (s supplyChainImpactBuildStats) aliasGroupsGrouped() int {
	total := 0
	for key, count := range s.aliasGroups {
		if key.result == aliasGroupResultGrouped {
			total += count
		}
	}
	return total
}

// countOSAdvisoriesJoinedViaSource counts the final findings that joined
// through an installed row's source package name (#9859).
func countOSAdvisoriesJoinedViaSource(findings []SupplyChainImpactFinding) int {
	total := 0
	for _, finding := range findings {
		if finding.OSPackageMatchDerivation == osPackageMatchDerivationSource {
			total++
		}
	}
	return total
}

// countOSReleaseNotInAdvisory counts the final findings whose advisory
// carries release tags but none for the installed release, by vendor. Only
// the reducer's own OS selection emits the reason, so the count is the
// operator-visible unmatched-release verdict set (#9806).
func countOSReleaseNotInAdvisory(findings []SupplyChainImpactFinding) map[string]int {
	var out map[string]int
	for _, finding := range findings {
		if finding.MatchReason != supplyChainVersionReasonOSReleaseNotInAdvisory {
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

// osReleaseNotInAdvisoryTotal sums the per-vendor unmatched-release verdicts.
func (s supplyChainImpactBuildStats) osReleaseNotInAdvisoryTotal() int {
	total := 0
	for _, count := range s.osReleaseNotInAdvisory {
		total += count
	}
	return total
}

// emitOSReleaseNotInAdvisory records one counter point per non-zero vendor
// cell.
func (h SupplyChainImpactHandler) emitOSReleaseNotInAdvisory(ctx context.Context, counts map[string]int) {
	if h.Instruments == nil || h.Instruments.SupplyChainImpactOSReleaseNotInAdvisory == nil {
		return
	}
	for vendor, count := range counts {
		if count == 0 {
			continue
		}
		h.Instruments.SupplyChainImpactOSReleaseNotInAdvisory.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrSource(vendor),
		))
	}
}

// osAdvisoriesConsidered returns how many OS advisory facts the pass loaded.
func (s supplyChainImpactBuildStats) osAdvisoriesConsidered() int {
	total := 0
	for _, count := range s.osAdvisoryJoins {
		total += count
	}
	return total
}

// osAdvisoriesJoined returns how many loaded OS advisory facts joined an
// installed row.
func (s supplyChainImpactBuildStats) osAdvisoriesJoined() int {
	total := 0
	for key, count := range s.osAdvisoryJoins {
		if key.outcome == osAdvisoryJoinOutcomeJoined {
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
func countOSAdvisoryJoins(index supplyChainImpactIndex) map[osAdvisoryJoinKey]int {
	var out map[osAdvisoryJoinKey]int
	// The upstream grouping pass (#9914) files one OS fact under every CVE its
	// record names; the census counts each fact once, as before.
	var counted map[string]struct{}
	if index.osUpstream.rekeyed {
		counted = make(map[string]struct{})
	}
	for _, pkgs := range index.affectedPackages {
		for _, pkg := range pkgs {
			if !isOSAffectedPackage(pkg.Ecosystem, pkg.PURL) {
				continue
			}
			if counted != nil {
				if _, seen := counted[pkg.FactID]; seen {
					continue
				}
				counted[pkg.FactID] = struct{}{}
			}
			vendor := classifyAffectedPackageAdvisorySource(pkg)
			if vendor == "" {
				continue
			}
			key := osAdvisoryJoinKey{vendor: osAdvisoryJoinVendorLabel(vendor), outcome: osAdvisoryJoinOutcomeNotJoined}
			if release, ok := strongestOSAdvisoryReleaseResult(pkg, index); ok {
				key.outcome = osAdvisoryJoinOutcomeJoined
				key.release = release
			}
			if out == nil {
				out = make(map[osAdvisoryJoinKey]int, 2)
			}
			out[key]++
		}
	}
	return out
}

// addOSAdvisoryJoins adds every cell of src into dst. The authorized pass
// uses it to fold each scan target's index counts into the pass total, so the
// signal counts one point per OS advisory fact per index the pass evaluated.
func addOSAdvisoryJoins(dst, src map[osAdvisoryJoinKey]int) {
	for key, count := range src {
		dst[key] += count
	}
}

func isOSAffectedPackage(ecosystem string, purl string) bool {
	if packageidentity.LowerASCII(strings.TrimSpace(ecosystem)) == string(packageidentity.EcosystemOS) {
		return true
	}
	return osPackageFamilyFromPURL(purl) != ""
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

// emitOSAdvisoryJoins records one counter point per non-zero (vendor,
// outcome) cell.
func (h SupplyChainImpactHandler) emitOSAdvisoryJoins(ctx context.Context, joins map[osAdvisoryJoinKey]int) {
	if h.Instruments == nil || h.Instruments.SupplyChainImpactOSAdvisoryJoins == nil {
		return
	}
	for key, count := range joins {
		if count == 0 {
			continue
		}
		h.Instruments.SupplyChainImpactOSAdvisoryJoins.Add(ctx, int64(count), metric.WithAttributes(
			telemetry.AttrSource(key.vendor),
			telemetry.AttrOutcome(key.outcome),
		))
	}
}

// osAdvisoriesConsideredSubSignal and osAdvisoriesJoinedSubSignal are the
// Result.SubSignals keys for the OS advisory join counts; both are 0 on a
// pass with no OS advisory so a clean pass is visible (#9848).
//
// osReleaseNotInAdvisorySubSignal carries the unmatched-release verdict
// count; 0 on a pass with no such verdict so a clean pass is visible (#9806).
const (
	osAdvisoriesConsideredSubSignal      = "os_advisories_considered"
	osAdvisoriesJoinedSubSignal          = "os_advisories_joined"
	osAdvisoriesJoinedViaSourceSubSignal = "os_advisories_joined_via_source"
	osReleaseNotInAdvisorySubSignal      = "os_release_not_in_advisory"
)

// recordBuildStats emits the OS advisory join counter and writes the build
// counts into the pass's result sub-signals.
func (h SupplyChainImpactHandler) recordBuildStats(
	ctx context.Context,
	stats supplyChainImpactBuildStats,
	subSignals map[string]float64,
) {
	h.emitOSAdvisoryJoins(ctx, stats.osAdvisoryJoins)
	h.emitOSAdvisoryReleaseSelections(ctx, stats.osAdvisoryJoins)
	h.emitOSReleaseNotInAdvisory(ctx, stats.osReleaseNotInAdvisory)
	h.emitOSAdvisoryUpstreamGroups(ctx, stats.osUpstreamGroups)
	h.emitAliasAdvisoryGroups(ctx, stats)
	subSignals[osAdvisoriesGroupedSubSignal] = float64(stats.osAdvisoriesWithGrouping(osUpstreamGrouped))
	subSignals[osAdvisoriesUngroupedSubSignal] = float64(stats.osAdvisoriesWithGrouping(osUpstreamUngrouped))
	subSignals[aliasAdvisoryGroupsSubSignal] = float64(stats.aliasGroupsGrouped())
	subSignals[aliasAdvisoryGroupsQuarantinedSubSignal] = float64(stats.aliasGroupsQuarantined())
	h.recordOSRepresentativeOutcomes(ctx, stats, subSignals)
	subSignals[negatedProductsExcludedSubSignal] = float64(stats.negatedProductsExcluded)
	subSignals[productsDroppedByNewestCopySubSignal] = float64(stats.productsDroppedByNewestCopy)
	subSignals[osAdvisoriesConsideredSubSignal] = float64(stats.osAdvisoriesConsidered())
	subSignals[osAdvisoriesJoinedSubSignal] = float64(stats.osAdvisoriesJoined())
	subSignals[osAdvisoriesJoinedViaSourceSubSignal] = float64(stats.osAdvisoriesJoinedViaSource)
	subSignals[osAdvisoriesReleaseMatchedSubSignal] = float64(stats.osAdvisoriesWithRelease(osAdvisoryReleaseMatched))
	subSignals[osAdvisoriesReleaseUnlistedSubSignal] = float64(stats.osAdvisoriesWithRelease(osAdvisoryReleaseUnlisted))
	subSignals[osAdvisoriesReleaseUntaggedSubSignal] = float64(stats.osAdvisoriesWithRelease(osAdvisoryReleaseUntagged))
	subSignals[osAdvisoriesVendorLineMismatchSubSignal] = float64(stats.osAdvisoriesWithRelease(osAdvisoryReleaseVendorLineMismatch))
	subSignals[osAdvisoriesVendorLineUnknownSubSignal] = float64(stats.osAdvisoriesWithRelease(osAdvisoryReleaseVendorLineUnknown))
	subSignals[osReleaseNotInAdvisorySubSignal] = float64(stats.osReleaseNotInAdvisoryTotal())
	subSignals[multiVersionRepositoryGroupsSubSignal] = float64(stats.multiVersionRepositoryGroups)
	subSignals[cpeConsumptionMatchesSubSignal] = float64(stats.cpeConsumptionMatches)
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// OsAdvisoryReleaseMatched defines a supply-chain domain constant in the evaluate package.
const

// osAdvisoryReleaseMatched: every range of the OSV fact names its release
// lines and one names the installed row's line, so the join decides on
// the host's own range and fix.
OsAdvisoryReleaseMatched = "release_matched"

// OsAdvisoryReleaseUnlisted defines a supply-chain domain constant in the evaluate package.
const

// osAdvisoryReleaseUnlisted: every range names its release lines and none
// names the installed row's line.
OsAdvisoryReleaseUnlisted = "release_unlisted"

// OsAdvisoryReleaseUntagged defines a supply-chain domain constant in the evaluate package.
const

// osAdvisoryReleaseUntagged: some range of the OSV fact names no release
// line, so the join keeps the untagged union rules (#9848 ruling D).
OsAdvisoryReleaseUntagged = "release_untagged"

// OsAdvisoryReleaseHostUnknown defines a supply-chain domain constant in the evaluate package.
const

// osAdvisoryReleaseHostUnknown: the fact is tagged but the installed
// row's distro_version maps to no release line.
OsAdvisoryReleaseHostUnknown = "host_release_unknown"

// OsAdvisoryReleaseVendorSource defines a supply-chain domain constant in the evaluate package.
const

// osAdvisoryReleaseVendorSource: a vendor-sourced fact (source debian,
// ubuntu, alpine) whose purl distro qualifier names the installed row's
// release line, so it decides the host as published (#9945). It also
// labels a non-OSV fact that is not the installed row's own vendor
// source, which the line check leaves alone.
OsAdvisoryReleaseVendorSource = "vendor_source"

// OsAdvisoryReleaseVendorLineMismatch defines a supply-chain domain constant in the evaluate package.
const

// osAdvisoryReleaseVendorLineMismatch: a vendor-sourced fact whose purl
// distro qualifier names another release than the installed row's. The
// fact is excluded from the exact and known-fixed verdicts (#9945).
OsAdvisoryReleaseVendorLineMismatch = "vendor_line_mismatch"

// OsAdvisoryReleaseVendorLineUnknown defines a supply-chain domain constant in the evaluate package.
const

// osAdvisoryReleaseVendorLineUnknown: a vendor-sourced fact whose release
// line cannot be compared: its purl names no distro line the reducer can
// read, or the installed row's own line is unknown. It carries no release
// evidence and its fixed versions are withheld, so it never yields
// affected_exact or not_affected_known_fixed (#9945).
OsAdvisoryReleaseVendorLineUnknown = "vendor_line_unknown"

// OsAdvisoriesReleaseMatchedSubSignal defines a supply-chain domain constant in the evaluate package.
const

// Success-log sub-signal names for the release split of the joined OS
// advisory facts. They sum the counter's cells over vendors, so an operator
// reading the reducer's success line sees how many joined facts were decided on
// the host's own release, how many named other releases only, and how many were
// untagged when any ECOSYSTEM range carries no release tag; fully tagged facts were untagged only before the rc.13 pin (#9859).

OsAdvisoriesReleaseMatchedSubSignal = "os_advisories_release_matched"

// OsAdvisoriesReleaseUnlistedSubSignal defines a supply-chain domain constant in the evaluate package.
const OsAdvisoriesReleaseUnlistedSubSignal = "os_advisories_release_unlisted"

// OsAdvisoriesReleaseUntaggedSubSignal defines a supply-chain domain constant in the evaluate package.
const OsAdvisoriesReleaseUntaggedSubSignal = "os_advisories_release_untagged"

// OsAdvisoriesVendorLineMismatchSubSignal defines a supply-chain domain constant in the evaluate package.
const

// The vendor line check (#9945) reports the vendor facts it excluded
// (another release) and the ones it could not compare (no readable line),
// so an operator without a metrics backend sees them on the success line.
OsAdvisoriesVendorLineMismatchSubSignal = "os_advisories_vendor_line_mismatch"

// OsAdvisoriesVendorLineUnknownSubSignal defines a supply-chain domain constant in the evaluate package.
const OsAdvisoriesVendorLineUnknownSubSignal = "os_advisories_vendor_line_unknown"

// OsAdvisoriesWithRelease returns how many joined OS advisory facts carry the
// given release result.
func (s SupplyChainImpactBuildStats) OsAdvisoriesWithRelease(result string) int {
	total := 0
	for key, count := range s.OsAdvisoryJoins {
		if key.Outcome == OsAdvisoryJoinOutcomeJoined && key.Release == result {
			total += count
		}
	}
	return total
}

// OsAdvisoryReleaseResult reports what one joined OS advisory fact says about
// the installed row's release line, using the same rule
// selectOSAdvisoryRelease applies before classification.
func OsAdvisoryReleaseResult(pkg supplychainmodel.AffectedPackage, installed supplychainmodel.OSPackage) string {
	if version.OsAdvisoryFactIsHostVendorFact(pkg.Source, installed.VendorAdvisorySource) {
		switch version.OsVendorFactLineStatus(pkg, version.OsHostReleaseLine(installed.Distro, installed.DistroVersion)) {
		case version.OsVendorLineMatched:
			return OsAdvisoryReleaseVendorSource
		case version.OsVendorLineMismatch:
			return OsAdvisoryReleaseVendorLineMismatch
		default:
			return OsAdvisoryReleaseVendorLineUnknown
		}
	}
	if version.ClassifyAdvisorySource(pkg.Source, pkg.AdvisoryID) != "osv" {
		return OsAdvisoryReleaseVendorSource
	}
	if !version.OsAdvisoryRangesAllTagged(pkg) {
		return OsAdvisoryReleaseUntagged
	}
	host := version.OsHostReleaseLine(installed.Distro, installed.DistroVersion)
	if host == "" {
		return OsAdvisoryReleaseHostUnknown
	}
	selected := version.SelectOSAdvisoryFactRelease(pkg, host)
	if selected.ReleaseLine != "" {
		return OsAdvisoryReleaseMatched
	}
	return OsAdvisoryReleaseUnlisted
}

// osAdvisoryReleaseRank orders joined release results by how decisive they are
// for a host: a result that decides a host from its own line outranks one that
// only excludes lines, which outranks carrying no evidence. The counter keeps
// one label per joined fact, so the strongest result over every joined row
// wins and the label never depends on row order (#10056).
func osAdvisoryReleaseRank(result string) int {
	switch result {
	case OsAdvisoryReleaseMatched, OsAdvisoryReleaseVendorSource:
		return 3
	case OsAdvisoryReleaseUntagged:
		return 2
	case OsAdvisoryReleaseUnlisted, OsAdvisoryReleaseVendorLineMismatch:
		return 1
	default:
		return 0
	}
}

// strongestOSAdvisoryReleaseResult reports the joined release result for pkg
// across every installed row it joins, strongest first (#10056). It walks the
// same lookup keys with the same match predicate as firstOSPackageImpactPath,
// so the joined set is unchanged: only the label selection moves, from the
// first row in index order to the strongest result over all joined rows. Each
// row's own verdict is unchanged; read a finding's match_reason for it.
func strongestOSAdvisoryReleaseResult(pkg supplychainmodel.AffectedPackage, index SupplyChainImpactIndex) (string, bool) {
	vendorSource := version.ClassifyAffectedPackageAdvisorySource(pkg)
	if vendorSource == "" {
		return "", false
	}
	strongest := ""
	rank := -1
	joined := false
	for _, key := range version.AffectedOSPackageLookupKeys(pkg) {
		for _, installed := range index.OsPackages[key] {
			if !osPackageMatchesAffectedPackage(installed, pkg, vendorSource) {
				continue
			}
			joined = true
			result := OsAdvisoryReleaseResult(pkg, installed)
			if r := osAdvisoryReleaseRank(result); r > rank {
				strongest, rank = result, r
			}
		}
	}
	return strongest, joined
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// SupplyChainVersionReasonDPKGKnownFixed defines a supply-chain domain constant in the version package.
const SupplyChainVersionReasonDPKGKnownFixed = "dpkg_known_fixed"

// SupplyChainVersionReasonAPKKnownFixed defines a supply-chain domain constant in the version package.
const SupplyChainVersionReasonAPKKnownFixed = "apk_known_fixed"

// SupplyChainVersionReasonOSReleaseAmbiguous defines a supply-chain domain constant in the version package.
const

// supplyChainVersionReasonOSReleaseAmbiguous marks an OS advisory fact
// whose untagged ranges disagree about the observed version: one range
// contains it while another range's fix is at or below it. The fact does
// not say which release line the host is on, so the answer is
// possibly_affected, never an exact claim (#9848).
SupplyChainVersionReasonOSReleaseAmbiguous = "os_release_ambiguous"

// SupplyChainVersionReasonOSReleaseUnverified defines a supply-chain domain constant in the version package.
const

// supplyChainVersionReasonOSReleaseUnverified marks an OS advisory fact
// with no release evidence whose ranges or exact-version list call the
// observed version affected, with no range fixed at or below it. The
// host's release line is not verified to be one the advisory lists (a
// release the record omits falls below every listed fix), so the answer
// is possibly_affected, never an exact claim (#9848, ruling D).
SupplyChainVersionReasonOSReleaseUnverified = "os_release_unverified"

// SupplyChainMissingOSReleaseLine defines a supply-chain domain constant in the version package.
const

// supplyChainMissingOSReleaseLine is the missing evidence behind
// supplyChainVersionReasonOSReleaseAmbiguous and
// supplyChainVersionReasonOSReleaseUnverified.
SupplyChainMissingOSReleaseLine = "advisory release line for installed package unknown"

// SupplyChainVersionReasonOSReleaseNotInAdvisory defines a supply-chain domain constant in the version package.
const

// supplyChainVersionReasonOSReleaseNotInAdvisory marks a tagged OSV OS
// fact that lists releases but not the installed row's: the selected set
// is empty, so absence of a host entry is not proven "not affected", and
// dpkg/apk versions are not comparable across release lines, so it must
// not read known-fixed even when the observed version sits above every
// other release's fix (#9806, ruling Q1.3). It is the weakest signal: it
// surfaces only when no fact for the CVE gives a host-applicable signal,
// and it settles a finding like unverified or ambiguous without
// supporting remediation.
SupplyChainVersionReasonOSReleaseNotInAdvisory = "os_release_not_in_advisory"

// SupplyChainMissingOSReleaseNotListed defines a supply-chain domain constant in the version package.
const

// supplyChainMissingOSReleaseNotListed is the missing evidence behind
// supplyChainVersionReasonOSReleaseNotInAdvisory.
SupplyChainMissingOSReleaseNotListed = "advisory does not list the installed release"

// EvaluateOSPackageVersionMatch executes supply-chain reducer logic in the version package.
func EvaluateOSPackageVersionMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
	affectedReason string,
	knownFixedReason string,
	rangeAffectedReason string,
	rangeKnownFixedReason string,
	compare VersionCompareFunc,
) SupplyChainVersionMatchDecision {
	if _, ok := compare(observed, observed); !ok {
		return malformedInstalledVersionDecision()
	}
	verdict := osPackageRangesVerdict(observed, pkgs, compare)
	if verdict.exact {
		return affectedVersionDecision(rangeAffectedReason)
	}
	// A vendor fact's exact list that names the host settles it as affected.
	// The fact reaches here with release evidence only after the join checked
	// its purl line against the host's (selectOSVendorFactLine, #9945). It
	// outranks every verdict below, which are built from untagged OSV ranges
	// that merge every release (#9929).
	if OsReleaseEvidenceListNamesObserved(observed, pkgs, compare) {
		return affectedVersionDecision(affectedReason)
	}
	switch {
	case verdict.ambiguous:
		return PossiblyAffectedDecision(SupplyChainVersionReasonOSReleaseAmbiguous, []string{SupplyChainMissingOSReleaseLine})
	case verdict.unverified:
		return PossiblyAffectedDecision(SupplyChainVersionReasonOSReleaseUnverified, []string{SupplyChainMissingOSReleaseLine})
	case verdict.malformed:
		return malformedVersionDecision()
	}
	// Release filtering already ran at the fact-to-finding boundary
	// (selectOSAdvisoryRelease): a ReleaseUnlisted fact carries no
	// FixedVersions, so the single-fix shortcut below can only honor the
	// host's own fix or an untagged fact's fix, never another release
	// line's (ruling Q2.10).
	if fixedVersion != "" && !osVersionListBlocksKnownFixed(observed, pkgs, compare) {
		cmp, valid := compare(observed, fixedVersion)
		if !valid {
			return malformedVersionDecision()
		}
		if cmp == 0 {
			return knownFixedDecision(knownFixedReason)
		}
		if cmp > 0 {
			return knownFixedDecision(rangeKnownFixedReason)
		}
	}
	listedWithoutRelease := false
	listedUnlisted := false
	for _, pkg := range pkgs {
		for _, candidate := range pkg.AffectedVersions {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" {
				continue
			}
			cmp, ok := compare(observed, candidate)
			if !ok {
				return malformedVersionDecision()
			}
			if cmp != 0 {
				continue
			}
			if OsAffectedFactCarriesReleaseEvidence(pkg) {
				return affectedVersionDecision(affectedReason)
			}
			// An OSV list names versions from every release line, so a match
			// is no more release evidence than a range (#9848, ruling D).
			// Keep scanning: a vendor fact may still settle it exactly.
			if pkg.ReleaseUnlisted {
				listedUnlisted = true
			}
			listedWithoutRelease = true
		}
	}
	if listedWithoutRelease {
		if listedUnlisted {
			// An exact-version list that names the host on a fact whose
			// ranges are all tagged for other lines: the list is no release
			// evidence, so the host stays possibly affected, now under the
			// not-in-advisory reason (#9806, ruling Q1.3).
			return PossiblyAffectedDecision(SupplyChainVersionReasonOSReleaseNotInAdvisory, []string{SupplyChainMissingOSReleaseNotListed})
		}
		if verdict.fixed {
			return PossiblyAffectedDecision(SupplyChainVersionReasonOSReleaseAmbiguous, []string{SupplyChainMissingOSReleaseLine})
		}
		return PossiblyAffectedDecision(SupplyChainVersionReasonOSReleaseUnverified, []string{SupplyChainMissingOSReleaseLine})
	}
	if verdict.fixed {
		// Several fixed versions leave fixedVersion blank, so the ranges
		// carry the answer: none contains the observed version and at least
		// one host-visible fix is at or below it. A fix on a ReleaseUnlisted
		// fact never reaches this verdict: unlisted facts contribute only
		// the weak signal below.
		return knownFixedDecision(rangeKnownFixedReason)
	}
	if verdict.unlisted {
		// Weakest signal (ruling Q1.5): a tagged fact names no range for the
		// host's line. It surfaces only here, after every host-applicable
		// signal had its chance, and it never vetoes another fact.
		return PossiblyAffectedDecision(SupplyChainVersionReasonOSReleaseNotInAdvisory, []string{SupplyChainMissingOSReleaseNotListed})
	}
	return PossiblyAffectedDecision(SupplyChainVersionReasonNoAffectedMatch, nil)
}

// hasOSPackageECOSYSTEMRanges reports whether any affected fact carries a
// typed ECOSYSTEM range, the OSV OS advisory shape the release-aware verdict
// reads. Facts with only exact-version lists or scalar fixes keep their
// family matcher.
func hasOSPackageECOSYSTEMRanges(pkgs []supplychainmodel.AffectedPackage) bool {
	for _, pkg := range pkgs {
		for _, affectedRange := range pkg.AffectedRanges {
			if strings.EqualFold(affectedRange.Kind, "ECOSYSTEM") {
				return true
			}
		}
	}
	return false
}

// osRangesVerdict is what an OS advisory's ECOSYSTEM ranges say about one
// observed version, combined over every affected fact for the CVE.
type osRangesVerdict struct {
	// exact: some fact that carries release evidence has a range containing
	// the version and no range whose fix is at or below it.
	exact bool
	// ambiguous: some fact has a range containing the version AND a range
	// whose fix is at or below it. Ranges carry no release tag, so the fact
	// cannot say which line the host is on (#9848).
	ambiguous bool
	// unverified: some fact without release evidence has a range containing
	// the version and no range whose fix is at or below it. Every line it
	// lists agrees, but the host's line may be one it does not list.
	unverified bool
	// fixed: some fact has no range containing the version and a fix at or
	// below it.
	fixed bool
	// malformed: some fact has an unreadable range and no range containing
	// the version.
	malformed bool
	// unlisted: some release-tagged fact names no range for the host's line.
	// The fact provably omits the host's line, so it contributes the weakest
	// signal, never known-fixed (#9806, ruling Q1.3).
	unlisted bool
}

func osPackageRangesVerdict(
	observed string,
	pkgs []supplychainmodel.AffectedPackage,
	compare VersionCompareFunc,
) osRangesVerdict {
	var out osRangesVerdict
	for _, pkg := range pkgs {
		if pkg.ReleaseUnlisted {
			switch osUnlistedFactOutcome(observed, pkg, compare) {
			case osUnlistedPossible:
				out.unlisted = true
			case osUnlistedMalformed:
				out.malformed = true
			}
			continue
		}
		contains, fixedBelow, malformed := OsPackageRangeSignals(observed, pkg, compare)
		if OsAffectedFactIsUnverifiedVendor(pkg) {
			// A vendor record of unknown release says nothing exact about the
			// host: a range that contains it or a fix at or below it only
			// leaves the host possibly affected, and never known fixed.
			switch {
			case contains:
				out.unverified = true
			case malformed:
				out.malformed = true
			case fixedBelow:
				out.unverified = true
			}
			continue
		}
		switch {
		case contains && !fixedBelow && OsAffectedFactCarriesReleaseEvidence(pkg):
			out.exact = true
			return out
		case contains && !fixedBelow:
			// Keep scanning: another fact for the CVE may carry release
			// evidence and settle the answer.
			out.unverified = true
		case contains:
			out.ambiguous = true
		case malformed:
			out.malformed = true
		case fixedBelow:
			out.fixed = true
		}
	}
	return out
}

// OsAffectedFactCarriesReleaseEvidence reports whether an affected OS fact's
// ranges and exact-version list describe the host's release line. It is true
// only when ReleaseLine is set, which only a verified join sets (#9945): a
// tagged OSV fact whose ranges name the host's line (#9806 PR-2b), or a vendor
// fact whose purl distro qualifier equals it (selectOSVendorFactLine).
//
// Trust is positive. A fact that skipped selection, a vendor fact whose line is
// another release or unreadable, an untagged OSV fact (the union of every
// release's ranges, #9847, #9848 ruling D) and a blank-source fact all carry
// none, so the answer never depends on selection having run first.
func OsAffectedFactCarriesReleaseEvidence(pkg supplychainmodel.AffectedPackage) bool {
	return pkg.ReleaseLine != ""
}

// OsAffectedFactIsUnverifiedVendor reports whether pkg is a vendor-sourced OS
// fact (any non-OSV source) that no join verified against the host's line and
// that is not marked as another release's: it describes one release of unknown
// identity, so neither its ranges nor its fixes may decide the host.
func OsAffectedFactIsUnverifiedVendor(pkg supplychainmodel.AffectedPackage) bool {
	return pkg.ReleaseLine == "" && !pkg.ReleaseUnlisted &&
		ClassifyAdvisorySource(pkg.Source, pkg.AdvisoryID) != "osv"
}

// OsPackageRangeSignals reads one fact's ECOSYSTEM ranges: whether any range
// contains observed, whether any range that does not contain it has a fix at
// or below it, and whether any range is unreadable. A range whose introduced
// version is above observed contributes neither signal. A single range can
// never set both of the first two, so single-range facts keep the plain
// contains-or-not answer.
func OsPackageRangeSignals(
	observed string,
	pkg supplychainmodel.AffectedPackage,
	compare VersionCompareFunc,
) (contains bool, fixedBelow bool, malformed bool) {
	for _, affectedRange := range pkg.AffectedRanges {
		if !strings.EqualFold(affectedRange.Kind, "ECOSYSTEM") {
			continue
		}
		affected, ok := VersionRangeContainsDecision(affectedRange, observed, compare)
		switch {
		case !ok:
			malformed = true
		case affected:
			contains = true
		default:
			fixed, valid := rangeFixedAtOrBelow(affectedRange, observed, compare)
			if !valid {
				malformed = true
			} else if fixed {
				fixedBelow = true
			}
		}
	}
	return contains, fixedBelow, malformed
}

// rangeFixedAtOrBelow reports whether a range names a fixed version at or
// below observed.
func rangeFixedAtOrBelow(
	affectedRange supplychainmodel.AffectedRange,
	observed string,
	compare VersionCompareFunc,
) (bool, bool) {
	for _, event := range affectedRange.Events {
		if strings.TrimSpace(event.Fixed) == "" {
			continue
		}
		atLeast, valid := VersionAtLeast(observed, event.Fixed, compare)
		if !valid {
			return false, false
		}
		if atLeast {
			return true, true
		}
	}
	return false, true
}

func affectedVersionDecision(reason string) SupplyChainVersionMatchDecision {
	return SupplyChainVersionMatchDecision{
		Status:              finding.SupplyChainImpactAffectedExact,
		Confidence:          "exact",
		RuntimeReachability: "package_manifest",
		Reason:              reason,
	}
}

func knownFixedDecision(reason string) SupplyChainVersionMatchDecision {
	return SupplyChainVersionMatchDecision{
		Status:              finding.SupplyChainImpactNotAffectedKnownFixed,
		Confidence:          "exact",
		RuntimeReachability: "known_fixed",
		Reason:              reason,
	}
}

func malformedVersionDecision() SupplyChainVersionMatchDecision {
	return PossiblyAffectedDecision(SupplyChainVersionReasonMalformedRange, []string{SupplyChainMissingMalformedRange})
}

func malformedInstalledVersionDecision() SupplyChainVersionMatchDecision {
	return PossiblyAffectedDecision(
		SupplyChainVersionReasonMalformedInstalled,
		[]string{SupplyChainMissingMalformedInstalled},
	)
}

// OsPackageSettlesFinding reports whether an installed os_package row decides
// the finding with image_os_package reachability. An exact match always does.
// A release-line ambiguity, an unverified release line (#9848), or a release
// line the advisory does not list (#9806) does when no SBOM component path
// competes: the package is installed, only the advisory's release line is
// unknown or absent.
func OsPackageSettlesFinding(decision SupplyChainVersionMatchDecision, hasComponentPath bool) bool {
	return decision.Status == finding.SupplyChainImpactAffectedExact ||
		(!hasComponentPath && (decision.Reason == SupplyChainVersionReasonOSReleaseAmbiguous ||
			decision.Reason == SupplyChainVersionReasonOSReleaseUnverified ||
			decision.Reason == SupplyChainVersionReasonOSReleaseNotInAdvisory))
}

// PossiblyAffectedDecision executes supply-chain reducer logic in the version package.
func PossiblyAffectedDecision(reason string, missing []string) SupplyChainVersionMatchDecision {
	return SupplyChainVersionMatchDecision{
		Status:          finding.SupplyChainImpactPossiblyAffected,
		Confidence:      "partial",
		Reason:          reason,
		MissingEvidence: missing,
		FailClosed: reason == SupplyChainVersionReasonMalformedRange ||
			reason == SupplyChainVersionReasonMalformedInstalled,
	}
}

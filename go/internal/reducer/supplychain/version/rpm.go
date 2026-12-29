// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// EvaluateRPMVersionMatch executes supply-chain reducer logic in the version package.
func EvaluateRPMVersionMatch(
	observed string,
	fixedVersion string,
	pkgs []supplychainmodel.AffectedPackage,
) SupplyChainVersionMatchDecision {
	if !validRPMEVR(observed) {
		return malformedInstalledVersionDecision()
	}
	if hasOSPackageECOSYSTEMRanges(pkgs) {
		// An OSV rpm fact carries ECOSYSTEM ranges over every release line
		// with no release tag, so it can never settle affected_exact: the
		// release-aware verdict reads a contained version as
		// possibly_affected and a fix at or below it as known fixed (#9844,
		// ruling D inherited from #9848). The exact branches stay armed for
		// a release-evidenced vendor fact under the existing rpm reasons, so
		// no profile, remediation, or telemetry label changes. The family is
		// the guarded one: RPM dist releases order nothing across lines (an
		// el8 host is not past an el9 fix), so an unlisted host must never
		// take the cross-line known-fixed path, and the upstream guard never
		// settles an RPM EVR. Untagged OSV facts never reach that path, and
		// the collector tags no rpm ranges yet, so this only repairs the
		// #9927 rebase signature without changing reachable behavior.
		return EvaluateOSPackageVersionMatch(
			observed,
			fixedVersion,
			pkgs,
			finding.SupplyChainVersionReasonRPMExactAffected,
			finding.SupplyChainVersionReasonRPMKnownFixed,
			finding.SupplyChainVersionReasonRPMExactAffected,
			finding.SupplyChainVersionReasonRPMKnownFixed,
			CompareRPMEVR,
		)
	}
	// An exact-version list names the host only for the release the fact was
	// published for. The host-line table has no rpm row, so no rpm fact earns
	// a verified ReleaseLine and a list match reads possibly_affected with
	// os_release_unverified instead of affected_exact (#9945). A later
	// unreadable entry still fails closed as malformed.
	listedWithoutRelease := false
	for _, pkg := range pkgs {
		for _, affected := range pkg.AffectedVersions {
			cmp, ok := CompareRPMEVR(observed, affected)
			if ok && cmp == 0 {
				if OsAffectedFactCarriesReleaseEvidence(pkg) {
					return affectedVersionDecision(finding.SupplyChainVersionReasonRPMExactAffected)
				}
				listedWithoutRelease = true
			}
			if !ok {
				return malformedVersionDecision()
			}
		}
	}
	if listedWithoutRelease {
		return PossiblyAffectedDecision(SupplyChainVersionReasonOSReleaseUnverified, []string{SupplyChainMissingOSReleaseLine})
	}
	if fixedVersion != "" {
		cmp, ok := CompareRPMEVR(observed, fixedVersion)
		if !ok {
			return malformedVersionDecision()
		}
		if cmp >= 0 {
			return knownFixedDecision(finding.SupplyChainVersionReasonRPMKnownFixed)
		}
	}
	return PossiblyAffectedDecision(SupplyChainVersionReasonNoAffectedMatch, nil)
}

func validRPMEVR(value string) bool {
	evr := strings.TrimSpace(value)
	if evr == "" || strings.ContainsAny(evr, " \t\r\n") {
		return false
	}
	parsed := parseRPMEVR(evr)
	return parsed.version != ""
}

type rpmEVR struct {
	epoch   string
	version string
	release string
}

func parseRPMEVR(raw string) rpmEVR {
	rest := strings.TrimSpace(raw)
	epoch := ""
	if before, after, ok := strings.Cut(rest, ":"); ok && isDecimalString(before) {
		epoch = before
		rest = after
	}
	version := rest
	release := ""
	if before, after, ok := strings.Cut(rest, "-"); ok {
		version = before
		release = after
	}
	return rpmEVR{epoch: epoch, version: version, release: release}
}

// CompareRPMEVR executes supply-chain reducer logic in the version package.
func CompareRPMEVR(a string, b string) (int, bool) {
	left := parseRPMEVR(a)
	right := parseRPMEVR(b)
	if left.version == "" || right.version == "" {
		return 0, false
	}
	if cmp := compareRPMEpoch(left.epoch, right.epoch); cmp != 0 {
		return cmp, true
	}
	if cmp := compareRPMSegments(left.version, right.version); cmp != 0 {
		return cmp, true
	}
	return compareRPMSegments(left.release, right.release), true
}

func compareRPMEpoch(a string, b string) int {
	ai := parseRPMEpoch(a)
	bi := parseRPMEpoch(b)
	switch {
	case ai < bi:
		return -1
	case ai > bi:
		return 1
	default:
		return 0
	}
}

func parseRPMEpoch(value string) int64 {
	if value == "" {
		return 0
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}

func compareRPMSegments(a string, b string) int {
	left := rpmSegmentScanner{value: a}
	right := rpmSegmentScanner{value: b}
	for {
		ls := left.next()
		rs := right.next()
		if ls.value == "" && rs.value == "" {
			return 0
		}
		if ls.value == "" {
			return -1
		}
		if rs.value == "" {
			return 1
		}
		if ls.numeric != rs.numeric {
			if ls.numeric {
				return 1
			}
			return -1
		}
		if cmp := compareRPMSegmentValue(ls, rs); cmp != 0 {
			return cmp
		}
	}
}

type rpmSegment struct {
	value   string
	numeric bool
}

type rpmSegmentScanner struct {
	value string
	pos   int
}

func (s *rpmSegmentScanner) next() rpmSegment {
	for s.pos < len(s.value) && !isRPMSegmentByte(s.value[s.pos]) {
		s.pos++
	}
	if s.pos >= len(s.value) {
		return rpmSegment{}
	}
	start := s.pos
	numeric := unicode.IsDigit(rune(s.value[s.pos]))
	for s.pos < len(s.value) {
		r := rune(s.value[s.pos])
		if numeric != unicode.IsDigit(r) || !isRPMSegmentByte(s.value[s.pos]) {
			break
		}
		s.pos++
	}
	return rpmSegment{value: s.value[start:s.pos], numeric: numeric}
}

func compareRPMSegmentValue(a rpmSegment, b rpmSegment) int {
	left := a.value
	right := b.value
	if a.numeric {
		left = strings.TrimLeft(left, "0")
		right = strings.TrimLeft(right, "0")
		if len(left) != len(right) {
			if len(left) < len(right) {
				return -1
			}
			return 1
		}
	}
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	default:
		return 0
	}
}

func isRPMSegmentByte(value byte) bool {
	r := rune(value)
	return unicode.IsDigit(r) || unicode.IsLetter(r)
}

func isDecimalString(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

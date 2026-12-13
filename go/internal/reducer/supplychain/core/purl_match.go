// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

type cpeMatchOutcome uint8

const (
	cpeMatchNone cpeMatchOutcome = iota
	cpeMatchExact
	cpeMatchRange
	cpeMatchUnboundedWildcardSkipped
)

// componentMatchesAffectedPackage reports whether an SBOM component and a
// vulnerability affected_package describe the same package.
func componentMatchesAffectedPackage(component supplychainmodel.SBOMComponent, pkg supplychainmodel.AffectedPackage) bool {
	if pkg.PURL != "" && component.PURL == pkg.PURL {
		return true
	}
	if pkg.PackageID != "" && component.PackageID == pkg.PackageID {
		return true
	}
	if pkg.PURL != "" && component.PURL != "" &&
		packageIDFromPURL(component.PURL) == packageIDFromPURL(pkg.PURL) {
		return true
	}
	return false
}

func affectedProductHasVersionBounds(product supplychainmodel.AffectedProduct) bool {
	return product.VersionStartIncluding != "" ||
		product.VersionStartExcluding != "" ||
		product.VersionEndIncluding != "" ||
		product.VersionEndExcluding != ""
}

func componentMatchesAffectedProduct(component supplychainmodel.SBOMComponent, product supplychainmodel.AffectedProduct) bool {
	outcome := evaluateCPEProductMatch(component, product)
	return outcome == cpeMatchExact || outcome == cpeMatchRange
}

func evaluateCPEProductMatch(component supplychainmodel.SBOMComponent, product supplychainmodel.AffectedProduct) cpeMatchOutcome {
	criteria := strings.TrimSpace(product.Criteria)
	cpe := strings.TrimSpace(component.CPE)
	if criteria == "" || cpe == "" {
		return cpeMatchNone
	}
	hasBounds := affectedProductHasVersionBounds(product)
	// Fail closed if a wildcard-CPE component carries conflicting PayloadVersion
	// and PURLVersion even when Criteria == CPE (#11098).
	if isWildcardVersionCPE23(cpe) && sbomComponentVersionsConflict(component) {
		return cpeMatchNone
	}
	// Legacy exact fast path: preserves 100% of existing exact-text matches
	// when no version bounds are present (#11098).
	if !hasBounds && strings.EqualFold(criteria, cpe) {
		return cpeMatchExact
	}
	prodCPE, prodOK := parseCPE23(criteria)
	compCPE, compOK := parseCPE23(cpe)
	if !prodOK || !compOK || !cpe23SameIdentity(compCPE, prodCPE) {
		return cpeMatchNone
	}
	if !cpe23TailCompatible(compCPE.tail, prodCPE.tail) {
		return cpeMatchNone
	}
	// Unbounded wildcards (* or - with no version_* bounds) fail closed for
	// any component carrying a concrete version (#11098).
	if isCPEWildcard(prodCPE.version) && !hasBounds {
		if ver, ok := sbomComponentEffectiveVersion(component); ok && ver != "" {
			return cpeMatchUnboundedWildcardSkipped
		}
		return cpeMatchNone
	}
	compVer, ok := sbomComponentEffectiveVersion(component)
	if !ok || compVer == "" {
		return cpeMatchNone
	}
	if !isCPEWildcard(prodCPE.version) {
		c, ok := compareCPEVersion(compVer, prodCPE.version)
		if !ok || c != 0 {
			return cpeMatchNone
		}
	}
	if hasBounds && !cpeVersionSatisfiesBounds(compVer, product) {
		return cpeMatchNone
	}
	return cpeMatchRange
}

func cpeVersionSatisfiesBounds(version string, product supplychainmodel.AffectedProduct) bool {
	if product.VersionStartIncluding != "" {
		if c, ok := compareCPEVersion(version, product.VersionStartIncluding); !ok || c < 0 {
			return false
		}
	}
	if product.VersionStartExcluding != "" {
		if c, ok := compareCPEVersion(version, product.VersionStartExcluding); !ok || c <= 0 {
			return false
		}
	}
	if product.VersionEndIncluding != "" {
		if c, ok := compareCPEVersion(version, product.VersionEndIncluding); !ok || c > 0 {
			return false
		}
	}
	if product.VersionEndExcluding != "" {
		if c, ok := compareCPEVersion(version, product.VersionEndExcluding); !ok || c >= 0 {
			return false
		}
	}
	return true
}

// sbomComponentVersionsConflict reports whether PayloadVersion and PURLVersion
// are both set and do not compare equal.
func sbomComponentVersionsConflict(component supplychainmodel.SBOMComponent) bool {
	pv := strings.TrimSpace(component.PayloadVersion)
	uv := strings.TrimSpace(component.PURLVersion)
	if pv == "" || uv == "" {
		return false
	}
	c, ok := compareCPEVersion(pv, uv)
	return !ok || c != 0
}

// sbomComponentEffectiveVersion returns (ver, true) iff a non-empty effective version exists; ok is always false when ver == "".
// It resolves the version for CPE 2.3 range comparison (#11098): the pinned CPE
// version wins over component.Version. When the CPE version is wildcarded and
// PayloadVersion and PURLVersion disagree, it fails closed.
func sbomComponentEffectiveVersion(component supplychainmodel.SBOMComponent) (string, bool) {
	if cpeVer := versionFromCPE23Criteria(component.CPE); cpeVer != "" {
		return cpeVer, true
	}
	if sbomComponentVersionsConflict(component) {
		return "", false
	}
	v := strings.TrimSpace(component.Version)
	return v, v != ""
}

// packageIDFromPURL returns the purl with any version qualifier removed.
func packageIDFromPURL(purl string) string {
	identity, _ := splitPackagePURLVersion(purl)
	return identity
}

func versionFromPURL(purl string) string {
	_, version := splitPackagePURLVersion(purl)
	return version
}

func splitPackagePURLVersion(purl string) (string, string) {
	purl = strings.TrimSpace(purl)
	base := purl
	if cut := strings.IndexAny(base, "?#"); cut >= 0 {
		base = base[:cut]
	}
	at := strings.LastIndex(base, "@")
	if at <= strings.LastIndex(base, "/") {
		return purl, ""
	}
	return base[:at], base[at+1:]
}

func versionFromCPE23Criteria(criteria string) string {
	parsed, ok := parseCPE23(criteria)
	if !ok || isCPEWildcard(parsed.version) {
		return ""
	}
	return parsed.version
}

type parsedCPE23 struct {
	part, vendor, product, version string
	tail                           [7]string
}

func isCPEWildcard(value string) bool { return value == "*" || value == "-" }

func isWildcardVersionCPE23(criteria string) bool {
	parsed, ok := parseCPE23(criteria)
	return ok && isCPEWildcard(parsed.version)
}

func cpe23SameIdentity(a, b parsedCPE23) bool {
	return strings.EqualFold(a.part, b.part) &&
		strings.EqualFold(a.vendor, b.vendor) &&
		strings.EqualFold(a.product, b.product)
}

func (c parsedCPE23) identityKey() string {
	return strings.ToLower(c.part) + "\x00" + strings.ToLower(c.vendor) + "\x00" + strings.ToLower(c.product)
}

func cpe23TailCompatible(compTail, prodTail [7]string) bool {
	for i := range prodTail {
		p, c := prodTail[i], compTail[i]
		switch p {
		case "*":
		case "-":
			if c != "-" && c != "*" {
				return false
			}
		default:
			if c == "*" || c == "-" || !strings.EqualFold(c, p) {
				return false
			}
		}
	}
	return true
}

func parseCPE23(raw string) (parsedCPE23, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 8 || !strings.EqualFold(s[:8], "cpe:2.3:") {
		return parsedCPE23{}, false
	}
	fields := splitCPE23Fields(s[8:])
	if len(fields) < 4 || len(fields) > 11 {
		return parsedCPE23{}, false
	}
	out := parsedCPE23{
		part:    strings.TrimSpace(fields[0]),
		vendor:  strings.TrimSpace(fields[1]),
		product: strings.TrimSpace(fields[2]),
		version: strings.TrimSpace(fields[3]),
	}
	if out.part == "" || isCPEWildcard(out.part) ||
		out.vendor == "" || isCPEWildcard(out.vendor) ||
		out.product == "" || isCPEWildcard(out.product) ||
		out.version == "" {
		return parsedCPE23{}, false
	}
	for i := range out.tail {
		if 4+i < len(fields) {
			val := strings.TrimSpace(fields[4+i])
			if val == "" {
				return parsedCPE23{}, false
			}
			out.tail[i] = val
		} else {
			out.tail[i] = "*"
		}
	}
	return out, true
}

func splitCPE23Fields(rest string) []string {
	var fields []string
	start := 0
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\\' && i+1 < len(rest) {
			i++
			continue
		}
		if rest[i] == ':' {
			fields = append(fields, rest[start:i])
			start = i + 1
		}
	}
	return append(fields, rest[start:])
}

type cpeVersion struct {
	nums      []int
	letter    string
	patchNum  int
	tier      int
	subRank   int
	qualNums  []int
	qualExtra string
}

// compareCPEVersion compares two CPE version strings deterministically and
// fails closed (ok=false) on empty, wildcarded, non-numeric-leading, or
// unrecognized tokens (#11098).
func compareCPEVersion(a, b string) (int, bool) {
	va, ok := parseCPEVersion(a)
	if !ok {
		return 0, false
	}
	vb, ok := parseCPEVersion(b)
	if !ok {
		return 0, false
	}
	for i := 0; i < max(len(va.nums), len(vb.nums)); i++ {
		na, nb := 0, 0
		if i < len(va.nums) {
			na = va.nums[i]
		}
		if i < len(vb.nums) {
			nb = vb.nums[i]
		}
		if c := cmp.Compare(na, nb); c != 0 {
			return c, true
		}
	}
	if c := cmp.Compare(va.letter, vb.letter); c != 0 {
		return c, true
	}
	if c := cmp.Compare(va.patchNum, vb.patchNum); c != 0 {
		return c, true
	}
	if c := cmp.Compare(va.tier, vb.tier); c != 0 {
		return c, true
	}
	if c := cmp.Compare(va.subRank, vb.subRank); c != 0 {
		return c, true
	}
	for i := 0; i < max(len(va.qualNums), len(vb.qualNums)); i++ {
		qa, qb := 0, 0
		if i < len(va.qualNums) {
			qa = va.qualNums[i]
		}
		if i < len(vb.qualNums) {
			qb = vb.qualNums[i]
		}
		if c := cmp.Compare(qa, qb); c != 0 {
			return c, true
		}
	}
	return cmp.Compare(va.qualExtra, vb.qualExtra), true
}

func parseCPEVersion(raw string) (cpeVersion, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n*?") {
		return cpeVersion{}, false
	}
	if plus := strings.IndexByte(s, '+'); plus >= 0 {
		if plus == 0 {
			return cpeVersion{}, false
		}
		s = s[:plus]
	}
	if s[0] < '0' || s[0] > '9' {
		return cpeVersion{}, false
	}
	core, suffix, sep := splitCPEVersionSuffix(s)
	var out cpeVersion
	parts := strings.FieldsFunc(core, func(r rune) bool { return r == '.' || r == '_' })
	if len(parts) == 0 {
		return cpeVersion{}, false
	}
	for i, part := range parts {
		n, tail, ok := splitLeadingDigits(part)
		if !ok {
			return cpeVersion{}, false
		}
		out.nums = append(out.nums, n)
		if tail == "" {
			continue
		}
		if i != len(parts)-1 || !applyAttachedCPECoreTail(&out, tail) {
			return cpeVersion{}, false
		}
	}
	if sep != 0 && !applyCPEVersionSuffix(&out, sep, suffix) {
		return cpeVersion{}, false
	}
	return out, true
}

func splitCPEVersionSuffix(s string) (string, string, byte) {
	for i := 0; i < len(s); i++ {
		if s[i] == '-' || s[i] == '~' {
			return s[:i], s[i+1:], s[i]
		}
	}
	return s, "", 0
}

func splitLeadingDigits(s string) (int, string, bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, "", false
	}
	n, err := strconv.Atoi(s[:i])
	if err != nil {
		return 0, "", false
	}
	return n, s[i:], true
}

func applyAttachedCPECoreTail(out *cpeVersion, tail string) bool {
	lower := strings.ToLower(tail)
	if len(lower) == 1 && lower[0] >= 'a' && lower[0] <= 'z' {
		out.letter = lower
		return true
	}
	if len(lower) >= 2 && lower[0] == 'p' {
		if n, rem, ok := splitLeadingDigits(lower[1:]); ok && rem == "" && n > 0 {
			out.patchNum = n
			return true
		}
	}
	return applyCPEVersionSuffix(out, '-', lower)
}

func applyCPEVersionSuffix(out *cpeVersion, sep byte, suffix string) bool {
	lower := strings.ToLower(strings.TrimSpace(suffix))
	if lower == "" {
		return false
	}
	if sep == '~' {
		out.tier, out.subRank = -1, 1
		out.qualNums, out.qualExtra = parseSuffixQualifiers(lower)
		return true
	}
	for _, tag := range []struct {
		prefix string
		rank   int
	}{
		{"snapshot", 1}, {"dev", 2}, {"alpha", 3}, {"beta", 4}, {"preview", 5}, {"pre", 6}, {"rc", 7}, {"a", 3}, {"b", 4},
	} {
		if rem, ok := matchSuffixTag(lower, tag.prefix); ok {
			if (tag.prefix == "a" || tag.prefix == "b") && rem != "" && (rem[0] < '0' || rem[0] > '9') && rem[0] != '.' {
				continue
			}
			out.tier, out.subRank = -1, tag.rank
			out.qualNums, out.qualExtra = parseSuffixQualifiers(rem)
			return true
		}
	}
	for _, tag := range []struct {
		prefix string
		rank   int
	}{
		{"patch", 1}, {"sp", 2}, {"p", 3}, {"r", 4},
	} {
		if rem, ok := matchSuffixTag(lower, tag.prefix); ok && rem != "" {
			rem = strings.TrimPrefix(rem, ".")
			if n, rest, ok := splitLeadingDigits(rem); ok && rest == "" {
				out.tier, out.subRank, out.qualNums = 1, tag.rank, []int{n}
				return true
			}
			return false
		}
	}
	return false
}

func matchSuffixTag(lower, prefix string) (string, bool) {
	if !strings.HasPrefix(lower, prefix) {
		return "", false
	}
	rem := lower[len(prefix):]
	if rem == "" || rem[0] == '.' || rem[0] == '-' || (rem[0] >= '0' && rem[0] <= '9') {
		return rem, true
	}
	return "", false
}

func parseSuffixQualifiers(rem string) ([]int, string) {
	rem = strings.TrimLeft(rem, ".-_")
	if rem == "" {
		return nil, ""
	}
	var nums []int
	parts := strings.FieldsFunc(rem, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	for i, part := range parts {
		n, rest, ok := splitLeadingDigits(part)
		if !ok || rest != "" {
			return nums, strings.Join(parts[i:], ".")
		}
		nums = append(nums, n)
	}
	return nums, ""
}

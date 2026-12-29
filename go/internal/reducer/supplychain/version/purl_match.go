// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// CpeMatchOutcome defines a supply-chain domain type in the version package.
type CpeMatchOutcome uint8

const (
	// CpeMatchNone defines a supply-chain domain constant in the version package.
	CpeMatchNone CpeMatchOutcome = iota
	// CpeMatchExact defines a supply-chain domain constant in the version package.
	CpeMatchExact
	// CpeMatchRange defines a supply-chain domain constant in the version package.
	CpeMatchRange
	// CpeMatchUnboundedWildcardSkipped defines a supply-chain domain constant in the version package.
	CpeMatchUnboundedWildcardSkipped
)

// ComponentMatchesAffectedPackage reports whether an SBOM component and a
// vulnerability affected_package describe the same package.
func ComponentMatchesAffectedPackage(component supplychainmodel.SBOMComponent, pkg supplychainmodel.AffectedPackage) bool {
	if pkg.PURL != "" && component.PURL == pkg.PURL {
		return true
	}
	if pkg.PackageID != "" && component.PackageID == pkg.PackageID {
		return true
	}
	if pkg.PURL != "" && component.PURL != "" &&
		PackageIDFromPURL(component.PURL) == PackageIDFromPURL(pkg.PURL) {
		return true
	}
	return false
}

// AffectedProductHasVersionBounds executes supply-chain reducer logic in the version package.
func AffectedProductHasVersionBounds(product supplychainmodel.AffectedProduct) bool {
	return product.VersionStartIncluding != "" ||
		product.VersionStartExcluding != "" ||
		product.VersionEndIncluding != "" ||
		product.VersionEndExcluding != ""
}

// ComponentMatchesAffectedProduct executes supply-chain reducer logic in the version package.
func ComponentMatchesAffectedProduct(component supplychainmodel.SBOMComponent, product supplychainmodel.AffectedProduct) bool {
	outcome := EvaluateCPEProductMatch(component, product)
	return outcome == CpeMatchExact || outcome == CpeMatchRange
}

// EvaluateCPEProductMatch executes supply-chain reducer logic in the version package.
func EvaluateCPEProductMatch(component supplychainmodel.SBOMComponent, product supplychainmodel.AffectedProduct) CpeMatchOutcome {
	criteria := strings.TrimSpace(product.Criteria)
	cpe := strings.TrimSpace(component.CPE)
	if criteria == "" || cpe == "" {
		return CpeMatchNone
	}
	hasBounds := AffectedProductHasVersionBounds(product)
	// Fail closed if a wildcard-CPE component carries conflicting PayloadVersion
	// and PURLVersion even when Criteria == CPE (#11098).
	if IsWildcardVersionCPE23(cpe) && sbomComponentVersionsConflict(component) {
		return CpeMatchNone
	}
	// Legacy exact fast path: preserves 100% of existing exact-text matches
	// when no version bounds are present (#11098).
	if !hasBounds && strings.EqualFold(criteria, cpe) {
		return CpeMatchExact
	}
	prodCPE, prodOK := ParseCPE23(criteria)
	compCPE, compOK := ParseCPE23(cpe)
	if !prodOK || !compOK || !cpe23SameIdentity(compCPE, prodCPE) {
		return CpeMatchNone
	}
	if !cpe23TailCompatible(compCPE.Tail, prodCPE.Tail) {
		return CpeMatchNone
	}
	// Unbounded wildcards (* or - with no version_* bounds) fail closed for
	// any component carrying a concrete version (#11098).
	if IsCPEWildcard(prodCPE.Version) && !hasBounds {
		if ver, ok := SbomComponentEffectiveVersion(component); ok && ver != "" {
			return CpeMatchUnboundedWildcardSkipped
		}
		return CpeMatchNone
	}
	compVer, ok := SbomComponentEffectiveVersion(component)
	if !ok || compVer == "" {
		return CpeMatchNone
	}
	if !IsCPEWildcard(prodCPE.Version) {
		c, ok := CompareCPEVersion(compVer, prodCPE.Version)
		if !ok || c != 0 {
			return CpeMatchNone
		}
	}
	if hasBounds && !CpeVersionSatisfiesBounds(compVer, product) {
		return CpeMatchNone
	}
	return CpeMatchRange
}

// CpeVersionSatisfiesBounds executes supply-chain reducer logic in the version package.
func CpeVersionSatisfiesBounds(version string, product supplychainmodel.AffectedProduct) bool {
	if product.VersionStartIncluding != "" {
		if c, ok := CompareCPEVersion(version, product.VersionStartIncluding); !ok || c < 0 {
			return false
		}
	}
	if product.VersionStartExcluding != "" {
		if c, ok := CompareCPEVersion(version, product.VersionStartExcluding); !ok || c <= 0 {
			return false
		}
	}
	if product.VersionEndIncluding != "" {
		if c, ok := CompareCPEVersion(version, product.VersionEndIncluding); !ok || c > 0 {
			return false
		}
	}
	if product.VersionEndExcluding != "" {
		if c, ok := CompareCPEVersion(version, product.VersionEndExcluding); !ok || c >= 0 {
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
	c, ok := CompareCPEVersion(pv, uv)
	return !ok || c != 0
}

// SbomComponentEffectiveVersion returns (ver, true) iff a non-empty effective version exists; ok is always false when ver == "".
// It resolves the version for CPE 2.3 range comparison (#11098): the pinned CPE
// version wins over component.Version. When the CPE version is wildcarded and
// PayloadVersion and PURLVersion disagree, it fails closed.
func SbomComponentEffectiveVersion(component supplychainmodel.SBOMComponent) (string, bool) {
	if cpeVer := VersionFromCPE23Criteria(component.CPE); cpeVer != "" {
		return cpeVer, true
	}
	if sbomComponentVersionsConflict(component) {
		return "", false
	}
	v := strings.TrimSpace(component.Version)
	return v, v != ""
}

// PackageIDFromPURL returns the purl with any version qualifier removed.
func PackageIDFromPURL(purl string) string {
	identity, _ := SplitPackagePURLVersion(purl)
	return identity
}

// VersionFromPURL executes supply-chain reducer logic in the version package.
func VersionFromPURL(purl string) string {
	_, version := SplitPackagePURLVersion(purl)
	return version
}

// SplitPackagePURLVersion executes supply-chain reducer logic in the version package.
func SplitPackagePURLVersion(purl string) (string, string) {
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

// VersionFromCPE23Criteria executes supply-chain reducer logic in the version package.
func VersionFromCPE23Criteria(criteria string) string {
	parsed, ok := ParseCPE23(criteria)
	if !ok || IsCPEWildcard(parsed.Version) {
		return ""
	}
	return parsed.Version
}

// ParsedCPE23 defines a supply-chain domain type in the version package.
type ParsedCPE23 struct {
	Part, Vendor, Product, Version string
	Tail                           [7]string
}

// IsCPEWildcard executes supply-chain reducer logic in the version package.
func IsCPEWildcard(value string) bool { return value == "*" || value == "-" }

// IsWildcardVersionCPE23 executes supply-chain reducer logic in the version package.
func IsWildcardVersionCPE23(criteria string) bool {
	parsed, ok := ParseCPE23(criteria)
	return ok && IsCPEWildcard(parsed.Version)
}

func cpe23SameIdentity(a, b ParsedCPE23) bool {
	return strings.EqualFold(a.Part, b.Part) &&
		strings.EqualFold(a.Vendor, b.Vendor) &&
		strings.EqualFold(a.Product, b.Product)
}

// IdentityKey handles this operation in the version package.
func (c ParsedCPE23) IdentityKey() string {
	return strings.ToLower(c.Part) + "\x00" + strings.ToLower(c.Vendor) + "\x00" + strings.ToLower(c.Product)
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

// ParseCPE23 executes supply-chain reducer logic in the version package.
func ParseCPE23(raw string) (ParsedCPE23, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 8 || !strings.EqualFold(s[:8], "cpe:2.3:") {
		return ParsedCPE23{}, false
	}
	fields := splitCPE23Fields(s[8:])
	if len(fields) < 4 || len(fields) > 11 {
		return ParsedCPE23{}, false
	}
	out := ParsedCPE23{
		Part:    strings.TrimSpace(fields[0]),
		Vendor:  strings.TrimSpace(fields[1]),
		Product: strings.TrimSpace(fields[2]),
		Version: strings.TrimSpace(fields[3]),
	}
	if out.Part == "" || IsCPEWildcard(out.Part) ||
		out.Vendor == "" || IsCPEWildcard(out.Vendor) ||
		out.Product == "" || IsCPEWildcard(out.Product) ||
		out.Version == "" {
		return ParsedCPE23{}, false
	}
	for i := range out.Tail {
		if 4+i < len(fields) {
			val := strings.TrimSpace(fields[4+i])
			if val == "" {
				return ParsedCPE23{}, false
			}
			out.Tail[i] = val
		} else {
			out.Tail[i] = "*"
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

// CompareCPEVersion compares two CPE version strings deterministically and
// fails closed (ok=false) on empty, wildcarded, non-numeric-leading, or
// unrecognized tokens (#11098).
func CompareCPEVersion(a, b string) (int, bool) {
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

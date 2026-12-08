// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cpe

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

const (
	// ConfidenceCPEExact classifies a direct canonical curated GAV-to-CPE or
	// unambiguous reverse-DNS vendor+product match backed by version evaluation.
	ConfidenceCPEExact = "cpe_exact"
	// ConfidenceCPEMapped classifies a deterministic curated alias or host
	// package mapping (such as SSM RPM/deb application names or legacy Maven
	// group relocations).
	ConfidenceCPEMapped = "cpe_mapped"
)

// CPE23 is a parsed CPE 2.3 formatted string (cpe:2.3:part:vendor:product:...).
type CPE23 struct {
	Part      string
	Vendor    string
	Product   string
	Version   string
	Update    string
	Edition   string
	Language  string
	SWEdition string
	TargetSW  string
	TargetHW  string
	Other     string
}

// Match is one deterministic CPE match decision with explicit confidence tier
// and status/version evaluation.
type Match struct {
	Product         supplychainmodel.AffectedProduct
	CPE             CPE23
	Vendor          string
	ProductName     string
	ObservedVersion string
	RequestedRange  string
	FixedVersion    string
	VulnerableRange string
	MatchReason     string
	Status          string
	Confidence      string
}

// ParseCPE23 parses a CPE 2.3 formatted URI string into its 11 attributes.
func ParseCPE23(raw string) (CPE23, bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "cpe:2.3:") {
		return CPE23{}, false
	}
	parts := splitUnescapedColons(trimmed)
	if len(parts) < 6 {
		return CPE23{}, false
	}
	get := func(idx int) string {
		if idx < len(parts) {
			return unescapeCPEValue(parts[idx])
		}
		return "*"
	}
	parsed := CPE23{
		Part:      strings.ToLower(strings.TrimSpace(get(2))),
		Vendor:    strings.ToLower(strings.TrimSpace(get(3))),
		Product:   strings.ToLower(strings.TrimSpace(get(4))),
		Version:   strings.TrimSpace(get(5)),
		Update:    strings.TrimSpace(get(6)),
		Edition:   strings.TrimSpace(get(7)),
		Language:  strings.TrimSpace(get(8)),
		SWEdition: strings.TrimSpace(get(9)),
		TargetSW:  strings.ToLower(strings.TrimSpace(get(10))),
		TargetHW:  strings.TrimSpace(get(11)),
		Other:     strings.TrimSpace(get(12)),
	}
	if parsed.Vendor == "" || parsed.Vendor == "*" || parsed.Vendor == "-" {
		return CPE23{}, false
	}
	if parsed.Product == "" || parsed.Product == "*" || parsed.Product == "-" {
		return CPE23{}, false
	}
	return parsed, true
}

func splitUnescapedColons(raw string) []string {
	var parts []string
	var cur strings.Builder
	escaped := false
	for _, r := range raw {
		if escaped {
			cur.WriteRune('\\')
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == ':' {
			parts = append(parts, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if escaped {
		cur.WriteRune('\\')
	}
	parts = append(parts, cur.String())
	return parts
}

func unescapeCPEValue(raw string) string {
	var out strings.Builder
	escaped := false
	for _, r := range raw {
		if escaped {
			out.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

func isWildcardOrNA(val string) bool {
	v := strings.TrimSpace(val)
	return v == "" || v == "*" || v == "-"
}

// evaluateVersion compares an observed version against a CPE version field and
// NVD version range bounds.
func evaluateVersion(
	observed string,
	spec CPE23,
	prod supplychainmodel.AffectedProduct,
	rangeReason string,
	exactReason string,
	fixedReason string,
	unknownReason string,
) (status, reason, vulnRange, fixedVer string, matched bool) {
	obs := normalizeObservedVersion(observed)
	hasRange := prod.VersionStartIncluding != "" ||
		prod.VersionStartExcluding != "" ||
		prod.VersionEndIncluding != "" ||
		prod.VersionEndExcluding != ""
	vulnRange = formatRangeDescription(spec, prod)

	if obs == "" {
		return "possibly_affected", unknownReason, vulnRange, "", true
	}

	if hasRange {
		return evaluateVersionRange(obs, prod, vulnRange, rangeReason, fixedReason)
	}

	if isWildcardOrNA(spec.Version) {
		return "affected_derived", rangeReason, vulnRange, "", true
	}

	cpeVer := normalizeObservedVersion(spec.Version)
	if !isWildcardOrNA(spec.Update) {
		upd := strings.ToLower(strings.TrimSpace(spec.Update))
		if uDigits, ok := parseJavaUpdateSuffix(upd); ok && !strings.ContainsAny(cpeVer, "u_") {
			if !strings.ContainsRune(cpeVer, '.') {
				cpeVer = cpeVer + "u" + uDigits
			} else {
				cpeVer = cpeVer + "_" + uDigits
			}
		} else {
			cpeVer = cpeVer + "-" + upd
		}
	}
	cmp, ok := compareVersions(obs, cpeVer)
	if !ok {
		if strings.EqualFold(obs, cpeVer) {
			return "affected_exact", exactReason, vulnRange, "", true
		}
		return "possibly_affected", unknownReason, vulnRange, "", true
	}
	if cmp == 0 {
		return "affected_exact", exactReason, vulnRange, "", true
	}
	return "", "", "", "", false
}

func evaluateVersionRange(
	obs string,
	prod supplychainmodel.AffectedProduct,
	vulnRange string,
	rangeReason string,
	fixedReason string,
) (status, reason, outRange, fixedVer string, matched bool) {
	if prod.VersionStartIncluding != "" {
		cmp, ok := compareVersions(obs, normalizeObservedVersion(prod.VersionStartIncluding))
		if !ok {
			return "possibly_affected", rangeReason, vulnRange, "", true
		}
		if cmp < 0 {
			return "", "", "", "", false
		}
	}
	if prod.VersionStartExcluding != "" {
		cmp, ok := compareVersions(obs, normalizeObservedVersion(prod.VersionStartExcluding))
		if !ok {
			return "possibly_affected", rangeReason, vulnRange, "", true
		}
		if cmp <= 0 {
			return "", "", "", "", false
		}
	}
	if prod.VersionEndExcluding != "" {
		cmp, ok := compareVersions(obs, normalizeObservedVersion(prod.VersionEndExcluding))
		if !ok {
			return "possibly_affected", rangeReason, vulnRange, "", true
		}
		if cmp >= 0 {
			return "not_affected_known_fixed", fixedReason, vulnRange, prod.VersionEndExcluding, true
		}
	}
	if prod.VersionEndIncluding != "" {
		cmp, ok := compareVersions(obs, normalizeObservedVersion(prod.VersionEndIncluding))
		if !ok {
			return "possibly_affected", rangeReason, vulnRange, "", true
		}
		if cmp > 0 {
			return "not_affected_known_fixed", fixedReason, vulnRange, ">" + prod.VersionEndIncluding, true
		}
	}
	return "affected_exact", rangeReason, vulnRange, "", true
}

func formatRangeDescription(spec CPE23, prod supplychainmodel.AffectedProduct) string {
	var parts []string
	if prod.VersionStartIncluding != "" {
		parts = append(parts, ">= "+prod.VersionStartIncluding)
	}
	if prod.VersionStartExcluding != "" {
		parts = append(parts, "> "+prod.VersionStartExcluding)
	}
	if prod.VersionEndExcluding != "" {
		parts = append(parts, "< "+prod.VersionEndExcluding)
	}
	if prod.VersionEndIncluding != "" {
		parts = append(parts, "<= "+prod.VersionEndIncluding)
	}
	if len(parts) > 0 {
		return strings.Join(parts, " AND ")
	}
	if !isWildcardOrNA(spec.Version) {
		return "= " + spec.Version
	}
	return ""
}

func normalizeToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "-", "_")
	return s
}

// ProductKey returns the canonical lookup key for a (vendor, product) CPE pair.
func ProductKey(vendor, product string) string {
	return normalizeToken(vendor) + ":" + normalizeToken(product)
}

func formatWildcardCPE23(vendor, product string) string {
	return "cpe:2.3:a:" + vendor + ":" + product + ":*:*:*:*:*:*:*:*"
}

func uniqueSorted(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	slices.Sort(out)
	return out
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package alert

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/contract/str"
)

// SecurityAlertReconciliationFactFilter bounds active security-alert
// reconciliation fact loads by repository, package, CVE, and GHSA keys.
type SecurityAlertReconciliationFactFilter struct {
	RepositoryIDs []string
	PackageIDs    []string
	CVEIDs        []string
	GHSAIDs       []string
}

// SupportsKeyMatches reports whether a support payload carries the
// reconciliation filter's keys: one of the filter's packages when the filter
// names any, and one of its CVE or advisory identifiers.
func SupportsKeyMatches(
	filter SecurityAlertReconciliationFactFilter,
	payload map[string]any,
) bool {
	if len(filter.PackageIDs) > 0 {
		payloadPackageID := str.PayloadStr(payload, "package_id")
		matchedPackage := false
		for _, candidate := range filter.PackageIDs {
			if PackageIDsMatch(candidate, payloadPackageID) {
				matchedPackage = true
				break
			}
		}
		if !matchedPackage {
			return false
		}
	}
	return AdvisoryIDsMatch(
		filter.CVEIDs,
		filter.GHSAIDs,
		str.PayloadStr(payload, "cve_id"),
		str.PayloadStr(payload, "advisory_id"),
		ExtractImpactAdvisorySources(payload),
	)
}

// AdvisoryIDsMatch reports whether any of impactCVEID, impactAdvisoryID, or
// impactAdvisorySources matches cveIDs or ghsaIDs case-insensitively.
func AdvisoryIDsMatch(
	cveIDs []string,
	ghsaIDs []string,
	impactCVEID string,
	impactAdvisoryID string,
	impactAdvisorySources []string,
) bool {
	if len(cveIDs) == 0 && len(ghsaIDs) == 0 {
		return false
	}
	if IDMatches(cveIDs, impactCVEID) ||
		IDMatches(ghsaIDs, impactCVEID) ||
		IDMatches(cveIDs, impactAdvisoryID) ||
		IDMatches(ghsaIDs, impactAdvisoryID) {
		return true
	}
	for _, sourceID := range impactAdvisorySources {
		if IDMatches(cveIDs, sourceID) || IDMatches(ghsaIDs, sourceID) {
			return true
		}
	}
	return false
}

// ExtractImpactAdvisorySources collects deduplicated sorted advisory IDs from
// top-level advisory_sources and provenance.{advisory_sources,advisory_group_members}.
func ExtractImpactAdvisorySources(payload map[string]any) []string {
	if len(payload) == 0 {
		return nil
	}
	var ids []string
	collectFromSlice := func(raw any) {
		switch items := raw.(type) {
		case []map[string]any:
			for _, item := range items {
				if id := str.PayloadStr(item, "advisory_id"); id != "" {
					ids = append(ids, id)
				}
			}
		case []any:
			for _, elem := range items {
				if item, ok := elem.(map[string]any); ok {
					if id := str.PayloadStr(item, "advisory_id"); id != "" {
						ids = append(ids, id)
					}
				}
			}
		}
	}
	collectFromSlice(payload["advisory_sources"])
	if provenance, ok := payload["provenance"].(map[string]any); ok {
		collectFromSlice(provenance["advisory_sources"])
		ids = append(ids, payloadStringSlice(provenance["advisory_group_members"])...)
	}
	return uniqueSortedStrings(ids)
}

// CanonicalPackageID canonicalizes a pkg: PURL to a package URI when possible.
func CanonicalPackageID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(packageidentity.LowerASCII(trimmed), "pkg:") {
		if canonical, err := packageidentity.PackageIDFromPURL(trimmed); err == nil && canonical != "" {
			return canonical
		}
	}
	return trimmed
}

// PackageIDsMatch reports whether two package identifiers represent the same
// package via exact equality, canonicalized PURL equality, or overlapping
// consumption keys.
func PackageIDsMatch(left, right string) bool {
	left = strings.TrimSpace(left)
	if left == "" {
		return false
	}
	right = strings.TrimSpace(right)
	if right == "" {
		return false
	}
	if left == right {
		return true
	}
	if CanonicalPackageID(left) == CanonicalPackageID(right) {
		return true
	}
	return ConsumptionKeysOverlap(
		PackageConsumptionKeys(left),
		PackageConsumptionKeys(right),
	)
}

// PackageConsumptionKeys derives canonical consumption keys from a PURL,
// package URI, or custom-registry package URI.
func PackageConsumptionKeys(rawPackageID string) []packageidentity.ConsumptionKey {
	trimmed := strings.TrimSpace(rawPackageID)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(packageidentity.LowerASCII(trimmed), "pkg:") {
		return packageidentity.ConsumptionKeysFromPURL(trimmed)
	}
	candidates := []string{trimmed}
	if unescaped, err := url.PathUnescape(trimmed); err == nil && unescaped != "" && unescaped != trimmed {
		candidates = append(candidates, unescaped)
	}
	var keys []packageidentity.ConsumptionKey
	for _, candidate := range candidates {
		keys = append(keys, packageidentity.ConsumptionKeysFromPackageID(candidate)...)
	}
	if len(keys) > 0 {
		return keys
	}
	scheme, rest, ok := strings.Cut(trimmed, "://")
	if !ok {
		return nil
	}
	registry, _, hasPath := strings.Cut(rest, "/")
	normalizedRegistry := packageidentity.LowerASCII(strings.TrimSpace(registry))
	if !hasPath || normalizedRegistry == "" {
		return nil
	}
	var names []string
	for _, candidate := range candidates {
		if name := packageNameFromPackageID(candidate); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	scoped := packageidentity.ConsumptionKeys(scheme, names...)
	for i := range scoped {
		scoped[i].PackageName = strings.Join([]string{normalizedRegistry, scoped[i].PackageName}, "//")
	}
	return scoped
}

// ConsumptionKeysOverlap reports whether two consumption-key slices share an
// element.
func ConsumptionKeysOverlap(left, right []packageidentity.ConsumptionKey) bool {
	if len(left) == 0 || len(right) == 0 {
		return false
	}
	for _, a := range left {
		if slices.Contains(right, a) {
			return true
		}
	}
	return false
}

// IDMatches reports whether want (trimmed) case-insensitively equals any entry
// of values (each also trimmed before comparison).
func IDMatches(values []string, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" {
		return false
	}
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), want) {
			return true
		}
	}
	return false
}

func packageNameFromPackageID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	scheme, afterScheme, ok := strings.Cut(raw, "://")
	if !ok {
		return ""
	}
	_, path, ok := strings.Cut(afterScheme, "/")
	if !ok {
		return ""
	}
	path = strings.TrimSpace(path)
	if strings.EqualFold(scheme, "maven") {
		if lastSlash := strings.LastIndex(path, "/"); lastSlash >= 0 {
			path = strings.TrimSpace(path[lastSlash+1:])
		}
	}
	return path
}

func payloadStringSlice(raw any) []string {
	switch typed := raw.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for _, value := range typed {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, value := range typed {
			if text := strings.TrimSpace(fmt.Sprint(value)); text != "" && text != "<nil>" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func uniqueSortedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

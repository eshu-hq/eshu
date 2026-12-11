// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"net/url"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/packageidentity"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// ExactSecurityAlertConsumptions returns every exact candidate
// reconciliation chooses among (same repository, same PackageID, and the
// alert's ManifestPath or none), in input order, plus the ambiguity bit for
// the same input. The impact path reads it to classify each installed version
// once (#11121): a lockfile can hold several versions of the alerted package,
// and one pick would judge them all on one row. SelectSecurityAlertConsumption
// picks within a subset by the same rule.
func ExactSecurityAlertConsumptions(
	alert ProviderSecurityAlert,
	consumptions []SecurityAlertConsumption,
) ([]SecurityAlertConsumption, bool) {
	exactCandidates, staleCandidates := securityAlertConsumptionCandidates(alert, consumptions)
	exact, exactAmbiguous := selectSecurityAlertConsumption(exactCandidates)
	_, staleAmbiguous := selectSecurityAlertConsumption(staleCandidates)
	return exactCandidates, exactAmbiguous || (exact.FactID == "" && staleAmbiguous)
}

// SelectSecurityAlertConsumption picks one row from candidates by the
// reconciliation pick rule: the newest ObservedAt, then the lower FactID. It
// reports ambiguity when the candidates span more than one repository, and
// then returns the zero value.
func SelectSecurityAlertConsumption(candidates []SecurityAlertConsumption) (SecurityAlertConsumption, bool) {
	return selectSecurityAlertConsumption(candidates)
}

// securityAlertConsumptionCandidates splits consumptions into the exact and
// stale candidate sets for alert; both matchers above read it, so they cannot
// disagree about which rows are candidates.
func securityAlertConsumptionCandidates(
	alert ProviderSecurityAlert,
	consumptions []SecurityAlertConsumption,
) (exactCandidates, staleCandidates []SecurityAlertConsumption) {
	for _, consumption := range consumptions {
		if !SecurityAlertRepositoryScopeMatches(alert, consumption) || !securityAlertPackageIDsMatch(alert.PackageID, consumption.PackageID) {
			continue
		}
		if alert.ManifestPath == "" || consumption.RelativePath == alert.ManifestPath {
			exactCandidates = append(exactCandidates, consumption)
			continue
		}
		if !alert.updatedAtTime.IsZero() && consumption.ObservedAt.After(alert.updatedAtTime) {
			staleCandidates = append(staleCandidates, consumption)
		}
	}
	return exactCandidates, staleCandidates
}

// SecurityAlertRepositoryScopeMatches reports whether alert and consumption
// identify the same repository. It prefers an exact, non-empty RepositoryID
// match on both sides; only when either RepositoryID is blank does it fall
// back to comparing repository names case-insensitively
// (normalizeSecurityAlertRepositoryName). A blank RepositoryID on both sides
// is never treated as a match — the fallback still requires a non-empty
// normalized name — so two alerts/consumptions that both lack identity never
// collide.
func SecurityAlertRepositoryScopeMatches(
	alert ProviderSecurityAlert,
	consumption SecurityAlertConsumption,
) bool {
	alertRepositoryID := strings.TrimSpace(alert.RepositoryID)
	consumptionRepositoryID := strings.TrimSpace(consumption.RepositoryID)
	if alertRepositoryID != "" && consumptionRepositoryID != "" && alertRepositoryID == consumptionRepositoryID {
		return true
	}
	alertRepositoryName := normalizeSecurityAlertRepositoryName(alert.RepositoryName)
	consumptionRepositoryName := normalizeSecurityAlertRepositoryName(consumption.RepositoryName)
	return alertRepositoryName != "" && alertRepositoryName == consumptionRepositoryName
}

func selectSecurityAlertConsumption(candidates []SecurityAlertConsumption) (SecurityAlertConsumption, bool) {
	if len(candidates) == 0 {
		return SecurityAlertConsumption{}, false
	}
	selected := candidates[0]
	for _, candidate := range candidates[1:] {
		if candidate.RepositoryID != selected.RepositoryID {
			return SecurityAlertConsumption{}, true
		}
		if securityAlertConsumptionIsNewerStaleCandidate(candidate, selected) {
			selected = candidate
		}
	}
	return selected, false
}

func securityAlertConsumptionIsNewerStaleCandidate(
	candidate SecurityAlertConsumption,
	current SecurityAlertConsumption,
) bool {
	if current.FactID == "" {
		return true
	}
	if candidate.ObservedAt.After(current.ObservedAt) {
		return true
	}
	if candidate.ObservedAt.Equal(current.ObservedAt) {
		return candidate.FactID < current.FactID
	}
	return false
}

func normalizeSecurityAlertRepositoryName(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func securityAlertRepositoryNameFromID(repositoryID string) string {
	trimmed := strings.TrimSpace(repositoryID)
	if trimmed == "" {
		return ""
	}
	if slash := strings.LastIndex(trimmed, "/"); slash >= 0 && slash+1 < len(trimmed) {
		return strings.TrimSpace(trimmed[slash+1:])
	}
	return ""
}

// SecurityAlertSupportsKeyMatches reports whether a support payload carries
// the reconciliation filter's keys: one of the filter's packages when the
// filter names any (canonicalizing pkg: PURLs and canonical package URIs via
// packageidentity), and one of its CVE or advisory identifiers (cross-checking
// combined filter CVEIDs and GHSAIDs against cve_id, advisory_id, and
// provenance.advisory_sources). The repository is not checked: the supports
// drain reads only the filter's repositories, so the arm implies it. Every
// impact the downstream admission predicate (via the consumption-resolved
// repository id) can accept satisfies this predicate; the handler drops the
// rest exactly. Filter-only reads: a missing key drops the row, and a blank
// package id never equals a cleaned key.
func SecurityAlertSupportsKeyMatches(
	filter SecurityAlertReconciliationFactFilter,
	payload map[string]any,
) bool {
	if len(filter.PackageIDs) > 0 {
		payloadPackageID := payloadcore.PayloadStr(payload, "package_id")
		matchedPackage := false
		for _, candidate := range filter.PackageIDs {
			if securityAlertPackageIDsMatch(candidate, payloadPackageID) {
				matchedPackage = true
				break
			}
		}
		if !matchedPackage {
			return false
		}
	}
	return securityAlertAdvisoryIDsMatch(
		filter.CVEIDs,
		filter.GHSAIDs,
		payloadcore.PayloadStr(payload, "cve_id"),
		payloadcore.PayloadStr(payload, "advisory_id"),
		extractSecurityAlertImpactAdvisorySources(payload),
	)
}

func securityAlertAdvisoryIDsMatch(
	cveIDs []string,
	ghsaIDs []string,
	impactCVEID string,
	impactAdvisoryID string,
	impactAdvisorySources []string,
) bool {
	if len(cveIDs) == 0 && len(ghsaIDs) == 0 {
		return false
	}
	if SecurityAlertIDMatches(cveIDs, impactCVEID) ||
		SecurityAlertIDMatches(ghsaIDs, impactCVEID) ||
		SecurityAlertIDMatches(cveIDs, impactAdvisoryID) ||
		SecurityAlertIDMatches(ghsaIDs, impactAdvisoryID) {
		return true
	}
	for _, sourceID := range impactAdvisorySources {
		if SecurityAlertIDMatches(cveIDs, sourceID) || SecurityAlertIDMatches(ghsaIDs, sourceID) {
			return true
		}
	}
	return false
}

func extractSecurityAlertImpactAdvisorySources(payload map[string]any) []string {
	if len(payload) == 0 {
		return nil
	}
	var ids []string
	collectFromSlice := func(raw any) {
		switch items := raw.(type) {
		case []map[string]any:
			for _, item := range items {
				if id := payloadcore.PayloadStr(item, "advisory_id"); id != "" {
					ids = append(ids, id)
				}
			}
		case []any:
			for _, elem := range items {
				if item, ok := elem.(map[string]any); ok {
					if id := payloadcore.PayloadStr(item, "advisory_id"); id != "" {
						ids = append(ids, id)
					}
				}
			}
		}
	}
	collectFromSlice(payload["advisory_sources"])
	if provenance, ok := payload["provenance"].(map[string]any); ok {
		collectFromSlice(provenance["advisory_sources"])
		ids = append(ids, payloadcore.PayloadStrings(provenance, "", "advisory_group_members")...)
	}
	return payloadcore.UniqueSortedStrings(ids)
}

func canonicalSecurityAlertPackageID(raw string) string {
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

func securityAlertPackageIDsMatch(left, right string) bool {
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
	if canonicalSecurityAlertPackageID(left) == canonicalSecurityAlertPackageID(right) {
		return true
	}
	return securityAlertConsumptionKeysOverlap(
		securityAlertPackageConsumptionKeys(left),
		securityAlertPackageConsumptionKeys(right),
	)
}

func securityAlertImpactPackageMatches(alert ProviderSecurityAlert, impact SecurityAlertImpact) bool {
	if securityAlertPackageIDsMatch(alert.PackageID, impact.PackageID) {
		return true
	}
	if strings.TrimSpace(impact.PackageID) == "" && strings.TrimSpace(impact.PackageName) == "" {
		return false
	}
	alertKeys := securityAlertPackageConsumptionKeys(alert.PackageID)
	if len(alertKeys) == 0 && strings.TrimSpace(alert.Ecosystem) != "" {
		alertKeys = packageidentity.ConsumptionKeys(alert.Ecosystem, SecurityAlertPackageNameCandidates(alert)...)
	}
	impactKeys := securityAlertPackageConsumptionKeys(impact.PackageID)
	if len(impactKeys) == 0 && strings.TrimSpace(impact.Ecosystem) != "" && strings.TrimSpace(impact.PackageName) != "" {
		impactKeys = packageidentity.ConsumptionKeys(impact.Ecosystem, impact.PackageName)
	}
	return securityAlertConsumptionKeysOverlap(alertKeys, impactKeys)
}

func securityAlertPackageConsumptionKeys(rawPackageID string) []packageidentity.ConsumptionKey {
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
	// Custom-registry URI (<ecosystem>://<registry>/<name>): include normalized
	// registry host so distinct custom registries with the same name stay apart.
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

func securityAlertConsumptionKeysOverlap(left, right []packageidentity.ConsumptionKey) bool {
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

func securityAlertImpactOutranks(candidate, current SecurityAlertImpact) bool {
	if a, b := securityAlertImpactStatusRank(candidate.Status), securityAlertImpactStatusRank(current.Status); a != b {
		return a < b
	}
	return candidate.FactID < current.FactID
}

// securityAlertImpactStatusRank orders impact statuses from most to least
// severe for an open alert: an affected verdict first, an undecided one next,
// and a known-fixed one last.
func securityAlertImpactStatusRank(status string) int {
	switch strings.TrimSpace(status) {
	case "affected_exact":
		return 0
	case "affected_derived":
		return 1
	case "possibly_affected":
		return 2
	case "unknown_impact":
		return 3
	case "not_affected_known_fixed":
		return 4
	}
	return 5
}

// SecurityAlertIDMatches reports whether want (trimmed) case-insensitively
// equals any entry of values (each also trimmed before comparison). A blank
// want always returns false, so an alert or impact finding with no CVE/GHSA
// identifier never matches by omission. Used to compare a
// ProviderSecurityAlert's CVEIDs/GHSAIDs against a SecurityAlertImpact's
// CVEID/AdvisoryID.
func SecurityAlertIDMatches(values []string, want string) bool {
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

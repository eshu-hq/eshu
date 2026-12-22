// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Closed-set telemetry values for readiness execution mode and executed
// per-group SQL units (#13165). Only these low-cardinality identifiers may be
// attached to trace spans; never anchor values.
const (
	readinessModeSpanAttribute   = "eshu.query.readiness_mode"
	readinessGroupsSpanAttribute = "eshu.query.readiness_groups"

	readinessModeDecomposed         = "decomposed"
	readinessModeMonolithicFallback = "monolithic_fallback"

	readinessGroupSourceHealth               = "source_health"
	readinessGroupAdvisoryExploitability     = "advisory_exploitability"
	readinessGroupPackageConsumptionRegistry = "package_consumption_registry"
	readinessGroupImageScanTier              = "image_scan_tier"
	readinessGroupUnsupportedRepoPackage     = "unsupported_repo_package"
	readinessGroupUnsupportedImage           = "unsupported_image"
	readinessGroupGovulncheckSourceState     = "govulncheck_source_state"
)

const readinessRowColumnsSQL = "family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json"

const (
	readinessCanonicalBaseArgCount      = 25
	readinessCanonicalProtectedArgCount = 31
	readinessScannerAuthFirstCanonical  = 26
	readinessScannerAuthArgCount        = 6
)

// compiledReadinessGroupQuery is one focused readiness SQL statement assembled
// from the shared readiness CTE constants and compacted to dense PostgreSQL
// positional parameters ($1..$k).
type compiledReadinessGroupQuery struct {
	name           string
	sql            string
	argIndices     []int
	hasScannerAuth bool
}

// bind slices the canonical 25- or 31-element argument vector into the dense
// parameter slice this compiled group query expects.
func (q compiledReadinessGroupQuery) bind(canonicalArgs []any) []any {
	bound := make([]any, len(q.argIndices))
	for i, canonical := range q.argIndices {
		bound[i] = canonicalArgs[canonical-1]
	}
	return bound
}

type readinessPlaceholderSpan struct {
	start     int
	end       int
	canonical int
}

// compileReadinessGroupQuery scans rawSQL in a single pass, skipping
// single-quoted SQL string literals (including doubled single-quote escapes)
// and SQL comments (-- and /* */), collects every canonical $n parameter
// reference, and emits a compacted statement with dense $1..$k placeholders.
func compileReadinessGroupQuery(
	name string,
	rawSQL string,
	maxCanonicalArgs int,
	hasScannerAuth bool,
) compiledReadinessGroupQuery {
	spans := scanReadinessSQLPlaceholders(name, rawSQL, maxCanonicalArgs)
	seen := make(map[int]struct{}, len(spans))
	argIndices := make([]int, 0, len(spans))
	for _, span := range spans {
		if _, ok := seen[span.canonical]; ok {
			continue
		}
		seen[span.canonical] = struct{}{}
		argIndices = append(argIndices, span.canonical)
	}
	sort.Ints(argIndices)

	if hasScannerAuth {
		for offset := range readinessScannerAuthArgCount {
			canonical := readinessScannerAuthFirstCanonical + offset
			if _, ok := seen[canonical]; !ok {
				panic(fmt.Sprintf("readiness group %q with scanner auth is missing canonical placeholder $%d", name, canonical))
			}
		}
	} else {
		for _, canonical := range argIndices {
			if canonical > readinessCanonicalBaseArgCount {
				panic(fmt.Sprintf("readiness group %q without scanner auth references canonical placeholder $%d", name, canonical))
			}
		}
	}

	canonicalToDense := make(map[int]int, len(argIndices))
	for i, canonical := range argIndices {
		canonicalToDense[canonical] = i + 1
	}

	var out strings.Builder
	out.Grow(len(rawSQL))
	cursor := 0
	for _, span := range spans {
		out.WriteString(rawSQL[cursor:span.start])
		out.WriteByte('$')
		out.WriteString(strconv.Itoa(canonicalToDense[span.canonical]))
		cursor = span.end
	}
	out.WriteString(rawSQL[cursor:])

	return compiledReadinessGroupQuery{
		name:           name,
		sql:            out.String(),
		argIndices:     argIndices,
		hasScannerAuth: hasScannerAuth,
	}
}

func scanReadinessSQLPlaceholders(name, rawSQL string, maxCanonicalArgs int) []readinessPlaceholderSpan {
	var spans []readinessPlaceholderSpan
	n := len(rawSQL)
	for i := 0; i < n; {
		ch := rawSQL[i]
		// Skip single-quoted SQL string literals, honoring doubled '' escapes.
		if ch == '\'' {
			i++
			for i < n {
				if rawSQL[i] == '\'' {
					if i+1 < n && rawSQL[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		// Skip -- line comments so prose referencing $11/$20 never creates
		// unbound placeholders.
		if ch == '-' && i+1 < n && rawSQL[i+1] == '-' {
			i += 2
			for i < n && rawSQL[i] != '\n' {
				i++
			}
			continue
		}
		// Skip /* */ block comments.
		if ch == '/' && i+1 < n && rawSQL[i+1] == '*' {
			i += 2
			for i+1 < n && (rawSQL[i] != '*' || rawSQL[i+1] != '/') {
				i++
			}
			if i+1 < n {
				i += 2
			}
			continue
		}
		if ch == '$' && i+1 < n && isASCIIDigit(rawSQL[i+1]) && (i == 0 || !isSQLIdentChar(rawSQL[i-1])) {
			j := i + 1
			for j < n && isASCIIDigit(rawSQL[j]) {
				j++
			}
			if j < n && isSQLIdentChar(rawSQL[j]) {
				i = j
				continue
			}
			canonical, err := strconv.Atoi(rawSQL[i+1 : j])
			if err != nil || canonical < 1 || canonical > maxCanonicalArgs {
				panic(fmt.Sprintf("readiness group %q has out-of-range placeholder %q (max $%d)", name, rawSQL[i:j], maxCanonicalArgs))
			}
			spans = append(spans, readinessPlaceholderSpan{start: i, end: j, canonical: canonical})
			i = j
			continue
		}
		i++
	}
	return spans
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isSQLIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || isASCIIDigit(b) || b == '_'
}

func buildReadinessCTEQuery(ctes []string, finalSelects []string) string {
	var body strings.Builder
	body.WriteString("\nWITH ")
	for _, cte := range ctes {
		body.WriteString(strings.TrimLeft(cte, "\n"))
	}
	trimmed := strings.TrimRight(body.String(), " \t\n")
	trimmed = strings.TrimSuffix(trimmed, ",")

	var out strings.Builder
	out.WriteString(trimmed)
	out.WriteByte('\n')
	for i, cteName := range finalSelects {
		if i > 0 {
			out.WriteString("UNION ALL ")
		}
		out.WriteString("SELECT ")
		out.WriteString(readinessRowColumnsSQL)
		out.WriteString(" FROM ")
		out.WriteString(cteName)
		out.WriteByte('\n')
	}
	return out.String()
}

// Group 1 (source_health): vulnerability source configuration validation,
// 200-target overflow check across all 4 source-scope legs, configured/derived/
// rolling source states, and source snapshots. Contains zero scanner_worker
// CTEs and zero currentScannerFactPredicate copies.
var readinessGroupSourceHealthRawSQL = buildReadinessCTEQuery(
	[]string{
		readinessPackageConsumptionCorrelationActiveCTE,
		readinessPackageManifestActiveCTE,
		readinessPackageRegistryActiveCTE,
		readinessVulnerabilitySourceSnapshotActiveCTE,
		readinessTargetConsumptionKeysCTE,
		readinessTargetVulnerabilitySourceEcosystemsCTE,
		readinessConfiguredSourceTargetsCTE,
		readinessVulnerabilitySourceSnapshotCTE,
		readinessConfiguredSourceStateCandidatesCTE,
		"vulnerability_source_state_candidates AS (\n" + readinessSourceStateCandidatesCoreSQL + "\n),\n",
		readinessVulnerabilitySourceStateMainAndGuardsCTEs,
	},
	[]string{
		"vulnerability_source_state_invalid",
		"vulnerability_source_state_overflow",
		"vulnerability_source_state",
		"vulnerability_source_snapshot",
	},
)

// Group 2 (advisory_exploitability): vulnerability.advisory and
// vulnerability.exploitability counts and freshness.
var readinessGroupAdvisoryExploitabilityRawSQL = buildReadinessCTEQuery(
	[]string{
		readinessExploitabilityActiveFullCTE,
		readinessPackageConsumptionCorrelationActiveCTE,
		readinessContainerImageIdentityActiveCTE,
		readinessTargetImageDigestsCTE,
		readinessTargetConsumptionPackageIDsCTE,
		readinessTargetAdvisoryPackagesCTE,
		readinessVulnerabilityAdvisoryFullCTE,
		readinessVulnerabilityExploitabilityCTE,
	},
	[]string{
		"vulnerability_advisory",
		"vulnerability_exploitability",
	},
)

// Group 3 (package_consumption_registry): package.consumption (correlation and
// manifest dependency) and package.registry counts and freshness. Gated to
// queries where usesPackageConsumptionKeys() is true.
var readinessGroupPackageConsumptionRegistryRawSQL = buildReadinessCTEQuery(
	[]string{
		readinessPackageConsumptionCorrelationActiveCTE,
		readinessPackageManifestActiveCTE,
		readinessPackageRegistryActiveCTE,
		readinessTargetConsumptionKeysCTE,
		readinessTargetConsumptionPackageIDsCTE,
		readinessPackageConsumptionCorrelationCTE,
		listSupplyChainImpactReadinessPackageManifestQuery,
		listSupplyChainImpactReadinessQueryCoreAfterPackageManifestPrefix,
	},
	[]string{
		"package_consumption_correlation",
		"package_manifest_dependency",
		"package_registry",
	},
)

// Group 4 (image_scan_tier): container_image.identity, sbom.component,
// sbom.attestation, scanner_worker.analysis, and vulnerability.os_package.
// Gated to raw image anchors (SubjectDigest != "" || ImageRef != "").
var readinessGroupImageScanTierLegacyRawSQL = buildReadinessCTEQuery(
	[]string{
		readinessContainerImageIdentityActiveCTE,
		readinessTargetImageDigestsCTE,
		readinessSBOMAttestationActiveCTE,
		listSupplyChainImpactReadinessSBOMComponentQuery,
		readinessSBOMAttestationAndImageIdentityCTEs,
		listSupplyChainImpactReadinessQueryScanTier,
	},
	[]string{
		"sbom_component",
		"sbom_attestation",
		"container_image_identity",
		"scanner_worker_analysis",
		"vulnerability_os_package",
	},
)

// Group 5a (unsupported_repo_package): repository and package-registry
// unsupported target arms (ecosystem, package_manager_file, dependency_source,
// package_registry_metadata). Gated to raw PackageID != "" || RepositoryID != "".
var readinessGroupUnsupportedRepoPackageRawSQL = buildReadinessCTEQuery(
	[]string{
		readinessPackageConsumptionCorrelationActiveCTE,
		readinessPackageManifestActiveCTE,
		readinessPackageRegistryWarningActiveCTE,
		readinessPackageDependencyGapActiveCTE,
		"unsupported_target_rows AS (\n" +
			readinessUnsupportedTargetRepoManifestArmsSQL +
			"    UNION ALL\n" +
			readinessUnsupportedTargetRegistryMetadataArmSQL +
			"),\n",
		readinessUnsupportedTargetAggregateCTE,
	},
	[]string{"unsupported_target"},
)

// Group 5b (unsupported_image): SBOM and image scanner unsupported target arms
// (sbom_target, image_target). Gated to raw SubjectDigest != "" || ImageRef != "".
var readinessGroupUnsupportedImageLegacyRawSQL = buildReadinessCTEQuery(
	[]string{
		readinessSBOMDocumentActiveCTE,
		readinessSBOMWarningActiveCTE,
		readinessScannerWorkerWarningActiveCTE,
		readinessContainerImageIdentityActiveCTE,
		readinessTargetImageDigestsCTE,
		"unsupported_target_rows AS (\n" +
			readinessUnsupportedTargetSBOMArmSQL +
			"    UNION ALL\n" +
			readinessUnsupportedTargetImageArmSQL +
			"),\n",
		readinessUnsupportedTargetAggregateCTE,
	},
	[]string{"unsupported_target"},
)

// Group 5c (govulncheck_source_state): repository-anchored govulncheck
// scanner warnings emitted as a vulnerability.source_state aggregate row,
// mirroring the monolith's incomplete logic even when zero warnings match.
// Gated to raw RepositoryID != "".
var readinessGroupGovulncheckLegacyRawSQL = buildReadinessCTEQuery(
	[]string{
		readinessScannerWorkerWarningActiveCTE,
		readinessGovulncheckScannerStateCandidatesCTE,
		`vulnerability_source_state AS (
    SELECT
        'vulnerability.source_state' AS family,
        0::int AS fact_count,
        MAX(updated_at) AS latest_observed_at,
        BOOL_OR(coverage_missing OR freshness_state IN ('pending', 'stale', 'rate_limited', 'failed', 'partial')) AS target_incomplete,
        COALESCE(ARRAY_REMOVE(ARRAY_AGG(DISTINCT CASE
            WHEN coverage_missing THEN source || ':committed_snapshot_missing'
            WHEN freshness_state IN ('pending', 'stale', 'rate_limited', 'failed', 'partial')
                THEN source || ':' || freshness_state
            ELSE NULL END), NULL), '{}'::text[]) AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        COALESCE(
            JSONB_AGG(DISTINCT ` + readinessSourceStateJSONObjectSQL + `) FILTER (WHERE scope_id IS NOT NULL),
            '[]'::jsonb
        )::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM govulncheck_scanner_state_candidates
),
`,
	},
	[]string{"vulnerability_source_state"},
)

var (
	readinessGroupQuerySourceHealth = compileReadinessGroupQuery(
		readinessGroupSourceHealth, readinessGroupSourceHealthRawSQL, readinessCanonicalBaseArgCount, false)
	readinessGroupQueryAdvisoryExploitability = compileReadinessGroupQuery(
		readinessGroupAdvisoryExploitability, readinessGroupAdvisoryExploitabilityRawSQL, readinessCanonicalBaseArgCount, false)
	readinessGroupQueryPackageConsumptionRegistry = compileReadinessGroupQuery(
		readinessGroupPackageConsumptionRegistry, readinessGroupPackageConsumptionRegistryRawSQL, readinessCanonicalBaseArgCount, false)
	readinessGroupQueryImageScanTierLegacy = compileReadinessGroupQuery(
		readinessGroupImageScanTier, readinessGroupImageScanTierLegacyRawSQL, readinessCanonicalBaseArgCount, false)
	readinessGroupQueryImageScanTierCurrent = compileReadinessGroupQuery(
		readinessGroupImageScanTier,
		spliceCurrentScannerFactPredicate(readinessGroupImageScanTierLegacyRawSQL, readinessScannerAnalysisAuthMarker),
		readinessCanonicalProtectedArgCount, true)
	readinessGroupQueryUnsupportedRepoPackage = compileReadinessGroupQuery(
		readinessGroupUnsupportedRepoPackage, readinessGroupUnsupportedRepoPackageRawSQL, readinessCanonicalBaseArgCount, false)
	readinessGroupQueryUnsupportedImageLegacy = compileReadinessGroupQuery(
		readinessGroupUnsupportedImage, readinessGroupUnsupportedImageLegacyRawSQL, readinessCanonicalBaseArgCount, false)
	readinessGroupQueryUnsupportedImageCurrent = compileReadinessGroupQuery(
		readinessGroupUnsupportedImage,
		spliceCurrentScannerFactPredicate(readinessGroupUnsupportedImageLegacyRawSQL, readinessScannerWarningAuthMarker),
		readinessCanonicalProtectedArgCount, true)
	readinessGroupQueryGovulncheckLegacy = compileReadinessGroupQuery(
		readinessGroupGovulncheckSourceState, readinessGroupGovulncheckLegacyRawSQL, readinessCanonicalBaseArgCount, false)
	readinessGroupQueryGovulncheckCurrent = compileReadinessGroupQuery(
		readinessGroupGovulncheckSourceState,
		spliceCurrentScannerFactPredicate(readinessGroupGovulncheckLegacyRawSQL, readinessScannerWarningAuthMarker),
		readinessCanonicalProtectedArgCount, true)
)

// selectReadinessGroupQueries returns the ordered subset of decomposed
// readiness group queries required for query using raw (untrimmed) anchor
// comparisons that match SQL's non-empty string predicates verbatim (#13165).
// Group 1 (source_health) always runs first so malformed config and >200
// target overflow fail closed before any later group executes.
func selectReadinessGroupQueries(query ReadinessQuery, protected bool) []compiledReadinessGroupQuery {
	groups := make([]compiledReadinessGroupQuery, 0, 7)
	groups = append(groups, readinessGroupQuerySourceHealth)
	groups = append(groups, readinessGroupQueryAdvisoryExploitability)
	if query.usesPackageConsumptionKeys() {
		groups = append(groups, readinessGroupQueryPackageConsumptionRegistry)
	}
	if query.hasRawImageAnchor() {
		if protected {
			groups = append(groups, readinessGroupQueryImageScanTierCurrent)
		} else {
			groups = append(groups, readinessGroupQueryImageScanTierLegacy)
		}
	}
	if query.PackageID != "" || query.RepositoryID != "" {
		groups = append(groups, readinessGroupQueryUnsupportedRepoPackage)
	}
	if query.hasRawImageAnchor() {
		if protected {
			groups = append(groups, readinessGroupQueryUnsupportedImageCurrent)
		} else {
			groups = append(groups, readinessGroupQueryUnsupportedImageLegacy)
		}
	}
	if query.RepositoryID != "" {
		if protected {
			groups = append(groups, readinessGroupQueryGovulncheckCurrent)
		} else {
			groups = append(groups, readinessGroupQueryGovulncheckLegacy)
		}
	}
	return groups
}

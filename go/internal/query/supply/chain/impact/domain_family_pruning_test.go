// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestImpactFactRecordsQueriesDomainFamilyDriftGuard enforces #11944 partition
// pruning across every fact_records SQL builder in package impact:
//  1. Every fact_kind constant, slice, or inline literal paired with a
//     fact_records read must resolve via facts.DomainFamilyForFactKind(kind)
//     to the exact domain_family value(s) asserted by its SQL predicate
//     (fail-closed if a future fact_kind crosses domain families or is
//     unregistered).
//  2. Every FROM/JOIN fact_records occurrence in every shipped SQL query
//     (outside the explicit allowlist of cross-family fact_id-only / total
//     generation integrity checks) must carry a matching domain_family
//     predicate for its alias.
func TestImpactFactRecordsQueriesDomainFamilyDriftGuard(t *testing.T) {
	t.Parallel()

	groupedServiceSQL, err := groupedInventoryQuery(GroupedInventoryByService)
	if err != nil {
		t.Fatalf("groupedInventoryQuery(service): %v", err)
	}
	groupedWorkloadSQL, err := groupedInventoryQuery(GroupedInventoryByWorkload)
	if err != nil {
		t.Fatalf("groupedInventoryQuery(workload): %v", err)
	}
	groupedEnvSQL, err := groupedInventoryQuery(GroupedInventoryByEnvironment)
	if err != nil {
		t.Fatalf("groupedInventoryQuery(environment): %v", err)
	}

	type querySpec struct {
		name      string
		sql       string
		factKinds []string
		// aliasFamilies maps each expected fact_records table alias ("" for
		// unaliased FROM fact_records) to the ordered slice of expected
		// canonical domain_family values across every pruned occurrence of
		// that alias in sql.
		expectedSiteFamilies map[string][]string
		// unprunedSites counts the exact number of intentionally unpruned
		// cross-family fact_records sites in sql (e.g. arbitrary evidence
		// fact_id hydration or generation-wide tamper count).
		unprunedSites int
	}

	specs := []querySpec{
		{
			name:      "ListFindingsQuery",
			sql:       ListFindingsQuery,
			factKinds: []string{FindingFactKind, WorkloadIdentityFactKindQuery, serviceCatalogCorrelationFactKind, cicdRunCorrelationFactKind, kubernetesCorrelationFactKindQuery, "aws_image_reference", "vulnerability.cve", "vulnerability.affected_package", "vulnerability.affected_product", "vulnerability.epss_score", "vulnerability.known_exploited", "scanner_worker.analysis", "scanner_worker.warning", "vulnerability.os_package", "vulnerability.warning"},
			expectedSiteFamilies: map[string][]string{
				"":                  {"reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived"},
				"corr_fact":         {"reducer_derived"},
				"aws_fact":          {"cloud_infra"},
				"env_fact":          {"reducer_derived"},
				"env_match":         {"reducer_derived"},
				"fact":              {"reducer_derived", "reducer_derived"},
				"source":            {"reducer_derived"},
				"override":          {"reducer_derived"},
				"evidence":          {"supply_chain", "supply_chain"},
				"advisory_evidence": {"supply_chain"},
				"generation_fact":   {"supply_chain"},
			},
			unprunedSites: 1,
		},
		{
			name:      "ListFindingsProtectedQuery",
			sql:       ListFindingsProtectedQuery,
			factKinds: []string{FindingFactKind, WorkloadIdentityFactKindQuery, serviceCatalogCorrelationFactKind, cicdRunCorrelationFactKind, kubernetesCorrelationFactKindQuery, "aws_image_reference", "vulnerability.cve", "vulnerability.affected_package", "vulnerability.affected_product", "vulnerability.epss_score", "vulnerability.known_exploited", "scanner_worker.analysis", "scanner_worker.warning", "vulnerability.os_package", "vulnerability.warning"},
			expectedSiteFamilies: map[string][]string{
				"":                  {"reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived"},
				"corr_fact":         {"reducer_derived"},
				"aws_fact":          {"cloud_infra"},
				"env_fact":          {"reducer_derived"},
				"env_match":         {"reducer_derived"},
				"fact":              {"reducer_derived", "reducer_derived"},
				"source":            {"reducer_derived"},
				"override":          {"reducer_derived"},
				"evidence":          {"supply_chain", "supply_chain"},
				"advisory_evidence": {"supply_chain"},
				"generation_fact":   {"supply_chain"},
			},
			// receipt.fact_count = (SELECT count(*) FROM fact_records AS generation_fact ...)
			// counts every fact in the advisory generation across all families as a tamper guard.
			unprunedSites: 1,
		},
		{
			name:      "AggregateCanonicalFactsCTE",
			sql:       AggregateCanonicalFactsCTE,
			factKinds: []string{FindingFactKind, WorkloadIdentityFactKindQuery, serviceCatalogCorrelationFactKind, cicdRunCorrelationFactKind, kubernetesCorrelationFactKindQuery, "aws_image_reference", "vulnerability.cve", "vulnerability.affected_package", "vulnerability.affected_product", "vulnerability.epss_score", "vulnerability.known_exploited", "scanner_worker.analysis", "scanner_worker.warning", "vulnerability.os_package", "vulnerability.warning"},
			expectedSiteFamilies: map[string][]string{
				"":                  {"reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived"},
				"corr_fact":         {"reducer_derived"},
				"aws_fact":          {"cloud_infra"},
				"env_fact":          {"reducer_derived"},
				"env_match":         {"reducer_derived"},
				"fact":              {"reducer_derived", "reducer_derived"},
				"evidence":          {"supply_chain", "supply_chain"},
				"advisory_evidence": {"supply_chain"},
				"generation_fact":   {"supply_chain"},
			},
			unprunedSites: 1,
		},
		{
			name:      "ExplainFindingQuery",
			sql:       ExplainFindingQuery,
			factKinds: []string{FindingFactKind, WorkloadIdentityFactKindQuery, serviceCatalogCorrelationFactKind, "vulnerability.cve", "vulnerability.affected_package", "vulnerability.affected_product", "vulnerability.epss_score", "vulnerability.known_exploited", "scanner_worker.analysis", "scanner_worker.warning", "vulnerability.os_package", "vulnerability.warning"},
			expectedSiteFamilies: map[string][]string{
				"":                  {"reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived"},
				"fact":              {"reducer_derived", "reducer_derived"},
				"evidence":          {"supply_chain", "supply_chain"},
				"advisory_evidence": {"supply_chain"},
				"generation_fact":   {"supply_chain"},
			},
			unprunedSites: 1,
		},
		{
			name:      "ExplainFindingByPublicIDQuery",
			sql:       ExplainFindingByPublicIDQuery,
			factKinds: []string{FindingFactKind, WorkloadIdentityFactKindQuery, serviceCatalogCorrelationFactKind, "vulnerability.cve", "vulnerability.affected_package", "vulnerability.affected_product", "vulnerability.epss_score", "vulnerability.known_exploited", "scanner_worker.analysis", "scanner_worker.warning", "vulnerability.os_package", "vulnerability.warning"},
			expectedSiteFamilies: map[string][]string{
				"":                  {"reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived"},
				"fact":              {"reducer_derived", "reducer_derived"},
				"evidence":          {"supply_chain", "supply_chain"},
				"advisory_evidence": {"supply_chain"},
				"generation_fact":   {"supply_chain"},
			},
			unprunedSites: 1,
		},
		{
			name:      "SelectRuntimeContextQuery",
			sql:       SelectRuntimeContextQuery,
			factKinds: RuntimeContextFactKinds,
			expectedSiteFamilies: map[string][]string{
				"fact": {"reducer_derived", "reducer_derived", "reducer_derived"},
			},
		},
		{
			name:      "selectSupplyChainImpactRuntimeEnvironmentEvidenceQuery",
			sql:       selectSupplyChainImpactRuntimeEnvironmentEvidenceQuery,
			factKinds: []string{cicdRunCorrelationFactKind},
			expectedSiteFamilies: map[string][]string{
				"fact": {"reducer_derived"},
			},
		},
		{
			name:      "SelectKubernetesNamespaceEnvironmentsByDigestQuery",
			sql:       SelectKubernetesNamespaceEnvironmentsByDigestQuery,
			factKinds: []string{kubernetesCorrelationFactKindQuery},
			expectedSiteFamilies: map[string][]string{
				"corr_fact": {"reducer_derived"},
			},
		},
		{
			name:      "groupedInventoryQuery(service)",
			sql:       groupedServiceSQL,
			factKinds: []string{WorkloadIdentityFactKindQuery, serviceCatalogCorrelationFactKind, cicdRunCorrelationFactKind, kubernetesCorrelationFactKindQuery, "aws_image_reference"},
			expectedSiteFamilies: map[string][]string{
				"":             {"reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived"},
				"corr_fact":    {"reducer_derived"},
				"aws_fact":     {"cloud_infra"},
				"env_fact":     {"reducer_derived"},
				"env_match":    {"reducer_derived"},
				"runtime_fact": {"reducer_derived"},
			},
		},
		{
			name:      "groupedInventoryQuery(workload)",
			sql:       groupedWorkloadSQL,
			factKinds: []string{WorkloadIdentityFactKindQuery, serviceCatalogCorrelationFactKind, cicdRunCorrelationFactKind, kubernetesCorrelationFactKindQuery, "aws_image_reference"},
			expectedSiteFamilies: map[string][]string{
				"":             {"reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived"},
				"corr_fact":    {"reducer_derived"},
				"aws_fact":     {"cloud_infra"},
				"env_fact":     {"reducer_derived"},
				"env_match":    {"reducer_derived"},
				"runtime_fact": {"reducer_derived", "reducer_derived", "reducer_derived"},
			},
		},
		{
			name:      "groupedInventoryQuery(environment)",
			sql:       groupedEnvSQL,
			factKinds: []string{WorkloadIdentityFactKindQuery, serviceCatalogCorrelationFactKind, cicdRunCorrelationFactKind, kubernetesCorrelationFactKindQuery, "aws_image_reference"},
			expectedSiteFamilies: map[string][]string{
				"":             {"reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived", "reducer_derived"},
				"corr_fact":    {"reducer_derived", "reducer_derived"},
				"aws_fact":     {"cloud_infra"},
				"env_fact":     {"reducer_derived"},
				"env_match":    {"reducer_derived"},
				"runtime_fact": {"reducer_derived"},
				"ref_fact":     {"cloud_infra"},
			},
		},
		{
			name:      "readinessTargetKeyOwnersQuery",
			sql:       readinessTargetKeyOwnersQuery,
			factKinds: []string{"package_registry.package"},
			expectedSiteFamilies: map[string][]string{
				"fact": {"supply_chain"},
			},
		},
		{
			name:      "readinessPackageRegistryTargetQuery",
			sql:       readinessPackageRegistryTargetQuery,
			factKinds: []string{"package_registry.package"},
			expectedSiteFamilies: map[string][]string{
				"fact": {"supply_chain"},
			},
		},
		{
			name:      "readinessAffectedPackageTargetQuery",
			sql:       readinessAffectedPackageTargetQuery,
			factKinds: []string{"vulnerability.affected_package"},
			expectedSiteFamilies: map[string][]string{
				"fact": {"supply_chain"},
			},
		},
		{
			name:      "readinessDigestComponentTargetQuery",
			sql:       readinessDigestComponentTargetQuery,
			factKinds: []string{"sbom.document", "sbom.component"},
			expectedSiteFamilies: map[string][]string{
				"document":  {"supply_chain"},
				"component": {"supply_chain"},
			},
		},
		{
			name: "ListReadinessQuery",
			sql:  ListReadinessQuery,
			factKinds: concatKindSlices(
				vulnerabilityAdvisoryFactKinds,
				vulnerabilityExploitabilityFactKinds,
				packageConsumptionCorrelationFactKinds,
				packageRegistryFactKinds,
				sbomComponentFactKinds,
				sbomAttestationFactKinds,
				containerImageIdentityFactKinds,
				vulnerabilitySourceSnapshotFactKinds,
				vulnerabilityOSPackageFactKinds,
				scannerWorkerAnalysisFactKinds,
				[]string{
					"sbom.document",
					"sbom.warning",
					"scanner_worker.warning",
					"package_registry.warning",
					"content_entity",
					"vulnerability.reference",
					"vulnerability.go_module_evidence",
				},
			),
			expectedSiteFamilies: map[string][]string{
				"fact": {
					"supply_chain",    // sbom.document
					"supply_chain",    // sbom.warning
					"supply_chain",    // scanner_worker.warning
					"supply_chain",    // exploitability arm 1
					"supply_chain",    // exploitability arm 2 (KEV)
					"supply_chain",    // exploitability arm 3 (EPSS)
					"reducer_derived", // package_consumption_correlation
					"supply_chain",    // package_registry
					"supply_chain",    // package_registry.warning
					"supply_chain",    // vulnerability.source_snapshot
					"reducer_derived", // sbom_attestation
					"supply_chain",    // derived_vulnerability_release_fleet_presence (os_package)
					"supply_chain",    // advisory arm 1
					"supply_chain",    // advisory arm 2
					"supply_chain",    // advisory arm 3
					"supply_chain",    // advisory arm 4
					"code",            // package_manifest_dependency consumption keys join
					"supply_chain",    // os_package_active
					"supply_chain",    // scanner_worker_analysis_in_scope
				},
				"dependency": {"code", "code", "code"}, // package_manifest_active x2 + package_dependency_gap_active
				"document":   {"supply_chain"},         // sbom_component document
				"component":  {"supply_chain"},         // sbom_component component
				"evidence":   {"supply_chain"},         // govulncheck go_module_evidence
			},
		},
	}

	// Verify every fact_kind slice used as an ANY($N::text[]) parameter maps
	// to a single closed canonical domain_family (fail-closed if a future kind
	// crosses domain families).
	paramSliceFamilies := []struct {
		name       string
		kinds      []string
		wantFamily string
	}{
		{"FindingFactKind", []string{FindingFactKind}, "reducer_derived"},
		{"RuntimeContextFactKinds", RuntimeContextFactKinds, "reducer_derived"},
		{"vulnerabilityAdvisoryFactKinds", vulnerabilityAdvisoryFactKinds, "supply_chain"},
		{"vulnerabilityExploitabilityFactKinds", vulnerabilityExploitabilityFactKinds, "supply_chain"},
		{"packageConsumptionCorrelationFactKinds", packageConsumptionCorrelationFactKinds, "reducer_derived"},
		{"packageRegistryFactKinds", packageRegistryFactKinds, "supply_chain"},
		{"sbomComponentFactKinds", sbomComponentFactKinds, "supply_chain"},
		{"sbomAttestationFactKinds", sbomAttestationFactKinds, "reducer_derived"},
		{"containerImageIdentityFactKinds", containerImageIdentityFactKinds, "reducer_derived"},
		{"vulnerabilitySourceSnapshotFactKinds", vulnerabilitySourceSnapshotFactKinds, "supply_chain"},
		{"vulnerabilityOSPackageFactKinds", vulnerabilityOSPackageFactKinds, "supply_chain"},
		{"scannerWorkerAnalysisFactKinds", scannerWorkerAnalysisFactKinds, "supply_chain"},
	}
	for _, tc := range paramSliceFamilies {
		for _, kind := range tc.kinds {
			got, err := facts.DomainFamilyForFactKind(kind)
			if err != nil {
				t.Errorf("%s: facts.DomainFamilyForFactKind(%q) error = %v", tc.name, kind, err)
				continue
			}
			if got != tc.wantFamily {
				t.Errorf("%s: kind %q maps to domain_family %q, want %q (SQL predicate must be updated if a kind crosses families)", tc.name, kind, got, tc.wantFamily)
			}
		}
	}

	for _, tc := range specs {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Every declared fact_kind must resolve cleanly in facts.DomainFamilyForFactKind
			// and its resolved family must appear in the query's expectedSiteFamilies.
			expectedFamilySet := make(map[string]struct{})
			for _, fams := range tc.expectedSiteFamilies {
				for _, fam := range fams {
					expectedFamilySet[fam] = struct{}{}
				}
			}
			for _, kind := range tc.factKinds {
				fam, err := facts.DomainFamilyForFactKind(kind)
				if err != nil {
					t.Fatalf("facts.DomainFamilyForFactKind(%q): %v", kind, err)
				}
				if _, ok := expectedFamilySet[fam]; !ok {
					t.Errorf("fact_kind %q resolves to domain_family %q which is not present in expectedSiteFamilies %v", kind, fam, tc.expectedSiteFamilies)
				}
			}

			// Parse every FROM/JOIN fact_records site in the comment-stripped SQL
			// and verify its alias carries a domain_family predicate matching the
			// canonical family of every inline fact_kind literal in that block.
			gotSites, gotUnpruned := extractFactRecordsPruningSites(t, stripSQLLineComments(tc.sql))
			if gotUnpruned != tc.unprunedSites {
				t.Errorf("%s: unpruned fact_records sites = %d, want %d (got pruned sites: %v)", tc.name, gotUnpruned, tc.unprunedSites, gotSites)
			}
			if len(gotSites) != len(tc.expectedSiteFamilies) {
				t.Errorf("%s: pruned alias keys = %v, want %v", tc.name, gotSites, tc.expectedSiteFamilies)
			}
			for alias, wantFams := range tc.expectedSiteFamilies {
				gotFams := gotSites[alias]
				if !slices.Equal(gotFams, wantFams) {
					t.Errorf("%s: alias %q domain_family sequence = %v, want %v", tc.name, alias, gotFams, wantFams)
				}
			}
		})
	}
}

// TestImpactPackageHasNoUnaccountedFactRecordsReferences scans every non-test
// Go file in package impact for SQL string literals mentioning "fact_records"
// so no new reader can land without either a domain_family predicate or an
// explicit cross-family review entry.
func TestImpactPackageHasNoUnaccountedFactRecordsReferences(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}
	allowUnprunedFiles := map[string]int{
		// explainSupplyChainImpactAuthorizedEvidenceFactsQuery and
		// explainSupplyChainImpactEvidenceFactsQuery hydrate arbitrary
		// evidence_fact_ids across domain families with no fact_kind filter.
		"explain_postgres.go": 2,
		// receipt.fact_count = (SELECT count(*) FROM fact_records AS generation_fact ...)
		// intentionally counts every fact across all families as a tamper guard.
		"finding_advisory_vector_sql.go": 1,
		// runtime_environment_store.go and runtime_repository_sql.go attach
		// corr_fact.domain_family = 'reducer_derived' via the helper function
		// supplyChainKubernetesCorrelationExactDigestPredicatesSQL("corr_fact")
		// (covered in composed form by TestImpactFactRecordsQueriesDomainFamilyDriftGuard).
		"runtime_environment_store.go": 1,
		"runtime_repository_sql.go":    1,
	}

	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		var allStrings []string
		hasFactRecords := false
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			if factRecordsTableRefPattern.MatchString(val) {
				hasFactRecords = true
			}
			allStrings = append(allStrings, val)
			return true
		})
		if !hasFactRecords {
			continue
		}
		combined := stripSQLLineComments(strings.Join(allStrings, "\n"))
		_, unpruned := extractFactRecordsPruningSites(t, combined)
		wantUnpruned := allowUnprunedFiles[name]
		if unpruned != wantUnpruned {
			t.Errorf("%s: unpruned FROM/JOIN fact_records sites in string literals = %d, want %d", name, unpruned, wantUnpruned)
		}
	}
}

var (
	factRecordsTableRefPattern = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records(?:\s+AS\s+([a-z_][a-z0-9_]*))?\b`)
	inlineFactKindEqPattern    = regexp.MustCompile(`([a-z_][a-z0-9_]*\.)?fact_kind\s*=\s*'([a-zA-Z0-9_.-]+)'`)
	inlineFactKindListPattern  = regexp.MustCompile(`(?s)([a-z_][a-z0-9_]*\.)?fact_kind\s+(?:IN\s*\(|=\s*ANY\s*\(\s*ARRAY\s*\[)([^)\]]+)[\)\]]`)
	quotedLiteralPattern       = regexp.MustCompile(`'([a-zA-Z0-9_.-]+)'`)
)

// extractFactRecordsPruningSites locates every FROM/JOIN fact_records site in
// sql, looks within its local query clause window (up to the next UNION ALL,
// CTE boundary, or semicolon) for `<alias>.domain_family = '<family>'` (or
// unaliased `domain_family = '<family>'`), and verifies that every inline
// fact_kind literal scoped to that alias resolves via
// facts.DomainFamilyForFactKind to that exact domain_family.
func extractFactRecordsPruningSites(t *testing.T, sqlText string) (map[string][]string, int) {
	t.Helper()

	matches := factRecordsTableRefPattern.FindAllStringSubmatchIndex(sqlText, -1)
	sites := make(map[string][]string)
	unpruned := 0

	for i, loc := range matches {
		alias := ""
		if loc[2] >= 0 && loc[3] >= 0 {
			alias = sqlText[loc[2]:loc[3]]
		}
		// Bound the local window to the next FROM/JOIN fact_records of the same
		// alias, next UNION ALL, next "),", or end of text. Note that a query
		// can JOIN fact_records twice (e.g. document + component, or source +
		// override) before the WHERE clause, so only cut on a same-alias ref,
		// UNION ALL, CTE boundary, or semicolon.
		windowEnd := len(sqlText)
		if idx := strings.Index(sqlText[loc[1]:], "\nUNION ALL"); idx >= 0 {
			windowEnd = min(windowEnd, loc[1]+idx)
		}
		if idx := strings.Index(sqlText[loc[1]:], ";"); idx >= 0 {
			windowEnd = min(windowEnd, loc[1]+idx)
		}
		if idx := strings.Index(sqlText[loc[1]:], "\n),"); idx >= 0 {
			windowEnd = min(windowEnd, loc[1]+idx)
		}
		for j := i + 1; j < len(matches); j++ {
			nextAlias := ""
			if matches[j][2] >= 0 && matches[j][3] >= 0 {
				nextAlias = sqlText[matches[j][2]:matches[j][3]]
			}
			if nextAlias == alias {
				windowEnd = min(windowEnd, matches[j][0])
				break
			}
		}
		window := sqlText[loc[1]:windowEnd]

		dfPattern := domainFamilyPredicatePattern(alias)
		dfMatch := dfPattern.FindStringSubmatch(window)
		if dfMatch == nil {
			unpruned++
			continue
		}
		family := dfMatch[1]
		sites[alias] = append(sites[alias], family)

		// Verify every inline fact_kind literal belonging to this alias maps to
		// the declared domain_family via facts.DomainFamilyForFactKind.
		wantPrefix := ""
		if alias != "" {
			wantPrefix = alias + "."
		}
		for _, km := range inlineFactKindEqPattern.FindAllStringSubmatch(window, -1) {
			if km[1] != wantPrefix {
				continue
			}
			kind := km[2]
			resolved, err := facts.DomainFamilyForFactKind(kind)
			if err != nil {
				t.Errorf("alias %q: inline fact_kind %q failed DomainFamilyForFactKind: %v", alias, kind, err)
				continue
			}
			if resolved != family {
				t.Errorf("alias %q: inline fact_kind %q resolves to %q, but SQL has domain_family = %q", alias, kind, resolved, family)
			}
		}
		for _, lm := range inlineFactKindListPattern.FindAllStringSubmatch(window, -1) {
			if lm[1] != wantPrefix {
				continue
			}
			for _, qm := range quotedLiteralPattern.FindAllStringSubmatch(lm[2], -1) {
				kind := qm[1]
				resolved, err := facts.DomainFamilyForFactKind(kind)
				if err != nil {
					t.Errorf("alias %q: inline fact_kind %q in list failed DomainFamilyForFactKind: %v", alias, kind, err)
					continue
				}
				if resolved != family {
					t.Errorf("alias %q: inline fact_kind %q in list resolves to %q, but SQL has domain_family = %q", alias, kind, resolved, family)
				}
			}
		}
	}

	return sites, unpruned
}

func domainFamilyPredicatePattern(alias string) *regexp.Regexp {
	if alias == "" {
		return regexp.MustCompile(`\bdomain_family\s*=\s*'([a-z_]+)'`)
	}
	return regexp.MustCompile(`\b` + regexp.QuoteMeta(alias) + `\.domain_family\s*=\s*'([a-z_]+)'`)
}

func concatKindSlices(slicesList ...[]string) []string {
	var out []string
	for _, s := range slicesList {
		out = append(out, s...)
	}
	return out
}

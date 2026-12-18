// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sql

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

var (
	incidentFactRecordsScanRE = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records(?:\s+AS\s+([a-z_][a-z0-9_]*))?\b`)
	incidentFactKindEqRE      = regexp.MustCompile(`([a-z_][a-z0-9_]*\.)?fact_kind\s*=\s*'([a-zA-Z0-9_.-]+)'`)
)

// TestIncidentSQLDomainFamilyPruningMatchesFactKinds is the #12920/#11944 drift
// guard for every fact_records reader in go/internal/query/incident/sql:
//   - every FROM/JOIN fact_records scan carries its own matching
//     <alias>.domain_family = '<family>' predicate (1:1 scan-to-predicate count
//     so stripping any single predicate fails the test), and
//   - every inline fact_kind literal scoped to that alias resolves via
//     facts.DomainFamilyForFactKind to that exact domain_family.
func TestIncidentSQLDomainFamilyPruningMatchesFactKinds(t *testing.T) {
	t.Parallel()

	specs := []struct {
		name                 string
		query                string
		expectedSiteFamilies map[string][]string
	}{
		{
			name:                 "ListIncidentsQuery",
			query:                ListIncidentsQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations", "operations"}},
		},
		{
			name:                 "ListTimelineQuery",
			query:                ListTimelineQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:                 "ListTimelineOffsetQuery",
			query:                ListTimelineOffsetQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:                 "ListChangeCandidatesQuery",
			query:                ListChangeCandidatesQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:                 "ListChangeCandidatesOffsetQuery",
			query:                ListChangeCandidatesOffsetQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:                 "ListPullRequestsByCommitQuery",
			query:                ListPullRequestsByCommitQuery,
			expectedSiteFamilies: map[string][]string{"repofact": {"code"}},
		},
		{
			name:  "ListWorkItemRecordsByKeyQuery",
			query: ListWorkItemRecordsByKeyQuery,
			expectedSiteFamilies: map[string][]string{
				"fact": {"operations"},
				"link": {"operations"},
			},
		},
		{
			name:                 "ListWorkItemProjectMetadataByIDQuery",
			query:                ListWorkItemProjectMetadataByIDQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:                 "ListWorkItemStatusMetadataByIDQuery",
			query:                ListWorkItemStatusMetadataByIDQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:                 "ListAppliedPagerDutyRoutingQuery",
			query:                ListAppliedPagerDutyRoutingQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:                 "ListObservedPagerDutyRoutingQuery",
			query:                ListObservedPagerDutyRoutingQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:                 "ListRoutingCoverageWarningsQuery",
			query:                ListRoutingCoverageWarningsQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:                 "ListServiceCatalogOperationalLinksQuery",
			query:                ListServiceCatalogOperationalLinksQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:                 "ListKubernetesCorrelationsByImageQuery",
			query:                ListKubernetesCorrelationsByImageQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"reducer_derived"}},
		},
		{
			name:                 "ListCICDRunCorrelationsByImageRefQuery",
			query:                ListCICDRunCorrelationsByImageRefQuery,
			expectedSiteFamilies: map[string][]string{"fact": {"reducer_derived"}},
		},
	}

	for _, tc := range specs {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotSites, unpruned := extractIncidentSQLPruningSites(t, tc.query)
			if unpruned != 0 {
				t.Errorf("%s: unpruned fact_records scans = %d, want 0 (pruned=%v)", tc.name, unpruned, gotSites)
			}
			if len(gotSites) != len(tc.expectedSiteFamilies) {
				t.Errorf("%s: pruned alias keys = %v, want %v", tc.name, gotSites, tc.expectedSiteFamilies)
			}
			for alias, want := range tc.expectedSiteFamilies {
				if !slices.Equal(gotSites[alias], want) {
					t.Errorf("%s: alias %q domain_family sequence = %v, want %v", tc.name, alias, gotSites[alias], want)
				}
			}
		})
	}
}

// TestIncidentSQLPackageHasNoUnprunedFactRecordsReferences sweeps every
// non-test Go file in package sql so no future fact_records query can land
// without a matching domain_family pruning predicate.
func TestIncidentSQLPackageHasNoUnprunedFactRecordsReferences(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read directory: %v", err)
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
		var literals []string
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
			if incidentFactRecordsScanRE.MatchString(val) {
				hasFactRecords = true
			}
			literals = append(literals, val)
			return true
		})
		if !hasFactRecords {
			continue
		}
		_, unpruned := extractIncidentSQLPruningSites(t, strings.Join(literals, "\n;\n"))
		if unpruned != 0 {
			t.Errorf("%s: found %d unpruned FROM/JOIN fact_records scan(s), want 0", name, unpruned)
		}
	}
}

func extractIncidentSQLPruningSites(t *testing.T, sqlText string) (map[string][]string, int) {
	t.Helper()

	matches := incidentFactRecordsScanRE.FindAllStringSubmatchIndex(sqlText, -1)
	sites := make(map[string][]string)
	unpruned := 0

	for i, loc := range matches {
		alias := ""
		if loc[2] >= 0 && loc[3] >= 0 {
			alias = sqlText[loc[2]:loc[3]]
		}
		windowEnd := len(sqlText)
		if idx := strings.Index(sqlText[loc[1]:], "\nUNION ALL"); idx >= 0 {
			windowEnd = min(windowEnd, loc[1]+idx)
		}
		if idx := strings.Index(sqlText[loc[1]:], ";"); idx >= 0 {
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

		dfPattern := regexp.MustCompile(`\bdomain_family\s*=\s*'([a-z_]+)'`)
		if alias != "" {
			dfPattern = regexp.MustCompile(`\b` + regexp.QuoteMeta(alias) + `\.domain_family\s*=\s*'([a-z_]+)'`)
		}
		dfMatch := dfPattern.FindStringSubmatch(window)
		if dfMatch == nil {
			unpruned++
			continue
		}
		family := dfMatch[1]
		sites[alias] = append(sites[alias], family)

		wantPrefix := ""
		if alias != "" {
			wantPrefix = alias + "."
		}
		kindCount := 0
		for _, km := range incidentFactKindEqRE.FindAllStringSubmatch(window, -1) {
			if km[1] != wantPrefix {
				continue
			}
			kindCount++
			kind := km[2]
			resolved, err := facts.DomainFamilyForFactKind(kind)
			if err != nil {
				t.Errorf("alias %q: fact_kind %q failed DomainFamilyForFactKind: %v", alias, kind, err)
				continue
			}
			if resolved != family {
				t.Errorf("alias %q: fact_kind %q resolves to %q, but SQL prunes domain_family = %q", alias, kind, resolved, family)
			}
		}
		if kindCount == 0 {
			t.Errorf("alias %q: pruned scan has no inline fact_kind literal in window:\n%s", alias, window)
		}
	}
	return sites, unpruned
}

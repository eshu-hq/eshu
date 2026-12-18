// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package support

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
	supportFactRecordsScanRE = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records(?:\s+AS\s+([a-z_][a-z0-9_]*))?\b`)
	supportFactKindEqRE      = regexp.MustCompile(`([a-z_][a-z0-9_]*\.)?fact_kind\s*=\s*'([a-zA-Z0-9_.-]+)'`)
)

// TestSupportDomainFamilyPruningMatchesFactKinds is the #12920/#11944 drift
// guard for JiraIssueLinkSQL, LinkedIssuesSQL, IncidentRoutingSQL, and
// AdmissibleCorrelationsSQL: every FROM/JOIN fact_records scan carries an exact
// 1:1 <alias>.domain_family predicate that matches facts.DomainFamilyForFactKind
// for every inline fact_kind literal in that scan window.
func TestSupportDomainFamilyPruningMatchesFactKinds(t *testing.T) {
	t.Parallel()

	jiraSQL, _ := JiraIssueLinkSQL("repository:r_test", 20)
	routingSQL, _ := IncidentRoutingSQL("repository:r_test", 20)

	specs := []struct {
		name                 string
		query                string
		expectedSiteFamilies map[string][]string
	}{
		{
			name:                 "JiraIssueLinkSQL",
			query:                jiraSQL,
			expectedSiteFamilies: map[string][]string{"fact": {"operations", "operations", "operations"}},
		},
		{
			name:                 "LinkedIssuesSQL",
			query:                LinkedIssuesSQL(),
			expectedSiteFamilies: map[string][]string{"fact": {"operations"}},
		},
		{
			name:  "IncidentRoutingSQL",
			query: routingSQL,
			expectedSiteFamilies: map[string][]string{
				"corr": {"reducer_derived"},
				"fact": {"operations", "operations"},
			},
		},
		{
			name:                 "AdmissibleCorrelationsSQL",
			query:                AdmissibleCorrelationsSQL(),
			expectedSiteFamilies: map[string][]string{"corr": {"reducer_derived"}},
		},
	}

	for _, tc := range specs {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotSites, unpruned := extractSupportPruningSites(t, tc.query)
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

// TestSupportPackageHasNoUnprunedFactRecordsReferences sweeps every non-test
// Go file in package support so no future fact_records query can land unpruned.
func TestSupportPackageHasNoUnprunedFactRecordsReferences(t *testing.T) {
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
			if supportFactRecordsScanRE.MatchString(val) {
				hasFactRecords = true
			}
			literals = append(literals, val)
			return true
		})
		if !hasFactRecords {
			continue
		}
		// Keep concatenated SQL builders intact by joining literals with empty
		// separator inside each file, then verify 1:1 scan-to-predicate parity.
		combined := strings.Join(literals, "")
		scans := len(supportFactRecordsScanRE.FindAllStringIndex(combined, -1))
		preds := len(regexp.MustCompile(`\b(?:fact|corr)\.domain_family\s*=\s*'[a-z_]+'`).FindAllStringIndex(combined, -1))
		if preds != scans {
			t.Errorf("%s: domain_family predicates = %d, fact_records scans = %d (want 1:1)", name, preds, scans)
		}
	}
}

func extractSupportPruningSites(t *testing.T, sqlText string) (map[string][]string, int) {
	t.Helper()

	matches := supportFactRecordsScanRE.FindAllStringSubmatchIndex(sqlText, -1)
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
		if idx := strings.Index(sqlText[loc[1]:], "OFFSET 0"); idx >= 0 {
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
		for _, km := range supportFactKindEqRE.FindAllStringSubmatch(window, -1) {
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

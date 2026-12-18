// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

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
	storeFactRecordsScanRE = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records(?:\s+AS\s+([a-z_][a-z0-9_]*))?\b`)
	storeFactKindEqRE      = regexp.MustCompile(`([a-z_][a-z0-9_]*\.)?fact_kind\s*=\s*'([a-zA-Z0-9_.-]+)'`)
)

// TestAuthorizerDomainFamilyPruningMatchesFactKinds is the #12920/#11944 drift
// guard for resolveDurableIncidentRepositoriesQuery in authorizer.go:
// both fact_records scans (fact -> incident.record -> operations, correlation
// -> reducer_incident_repository_correlation -> reducer_derived) carry exact
// 1:1 domain_family predicates matching facts.DomainFamilyForFactKind.
func TestAuthorizerDomainFamilyPruningMatchesFactKinds(t *testing.T) {
	t.Parallel()

	sites, unpruned := extractStorePruningSites(t, resolveDurableIncidentRepositoriesQuery)
	if unpruned != 0 {
		t.Fatalf("resolveDurableIncidentRepositoriesQuery unpruned scans = %d, want 0 (pruned=%v)", unpruned, sites)
	}
	want := map[string][]string{
		"fact":        {"operations"},
		"correlation": {"reducer_derived"},
	}
	if len(sites) != len(want) {
		t.Fatalf("pruned alias keys = %v, want %v", sites, want)
	}
	for alias, wantFams := range want {
		if !slices.Equal(sites[alias], wantFams) {
			t.Errorf("alias %q domain_family sequence = %v, want %v", alias, sites[alias], wantFams)
		}
	}
}

// TestIncidentStorePackageHasNoUnprunedFactRecordsReferences sweeps every
// non-test Go file in package store so no fact_records query can land without
// a matching domain_family pruning predicate.
func TestIncidentStorePackageHasNoUnprunedFactRecordsReferences(t *testing.T) {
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
			if storeFactRecordsScanRE.MatchString(val) {
				hasFactRecords = true
			}
			literals = append(literals, val)
			return true
		})
		if !hasFactRecords {
			continue
		}
		_, unpruned := extractStorePruningSites(t, strings.Join(literals, "\n;\n"))
		if unpruned != 0 {
			t.Errorf("%s: found %d unpruned FROM/JOIN fact_records scan(s), want 0", name, unpruned)
		}
	}
}

func extractStorePruningSites(t *testing.T, sqlText string) (map[string][]string, int) {
	t.Helper()

	matches := storeFactRecordsScanRE.FindAllStringSubmatchIndex(sqlText, -1)
	sites := make(map[string][]string)
	unpruned := 0

	for i, loc := range matches {
		alias := ""
		if loc[2] >= 0 && loc[3] >= 0 {
			alias = sqlText[loc[2]:loc[3]]
		}
		windowEnd := len(sqlText)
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
		for _, km := range storeFactKindEqRE.FindAllStringSubmatch(window, -1) {
			if km[1] != wantPrefix {
				continue
			}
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
	}
	return sites, unpruned
}

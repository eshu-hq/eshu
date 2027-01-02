// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

var factDomainFamilyWhenBlockRE = regexp.MustCompile(`(?is)\bWHEN\s+(.*?)\s+THEN\s+RETURN\s+'([^']+)'\s*;`)

// TestFactDomainFamilyCanonicalCloudIncidentMigrationParity pins migration 034
// as a metadata-only CREATE OR REPLACE FUNCTION whose WHEN ... THEN RETURN
// branches match facts.AllFactKindDomainFamilies() 1:1 (exact family per kind,
// no missing kinds, no extra SQL kinds, and no duplicate mappings).
func TestFactDomainFamilyCanonicalCloudIncidentMigrationParity(t *testing.T) {
	t.Parallel()

	rawSQL := definitionSQLBySuffix(t, "034_fact_domain_family_canonical_cloud_incident.sql")
	if !containsSQLForTest(rawSQL, "CREATE OR REPLACE FUNCTION fact_domain_family(kind text) RETURNS text") {
		t.Fatal("034 must replace fact_domain_family(kind text)")
	}

	stripped := stripSQLLineComments(rawSQL)
	matches := factDomainFamilyWhenBlockRE.FindAllStringSubmatch(stripped, -1)
	if len(matches) == 0 {
		t.Fatal("034 fact_domain_family contains no WHEN ... THEN RETURN blocks")
	}

	sqlMap := make(map[string]string)
	for _, block := range matches {
		whenExpr := block[1]
		family := block[2]
		for _, rawToken := range strings.Split(whenExpr, ",") {
			token := strings.TrimSpace(rawToken)
			if len(token) < 2 || token[0] != '\'' || token[len(token)-1] != '\'' {
				t.Fatalf("034 WHEN clause for family %q contains non-literal token %q", family, token)
			}
			kind := token[1 : len(token)-1]
			if kind == "" {
				t.Fatalf("034 WHEN clause for family %q contains empty kind literal", family)
			}
			if prev, dup := sqlMap[kind]; dup {
				t.Errorf("034 defines duplicate SQL mapping for kind %q (%q and %q)", kind, prev, family)
				continue
			}
			sqlMap[kind] = family
		}
	}

	goMap := facts.AllFactKindDomainFamilies()
	for kind, wantFamily := range goMap {
		gotFamily, ok := sqlMap[kind]
		if !ok {
			t.Errorf("034 fact_domain_family missing SQL mapping for Go kind %q (want family %q)", kind, wantFamily)
			continue
		}
		if gotFamily != string(wantFamily) {
			t.Errorf("034 fact_domain_family maps %q -> %q, want %q", kind, gotFamily, wantFamily)
		}
	}
	for kind, gotFamily := range sqlMap {
		if _, ok := goMap[kind]; !ok {
			t.Errorf("034 fact_domain_family defines extra SQL kind %q (family %q) absent from Go", kind, gotFamily)
		}
	}
}

func stripSQLLineComments(sql string) string {
	lines := strings.Split(sql, "\n")
	for i, line := range lines {
		if idx := strings.Index(line, "--"); idx >= 0 {
			lines[i] = line[:idx]
		}
	}
	return strings.Join(lines, "\n")
}

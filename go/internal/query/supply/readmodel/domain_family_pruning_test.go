// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

var (
	readmodelDomainFamilyLiteralRE = regexp.MustCompile(`(?i)domain_family\s*=\s*'([a-z_]+)'`)
	readmodelFactRecordsScanRE     = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records\b`)
	readmodelFactKindLiteralRE     = regexp.MustCompile(`(?i)fact_kind\s*=\s*'([a-z0-9_.-]+)'`)
)

// TestReadmodelDomainFamilyPruningMatchesFactKinds is the #12920 / #11944
// fail-closed drift guard for package readmodel: every fact_records scan in
// the Dependabot posture query (across AllScopes, scoped, and empty grants)
// carries its own domain_family predicate (1:1 scan-to-predicate count), and
// every fact_kind literal maps via facts.DomainFamilyForFactKind to a family
// present in the same query. It also scans every non-test *.go file in the
// package so any newly added fact_records scan without a domain_family
// predicate fails closed here.
func TestReadmodelDomainFamilyPruningMatchesFactKinds(t *testing.T) {
	t.Parallel()

	queries := map[string]string{}
	for name, grant := range map[string]Grant{
		"dependabot_all_scopes": {AllScopes: true},
		"dependabot_scoped": {
			AllowedRepositoryIDs: []string{"repository:r_1"},
			AllowedScopeIDs:      []string{"scope:other"},
		},
		"dependabot_empty": {},
	} {
		q, _ := buildDependabotPostureQuery("repository:r_1", grant)
		queries[name] = q
	}

	for name, query := range queries {
		scans := len(readmodelFactRecordsScanRE.FindAllStringIndex(query, -1))
		if scans == 0 {
			t.Errorf("%s: no fact_records scan found", name)
			continue
		}
		matches := readmodelDomainFamilyLiteralRE.FindAllStringSubmatch(query, -1)
		if len(matches) != scans {
			t.Errorf("%s: domain_family predicate count = %d, want %d (one per fact_records scan)", name, len(matches), scans)
		}
		families := make(map[string]bool, len(matches))
		for _, m := range matches {
			families[m[1]] = true
		}
		kinds := readmodelFactKindLiteralRE.FindAllStringSubmatch(query, -1)
		if len(kinds) == 0 {
			t.Errorf("%s: no fact_kind literal found alongside fact_records scan", name)
			continue
		}
		for _, m := range kinds {
			kind := m[1]
			family, err := facts.DomainFamilyForFactKind(kind)
			if err != nil {
				t.Errorf("%s: fact_kind %q has no registered domain family: %v", name, kind, err)
				continue
			}
			if !families[family] {
				t.Errorf("%s: fact_kind %q maps to family %q absent from query predicates %v", name, kind, family, families)
			}
		}
	}

	// Whole-package drift guard: every non-test Go source file in package
	// readmodel must maintain a 1:1 ratio between FROM/JOIN fact_records scans
	// and domain_family = '<family>' predicates.
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}
	totalScans := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(".", name))
		if readErr != nil {
			t.Fatalf("read %s: %v", name, readErr)
		}
		src := string(raw)
		scans := len(readmodelFactRecordsScanRE.FindAllStringIndex(src, -1))
		preds := readmodelDomainFamilyLiteralRE.FindAllStringSubmatch(src, -1)
		totalScans += scans
		if scans != len(preds) {
			t.Errorf("%s: fact_records scan count = %d, domain_family predicate count = %d (must stay 1:1)", name, scans, len(preds))
		}
		if scans == 0 {
			continue
		}
		fileFamilies := make(map[string]bool, len(preds))
		for _, m := range preds {
			if m[1] == "" {
				t.Errorf("%s: blank domain_family predicate", name)
				continue
			}
			fileFamilies[m[1]] = true
		}
		fileKinds := readmodelFactKindLiteralRE.FindAllStringSubmatch(src, -1)
		if len(fileKinds) == 0 {
			t.Errorf("%s: fact_records scan found without any fact_kind literal to validate domain_family", name)
			continue
		}
		for _, m := range fileKinds {
			kind := m[1]
			family, famErr := facts.DomainFamilyForFactKind(kind)
			if famErr != nil {
				t.Errorf("%s: fact_kind %q has no registered domain family: %v", name, kind, famErr)
				continue
			}
			if !fileFamilies[family] {
				t.Errorf("%s: fact_kind %q maps to family %q absent from file predicates %v", name, kind, family, fileFamilies)
			}
		}
	}
	if totalScans == 0 {
		t.Fatal("package readmodel no longer scans fact_records; update or retire this drift guard")
	}
}

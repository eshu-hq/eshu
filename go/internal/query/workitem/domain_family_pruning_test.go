// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

var (
	workItemFactRecordsScanRE  = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records\b`)
	workItemDomainFamilyPredRE = regexp.MustCompile(`\bfact\.domain_family\s*=\s*'([a-z_]+)'`)
)

// TestWorkItemDomainFamilyPruningMatchesFactKinds is the #12920/#11944 drift
// guard for listWorkItemEvidenceQuery:
//   - every fact_kind in EvidenceFactKinds (bound to $1) resolves via
//     facts.DomainFamilyForFactKind to "operations", and
//   - listWorkItemEvidenceQuery carries a 1:1 scan-to-predicate
//     fact.domain_family = 'operations' clause.
func TestWorkItemDomainFamilyPruningMatchesFactKinds(t *testing.T) {
	t.Parallel()

	if len(EvidenceFactKinds) == 0 {
		t.Fatal("EvidenceFactKinds is empty")
	}
	for _, kind := range EvidenceFactKinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("facts.DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if family != string(facts.DomainFamilyOperations) {
			t.Errorf("EvidenceFactKinds entry %q maps to domain_family %q, want %q", kind, family, facts.DomainFamilyOperations)
		}
	}

	scans := len(workItemFactRecordsScanRE.FindAllStringIndex(listWorkItemEvidenceQuery, -1))
	matches := workItemDomainFamilyPredRE.FindAllStringSubmatch(listWorkItemEvidenceQuery, -1)
	if scans != 1 {
		t.Fatalf("listWorkItemEvidenceQuery fact_records scan count = %d, want 1", scans)
	}
	if len(matches) != scans {
		t.Fatalf("listWorkItemEvidenceQuery domain_family predicate count = %d, want %d (1:1 scan-to-predicate)", len(matches), scans)
	}
	if matches[0][1] != string(facts.DomainFamilyOperations) {
		t.Errorf("listWorkItemEvidenceQuery domain_family = %q, want %q", matches[0][1], facts.DomainFamilyOperations)
	}
}

// TestWorkItemPackageHasNoUnprunedFactRecordsReferences sweeps every non-test
// Go file in package workitem so no new fact_records reader can land unpruned.
func TestWorkItemPackageHasNoUnprunedFactRecordsReferences(t *testing.T) {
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
			if workItemFactRecordsScanRE.MatchString(val) {
				hasFactRecords = true
			}
			literals = append(literals, val)
			return true
		})
		if !hasFactRecords {
			continue
		}
		combined := strings.Join(literals, "\n")
		scans := len(workItemFactRecordsScanRE.FindAllStringIndex(combined, -1))
		preds := len(workItemDomainFamilyPredRE.FindAllStringIndex(combined, -1))
		if preds != scans {
			t.Errorf("%s: domain_family predicates = %d, fact_records scans = %d (want 1:1)", name, preds, scans)
		}
	}
}

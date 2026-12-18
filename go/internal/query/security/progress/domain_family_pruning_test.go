// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"context"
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
	"github.com/eshu-hq/eshu/go/internal/security/remediation"
)

var (
	progressFactRecordsScanRE = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records(?:\s+AS\s+([a-z_][a-z0-9_]*))?\b`)
	progressFactKindEqRE      = regexp.MustCompile(`\bfr\.fact_kind\s*=\s*'([a-zA-Z0-9_.-]+)'`)
	progressDomainFamilyEqRE  = regexp.MustCompile(`\bfr\.domain_family\s*=\s*'([a-z_]+)'`)
)

// TestProgressAdaptersDomainFamilyPruningMatchesFactKinds is the #12920/#11944
// drift guard for PostgresWorkItemReader (work_item.record,
// work_item.status_metadata, work_item.external_link -> operations) and
// PostgresRegressionReader (reducer_aws_cloud_runtime_drift_finding ->
// reducer_derived). Every executed fact_records query must carry a 1:1
// fr.domain_family predicate agreeing with facts.DomainFamilyForFactKind.
func TestProgressAdaptersDomainFamilyPruningMatchesFactKinds(t *testing.T) {
	t.Parallel()

	qWI := &stubQueryer{
		responses: map[string][][]any{
			"'work_item.record'": {
				{
					"fact-1", "jira:demo", "1.0.0",
					[]byte(`{"provider":"jira","provider_work_item_id":"1001","work_item_key":"DEMO-42","project_key":"DEMO","status_id":"3","status_name":"Done"}`),
				},
			},
		},
	}
	if _, err := NewPostgresWorkItemReader(qWI).ListWorkItems(context.Background(), remediation.WorkItemFilter{
		ScopeIDs:   []string{"jira:demo"},
		ProjectKey: "DEMO",
		Limit:      10,
	}); err != nil {
		t.Fatalf("ListWorkItems() err = %v", err)
	}
	if len(qWI.queries) != 3 {
		t.Fatalf("ListWorkItems emitted %d queries, want 3 (record, status_metadata, external_link)", len(qWI.queries))
	}

	qRegr := &stubQueryer{}
	if _, err := NewPostgresRegressionReader(qRegr).ListAMIRegressions(context.Background(), remediation.RegressionFilter{
		AccountID: "123456789012",
		Region:    "us-east-1",
		Limit:     10,
	}); err != nil {
		t.Fatalf("ListAMIRegressions() err = %v", err)
	}
	if len(qRegr.queries) != 1 {
		t.Fatalf("ListAMIRegressions emitted %d queries, want 1", len(qRegr.queries))
	}

	allQueries := append(append([]string(nil), qWI.queries...), qRegr.queries...)
	wantKinds := map[string]string{
		"work_item.record":                        string(facts.DomainFamilyOperations),
		"work_item.status_metadata":               string(facts.DomainFamilyOperations),
		"work_item.external_link":                 string(facts.DomainFamilyOperations),
		"reducer_aws_cloud_runtime_drift_finding": string(facts.DomainFamilyReducerDerived),
	}
	seenKinds := make(map[string]bool, len(wantKinds))

	for i, q := range allQueries {
		scans := len(progressFactRecordsScanRE.FindAllStringIndex(q, -1))
		preds := progressDomainFamilyEqRE.FindAllStringSubmatch(q, -1)
		if scans != 1 {
			t.Errorf("query[%d] fact_records scan count = %d, want 1:\n%s", i, scans, q)
			continue
		}
		if len(preds) != scans {
			t.Errorf("query[%d] domain_family predicate count = %d, want %d (1:1 scan-to-predicate):\n%s", i, len(preds), scans, q)
			continue
		}
		df := preds[0][1]
		kinds := progressFactKindEqRE.FindAllStringSubmatch(q, -1)
		if len(kinds) != 1 {
			t.Errorf("query[%d] fact_kind literal count = %d, want 1:\n%s", i, len(kinds), q)
			continue
		}
		kind := kinds[0][1]
		seenKinds[kind] = true
		resolved, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Errorf("query[%d] DomainFamilyForFactKind(%q): %v", i, kind, err)
			continue
		}
		if resolved != df {
			t.Errorf("query[%d] fact_kind %q resolves to %q, but SQL prunes domain_family = %q", i, kind, resolved, df)
		}
		if wantFam, ok := wantKinds[kind]; !ok || wantFam != df {
			t.Errorf("query[%d] unexpected kind/family pair (%q, %q)", i, kind, df)
		}
	}
	for kind := range wantKinds {
		if !seenKinds[kind] {
			t.Errorf("expected query for fact_kind %q was not executed", kind)
		}
	}
}

// TestProgressPackageHasNoUnprunedFactRecordsReferences sweeps every non-test
// Go file in package progress so no new fact_records reader can land unpruned.
func TestProgressPackageHasNoUnprunedFactRecordsReferences(t *testing.T) {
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
			if progressFactRecordsScanRE.MatchString(val) {
				hasFactRecords = true
			}
			literals = append(literals, val)
			return true
		})
		if !hasFactRecords {
			continue
		}
		combined := strings.Join(literals, "\n")
		scans := len(progressFactRecordsScanRE.FindAllStringIndex(combined, -1))
		preds := len(progressDomainFamilyEqRE.FindAllStringIndex(combined, -1))
		if preds != scans {
			t.Errorf("%s: domain_family predicates = %d, fact_records scans = %d (want 1:1)", name, preds, scans)
		}
	}
}

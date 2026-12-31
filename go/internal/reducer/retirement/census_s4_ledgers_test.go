// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestCensusS4LedgerDispositions pins the #10822 S4 census moves: the two
// code ledgers prune at 2e in the runner's post-census finalize (only
// their repository-scoped evidence sources), while projected_source_edge
// is kept because every writer is non-repository-scoped.
func TestCensusS4LedgerDispositions(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		table, disposition, phrase string
		steps                      []string
	}{
		{"code_taint_evidence_projected_node", "2e", "reducer/code-taint", []string{"2e"}},
		{"code_interproc_projected_edge", "2e", "reducer/code-interproc", []string{"2e"}},
		{"projected_source_edge", "kept", "non-repository-scoped", nil},
	} {
		entry, ok := RetireTableDispositionFor(tc.table)
		if !ok {
			t.Fatalf("%s has no census row", tc.table)
		}
		if entry.Disposition != tc.disposition {
			t.Errorf("%s: disposition = %q, want %q", tc.table, entry.Disposition, tc.disposition)
		}
		if len(entry.RemoveSteps) != len(tc.steps) {
			t.Errorf("%s: steps = %v, want %v", tc.table, entry.RemoveSteps, tc.steps)
			continue
		}
		for i, step := range tc.steps {
			if entry.RemoveSteps[i] != step {
				t.Errorf("%s: steps = %v, want %v", tc.table, entry.RemoveSteps, tc.steps)
			}
		}
		if !strings.Contains(entry.Reason, tc.phrase) {
			t.Errorf("%s: reason %q does not name %q", tc.table, entry.Reason, tc.phrase)
		}
		if len(entry.KeyColumns) != 1 || entry.KeyColumns[0] != "scope_id" {
			t.Errorf("%s: key columns = %v, want [scope_id]", tc.table, entry.KeyColumns)
		}
	}
	interproc, _ := RetireTableDispositionFor("code_interproc_projected_edge")
	if !strings.Contains(interproc.Reason, "reducer/code-value-flow") ||
		!strings.Contains(interproc.Reason, "kept") {
		t.Errorf("code_interproc_projected_edge reason must state reducer/code-value-flow rows are kept: %q", interproc.Reason)
	}
	kept, _ := RetireTableDispositionFor("projected_source_edge")
	for _, writer := range []string{
		"reducer/aws-relationships", "reducer/azure-relationships",
		"reducer/gcp-relationships", "reducer/observability-coverage",
		"reducer/security-group-reachability",
	} {
		if !strings.Contains(kept.Reason, writer) {
			t.Errorf("projected_source_edge reason does not name writer %q: %q", writer, kept.Reason)
		}
	}
}

// projectedSourceEdgeWriters maps every production file allowed to record
// projected_source_edge rows to the plan.go domain that must stay
// non-repository-scoped. The backfiller is generic: its evidence sources
// come from the reducer wiring list, checked by AST in the same test.
var projectedSourceEdgeWriters = map[string]reducercontract.Domain{
	"internal/reducer/cloud/aws_relationship_join.go":                     reducercontract.DomainAWSRelationshipMaterialization,
	"internal/reducer/cloud/azure_relationship_materialization.go":        reducercontract.DomainAzureRelationshipMaterialization,
	"internal/reducer/cloud/gcp_relationship_materialization.go":          reducercontract.DomainGCPRelationshipMaterialization,
	"internal/reducer/observability/coverage/materialization.go":          reducercontract.DomainObservabilityCoverageMaterialization,
	"internal/reducer/aws/security/group/reachability_materialization.go": reducercontract.DomainSecurityGroupReachabilityMaterialization,
}

// projectedSourceEdgeInfraAllowlist holds the infrastructure files that
// implement the store and generic backfiller for projected_source_edge.
var projectedSourceEdgeInfraAllowlist = map[string]struct{}{
	"internal/reducer/cloud/projected_source_edge_backfill.go":                {},
	"internal/reducer/contract/projected_source_ledger.go":                    {},
	"internal/storage/postgres/code/valueflow/projected_source_edge_store.go": {},
}

// TestProjectedSourceEdgeWritersStayNonRepositoryScoped is the fail-closed
// guard behind the projected_source_edge census "kept" ruling: it scans
// all production Go under go/internal and go/cmd for both
// .RecordProjectedSources( calls and direct SQL INSERT INTO
// projected_source_edge writes, and parses the backfiller wiring with
// go/ast to enforce exact set equality on its EvidenceSources slice. Any
// writer outside the five non-repository-scoped domains fails here before
// a repository-scoped row can silently join a ledger the runner purge
// never deletes.
func TestProjectedSourceEdgeWritersStayNonRepositoryScoped(t *testing.T) {
	t.Parallel()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller cannot locate this test file")
	}
	goRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
	writerPattern := regexp.MustCompile(`(?i)(\.RecordProjectedSources\(|INSERT\s+INTO\s+projected_source_edge\b)`)
	found := make(map[string]struct{})
	for _, root := range []string{filepath.Join(goRoot, "internal"), filepath.Join(goRoot, "cmd")} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			content, err := os.ReadFile(path) //nolint:gosec // test scans its own source tree (#10822)
			if err != nil {
				return err
			}
			if !writerPattern.Match(content) {
				return nil
			}
			rel, err := filepath.Rel(goRoot, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if _, infra := projectedSourceEdgeInfraAllowlist[rel]; infra {
				return nil
			}
			found[rel] = struct{}{}
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", root, err)
		}
	}
	var unexpected, missing []string
	for rel := range found {
		if _, ok := projectedSourceEdgeWriters[rel]; !ok {
			unexpected = append(unexpected, rel)
		}
	}
	for rel, domain := range projectedSourceEdgeWriters {
		if _, ok := found[rel]; !ok {
			missing = append(missing, rel)
		}
		plan, ok := RetirementDomainPlanFor(domain)
		if !ok {
			t.Errorf("%s: domain %q has no retirement plan", rel, domain)
			continue
		}
		if plan.Class != RetireDomainNotRepositoryScoped {
			t.Errorf("%s: domain %q class = %q, want %q; a repository-scoped projected_source_edge writer breaks the kept census ruling",
				rel, domain, plan.Class, RetireDomainNotRepositoryScoped)
		}
	}
	sort.Strings(unexpected)
	sort.Strings(missing)
	if len(unexpected) > 0 {
		t.Errorf("projected_source_edge writers outside the five non-repository-scoped domains: %v", unexpected)
	}
	if len(missing) > 0 {
		t.Errorf("expected projected_source_edge writers not found, scan or allowlist drifted: %v", missing)
	}

	// Parse the backfiller wiring with go/ast and verify exact element-set
	// equality on ProjectedSourceEdgeBackfiller.EvidenceSources so a raw
	// string literal or 6th evidence source cannot sneak past a substring
	// count.
	wiringPath := filepath.Join(goRoot, "internal", "app", "reducer", "graph", "canonical_writers.go")
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, wiringPath, nil, 0)
	if err != nil {
		t.Fatalf("parse backfill wiring: %v", err)
	}
	var backfillerLits []*ast.CompositeLit
	ast.Inspect(parsed, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if sel, ok := lit.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "ProjectedSourceEdgeBackfiller" {
			backfillerLits = append(backfillerLits, lit)
		}
		return true
	})
	if len(backfillerLits) != 1 {
		t.Fatalf("found %d ProjectedSourceEdgeBackfiller literals in %s, want exactly 1", len(backfillerLits), wiringPath)
	}
	var gotSources []string
	foundField := false
	for _, elt := range backfillerLits[0].Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok || key.Name != "EvidenceSources" {
			continue
		}
		foundField = true
		sliceLit, ok := kv.Value.(*ast.CompositeLit)
		if !ok {
			t.Fatalf("ProjectedSourceEdgeBackfiller.EvidenceSources is %T, want []string composite literal", kv.Value)
		}
		for _, srcElt := range sliceLit.Elts {
			var buf bytes.Buffer
			if err := printer.Fprint(&buf, fset, srcElt); err != nil {
				t.Fatalf("format EvidenceSources element: %v", err)
			}
			gotSources = append(gotSources, buf.String())
		}
	}
	if !foundField {
		t.Fatal("ProjectedSourceEdgeBackfiller literal missing EvidenceSources field")
	}
	wantSources := []string{
		"cloud.AWSRelationshipEvidenceSource()",
		"cloud.AzureRelationshipEvidenceSource()",
		"cloud.GCPRelationshipEvidenceSource()",
		"coverage.ObservabilityCoverageEvidenceSource()",
		"secgroup.SecurityGroupReachabilityEvidenceSource()",
	}
	sort.Strings(gotSources)
	sort.Strings(wantSources)
	if len(gotSources) != len(wantSources) {
		t.Fatalf("ProjectedSourceEdgeBackfiller.EvidenceSources = %v, want exact set %v", gotSources, wantSources)
	}
	for i := range wantSources {
		if gotSources[i] != wantSources[i] {
			t.Fatalf("ProjectedSourceEdgeBackfiller.EvidenceSources = %v, want exact set %v", gotSources, wantSources)
		}
	}
}

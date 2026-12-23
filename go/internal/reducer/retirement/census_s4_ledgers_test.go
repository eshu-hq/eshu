// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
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
// come from the reducer wiring list, checked separately in the scan.
var projectedSourceEdgeWriters = map[string]reducercontract.Domain{
	"internal/reducer/aws_relationship_join.go":                                reducercontract.DomainAWSRelationshipMaterialization,
	"internal/reducer/azure_relationship_materialization.go":                   reducercontract.DomainAzureRelationshipMaterialization,
	"internal/reducer/gcp_relationship_materialization.go":                     reducercontract.DomainGCPRelationshipMaterialization,
	"internal/reducer/obscoverage/observability_coverage_materialization.go":   reducercontract.DomainObservabilityCoverageMaterialization,
	"internal/reducer/secgroup/security_group_reachability_materialization.go": reducercontract.DomainSecurityGroupReachabilityMaterialization,
}

// TestProjectedSourceEdgeWritersStayNonRepositoryScoped is the fail-closed
// guard behind the projected_source_edge census "kept" ruling: it scans
// the production reducer tree for ProjectedSourceLedger record calls, and
// any writer outside the five non-repository-scoped domains fails here
// before a repository-scoped row can silently join a ledger the runner
// purge never deletes.
func TestProjectedSourceEdgeWritersStayNonRepositoryScoped(t *testing.T) {
	t.Parallel()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller cannot locate this test file")
	}
	goRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
	recordCall := regexp.MustCompile(`\.RecordProjectedSources\(`)
	found := make(map[string]struct{})
	err := filepath.Walk(filepath.Join(goRoot, "internal", "reducer"), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		content, err := os.ReadFile(path) //nolint:gosec // test scans its own source tree (#10822)
		if err != nil {
			return err
		}
		if !recordCall.Match(content) {
			return nil
		}
		rel, err := filepath.Rel(goRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "internal/reducer/projected_source_edge_backfill.go" ||
			rel == "internal/reducer/contract/projected_source_ledger.go" {
			return nil
		}
		found[rel] = struct{}{}
		return nil
	})
	if err != nil {
		t.Fatalf("scan reducer tree: %v", err)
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

	// The backfiller's wiring list is the fifth writer surface: it must
	// name exactly the five evidence-source accessors, nothing else.
	wiring, err := os.ReadFile(filepath.Join(goRoot, "cmd", "reducer", "canonical_graph_writers.go")) //nolint:gosec // test reads its own source tree (#10822)
	if err != nil {
		t.Fatalf("read backfill wiring: %v", err)
	}
	match := regexp.MustCompile(`(?s)ProjectedSourceEdgeBackfiller\{.*?EvidenceSources: \[\]string\{(.*?)\}`).FindSubmatch(wiring)
	if match == nil {
		t.Fatal("ProjectedSourceEdgeBackfiller evidence-source list not found in reducer wiring")
	}
	accessors := []string{
		"AWSRelationshipEvidenceSource()", "AzureRelationshipEvidenceSource()",
		"GCPRelationshipEvidenceSource()", "ObservabilityCoverageEvidenceSource()",
		"SecurityGroupReachabilityEvidenceSource()",
	}
	for _, accessor := range accessors {
		if !strings.Contains(string(match[1]), accessor) {
			t.Errorf("backfill wiring does not name %s: %s", accessor, match[1])
		}
	}
	if got := strings.Count(string(match[1]), "EvidenceSource()"); got != len(accessors) {
		t.Errorf("backfill wiring names %d evidence sources, want exactly %d: %s", got, len(accessors), match[1])
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dorny_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates/dorny"
)

func TestDornyFiltersFile(t *testing.T) {
	root := t.TempDir()
	workflows := filepath.Join(root, ".github", "workflows")
	if err := os.MkdirAll(workflows, 0o755); err != nil {
		t.Fatal(err)
	}
	filterPath := filepath.Join(root, ".github", "filters.yml")
	if err := os.WriteFile(filterPath, []byte("evidence:\n  - 'specs/**'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	workflow := filepath.Join(workflows, "static.yml")
	writeWorkflow := func(ref string) {
		t.Helper()
		raw := "jobs:\n  changes:\n    steps:\n      - uses: dorny/paths-filter@v3\n        with:\n          filters: " + ref + "\n"
		if err := os.WriteFile(workflow, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeWorkflow(".github/filters.yml")
	filters, every, err := dorny.DornyFiltersFile(workflow)
	if err != nil || every || len(filters["evidence"]) != 1 || filters["evidence"][0] != "specs/**" {
		t.Fatalf("filters=%v every=%v err=%v", filters, every, err)
	}
	if err := os.WriteFile(filterPath, []byte("evidence: [specs/**]\nevidence: [docs/**]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dorny.DornyFiltersFile(workflow); err == nil {
		t.Fatal("duplicate filter key accepted")
	}
	if err := os.Remove(filterPath); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dorny.DornyFiltersFile(workflow); err == nil {
		t.Fatal("missing filter file accepted")
	}
	writeWorkflow("../../outside.yml")
	if _, _, err := dorny.DornyFiltersFile(workflow); err == nil {
		t.Fatal("escaping filter file accepted")
	}
}

// TestDornyFilters_ReportsEveryQuantifier pins the exported DornyFilters
// contract: the `predicate-quantifier: every` flag must surface to callers,
// because a coverage proof built on the default ANY-pattern semantics is
// unsound under `every` and the caller must be able to refuse it. Dropping
// the flag was the #6145 P1: the evidence-continuity self-check would have
// stayed green while an `every` filter stopped selecting its gate.
func TestDornyFilters_ReportsEveryQuantifier(t *testing.T) {
	t.Parallel()

	some := []byte("jobs:\n  changes:\n    steps:\n      - uses: dorny/paths-filter@v3\n        with:\n          filters: |\n            evidence:\n              - 'go/**'\n")
	filters, every := dorny.DornyFilters(some)
	if filters == nil || every {
		t.Fatalf("default quantifier: filters=%v every=%v, want non-nil filters and every=false", filters, every)
	}

	everyRaw := []byte("jobs:\n  changes:\n    steps:\n      - uses: dorny/paths-filter@v3\n        with:\n          predicate-quantifier: 'every'\n          filters: |\n            evidence:\n              - 'go/**'\n")
	filters, every = dorny.DornyFilters(everyRaw)
	if filters == nil || !every {
		t.Fatalf("every quantifier: filters=%v every=%v, want non-nil filters and every=true", filters, every)
	}
}

// TestDornyFilters_PicksFirstJobDeterministically pins the iteration order.
// dornyFilters walks the workflow's jobs, which yaml decodes into a map, and Go
// randomises map iteration -- so with two dorny steps "the first" would resolve
// to a different step run to run and a caller's verdict would flake. Sorted job
// order makes the lowest job key win every time. Repeated because a randomised
// walk passes roughly half the time on a single attempt.
func TestDornyFilters_PicksFirstJobDeterministically(t *testing.T) {
	t.Parallel()

	raw := []byte("jobs:\n" +
		"  zzz-changes:\n    steps:\n      - uses: dorny/paths-filter@v3\n        with:\n          filters: |\n            late:\n              - 'z/**'\n" +
		"  aaa-changes:\n    steps:\n      - uses: dorny/paths-filter@v3\n        with:\n          filters: |\n            early:\n              - 'a/**'\n")

	for i := 0; i < 50; i++ {
		filters, _ := dorny.DornyFilters(raw)
		if _, ok := filters["early"]; !ok {
			t.Fatalf("attempt %d: want the sorted-first job's filters (key %q), got %v", i, "early", filters)
		}
	}
}

func TestDocsSetGoGenerateDirectivePointsToExistingScript(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("docsset.go")
	if err != nil {
		t.Fatalf("ReadFile(docsset.go) error = %v", err)
	}
	var extracted string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "//go:generate ") {
			fields := strings.Fields(strings.TrimPrefix(line, "//go:generate "))
			if len(fields) == 0 {
				t.Fatalf("empty //go:generate directive in docsset.go: %q", line)
			}
			extracted = fields[0]
			break
		}
	}
	const wantTarget = "../../../../../scripts/generate/ci-lockstep.sh"
	if extracted != wantTarget {
		t.Fatalf("docsset.go //go:generate target = %q, want %q", extracted, wantTarget)
	}
	target := filepath.Clean(extracted)
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("go:generate target %q missing: %v", target, err)
	}
}

func TestDocsSetSkipsGateUsesConsolidatedCIWorkflow(t *testing.T) {
	t.Parallel()

	docsOnly := []string{"docs/public/synthetic-guide.md"}
	if !dorny.DocsSetSkipsGate("ci.yml", "go-core", docsOnly) {
		t.Fatal("DocsSetSkipsGate(ci.yml, go-core, docs-only) = false, want true")
	}
	if dorny.DocsSetSkipsGate("test.yml", "go-core", docsOnly) {
		t.Fatal("DocsSetSkipsGate(test.yml, go-core, docs-only) = true, want false after workflow consolidation")
	}
}

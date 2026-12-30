// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates_test

import (
	"github.com/eshu-hq/eshu/go/tools/internal/cigates/dorny"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

// TestDriftCheck_PathFilterCoverage_MissingFromWorkflowFilter reproduces the
// exact #5855 P1: a gate's registry trigger names a concrete script file, but
// the CI workflow's dorny/paths-filter block for that gate's key uses a glob
// that does not match it (dorny is gitignore-style: a single `*` does not
// cross `/`). A PR touching only that file would not select the gate's CI
// check, so the local-only pre-push hook is the sole enforcement -- exactly
// the drift the third review round of #5855 found.
func TestDriftCheck_PathFilterCoverage_MissingFromWorkflowFilter(t *testing.T) {
	t.Parallel()

	root := buildDriftRepo(t, minimalPreCommit("my-gate"), nil)
	writeWorkflow(t, root, "matrix.yml", "name: Static Contract Gates\non: [push, pull_request]\njobs:\n"+
		"  changes:\n    runs-on: ubuntu-latest\n    steps:\n"+
		"      - uses: dorny/paths-filter@v3\n"+
		"        with:\n"+
		"          filters: |\n"+
		"            telemetry:\n"+
		"              - 'scripts/*verify-telemetry-coverage*.sh'\n"+
		"  gate:\n    name: ${{ matrix.display }}\n    needs: changes\n    runs-on: ubuntu-latest\n    steps:\n"+
		"      - run: |\n"+
		"          append_gate \"${{ steps.filter.outputs.telemetry }}\" \"telemetry\" \"Verify telemetry coverage gate\" \"cmd\" \"cmd\"\n")

	g := gateWith("telemetry-coverage", "my-gate", "matrix.yml")
	g.CI.Job = "Verify telemetry coverage gate"
	g.Triggers = []string{"go/internal/**", "scripts/lib/telemetry-coverage-bucket-check.sh"}
	reg := minimalReg([]cigates.Gate{g}, nil, nil)

	errs := cigates.DriftCheck(root, reg)
	found := false
	for _, e := range errs {
		if e == nil {
			continue
		}
		if containsAll(e.Error(), "telemetry-coverage", "scripts/lib/telemetry-coverage-bucket-check.sh") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a path-filter-coverage drift error naming the uncovered literal trigger, got: %v", errs)
	}
}

// TestDriftCheck_PathFilterCoverage_CoveredByWorkflowFilter is the GREEN
// counterpart: once the workflow's filter gains a pattern that genuinely
// matches the literal trigger under dorny glob semantics, the check passes.
func TestDriftCheck_PathFilterCoverage_CoveredByWorkflowFilter(t *testing.T) {
	t.Parallel()

	root := buildDriftRepo(t, minimalPreCommit("my-gate"), nil)
	writeWorkflow(t, root, "matrix.yml", "name: Static Contract Gates\non: [push, pull_request]\njobs:\n"+
		"  changes:\n    runs-on: ubuntu-latest\n    steps:\n"+
		"      - uses: dorny/paths-filter@v3\n"+
		"        with:\n"+
		"          filters: |\n"+
		"            telemetry:\n"+
		"              - 'scripts/*verify-telemetry-coverage*.sh'\n"+
		"              - 'scripts/lib/telemetry-coverage-*.sh'\n"+
		"  gate:\n    name: ${{ matrix.display }}\n    needs: changes\n    runs-on: ubuntu-latest\n    steps:\n"+
		"      - run: |\n"+
		"          append_gate \"${{ steps.filter.outputs.telemetry }}\" \"telemetry\" \"Verify telemetry coverage gate\" \"cmd\" \"cmd\"\n")

	g := gateWith("telemetry-coverage", "my-gate", "matrix.yml")
	g.CI.Job = "Verify telemetry coverage gate"
	g.Triggers = []string{"go/internal/**", "scripts/lib/telemetry-coverage-bucket-check.sh"}
	reg := minimalReg([]cigates.Gate{g}, nil, nil)

	if errs := cigates.DriftCheck(root, reg); len(errs) != 0 {
		t.Errorf("literal trigger matched by the filter glob should not drift, got: %v", errs)
	}
}

// TestDriftCheck_PathFilterCoverage_GlobTriggerSkipped proves a glob-form
// registry trigger (e.g. "go/internal/**") is never checked against the CI
// filter -- there is no single concrete path to test a glob against, so this
// check must not false-positive on one, regardless of what the workflow's
// filter contains.
func TestDriftCheck_PathFilterCoverage_GlobTriggerSkipped(t *testing.T) {
	t.Parallel()

	root := buildDriftRepo(t, minimalPreCommit("my-gate"), nil)
	writeWorkflow(t, root, "matrix.yml", "name: Static Contract Gates\non: [push, pull_request]\njobs:\n"+
		"  changes:\n    runs-on: ubuntu-latest\n    steps:\n"+
		"      - uses: dorny/paths-filter@v3\n"+
		"        with:\n"+
		"          filters: |\n"+
		"            telemetry:\n"+
		"              - 'totally-unrelated/*.sh'\n"+
		"  gate:\n    name: ${{ matrix.display }}\n    needs: changes\n    runs-on: ubuntu-latest\n    steps:\n"+
		"      - run: |\n"+
		"          append_gate \"${{ steps.filter.outputs.telemetry }}\" \"telemetry\" \"Verify telemetry coverage gate\" \"cmd\" \"cmd\"\n")

	g := gateWith("telemetry-coverage", "my-gate", "matrix.yml")
	g.CI.Job = "Verify telemetry coverage gate"
	g.Triggers = []string{"go/internal/**", "go/cmd/**"}
	reg := minimalReg([]cigates.Gate{g}, nil, nil)

	if errs := cigates.DriftCheck(root, reg); len(errs) != 0 {
		t.Errorf("glob-form triggers must be skipped, not false-flagged, got: %v", errs)
	}
}

// TestDriftCheck_PathFilterCoverage_NonMatrixWorkflowSkipped proves a gate
// whose CI workflow does not use the dorny/paths-filter matrix pattern (no
// such step at all) is skipped entirely -- this check only fires where the
// gate-to-filter-key mapping is unambiguous.
func TestDriftCheck_PathFilterCoverage_NonMatrixWorkflowSkipped(t *testing.T) {
	t.Parallel()

	root := buildDriftRepo(t, minimalPreCommit("my-gate"), []string{"verify.yml"})
	g := gateWith("my-gate", "my-gate", "verify.yml")
	g.Triggers = []string{"scripts/some-script.sh"}
	reg := minimalReg([]cigates.Gate{g}, nil, nil)

	if errs := cigates.DriftCheck(root, reg); len(errs) != 0 {
		t.Errorf("a workflow with no dorny/paths-filter step must be skipped, got: %v", errs)
	}
}

// TestDriftCheck_PathFilterCoverage_UnresolvedKeySkipped proves a gate whose
// ci.job resolves to a real check (a plain job's static name, so
// checkJobNamesResolve is satisfied) but does NOT match any append_gate
// display is skipped by the path-filter check specifically -- the
// gate-to-dorny-key mapping cannot be determined for a non-matrix job, so
// this check must not false-flag it.
func TestDriftCheck_PathFilterCoverage_UnresolvedKeySkipped(t *testing.T) {
	t.Parallel()

	root := buildDriftRepo(t, minimalPreCommit("my-gate"), nil)
	writeWorkflow(t, root, "matrix.yml", "name: Static Contract Gates\non: [push, pull_request]\njobs:\n"+
		"  changes:\n    runs-on: ubuntu-latest\n    steps:\n"+
		"      - uses: dorny/paths-filter@v3\n"+
		"        with:\n"+
		"          filters: |\n"+
		"            telemetry:\n"+
		"              - 'go/tools/internal/devcmd/ci-gates/telemetrycov/*.go'\n"+
		"  gate:\n    name: ${{ matrix.display }}\n    needs: changes\n    runs-on: ubuntu-latest\n    steps:\n"+
		"      - run: |\n"+
		"          append_gate \"${{ steps.filter.outputs.telemetry }}\" \"telemetry\" \"Verify telemetry coverage gate\" \"cmd\" \"cmd\"\n"+
		"  plain-job:\n    name: A Plain Non-Matrix Check\n    runs-on: ubuntu-latest\n    steps: []\n")

	g := gateWith("my-gate", "my-gate", "matrix.yml")
	g.CI.Job = "A Plain Non-Matrix Check"
	g.Triggers = []string{"go/tools/internal/devcmd/ci-gates/telemetrycov/checks.go"}
	// The dispatch job is a workflow job like any other, so a row must own its
	// append_gate display (job ownership); this owner row's trigger is one the
	// telemetry filter selects, so it is clean under path-filter coverage.
	dispatch := gateWith("telemetry-dispatch", "", "matrix.yml")
	dispatch.CI.Job = "Verify telemetry coverage gate"
	dispatch.Triggers = []string{"go/tools/internal/devcmd/ci-gates/telemetrycov/run.go"}
	reg := minimalReg([]cigates.Gate{g, dispatch}, nil, nil)

	if errs := cigates.DriftCheck(root, reg); len(errs) != 0 {
		t.Errorf("a gate whose ci.job resolves to no dorny filter key must be skipped, got: %v", errs)
	}
}

// TestDriftCheck_PathFilterCoverage_DuplicateDisplayNameAmbiguous proves that
// two append_gate calls sharing a display name but naming DIFFERENT dorny
// filter keys are reported as ambiguous rather than silently collapsed onto
// whichever call's key a plain map[display]key assignment happened to
// process last. A silent last-write-wins collapse would check every
// registry gate naming that display against an arbitrary key, which can
// either wrongly pass (the guessed key's filter happens to cover the
// trigger) or wrongly fail (it does not) purely depending on append_gate
// call order in the workflow file -- neither is a real signal, so the fix
// must report the ambiguity instead of guessing, and must not also emit the
// guessed-key "not matched by any pattern" message.
func TestDriftCheck_PathFilterCoverage_DuplicateDisplayNameAmbiguous(t *testing.T) {
	t.Parallel()

	root := buildDriftRepo(t, minimalPreCommit("my-gate"), nil)
	writeWorkflow(t, root, "matrix.yml", "name: Static Contract Gates\non: [push, pull_request]\njobs:\n"+
		"  changes:\n    runs-on: ubuntu-latest\n    steps:\n"+
		"      - uses: dorny/paths-filter@v3\n"+
		"        with:\n"+
		"          filters: |\n"+
		"            telemetry:\n"+
		"              - 'scripts/known-file.sh'\n"+
		"            other:\n"+
		"              - 'totally/unrelated/*.sh'\n"+
		"  gate:\n    name: ${{ matrix.display }}\n    needs: changes\n    runs-on: ubuntu-latest\n    steps:\n"+
		"      - run: |\n"+
		"          append_gate \"${{ steps.filter.outputs.telemetry }}\" \"telemetry\" \"Verify telemetry coverage gate\" \"cmd\" \"cmd\"\n"+
		"          append_gate \"${{ steps.filter.outputs.other }}\" \"other\" \"Verify telemetry coverage gate\" \"cmd\" \"cmd\"\n")

	g := gateWith("telemetry-coverage", "my-gate", "matrix.yml")
	g.CI.Job = "Verify telemetry coverage gate"
	g.Triggers = []string{"scripts/known-file.sh"}
	reg := minimalReg([]cigates.Gate{g}, nil, nil)

	errs := cigates.DriftCheck(root, reg)

	foundAmbiguous := false
	foundMismatch := false
	for _, e := range errs {
		if e == nil {
			continue
		}
		msg := e.Error()
		if containsAll(msg, "telemetry-coverage", "ambiguous") {
			foundAmbiguous = true
		}
		if containsAll(msg, "telemetry-coverage", "not matched by any pattern") {
			foundMismatch = true
		}
	}
	if !foundAmbiguous {
		t.Errorf("expected an ambiguous-display-name drift error naming the gate, got: %v", errs)
	}
	if foundMismatch {
		t.Errorf("must not fall through to a guessed-key trigger-mismatch error once the display name is ambiguous, got: %v", errs)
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

// containsAll reports whether s contains every one of substrs.
func containsAll(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

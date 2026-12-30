// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetrycov

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Cases M1-M8 (#9790 marker-scope regression cases).
func TestMarkerScopeCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		row     string
		wantErr bool
	}{
		{
			name:    "M1_mid_cell_marker_with_bogus_metric",
			row:     "| mixed stage | go/internal/reducer/engine/service.go:3 | `eshu_dp_queue_claim_duration_seconds` plus No-Observability-Change: helper moved verbatim, still counted by `eshu_dp_ghost_metric_total` | reducer runtime |\n",
			wantErr: true,
		},
		{
			name:    "M2_marker_in_category_cell_with_bogus_metric",
			row:     "| other-cell stage | go/internal/reducer/engine/service.go:3 | `eshu_dp_ghost_metric_total` | No-Observability-Change: reducer runtime |\n",
			wantErr: true,
		},
		{
			name:    "M3_mid_cell_marker_with_registered_metrics_only",
			row:     "| mixed clean stage | go/internal/reducer/engine/service.go:3 | `eshu_dp_queue_claim_duration_seconds` plus No-Observability-Change: helper moved verbatim, still counted by `eshu_dp_reducer_run_duration_seconds` | reducer runtime |\n",
			wantErr: false,
		},
		{
			name:    "M4_bare_marker_without_backtick_retiring_metric",
			row:     "| bare marker stage | go/internal/reducer/engine/service.go:3 | No-Observability-Change: retired eshu_dp_retired_counter_total no longer emits | reducer runtime |\n",
			wantErr: false,
		},
		{
			name:    "M5_marker_first_with_bogus_metric_in_category_cell",
			row:     "| marker-first stage | go/internal/reducer/engine/service.go:3 | `No-Observability-Change: retired counter prose only` | reducer runtime (see eshu_dp_ghost_metric_total) |\n",
			wantErr: true,
		},
		{
			name:    "M6_marker_first_retires_unregistered_name_in_metric_cell",
			row:     "| marker-first retired | go/internal/reducer/engine/service.go:3 | `No-Observability-Change: eshu_dp_retired_counter_total was removed; eshu_dp_queue_claim_duration_seconds still covers the path` | reducer runtime |\n",
			wantErr: false,
		},
		{
			name:    "M7_marker_first_with_registered_metric_in_category_cell",
			row:     "| marker-first clean | go/internal/reducer/engine/service.go:3 | `No-Observability-Change: no new signal` | reducer runtime (see eshu_dp_reducer_run_duration_seconds) |\n",
			wantErr: false,
		},
		{
			name:    "M8_glued_row_after_marker_first_has_bogus_metric",
			row:     "| glued first | go/internal/reducer/engine/service.go:3 | `No-Observability-Change: prose only` | reducer runtime || glued second | go/internal/reducer/engine/service.go:4 | `eshu_dp_ghost_metric_total` | reducer runtime |\n",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			initTestRepoAt(t, dir)
			appendTestFile(t, filepath.Join(dir, coverageIndexTarget), tc.row)
			commitAll(t, dir, tc.name)
			_, stderr, err := runGate(dir, nil)
			if tc.wantErr && err == nil {
				t.Fatalf("expected failure, got pass")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected pass, got err=%v\nstderr:\n%s", err, stderr)
			}
		})
	}
}

func makePartsRepoAt(t *testing.T, dir string) string {
	t.Helper()
	initTestRepoAt(t, dir)
	indexPath := filepath.Join(dir, coverageIndexTarget)
	partPath := filepath.Join(dir, "docs/internal/observability/telemetry-coverage-reducer.md")
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	var tableLines, proseLines []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "|") {
			tableLines = append(tableLines, line)
		} else {
			proseLines = append(proseLines, line)
		}
	}
	writeTestFile(t, partPath, "# Telemetry Coverage Reducer Stages\n\nPart of the [Telemetry Coverage Contract](telemetry-coverage.md).\n\n"+strings.Join(tableLines, "\n")+"\n")
	writeTestFile(t, indexPath, strings.Join(proseLines, "\n")+"\n- [Reducer Stages](telemetry-coverage-reducer.md)\n")
	commitAll(t, dir, "split coverage doc into index and part")
	return partPath
}

// Cases P1-P8 (#9789 split-doc part files).
func TestPartsCases(t *testing.T) {
	t.Parallel()

	t.Run("P1_clean_linked_part", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		_ = makePartsRepoAt(t, dir)
		raw, err := os.ReadFile(filepath.Join(dir, coverageIndexTarget))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "eshu_dp_") {
			t.Fatal("fixture index must not contain metric rows")
		}
		if _, stderr, err := runGate(dir, nil); err != nil {
			t.Fatalf("expected pass, got %v\n%s", err, stderr)
		}
	})

	t.Run("P2_part_bogus_metric", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		part := makePartsRepoAt(t, dir)
		appendTestFile(t, part, "| ghost stage | go/internal/reducer/engine/service.go | `eshu_dp_ghost_part_metric_total` | reducer runtime |\n")
		commitAll(t, dir, "seed bogus metric")
		_, stderr, err := runGate(dir, nil)
		if err == nil || !strings.Contains(stderr, "eshu_dp_ghost_part_metric_total") {
			t.Fatalf("expected bogus part metric failure, err=%v stderr=%s", err, stderr)
		}
	})

	t.Run("P3_part_renamed_registered_metric_both_directions", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		_ = makePartsRepoAt(t, dir)
		instPath := filepath.Join(dir, instrumentsRelPath)
		raw, err := os.ReadFile(instPath)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, instPath, strings.Replace(string(raw), "eshu_dp_reducer_run_duration_seconds", "eshu_dp_reducer_run_seconds", 1))
		commitAll(t, dir, "rename registered metric")
		_, stderr, err := runGate(dir, nil)
		if err == nil {
			t.Fatal("expected failure")
		}
		if !strings.Contains(stderr, "doc references metric `eshu_dp_reducer_run_duration_seconds`") {
			t.Fatalf("missing stale doc metric error:\n%s", stderr)
		}
		if !strings.Contains(stderr, "registers `eshu_dp_reducer_run_seconds`") {
			t.Fatalf("missing undocumented new metric error:\n%s", stderr)
		}
	})

	t.Run("P4_part_stale_file_row", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		part := makePartsRepoAt(t, dir)
		appendTestFile(t, part, "| stale stage | go/internal/reducer/does_not_exist.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
		commitAll(t, dir, "seed stale row")
		_, stderr, err := runGate(dir, nil)
		if err == nil || !strings.Contains(stderr, "does_not_exist.go") {
			t.Fatalf("expected stale part row failure, err=%v stderr=%s", err, stderr)
		}
	})

	t.Run("P5_new_stage_covered_by_part", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		part := makePartsRepoAt(t, dir)
		writeTestFile(t, filepath.Join(dir, "go/internal/reducer/part_stage.go"), "package reducer\n")
		appendTestFile(t, part, "| part stage | go/internal/reducer/part_stage.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
		commitAll(t, dir, "add stage covered by part")
		if _, stderr, err := runGate(dir, nil); err != nil {
			t.Fatalf("expected pass, got %v\n%s", err, stderr)
		}
	})

	t.Run("P6_unlinked_part_fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		_ = makePartsRepoAt(t, dir)
		indexPath := filepath.Join(dir, coverageIndexTarget)
		raw, err := os.ReadFile(indexPath)
		if err != nil {
			t.Fatal(err)
		}
		var kept []string
		for _, line := range strings.Split(string(raw), "\n") {
			if !strings.Contains(line, "telemetry-coverage-reducer.md") {
				kept = append(kept, line)
			}
		}
		writeTestFile(t, indexPath, strings.Join(kept, "\n"))
		commitAll(t, dir, "unlink part")
		_, stderr, err := runGate(dir, nil)
		if err == nil || !strings.Contains(stderr, "telemetry-coverage-reducer.md is not linked from") {
			t.Fatalf("expected unlinked part failure, err=%v stderr=%s", err, stderr)
		}
	})

	t.Run("P7_part_histogram_buckets_pass_and_fail", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		part := makePartsRepoAt(t, dir)
		appendTestFile(t, filepath.Join(dir, instrumentsRelPath), `
	if _, err := meter.Float64Histogram(
		"eshu_dp_test_histogram_seconds",
		metric.WithExplicitBucketBoundaries(1, 10, 100),
	); err != nil {
		return nil, err
	}
`)
		appendTestFile(t, part, "| test histogram | go/internal/telemetry/instruments.go | `eshu_dp_test_histogram_seconds` | test |\n\n<!-- eshu:metric:section=histogram-buckets -->\n## Histogram Bucket Boundaries\n\n| set_name | boundary_values |\n| --- | --- |\n| test-histogram-seconds | 1, 10, 100 |\n")
		commitAll(t, dir, "add bucket section to part")
		if _, stderr, err := runGate(dir, nil); err != nil {
			t.Fatalf("expected pass, got %v\n%s", err, stderr)
		}
		appendTestFile(t, part, "| ghost-set-seconds | 2, 20, 200 |\n")
		commitAll(t, dir, "seed missing bucket set")
		_, stderr, err := runGate(dir, nil)
		if err == nil || !strings.Contains(stderr, "2,20,200") {
			t.Fatalf("expected missing bucket failure, err=%v stderr=%s", err, stderr)
		}
	})

	t.Run("P8_notes_page_ignored", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		_ = makePartsRepoAt(t, dir)
		writeTestFile(t, filepath.Join(dir, "docs/internal/observability", notesBasename), "# Notes\n\n| not | a | stage | row |\n")
		commitAll(t, dir, "add unlinked notes page")
		if _, stderr, err := runGate(dir, nil); err != nil {
			t.Fatalf("expected pass, got %v\n%s", err, stderr)
		}
	})
}

func makeEmissionRepoAt(t *testing.T, dir string) {
	t.Helper()
	initTestRepoAt(t, dir)
	appendTestFile(t, filepath.Join(dir, instrumentsRelPath), `
type Instruments struct {
	ClaimCount metric.Int64Counter
	RunCount   metric.Int64Counter
}

func RegisterSync(meter metric.Meter) (*Instruments, error) {
	inst := &Instruments{}
	var err error
	if inst.ClaimCount, err = meter.Int64Counter("eshu_dp_sync_claim_total"); err != nil {
		return nil, err
	}
	if inst.RunCount, err = meter.Int64Counter("eshu_dp_sync_run_total"); err != nil {
		return nil, err
	}
	return inst, nil
}
`)
	appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "| sync claim | go/internal/reducer/engine/service.go:1 | `eshu_dp_sync_claim_total` | reducer runtime |\n| sync run | go/internal/reducer/engine/service.go:2 | `eshu_dp_sync_run_total` | reducer runtime |\n")
	writeTestFile(t, filepath.Join(dir, "go/internal/reducer/engine/service.go"), "package reducer\n\nfunc Emit(claim, run any) (any, any) { _ = \"ClaimCount\"; _ = \"RunCount\"; return claim, run }\n")
	commitAll(t, dir, "add sync instruments with references")
}

// Cases E1-E5 (check 5 synchronous-instrument emission coverage).
func TestEmissionCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		mutate     func(t *testing.T, dir string)
		wantErr    bool
		wantStderr string
	}{
		{
			name:    "E1_clean_all_referenced",
			mutate:  func(t *testing.T, dir string) {},
			wantErr: false,
		},
		{
			name: "E2_dead_sync_instrument",
			mutate: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/engine/service.go"), "package reducer\n\nfunc Emit() { _ = \"ClaimCount\" }\n")
				commitAll(t, dir, "drop RunCount")
			},
			wantErr:    true,
			wantStderr: "instruments.go registers `RunCount` but nothing outside instruments.go references it",
		},
		{
			name: "E3_referenced_only_in_test_file",
			mutate: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/engine/service.go"), "package reducer\n\nfunc Emit() { _ = \"ClaimCount\" }\n")
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/engine/service_test.go"), "package reducer\n\nfunc TestEmit() { _ = \"RunCount\" }\n")
				commitAll(t, dir, "move RunCount to test file")
			},
			wantErr:    true,
			wantStderr: "instruments.go registers `RunCount` but nothing outside instruments.go references it",
		},
		{
			name: "E4_prefix_collision_not_whole_word",
			mutate: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/engine/service.go"), "package reducer\n\nfunc Emit() { _ = \"ClaimCount\"; _ = \"RunCountExtra\" }\n")
				commitAll(t, dir, "prefix collision")
			},
			wantErr:    true,
			wantStderr: "instruments.go registers `RunCount` but nothing outside instruments.go references it",
		},
		{
			name: "E5_zero_matches_search_failure_guard",
			mutate: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/engine/service.go"), "package reducer\n\nfunc Emit() {}\n")
				commitAll(t, dir, "remove all refs")
			},
			wantErr:    true,
			wantStderr: "the instrument reference scan matched nothing at all",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			makeEmissionRepoAt(t, dir)
			tc.mutate(t, dir)
			_, stderr, err := runGate(dir, nil)
			if tc.wantErr && err == nil {
				t.Fatalf("expected failure, got pass")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected pass, got err=%v\nstderr:\n%s", err, stderr)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("stderr missing %q:\n%s", tc.wantStderr, stderr)
			}
		})
	}
}

// Shared-shallow (#8048) and merge-ref (#10248) cases.
func TestShallowAndMergeRefCases(t *testing.T) {
	t.Parallel()

	t.Run("shallow_preserves_complete_checkout_depth", func(t *testing.T) {
		t.Parallel()
		seed := t.TempDir()
		initTestRepoAt(t, seed)
		clone := filepath.Join(t.TempDir(), "shallow-clone")
		testGit(t, "", "clone", "--quiet", "file://"+seed, clone)
		testGit(t, seed, "branch", "pr-base")
		if got := testGit(t, clone, "rev-parse", "--is-shallow-repository"); got != "false" {
			t.Fatalf("fixture clone started shallow: %s", got)
		}
		_, stderr, err := runGate(clone, map[string]string{
			"ESHU_TELEMETRY_COVERAGE_REPO_ROOT": clone,
			"GITHUB_BASE_REF":                   "pr-base",
		})
		if err != nil {
			t.Fatalf("expected pass, got %v\n%s", err, stderr)
		}
		if got := testGit(t, clone, "rev-parse", "--is-shallow-repository"); got != "false" {
			t.Fatalf("complete checkout was shallowed: %s", got)
		}
		testGit(t, clone, "rev-parse", "--verify", "--quiet", "origin/pr-base")
	})

	buildMergeRefSource := func(t *testing.T) string {
		t.Helper()
		src := t.TempDir()
		initTestRepoAt(t, src)
		writeTestFile(t, filepath.Join(src, "go/internal/reducer/old_stage.go"), "package reducer\n")
		commitAll(t, src, "baseline stage file")
		return src
	}

	buildMergeRefClone := func(t *testing.T, name, src string, prFn, mainFn func(string)) string {
		t.Helper()
		testGit(t, src, "branch", "-M", "main")
		base := testGit(t, src, "rev-parse", "HEAD")

		testGit(t, src, "checkout", "-q", "-b", "pr-"+name)
		prFn(src)
		commitAll(t, src, "pr head "+name)

		testGit(t, src, "checkout", "-q", "main")
		if mainFn != nil {
			mainFn(src)
			commitAll(t, src, "main moves "+name)
		}

		testGit(t, src, "checkout", "-q", "-b", "mergeref-"+name, base)
		testGit(t, src, "merge", "-q", "--no-ff", "-m", "merge ref "+name, "pr-"+name)
		testGit(t, src, "checkout", "-q", "main")

		clone := filepath.Join(t.TempDir(), "clone-"+name)
		testGit(t, "", "clone", "-q", "--depth=2", "--branch", "mergeref-"+name, "file://"+src, clone)
		return clone
	}

	buildLinearClone := func(t *testing.T, name, src string, fn1, fn2 func(string)) string {
		t.Helper()
		testGit(t, src, "branch", "-M", "main")
		testGit(t, src, "checkout", "-q", "-b", "linear-"+name, "main")
		fn1(src)
		commitAll(t, src, "linear one")
		fn2(src)
		commitAll(t, src, "linear two")
		testGit(t, src, "checkout", "-q", "main")

		clone := filepath.Join(t.TempDir(), "clone-"+name)
		testGit(t, "", "clone", "-q", "--depth=2", "--branch", "linear-"+name, "file://"+src, clone)
		return clone
	}

	prTouchDoc := func(src string) { writeTestFile(t, filepath.Join(src, "docs/pr-note.md"), "# note\n") }
	prAddStage := func(src string) {
		writeTestFile(t, filepath.Join(src, "go/internal/reducer/new_stage.go"), "package reducer\n")
	}
	mainRetireOld := func(src string) { _ = os.Remove(filepath.Join(src, "go/internal/reducer/old_stage.go")) }

	t.Run("merge_ref_moved_base_and_overrides", func(t *testing.T) {
		t.Parallel()
		moved := buildMergeRefClone(t, "moved", buildMergeRefSource(t), prTouchDoc, mainRetireOld)
		if _, stderr, err := runGate(moved, map[string]string{
			"ESHU_TELEMETRY_COVERAGE_REPO_ROOT": moved,
			"GITHUB_EVENT_NAME":                 "pull_request",
			"GITHUB_BASE_REF":                   "main",
		}); err != nil {
			t.Fatalf("retired main stage should not blame PR: %v\n%s", err, stderr)
		}

		testGit(t, moved, "fetch", "-q", "--depth=1", "origin", "main:refs/remotes/origin/main")
		_, stderr, err := runGate(moved, map[string]string{
			"ESHU_TELEMETRY_COVERAGE_REPO_ROOT": moved,
			"GITHUB_EVENT_NAME":                 "pull_request",
			"GITHUB_BASE_REF":                   "main",
			"ESHU_TELEMETRY_COVERAGE_BASE":      "origin/main",
		})
		if err == nil || !strings.Contains(stderr, "new stage file go/internal/reducer/old_stage.go is not covered") {
			t.Fatalf("explicit base override should restore moved-tip read, err=%v stderr=%s", err, stderr)
		}

		_, stderr, err = runGate(moved, map[string]string{
			"ESHU_TELEMETRY_COVERAGE_REPO_ROOT": moved,
			"GITHUB_EVENT_NAME":                 "push",
			"GITHUB_BASE_REF":                   "main",
		})
		if err == nil || !strings.Contains(stderr, "new stage file go/internal/reducer/old_stage.go is not covered") {
			t.Fatalf("push event should keep origin tip base, err=%v stderr=%s", err, stderr)
		}
	})

	t.Run("merge_ref_control_unmoved_main", func(t *testing.T) {
		t.Parallel()
		ctrl := buildMergeRefClone(t, "ctrl", buildMergeRefSource(t), prTouchDoc, nil)
		if _, stderr, err := runGate(ctrl, map[string]string{
			"ESHU_TELEMETRY_COVERAGE_REPO_ROOT": ctrl,
			"GITHUB_EVENT_NAME":                 "pull_request",
			"GITHUB_BASE_REF":                   "main",
		}); err != nil {
			t.Fatalf("control should stay green: %v\n%s", err, stderr)
		}
	})

	t.Run("merge_ref_pr_violation_without_blaming_retired_stage", func(t *testing.T) {
		t.Parallel()
		viol := buildMergeRefClone(t, "viol", buildMergeRefSource(t), prAddStage, mainRetireOld)
		_, stderr, err := runGate(viol, map[string]string{
			"ESHU_TELEMETRY_COVERAGE_REPO_ROOT": viol,
			"GITHUB_EVENT_NAME":                 "pull_request",
			"GITHUB_BASE_REF":                   "main",
		})
		if err == nil || !strings.Contains(stderr, "new stage file go/internal/reducer/new_stage.go is not covered") {
			t.Fatalf("PR violation should fail, err=%v stderr=%s", err, stderr)
		}
		if strings.Contains(stderr, "old_stage.go") {
			t.Fatalf("retired stage must not be blamed on PR:\n%s", stderr)
		}
	})

	t.Run("merge_ref_single_parent_does_not_trust_parent", func(t *testing.T) {
		t.Parallel()
		single := buildLinearClone(t, "single", buildMergeRefSource(t), prAddStage, prTouchDoc)
		_, stderr, err := runGate(single, map[string]string{
			"ESHU_TELEMETRY_COVERAGE_REPO_ROOT": single,
			"GITHUB_EVENT_NAME":                 "pull_request",
			"GITHUB_BASE_REF":                   "main",
		})
		if err == nil || !strings.Contains(stderr, "new stage file go/internal/reducer/new_stage.go is not covered") {
			t.Fatalf("single-parent HEAD should catch commit-1 stage, err=%v stderr=%s", err, stderr)
		}
	})
}

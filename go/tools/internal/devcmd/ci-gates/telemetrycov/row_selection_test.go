// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetrycov

import (
	"path/filepath"
	"strings"
	"testing"
)

// Cases 19-38 (#5855 malformed/stale row-selection regressions).
func TestRowSelectionCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		appendDoc        string
		wantErr          bool
		wantStderr       string
		wantAbsentStderr []string
	}{
		{
			name: "case19_stale_row_after_histogram_section",
			appendDoc: `
<!-- eshu:metric:section=histogram-buckets -->
## Histogram Bucket Boundaries

| set_name | boundary_values |
| --- | --- |

| ghost row after histogram section | go/internal/reducer/deleted_after_histogram.go:1 | ` + "`eshu_dp_queue_claim_duration_seconds`" + ` | reducer runtime |
`,
			wantErr:    true,
			wantStderr: "deleted_after_histogram.go, which does not exist",
		},
		{
			name:       "case20_malformed_row_missing_trailing_cols",
			appendDoc:  "\n| malformed missing cols | go/internal/reducer/does_not_exist_malformed.go |\n",
			wantErr:    true,
			wantStderr: "expected 4 columns",
		},
		{
			name:       "case21_blank_path_cell",
			appendDoc:  "\n| blank path stage |  | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n",
			wantErr:    true,
			wantStderr: "file/glob column is blank",
		},
		{
			name:       "case22_comma_only_path_cell",
			appendDoc:  "\n| comma only path stage | , , | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n",
			wantErr:    true,
			wantStderr: "file/glob column is blank",
		},
		{
			name:       "case23_existing_row_blank_metric_column",
			appendDoc:  "\n| blank metric stage | go/internal/reducer/engine/service.go:1 |  | reducer runtime |\n",
			wantErr:    true,
			wantStderr: "metric column is blank",
		},
		{
			name:             "case24_and_26_blank_stage_and_nonexistent_path_ignores_headers",
			appendDoc:        "\n|  | go/internal/reducer/does_not_exist.go:1 | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n",
			wantErr:          true,
			wantStderr:       "stage name (column 1) is blank",
			wantAbsentStderr: []string{`doc row "stage"`, `doc row "---"`},
		},
		{
			name:       "case25_blank_stage_with_valid_path_and_metric",
			appendDoc:  "\n|  | go/internal/reducer/engine/service.go:1 | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n",
			wantErr:    true,
			wantStderr: "stage name (column 1) is blank",
		},
		{
			name:       "case27_bare_single_pipe",
			appendDoc:  "\n|\n",
			wantErr:    true,
			wantStderr: "expected 4 columns",
		},
		{
			name:       "case28_all_pipes",
			appendDoc:  "\n|||\n",
			wantErr:    true,
			wantStderr: "expected 4 columns",
		},
		{
			name:       "case29_whitespace_only_between_pipes",
			appendDoc:  "\n|   |   |\n",
			wantErr:    true,
			wantStderr: "expected 4 columns",
		},
		{
			name:      "case30_prose_with_bare_pipes",
			appendDoc: "\n| reconciliation stage | go/internal/reducer/engine/service.go:1 | `No-Observability-Change: status is one of not_requested|applied|suppressed_input_invalid, covered by eshu_dp_reducer_run_duration_seconds` | reducer runtime |\n",
			wantErr:   false,
		},
		{
			name:       "case31_existing_row_metric_placeholder_todo",
			appendDoc:  "\n| todo metric stage | go/internal/reducer/engine/service.go:1 | TODO | reducer runtime |\n",
			wantErr:    true,
			wantStderr: "metric column is blank",
		},
		{
			name:       "case32_existing_row_metric_garbage_prose",
			appendDoc:  "\n| garbage metric stage | go/internal/reducer/engine/service.go:1 | garbage-not-a-real-metric | reducer runtime |\n",
			wantErr:    true,
			wantStderr: "metric column is blank",
		},
		{
			name:      "case33_existing_row_real_metric_name",
			appendDoc: "\n| valid metric stage | go/internal/reducer/engine/service.go:1 | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n",
			wantErr:   false,
		},
		{
			name:      "case34_existing_row_valid_marker",
			appendDoc: "\n| marked stage | go/internal/reducer/engine/service.go:1 | `No-Observability-Change: covered by eshu_dp_reducer_run_duration_seconds` | reducer runtime |\n",
			wantErr:   false,
		},
		{
			name:      "case35_existing_row_no_metric_log_key_convention",
			appendDoc: "\n| log key stage | go/internal/reducer/engine/service.go:1 | (no metric; structured log fields) | reducer runtime |\n",
			wantErr:   false,
		},
		{
			name:      "case36_existing_row_inline_metric_names",
			appendDoc: "\n| inline metric names stage | go/internal/reducer/engine/service.go:1 | `No-New-Metric: covered by eshu_dp_queue_claim_duration_seconds and eshu_dp_reducer_run_duration_seconds; this stage emits no metric of its own` | reducer runtime |\n",
			wantErr:   false,
		},
		{
			name:       "case37_blank_category_column",
			appendDoc:  "\n| blank category stage | go/internal/reducer/engine/service.go:1 | `eshu_dp_queue_claim_duration_seconds` |  |\n",
			wantErr:    true,
			wantStderr: "category column (last column) is blank",
		},
		{
			name:       "case38_blank_category_behind_embedded_pipe",
			appendDoc:  "\n| blank category behind embedded pipe stage | go/internal/reducer/engine/service.go:1 | `No-Observability-Change: a|b` |  |\n",
			wantErr:    true,
			wantStderr: "category column (last column) is blank",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := initTestRepo(t)
			appendTestFile(t, filepath.Join(dir, coverageIndexTarget), tc.appendDoc)
			commitAll(t, dir, tc.name)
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
			for _, absent := range tc.wantAbsentStderr {
				if strings.Contains(stderr, absent) {
					t.Fatalf("stderr unexpectedly contained %q:\n%s", absent, stderr)
				}
			}
		})
	}
}

// Cases 39-45 (#6681 multi-file doc-row coverage and glob boundary semantics).
func TestMultiFileAndGlobCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		setup      func(t *testing.T, dir string)
		wantErr    bool
		wantStderr string
	}{
		{
			name: "case39_multifile_third_of_four",
			setup: func(t *testing.T, dir string) {
				for _, f := range []string{"multifile_a.go", "multifile_b.go", "multifile_d.go"} {
					writeTestFile(t, filepath.Join(dir, "go/internal/reducer/multifile", f), "package multifile\n")
				}
				commitAll(t, dir, "seed siblings")
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/multifile/multifile_c.go"), "package multifile\n")
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| multifile stage | go/internal/reducer/multifile/multifile_a.go, go/internal/reducer/multifile/multifile_b.go, go/internal/reducer/multifile/multifile_c.go, go/internal/reducer/multifile/multifile_d.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
				commitAll(t, dir, "add third of four")
			},
			wantErr: false,
		},
		{
			name: "case40_multifile_first_of_two",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/multifile2/sibling.go"), "package multifile2\n")
				commitAll(t, dir, "seed sibling")
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/multifile2/leader.go"), "package multifile2\n")
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| multifile2 stage | go/internal/reducer/multifile2/leader.go, go/internal/reducer/multifile2/sibling.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
				commitAll(t, dir, "add first of two")
			},
			wantErr: false,
		},
		{
			name: "case41_multifile_bare_filename_inherits_dir",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/multifile3/workflow_seed.go"), "package multifile3\n")
				commitAll(t, dir, "seed workflow")
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/multifile3/packet_new.go"), "package multifile3\n")
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| multifile3 stage | go/internal/reducer/multifile3/workflow_seed.go, packet_new.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
				commitAll(t, dir, "add inherited bare filename")
			},
			wantErr: false,
		},
		{
			name: "case42_substring_prefix_collision_not_covered",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/multifile4/sync.gox"), "package multifile4\n")
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| unrelated gox stage | go/internal/reducer/multifile4/sync.gox | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
				commitAll(t, dir, "seed sync.gox")
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/multifile4/sync.go"), "package multifile4\n")
				commitAll(t, dir, "add uncovered sync.go")
			},
			wantErr:    true,
			wantStderr: "new stage file go/internal/reducer/multifile4/sync.go is not covered by any row",
		},
		{
			name: "case43_glob_row_covers_new_file_same_dir",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/globstage5/seed.go"), "package globstage5\n")
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| globstage5 stage | go/internal/reducer/globstage5/*.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
				commitAll(t, dir, "seed globstage5")
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/globstage5/new_addition.go"), "package globstage5\n")
				commitAll(t, dir, "add matching file")
			},
			wantErr: false,
		},
		{
			name: "case44_glob_row_does_not_cross_directory_boundary",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/globstage6/seed.go"), "package globstage6\n")
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| globstage6 stage | go/internal/reducer/globstage6/*.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
				commitAll(t, dir, "seed globstage6")
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/globstage6/subdir/nested.go"), "package subdir\n")
				commitAll(t, dir, "add nested file below glob")
			},
			wantErr:    true,
			wantStderr: "new stage file go/internal/reducer/globstage6/subdir/nested.go is not covered by any row",
		},
		{
			name: "case45_multifile_missing_middle_path_fails",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/multifile7/a.go"), "package multifile7\n")
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/multifile7/c.go"), "package multifile7\n")
				commitAll(t, dir, "seed a and c")
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| multifile7 stage | go/internal/reducer/multifile7/a.go, go/internal/reducer/multifile7/missing_b.go, go/internal/reducer/multifile7/c.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
				commitAll(t, dir, "add row with missing middle path")
			},
			wantErr:    true,
			wantStderr: "names go/internal/reducer/multifile7/missing_b.go, which does not exist",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := initTestRepo(t)
			tc.setup(t, dir)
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

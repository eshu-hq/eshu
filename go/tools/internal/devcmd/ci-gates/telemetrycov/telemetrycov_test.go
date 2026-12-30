// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetrycov

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fixtureDoc = `# Telemetry Coverage Contract

This page enumerates every observable stage in the Eshu data plane and the
metric, span, or log key it must emit. The CI coverage script (X2) diffs
against it.

## Reducer Stages

| stage | file:line | required metric name(s) | category |
| --- | --- | --- | --- |
| queue claim | go/internal/reducer/engine/service.go:1 | ` + "`eshu_dp_queue_claim_duration_seconds`" + ` | reducer runtime |
| reducer run | go/internal/reducer/engine/service.go:2 | ` + "`eshu_dp_reducer_run_duration_seconds`" + ` | reducer runtime |
`

const fixtureDocNoChange = `# Telemetry Coverage Contract

This page enumerates every observable stage in the Eshu data plane and the
metric, span, or log key it must emit. The CI coverage script (X2) diffs
against it.

## Reducer Stages

| stage | file:line | required metric name(s) | category |
| --- | --- | --- | --- |
| queue claim | go/internal/reducer/engine/service.go:1 | ` + "`eshu_dp_queue_claim_duration_seconds`" + ` | reducer runtime |
| reducer run | go/internal/reducer/engine/service.go:2 | ` + "`eshu_dp_reducer_run_duration_seconds`" + ` | reducer runtime |
| content re-read | go/internal/telemetry/instruments.go:1 | ` + "`No-Observability-Change: eshu_dp_content_rereads_total and eshu_dp_content_reread_skips_total counters are registered but no longer emit; facts emitted/fact batches committed cover the path`" + ` | reducer fact commit |
`

const fixtureInstruments = `// Package telemetry holds the metric instruments for the test repo.
package telemetry

import "go.opentelemetry.io/otel/metric"

type Inits struct{}

// InitInstruments registers all metrics referenced by the X1 doc.
func InitInstruments(meter metric.Meter) (*Inits, error) {
	if _, err := meter.Int64Histogram(
		"eshu_dp_queue_claim_duration_seconds",
		metric.WithDescription("queue claim duration"),
	); err != nil {
		return nil, err
	}
	if _, err := meter.Float64Histogram(
		"eshu_dp_reducer_run_duration_seconds",
		metric.WithDescription("reducer run duration"),
	); err != nil {
		return nil, err
	}
	return &Inits{}, nil
}
`

func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.email=test@example.invalid", "-c", "user.name=Eshu Test", "-c", "protocol.file.allow=always", "-c", "init.defaultBranch=main"}, args...)
	cmd := exec.Command("git", full...)
	if dir != "" {
		cmd.Dir = dir
	}
	env := filterEnv(os.Environ(), "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY")
	env = append(env, "GIT_TRACE2_EVENT=0", "GIT_TRACE2_PERF=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func appendTestFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open append %s: %v", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		t.Fatalf("append %s: %v", path, err)
	}
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	testGit(t, dir, "add", "-A")
	testGit(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

func initTestRepoAt(t *testing.T, dir string) {
	t.Helper()
	testGit(t, dir, "init", "-q")
	writeTestFile(t, filepath.Join(dir, coverageIndexTarget), fixtureDoc)
	writeTestFile(t, filepath.Join(dir, instrumentsRelPath), fixtureInstruments)
	writeTestFile(t, filepath.Join(dir, "go/internal/reducer/engine/service.go"), "package reducer\n")
	commitAll(t, dir, "initial")
}

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	initTestRepoAt(t, dir)
	return dir
}

func runGate(dir string, envMap map[string]string, args ...string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	getenv := func(k string) string {
		if envMap != nil {
			if v, ok := envMap[k]; ok {
				return v
			}
		}
		return ""
	}
	if envMap == nil {
		envMap = map[string]string{
			"ESHU_TELEMETRY_COVERAGE_REPO_ROOT": dir,
			"ESHU_TELEMETRY_COVERAGE_BASE":      "HEAD~1",
		}
		getenv = func(k string) string { return envMap[k] }
	}
	err := runWithEnv(args, getenv, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func TestCoreCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		setup      func(t *testing.T, dir string)
		wantErr    bool
		wantStderr string
	}{
		{
			name:    "case01_clean_agreement",
			setup:   func(t *testing.T, dir string) {},
			wantErr: false,
		},
		{
			name: "case02_doc_references_unregistered_metric",
			setup: func(t *testing.T, dir string) {
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| ghost stage | go/internal/reducer/engine/service.go:3 | `eshu_dp_ghost_metric_total` | reducer runtime |\n")
				commitAll(t, dir, "add ghost stage")
			},
			wantErr:    true,
			wantStderr: "doc references metric `eshu_dp_ghost_metric_total`",
		},
		{
			name: "case03_instruments_registers_undocumented_metric",
			setup: func(t *testing.T, dir string) {
				appendTestFile(t, filepath.Join(dir, instrumentsRelPath), `
	if _, err := meter.Int64Counter(
		"eshu_dp_undocumented_metric_total",
		metric.WithDescription("registered but not in the X1 doc"),
	); err != nil {
		return nil, err
	}
`)
				commitAll(t, dir, "register undocumented metric")
			},
			wantErr:    true,
			wantStderr: "registers `eshu_dp_undocumented_metric_total`",
		},
		{
			name: "case04_new_stage_file_uncovered",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/newstage/materialization.go"), "package newstage\n")
				commitAll(t, dir, "add new reducer stage")
			},
			wantErr:    true,
			wantStderr: "new stage file go/internal/reducer/newstage/materialization.go is not covered",
		},
		{
			name: "case04b_ignores_non_go_files_under_stage_owners",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/evidence-example.md"), "# evidence\n")
				writeTestFile(t, filepath.Join(dir, "go/internal/collector/README.md"), "# collector\n")
				commitAll(t, dir, "add non-go docs")
			},
			wantErr: false,
		},
		{
			name: "case04c_gitrepo_stage_uncovered",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/collector/gitrepo/git_new_stage.go"), "package gitrepo\n")
				commitAll(t, dir, "add gitrepo stage")
			},
			wantErr:    true,
			wantStderr: "new stage file go/internal/collector/gitrepo/git_new_stage.go is not covered",
		},
		{
			name: "case04c_gitrepo_leaf_stage_uncovered",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/collector/gitrepo/gitdocs/emitter.go"), "package gitdocs\n")
				commitAll(t, dir, "add gitrepo leaf stage")
			},
			wantErr:    true,
			wantStderr: "new stage file go/internal/collector/gitrepo/gitdocs/emitter.go is not covered",
		},
		{
			name: "case05_accepts_no_observability_change_marker",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, coverageIndexTarget), fixtureDocNoChange)
				commitAll(t, dir, "add No-Observability-Change marker")
			},
			wantErr: false,
		},
		{
			name: "case06_missing_doc_fails",
			setup: func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, coverageIndexTarget)); err != nil {
					t.Fatal(err)
				}
				commitAll(t, dir, "delete doc")
			},
			wantErr:    true,
			wantStderr: "is missing",
		},
		{
			name: "case07_new_stage_row_todo_metric_fails",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/reducer/blankstage/materialization.go"), "package blankstage\n")
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| blank stage | go/internal/reducer/blankstage/materialization.go:1 | TODO | reducer runtime |\n")
				commitAll(t, dir, "add stage with TODO metric")
			},
			wantErr:    true,
			wantStderr: "has no eshu_dp_* metric or No-Observability-Change: marker",
		},
		{
			name: "case08_content_shape_new_stage_uncovered",
			setup: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "go/internal/content/shape/newshape/materialize.go"), "package newshape\n")
				commitAll(t, dir, "add content shape stage")
			},
			wantErr:    true,
			wantStderr: "new stage file go/internal/content/shape/newshape/materialize.go is not covered",
		},
		{
			name: "case11_buckets_clean",
			setup: func(t *testing.T, dir string) {
				appendTestFile(t, filepath.Join(dir, instrumentsRelPath), `
	if _, err := meter.Float64Histogram(
		"eshu_dp_test_histogram_seconds",
		metric.WithDescription("test histogram"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(1, 10, 100),
	); err != nil {
		return nil, err
	}
`)
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), `
| test histogram | go/internal/telemetry/instruments.go:99 | `+"`eshu_dp_test_histogram_seconds`"+` | test |

<!-- eshu:metric:section=histogram-buckets -->
## Histogram Bucket Boundaries

| set_name | boundary_values |
| --- | --- |
| test-histogram-seconds | 1, 10, 100 |
`)
				commitAll(t, dir, "add matching buckets")
			},
			wantErr: false,
		},
		{
			name: "case12_buckets_undocumented_in_doc",
			setup: func(t *testing.T, dir string) {
				appendTestFile(t, filepath.Join(dir, instrumentsRelPath), `
	if _, err := meter.Float64Histogram(
		"eshu_dp_undocumented_histogram_seconds",
		metric.WithExplicitBucketBoundaries(5, 50, 500),
	); err != nil {
		return nil, err
	}
`)
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), `
<!-- eshu:metric:section=histogram-buckets -->
| set_name | boundary_values |
| --- | --- |
| known-set-seconds | 1, 10, 100 |
`)
				commitAll(t, dir, "add undocumented bucket set")
			},
			wantErr:    true,
			wantStderr: "bucket set [5,50,500] is in",
		},
		{
			name: "case13_buckets_missing_from_code",
			setup: func(t *testing.T, dir string) {
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), `
<!-- eshu:metric:section=histogram-buckets -->
| set_name | boundary_values |
| --- | --- |
| ghost-histogram-seconds | 7, 77, 777 |
`)
				commitAll(t, dir, "add ghost bucket set")
			},
			wantErr:    true,
			wantStderr: "bucket set [7,77,777] is documented in",
		},
		{
			name: "case14_buckets_multiline_in_code",
			setup: func(t *testing.T, dir string) {
				appendTestFile(t, filepath.Join(dir, instrumentsRelPath), `
	if _, err := meter.Float64Histogram(
		"eshu_dp_multiline_histogram_seconds",
		metric.WithExplicitBucketBoundaries(
			0.005,
			0.01,
			0.025,
			0.05,
			0.1,
			0.25,
			0.5,
			1,
			2.5,
			5,
			10,
		),
	); err != nil {
		return nil, err
	}
`)
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), `
| multi-line histogram | go/internal/telemetry/instruments.go:99 | `+"`eshu_dp_multiline_histogram_seconds`"+` | test |

<!-- eshu:metric:section=histogram-buckets -->
| set_name | boundary_values |
| --- | --- |
| multiline-seconds | 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10 |
`)
				commitAll(t, dir, "add multiline bucket literal")
			},
			wantErr: false,
		},
		{
			name: "case15_stale_target_file_does_not_exist",
			setup: func(t *testing.T, dir string) {
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| ghost row | go/internal/reducer/deleted_stage.go:9 | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
				commitAll(t, dir, "add stale target row")
			},
			wantErr:    true,
			wantStderr: "names go/internal/reducer/deleted_stage.go, which does not exist",
		},
		{
			name: "case16_deleted_instrumented_file_leaves_stale_rows",
			setup: func(t *testing.T, dir string) {
				testGit(t, dir, "rm", "-q", "go/internal/reducer/engine/service.go")
				commitAll(t, dir, "delete instrumented file")
			},
			wantErr:    true,
			wantStderr: "names go/internal/reducer/engine/service.go, which does not exist",
		},
		{
			name: "case17_glob_target_matches_existing_file",
			setup: func(t *testing.T, dir string) {
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| glob stage | go/internal/reducer/engine/*.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
				commitAll(t, dir, "add matching glob row")
			},
			wantErr: false,
		},
		{
			name: "case18_glob_target_matches_nothing",
			setup: func(t *testing.T, dir string) {
				appendTestFile(t, filepath.Join(dir, coverageIndexTarget), "\n| ghost glob stage | go/internal/reducer/ghoststage/*.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |\n")
				commitAll(t, dir, "add empty glob row")
			},
			wantErr:    true,
			wantStderr: "names go/internal/reducer/ghoststage/*.go, which does not exist",
		},
		{
			name: "caseR1_rename_with_lockstep_doc_repoint_passes",
			setup: func(t *testing.T, dir string) {
				testGit(t, dir, "mv", "go/internal/reducer/engine/service.go", "go/internal/reducer/service_renamed.go")
				raw, err := os.ReadFile(filepath.Join(dir, coverageIndexTarget))
				if err != nil {
					t.Fatal(err)
				}
				updated := strings.ReplaceAll(string(raw), "go/internal/reducer/engine/service.go", "go/internal/reducer/service_renamed.go")
				writeTestFile(t, filepath.Join(dir, coverageIndexTarget), updated)
				commitAll(t, dir, "rename with repoint")
			},
			wantErr: false,
		},
		{
			name: "caseR2_rename_without_doc_repoint_fails",
			setup: func(t *testing.T, dir string) {
				testGit(t, dir, "mv", "go/internal/reducer/engine/service.go", "go/internal/reducer/service_renamed.go")
				commitAll(t, dir, "rename without repoint")
			},
			wantErr:    true,
			wantStderr: "names go/internal/reducer/engine/service.go, which does not exist",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := initTestRepo(t)
			tc.setup(t, dir)
			stdout, stderr, err := runGate(dir, nil)
			if tc.wantErr && err == nil {
				t.Fatalf("expected failure, got pass\nstdout: %s\nstderr: %s", stdout, stderr)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected pass, got err=%v\nstdout: %s\nstderr: %s", err, stdout, stderr)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("stderr missing %q\nfull stderr:\n%s", tc.wantStderr, stderr)
			}
		})
	}
}

// Case 9: resolves repo_root under GIT_DIR via implicit cwd walk and explicit --repo-root.
func TestCase09RepoRootUnderGITDIR(t *testing.T) {
	dir := initTestRepo(t)
	writeTestFile(t, filepath.Join(dir, "docs/note.md"), "# note\n")
	commitAll(t, dir, "benign second commit")

	decoy := initTestRepo(t)
	writeTestFile(t, filepath.Join(decoy, "go/internal/reducer/decoy_uncovered.go"), "package reducer\n")
	commitAll(t, decoy, "decoy uncovered stage")

	t.Run("implicit_cwd_walk_without_repo_root_flag", func(t *testing.T) {
		t.Chdir(filepath.Join(dir, "go"))
		t.Setenv("GIT_DIR", filepath.Join(decoy, ".git"))
		t.Setenv("ESHU_TELEMETRY_COVERAGE_REPO_ROOT", "")
		t.Setenv("GITHUB_BASE_REF", "")
		t.Setenv("ESHU_TELEMETRY_COVERAGE_BASE", "HEAD~1")

		var stdout, stderr bytes.Buffer
		if err := Run(nil, &stdout, &stderr); err != nil {
			t.Fatalf("Run(nil) under GIT_DIR failed: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
		}
	})

	t.Run("explicit_repo_root_flag_under_GIT_DIR", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("GIT_DIR", filepath.Join(decoy, ".git"))
		t.Setenv("ESHU_TELEMETRY_COVERAGE_REPO_ROOT", "")
		t.Setenv("GITHUB_BASE_REF", "")
		t.Setenv("ESHU_TELEMETRY_COVERAGE_BASE", "HEAD~1")

		var stdout, stderr bytes.Buffer
		if err := Run([]string{"--repo-root", dir}, &stdout, &stderr); err != nil {
			t.Fatalf("Run(--repo-root) under GIT_DIR failed: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
		}
	})
}

// Case 10: merge-base fallback flags a stage added before HEAD~1.
func TestCase10MergeBaseFallback(t *testing.T) {
	t.Parallel()
	dir := initTestRepo(t)
	head := testGit(t, dir, "rev-parse", "HEAD")
	testGit(t, dir, "update-ref", "refs/remotes/origin/main", head)
	writeTestFile(t, filepath.Join(dir, "go/internal/reducer/branchstage/materialization.go"), "package branchstage\n")
	commitAll(t, dir, "B: uncovered stage")
	writeTestFile(t, filepath.Join(dir, "go/internal/reducer/engine/service.go"), "package reducer\n// trailing\n")
	commitAll(t, dir, "C: unrelated change")

	_, stderr, err := runGate(dir, map[string]string{
		"ESHU_TELEMETRY_COVERAGE_REPO_ROOT": dir,
	})
	if err == nil {
		t.Fatalf("expected merge-base fallback to catch uncovered stage from commit B")
	}
	if !strings.Contains(stderr, "go/internal/reducer/branchstage/materialization.go") {
		t.Fatalf("stderr did not name commit B's stage:\n%s", stderr)
	}
}

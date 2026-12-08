#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
verifier="${repo_root}/scripts/verify-telemetry-coverage.sh"

tmp_root="$(mktemp -d)"
# #8673: keep fixture repos out of the host git-ai daemon's Trace2 tracking.
# The daemon keys on its Trace2 socket env; any git process that emits to it
# teaches the daemon the fixture path (fixtures and their gate runs inherit
# this env). GIT_TRACE2_EVENT=0 disables the event stream (same convention as
# test-verify-moved-file-refs.sh); PERF likewise. Teardown retries stay as
# belt-and-braces.
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -rf "${tmp_root}"' EXIT

# Verifier output for the current case, per suite run. These were a fixed
# /tmp path shared by every checkout running this suite, so a concurrent run
# could overwrite one case's stderr before its assertion read it (#6681).
verifier_out="${tmp_root}/verifier.out"
verifier_err="${tmp_root}/verifier.err"

PASS=0
FAIL=0
TOTAL=0

record_pass() {
  PASS=$((PASS + 1))
  TOTAL=$((TOTAL + 1))
  printf 'ok - %s\n' "$1"
}

record_fail() {
  FAIL=$((FAIL + 1))
  TOTAL=$((TOTAL + 1))
  echo "not ok - $1" >&2
  if [ -f "${verifier_out}" ]; then
    echo '--- stdout ---' >&2
    sed -n '1,160p' "${verifier_out}" >&2
  fi
  if [ -f "${verifier_err}" ]; then
    echo '--- stderr ---' >&2
    sed -n '1,160p' "${verifier_err}" >&2
  fi
}

# init_repo <name> creates a fresh tmp git repo with a minimal but valid
# telemetry-coverage.md table and matching instruments.go, then commits.
# Writes the repo path to stdout.
init_repo() {
  local name="$1"
  local dir="${tmp_root}/${name}"
  mkdir -p "${dir}"
  git -C "${dir}" init -q
  git -C "${dir}" config user.email "test@example.invalid"
  git -C "${dir}" config user.name "Eshu Telemetry Coverage Test"
  mkdir -p "${dir}/docs/internal/observability" "${dir}/go/internal/telemetry" "${dir}/go/internal/reducer"
  # Delivered from a sibling fixture file, not a heredoc: Homebrew bash >= 5.1
  # writes an entire heredoc body to a pipe before forking the reader, and
  # macOS's 512-byte pipe buffer deadlocks on this ~516B body (#5074). The
  # body is fully static (was a quoted <<'MD', no shell expansion), so
  # the file is byte-identical to the original heredoc body.
  cat "${repo_root}/scripts/lib/test-verify-telemetry-coverage-telemetry-coverage.md" >"${dir}/docs/internal/observability/telemetry-coverage.md"
  # Delivered from a sibling fixture file, not a heredoc: Homebrew bash >= 5.1
  # writes an entire heredoc body to a pipe before forking the reader, and
  # macOS's 512-byte pipe buffer deadlocks on this ~635B body (#5074). The
  # body is fully static (was a quoted <<'GO', no shell expansion), so
  # the file is byte-identical to the original heredoc body. Named .go.tmpl (not
  # .go) so this fixture data is never mistaken for a real repo source file.
  cat "${repo_root}/scripts/lib/test-verify-telemetry-coverage-instruments.go.tmpl" >"${dir}/go/internal/telemetry/instruments.go"
  printf 'package reducer\n' >"${dir}/go/internal/reducer/service.go"
  git -C "${dir}" add .
  git -C "${dir}" commit -q -m initial
  printf '%s\n' "${dir}"
}

run_verifier() {
  local dir="$1"
  ESHU_TELEMETRY_COVERAGE_REPO_ROOT="${dir}" \
    ESHU_TELEMETRY_COVERAGE_BASE=HEAD~1 \
    "${verifier}" >"${verifier_out}" 2>"${verifier_err}"
}

expect_pass() {
  local label="$1"
  local dir="$2"
  if run_verifier "${dir}"; then
    record_pass "${label}"
  else
    record_fail "${label}"
  fi
}

expect_fail() {
  local label="$1"
  local dir="$2"
  if run_verifier "${dir}"; then
    record_fail "${label}"
  else
    record_pass "${label}"
  fi
}

# Case 1: a clean repo where the doc and instruments.go agree and there are
# no new files should pass.
case_pass="$(init_repo case-pass)"
expect_pass "passes when doc and instruments.go agree" "${case_pass}"

# Case 2: doc mentions a metric that is NOT registered in instruments.go.
# The verifier must fail with a per-stage report.
case_missing_metric="$(init_repo case-missing-metric)"
cat >>"${case_missing_metric}/docs/internal/observability/telemetry-coverage.md" <<'MD'

| ghost stage | go/internal/reducer/service.go:3 | `eshu_dp_ghost_metric_total` | reducer runtime |
MD
git -C "${case_missing_metric}" add .
git -C "${case_missing_metric}" commit -q -m "add ghost stage to doc"
expect_fail "fails when doc references unregistered metric" "${case_missing_metric}"

# Case 3: instruments.go registers a metric that is NOT in the doc.
# This is the #3633 defined-but-never-registered drift class.
case_drift_metric="$(init_repo case-drift-metric)"
cat >>"${case_drift_metric}/go/internal/telemetry/instruments.go" <<'GO'
	if _, err := meter.Int64Counter(
		"eshu_dp_undocumented_metric_total",
		metric.WithDescription("registered but not in the X1 doc"),
	); err != nil {
		return nil, err
	}
GO
git -C "${case_drift_metric}" add .
git -C "${case_drift_metric}" commit -q -m "register undocumented metric"
expect_fail "fails when instruments.go registers a metric missing from the doc" "${case_drift_metric}"

# Case 4: a new file appears under go/internal/ that the X1 doc does not
# reference. The verifier must flag the untracked stage.
case_new_file="$(init_repo case-new-file)"
mkdir -p "${case_new_file}/go/internal/reducer/newstage"
printf 'package newstage\n' >"${case_new_file}/go/internal/reducer/newstage/materialization.go"
git -C "${case_new_file}" add .
git -C "${case_new_file}" commit -q -m "add new reducer stage without doc row"
expect_fail "fails when a new go/internal file is not covered by the doc" "${case_new_file}"

# Case 4b: a new NON-.go file (package docs / evidence note) under a stage-owner
# directory must NOT be treated as a pipeline stage — a stage is a *.go source
# file; docs never register telemetry. Regression for the false positive that
# flagged go/internal/reducer/evidence-*.md.
case_new_doc="$(init_repo case-new-doc)"
mkdir -p "${case_new_doc}/go/internal/reducer" "${case_new_doc}/go/internal/collector"
printf '# evidence\n\nNo-Regression Evidence: n/a\n' >"${case_new_doc}/go/internal/reducer/evidence-example.md"
printf '# collector\n' >"${case_new_doc}/go/internal/collector/README.md"
git -C "${case_new_doc}" add .
git -C "${case_new_doc}" commit -q -m "add reducer evidence note + collector README"
expect_pass "ignores new non-.go files under stage-owner directories" "${case_new_doc}"

# Case 4c: the git collector lives in go/internal/collector/gitrepo (#6056) and
# its leaf emitters one level below that, so collector stage files are no longer
# all at go/internal/collector/*.go.
#
# The stage-owner check still reaches them, because these are `case` patterns
# and not filename globs: in a bash `case`, `*` crosses `/`, so
# go/internal/collector/*.go already matches at any depth. These two cases pin
# that rather than fix anything — they were written expecting a coverage gap and
# found none.
#
# They earn their place by making the property load-bearing: deleting the
# go/internal/collector/*.go arm turns both of them red, so a future edit that
# narrows the arm (or replaces the `case` with a real glob) cannot silently stop
# requiring a telemetry-coverage row for new collector stages.
case_gitrepo="$(init_repo case-gitrepo)"
mkdir -p "${case_gitrepo}/go/internal/collector/gitrepo"
printf 'package gitrepo\n' >"${case_gitrepo}/go/internal/collector/gitrepo/git_new_stage.go"
git -C "${case_gitrepo}" add .
git -C "${case_gitrepo}" commit -q -m "add new gitrepo stage without doc row"
expect_fail "fails when a new go/internal/collector/gitrepo file is not covered by the doc" "${case_gitrepo}"

case_gitrepo_leaf="$(init_repo case-gitrepo-leaf)"
mkdir -p "${case_gitrepo_leaf}/go/internal/collector/gitrepo/gitdocs"
printf 'package gitdocs\n' >"${case_gitrepo_leaf}/go/internal/collector/gitrepo/gitdocs/emitter.go"
git -C "${case_gitrepo_leaf}" add .
git -C "${case_gitrepo_leaf}" commit -q -m "add new gitrepo leaf stage without doc row"
expect_fail "fails when a new gitrepo leaf-package file is not covered by the doc" "${case_gitrepo_leaf}"

# Case 5: the doc has a No-Observability-Change: marker for a stage whose
# underlying counters are intentionally not registered. The verifier must
# accept the marker and exit 0.
case_no_change="$(init_repo case-no-change)"
# Delivered from a sibling fixture file, not a heredoc: Homebrew bash >= 5.1
# writes an entire heredoc body to a pipe before forking the reader, and
# macOS's 512-byte pipe buffer deadlocks on this ~793B body (#5074). The
# body is fully static (was a quoted <<'MD', no shell expansion), so
# the file is byte-identical to the original heredoc body.
cat "${repo_root}/scripts/lib/test-verify-telemetry-coverage-no-change-telemetry-coverage.md" >"${case_no_change}/docs/internal/observability/telemetry-coverage.md"
git -C "${case_no_change}" add .
git -C "${case_no_change}" commit -q -m "add No-Observability-Change marker"
expect_pass "accepts No-Observability-Change marker in doc row" "${case_no_change}"

# Case 6: missing doc entirely should fail cleanly with a clear error.
case_missing_doc="$(init_repo case-missing-doc)"
rm "${case_missing_doc}/docs/internal/observability/telemetry-coverage.md"
git -C "${case_missing_doc}" add -A
git -C "${case_missing_doc}" commit -q -m "delete doc"
expect_fail "fails when telemetry-coverage.md is missing" "${case_missing_doc}"

# Case 7: a new file is added AND a doc row is added that names the file,
# but the row's metric column is blank or TODO. The verifier must fail
# because the row has no eshu_dp_* metric or No-Observability-Change:
# marker, which would defeat the "every stage must register telemetry"
# policy. The fixed check requires a signal, not just a covered path.
case_blank_metric="$(init_repo case-blank-metric)"
mkdir -p "${case_blank_metric}/go/internal/reducer/blankstage"
printf 'package blankstage\n' >"${case_blank_metric}/go/internal/reducer/blankstage/materialization.go"
cat >>"${case_blank_metric}/docs/internal/observability/telemetry-coverage.md" <<'MD'

| blank stage | go/internal/reducer/blankstage/materialization.go:1 | TODO | reducer runtime |
MD
git -C "${case_blank_metric}" add .
git -C "${case_blank_metric}" commit -q -m "add stage with blank/TODO metric column"
expect_fail "fails when a new row's metric column has no signal" "${case_blank_metric}"

# Case 8: a new file is added under go/internal/content/shape. The
# verifier's allow-list must cover the real package path; the original
# allow-list had a wrong path (go/internal/contentshape/*) that let
# content-shape files slip through. The new path
# (go/internal/content/shape/*.go) catches them.
case_content_shape="$(init_repo case-content-shape)"
mkdir -p "${case_content_shape}/go/internal/content/shape/newshape"
printf 'package newshape\n' >"${case_content_shape}/go/internal/content/shape/newshape/materialize.go"
git -C "${case_content_shape}" add .
git -C "${case_content_shape}" commit -q -m "add content shape stage"
expect_fail "fails when a new go/internal/content/shape file is not covered by the doc" "${case_content_shape}"

# Case 9 (repo-root under GIT_DIR): the verifier must derive repo_root from its
# own location, not `git rev-parse --show-toplevel`. Git hooks export GIT_DIR,
# under which `git -C scripts rev-parse --show-toplevel` returns <repo>/scripts,
# so the doc/instruments existence checks resolve under the wrong root and report
# a false "is missing". Run a COPY of the verifier from the fixture's scripts/
# with GIT_DIR set and ESHU_TELEMETRY_COVERAGE_REPO_ROOT unset; it must resolve
# the fixture root and PASS.
case_gitdir="$(init_repo case-gitdir)"
mkdir -p "${case_gitdir}/scripts/lib"
cp "${verifier}" "${case_gitdir}/scripts/verify-telemetry-coverage.sh"
# The bucket-agreement check and the stage-table row check now live in
# sourced lib chunks (#5855); the copied verifier sources both relative to
# its own location (script_dir), so the fixture needs both sibling files
# too, not just the verifier itself.
cp "${repo_root}/scripts/lib/telemetry-coverage-bucket-check.sh" \
  "${case_gitdir}/scripts/lib/telemetry-coverage-bucket-check.sh"
cp "${repo_root}/scripts/lib/telemetry-coverage-row-check.sh" \
  "${case_gitdir}/scripts/lib/telemetry-coverage-row-check.sh"
cp "${repo_root}/scripts/lib/telemetry-coverage-required-names.sh" \
  "${case_gitdir}/scripts/lib/telemetry-coverage-required-names.sh"
cp "${repo_root}/scripts/lib/telemetry-coverage-doc-files.sh" \
  "${case_gitdir}/scripts/lib/telemetry-coverage-doc-files.sh"
# The verifier sources its base-fetch helper the same way (#8078).
cp "${repo_root}/scripts/lib/gate-diff-base.sh" \
  "${case_gitdir}/scripts/lib/gate-diff-base.sh"
cp "${repo_root}/scripts/lib/gate-fix-hint.sh" "${case_gitdir}/scripts/lib/gate-fix-hint.sh" # FIX: hint helper, same as above (#12390)
git -C "${case_gitdir}" add .
git -C "${case_gitdir}" commit -q -m "copy verifier into fixture scripts"
if env -u ESHU_TELEMETRY_COVERAGE_REPO_ROOT -u GITHUB_BASE_REF \
    GIT_DIR="${case_gitdir}/.git" ESHU_TELEMETRY_COVERAGE_BASE=HEAD~1 \
    "${case_gitdir}/scripts/verify-telemetry-coverage.sh" \
    >"${verifier_out}" 2>"${verifier_err}"; then
  record_pass "resolves repo_root from script location under GIT_DIR"
else
  record_fail "resolves repo_root from script location under GIT_DIR"
fi

# Case 10 (merge-base base): with no explicit base and no GITHUB_BASE_REF, the
# verifier must fall back to merge-base(origin/main, HEAD), not HEAD~1. On a
# branch with >1 commit past origin/main, a HEAD~1 base misses the first commit's
# new stage; merge-base catches it. origin/main is pinned at the initial commit,
# commit B adds an uncovered stage file, commit C (HEAD) is unrelated:
# merge-base flags B's stage and fails; a HEAD~1 base diffs only C and wrongly
# passes.
case_mergebase="$(init_repo case-mergebase)"
git -C "${case_mergebase}" update-ref refs/remotes/origin/main HEAD
mkdir -p "${case_mergebase}/go/internal/reducer/branchstage"
printf 'package branchstage\n' >"${case_mergebase}/go/internal/reducer/branchstage/materialization.go"
git -C "${case_mergebase}" add .
git -C "${case_mergebase}" commit -q -m "B: uncovered stage"
printf 'package reducer\n// trailing comment\n' >"${case_mergebase}/go/internal/reducer/service.go"
git -C "${case_mergebase}" add .
git -C "${case_mergebase}" commit -q -m "C: unrelated change"
if env -u ESHU_TELEMETRY_COVERAGE_BASE -u GITHUB_BASE_REF \
    ESHU_TELEMETRY_COVERAGE_REPO_ROOT="${case_mergebase}" \
    "${verifier}" >"${verifier_out}" 2>"${verifier_err}"; then
  record_fail "merge-base fallback flags a stage added before HEAD~1"
else
  record_pass "merge-base fallback flags a stage added before HEAD~1"
fi

# Case 11: clean bucket sets pass. Add a histogram with explicit buckets to
# instruments.go and a matching histogram-buckets doc section, plus a row in
# the main table so check (2) doesn't flag the new metric as undocumented.
# The verifier must confirm bidirectional bucket agreement.
case_buckets_clean="$(init_repo case-buckets-clean)"
cat >>"${case_buckets_clean}/go/internal/telemetry/instruments.go" <<'GO'
	if _, err := meter.Float64Histogram(
		"eshu_dp_test_histogram_seconds",
		metric.WithDescription("test histogram"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(1, 10, 100),
	); err != nil {
		return nil, err
	}
GO
cat >>"${case_buckets_clean}/docs/internal/observability/telemetry-coverage.md" <<'MD'

| test histogram | go/internal/telemetry/instruments.go:99 | `eshu_dp_test_histogram_seconds` | test |

<!-- eshu:metric:section=histogram-buckets -->
## Histogram Bucket Boundaries

| set_name | boundary_values |
| --- | --- |
| test-histogram-seconds | 1, 10, 100 |
MD
git -C "${case_buckets_clean}" add .
git -C "${case_buckets_clean}" commit -q -m "add histogram with doc row and bucket section"
expect_pass "passes when bucket sets agree between doc and code" "${case_buckets_clean}"

# Case 12: undocumented bucket set fails. Add a bucket set to instruments.go
# that is NOT in the doc's histogram-buckets section.
case_buckets_undocumented="$(init_repo case-buckets-undocumented)"
cat >>"${case_buckets_undocumented}/go/internal/telemetry/instruments.go" <<'GO'
	if _, err := meter.Float64Histogram(
		"eshu_dp_undocumented_histogram_seconds",
		metric.WithDescription("undocumented histogram"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(5, 50, 500),
	); err != nil {
		return nil, err
	}
GO
cat >>"${case_buckets_undocumented}/docs/internal/observability/telemetry-coverage.md" <<'MD'

<!-- eshu:metric:section=histogram-buckets -->
## Histogram Bucket Boundaries

| set_name | boundary_values |
| --- | --- |
| known-set-seconds | 1, 10, 100 |
MD
git -C "${case_buckets_undocumented}" add .
git -C "${case_buckets_undocumented}" commit -q -m "add undocumented bucket set"
expect_fail "fails when code has bucket set not in doc" "${case_buckets_undocumented}"

# Case 13: documented bucket set missing from code fails. Add a bucket set
# to the doc that does NOT exist in instruments.go.
case_buckets_missing="$(init_repo case-buckets-missing)"
cat >>"${case_buckets_missing}/docs/internal/observability/telemetry-coverage.md" <<'MD'

<!-- eshu:metric:section=histogram-buckets -->
## Histogram Bucket Boundaries

| set_name | boundary_values |
| --- | --- |
| ghost-histogram-seconds | 7, 77, 777 |
MD
git -C "${case_buckets_missing}" add .
git -C "${case_buckets_missing}" commit -q -m "add ghost bucket set to doc"
expect_fail "fails when doc has bucket set missing from code" "${case_buckets_missing}"

# Case 14: multi-line bucket literal in code. The verifier must parse
# bucket arrays that span multiple lines inside []float64{...}. This pins
# the parser against formatting drift where a developer splits a long
# bucket list across lines.
case_buckets_multiline="$(init_repo case-buckets-multiline)"
cat >>"${case_buckets_multiline}/go/internal/telemetry/instruments.go" <<'GO'
	if _, err := meter.Float64Histogram(
		"eshu_dp_multiline_histogram_seconds",
		metric.WithDescription("multi-line histogram"),
		metric.WithUnit("s"),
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
GO
cat >>"${case_buckets_multiline}/docs/internal/observability/telemetry-coverage.md" <<'MD'

| multi-line histogram | go/internal/telemetry/instruments.go:99 | `eshu_dp_multiline_histogram_seconds` | test |

<!-- eshu:metric:section=histogram-buckets -->
## Histogram Bucket Boundaries

| set_name | boundary_values |
| --- | --- |
| multiline-seconds | 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10 |
MD
git -C "${case_buckets_multiline}" add .
git -C "${case_buckets_multiline}" commit -q -m "add multi-line bucket literal"
expect_pass "passes when bucket set spans multiple lines in code" "${case_buckets_multiline}"

# Case 15 (#5855): a doc row names a file that does not exist anywhere in
# the repo (a stale row — e.g. left behind after the file it described was
# deleted or renamed). The verifier must fail and name the row plus the
# missing path; check (3) alone never catches this because it only diffs
# *new* files against the doc, not existing rows against the filesystem.
case_stale_target="$(init_repo case-stale-target)"
cat >>"${case_stale_target}/docs/internal/observability/telemetry-coverage.md" <<'MD'

| ghost row | go/internal/reducer/deleted_stage.go:9 | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |
MD
git -C "${case_stale_target}" add .
git -C "${case_stale_target}" commit -q -m "add row naming a nonexistent file"
expect_fail "fails when a doc row's file target does not exist" "${case_stale_target}"

# Case 16 (#5855): the exact mutation the issue describes — an instrumented
# file is deleted from the repo, but the doc rows that name it are left in
# place. This is the reproduction for the issue's acceptance criterion "a
# file deletion in an instrumented package fails the gate until its row is
# removed, proven by mutation."
case_deleted_file="$(init_repo case-deleted-file)"
git -C "${case_deleted_file}" rm -q go/internal/reducer/service.go
git -C "${case_deleted_file}" commit -q -m "delete instrumented file, leaving stale doc rows behind"
expect_fail "fails when an instrumented file is deleted but its doc rows remain" "${case_deleted_file}"

# Case 17 (#5855): a row whose second column is a glob (e.g.
# dir/*.go — the form used pervasively in the real X1 doc for parser and
# collector language sub-packages) must pass when the glob matches at
# least one real file.
case_glob_target="$(init_repo case-glob-target)"
cat >>"${case_glob_target}/docs/internal/observability/telemetry-coverage.md" <<'MD'

| glob stage | go/internal/reducer/*.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |
MD
git -C "${case_glob_target}" add .
git -C "${case_glob_target}" commit -q -m "add glob-form row matching an existing file"
expect_pass "passes when a glob-form row matches an existing file" "${case_glob_target}"

# Case 18 (#5855): a row whose glob matches nothing is the glob-form
# equivalent of a stale row and must fail the same way.
case_glob_missing="$(init_repo case-glob-missing)"
cat >>"${case_glob_missing}/docs/internal/observability/telemetry-coverage.md" <<'MD'

| ghost glob stage | go/internal/reducer/ghoststage/*.go | `eshu_dp_queue_claim_duration_seconds` | reducer runtime |
MD
git -C "${case_glob_missing}" add .
git -C "${case_glob_missing}" commit -q -m "add glob-form row matching no files"
expect_fail "fails when a glob-form row matches no files" "${case_glob_missing}"

# Cases 19-26 (#5855 malformed/stale-row series, including the third review
# round's row-selection P1): extracted to keep this orchestrator under the
# 500-line cap. Sourced, not executed -- reuses
# init_repo/expect_pass/expect_fail/run_verifier/record_pass/record_fail and
# case_pass from case 1 above.
# shellcheck source=scripts/lib/test-verify-telemetry-coverage-row-selection-cases.sh
. "${repo_root}/scripts/lib/test-verify-telemetry-coverage-row-selection-cases.sh"

# Cases 39-45 (#6681 multi-file doc-row coverage): extracted for the same
# 500-line-cap reason as the row-selection cases above. Sourced, not
# executed -- reuses the same init_repo/expect_pass/run_verifier/
# record_pass/record_fail helpers, and defines expect_fail_with for its own
# negative cases.
# shellcheck source=scripts/lib/test-verify-telemetry-coverage-multifile-cases.sh
. "${repo_root}/scripts/lib/test-verify-telemetry-coverage-multifile-cases.sh"

# Shared-shallow cases (#8048): CI base resolution preserves checkout depth.
# shellcheck source=scripts/lib/test-verify-telemetry-coverage-shallow-cases.sh
. "${repo_root}/scripts/lib/test-verify-telemetry-coverage-shallow-cases.sh"

# Rename cases (#6696): pure rename with lockstep doc repoint passes; without
# repoint it must still fail on the stale row.
# shellcheck source=scripts/lib/test-verify-telemetry-coverage-rename-cases.sh
. "${repo_root}/scripts/lib/test-verify-telemetry-coverage-rename-cases.sh"

# Marker-scope cases (#9790): No-Observability-Change: exempts names only in
# the metric cell it starts; the rest of the row and other rows stay checked.
# shellcheck source=scripts/lib/test-verify-telemetry-coverage-marker-scope-cases.sh
. "${repo_root}/scripts/lib/test-verify-telemetry-coverage-marker-scope-cases.sh"

# Split-doc cases (#9789): the verifier reads the index and every part.
# shellcheck source=scripts/lib/test-verify-telemetry-coverage-parts-cases.sh
. "${repo_root}/scripts/lib/test-verify-telemetry-coverage-parts-cases.sh"

# Emission cases: check (5) synchronous-instrument reference coverage.
# shellcheck source=scripts/lib/test-verify-telemetry-coverage-emission-cases.sh
. "${repo_root}/scripts/lib/test-verify-telemetry-coverage-emission-cases.sh"

if [ "${FAIL}" -ne 0 ]; then
  printf 'verify-telemetry-coverage tests FAILED: %d/%d failed\n' "${FAIL}" "${TOTAL}" >&2
  exit 1
fi

printf 'verify-telemetry-coverage tests passed: %d/%d\n' "${PASS}" "${TOTAL}"

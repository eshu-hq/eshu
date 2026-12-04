#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
verifier="${repo_root}/scripts/verify-collector-authoring-gate.sh"

tmp_root="$(mktemp -d)"
# #8673: keep fixture repos out of the host git-ai daemon's Trace2 tracking.
# The daemon keys on its Trace2 socket env; any git process that emits to it
# teaches the daemon the fixture path (fixtures and their gate runs inherit
# this env). GIT_TRACE2_EVENT=0 disables the event stream (same convention as
# test-verify-moved-file-refs.sh); PERF likewise. Teardown retries stay as
# belt-and-braces.
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -rf "${tmp_root}"' EXIT

init_repo() {
  local name="$1"
  local dir="${tmp_root}/${name}"
  mkdir -p "${dir}"
  git -C "${dir}" init -q
  git -C "${dir}" config user.email "test@example.invalid"
  git -C "${dir}" config user.name "Eshu Test"
  mkdir -p "${dir}/docs/public/reference/telemetry" "${dir}/go/internal/collector/base"
  printf '# Collector Authoring\n' >"${dir}/docs/public/guides-placeholder.md"
  printf '# Telemetry\n' >"${dir}/docs/public/reference/telemetry/index.md"
  printf 'package base\n' >"${dir}/go/internal/collector/base/doc.go"
  printf '# Base\n' >"${dir}/go/internal/collector/base/README.md"
  printf 'package base\nfunc TestBase(t interface{}) {}\n' >"${dir}/go/internal/collector/base/source_test.go"
  git -C "${dir}" add .
  git -C "${dir}" commit -q -m initial
  printf '%s\n' "${dir}"
}

run_verifier() {
  local dir="$1"
  ESHU_COLLECTOR_AUTHORING_REPO_ROOT="${dir}" \
    ESHU_COLLECTOR_AUTHORING_BASE=HEAD~1 \
    "${verifier}" >/tmp/eshu-collector-authoring.out 2>/tmp/eshu-collector-authoring.err
}

expect_pass() {
  local dir="$1"
  if ! run_verifier "${dir}"; then
    printf 'expected verifier to pass in %s\n' "${dir}" >&2
    sed -n '1,140p' /tmp/eshu-collector-authoring.err >&2
    exit 1
  fi
}

expect_fail() {
  local dir="$1"
  if run_verifier "${dir}"; then
    printf 'expected verifier to fail in %s\n' "${dir}" >&2
    sed -n '1,140p' /tmp/eshu-collector-authoring.out >&2
    exit 1
  fi
}

plain_repo="$(init_repo plain)"
printf '# docs only\n' >"${plain_repo}/README.md"
git -C "${plain_repo}" add .
git -C "${plain_repo}" commit -q -m 'docs only'
expect_pass "${plain_repo}"

missing_docs_repo="$(init_repo missing-docs)"
mkdir -p "${missing_docs_repo}/go/internal/collector/confluence2"
printf 'package confluence2\n' >"${missing_docs_repo}/go/internal/collector/confluence2/source.go"
git -C "${missing_docs_repo}" add .
git -C "${missing_docs_repo}" commit -q -m 'collector without package docs'
expect_fail "${missing_docs_repo}"

missing_markers_repo="$(init_repo missing-markers)"
mkdir -p "${missing_markers_repo}/go/internal/collector/confluence2"
printf 'package confluence2\n' >"${missing_markers_repo}/go/internal/collector/confluence2/source.go"
printf 'package confluence2\n' >"${missing_markers_repo}/go/internal/collector/confluence2/doc.go"
printf '# Confluence2\n' >"${missing_markers_repo}/go/internal/collector/confluence2/README.md"
printf 'package confluence2\nfunc TestSource(t interface{}) {}\n' >"${missing_markers_repo}/go/internal/collector/confluence2/source_test.go"
git -C "${missing_markers_repo}" add .
git -C "${missing_markers_repo}" commit -q -m 'collector without evidence markers'
expect_fail "${missing_markers_repo}"

deleted_repo="$(init_repo deleted-package)"
mkdir -p "${deleted_repo}/go/internal/collector/oldsource"
printf 'package oldsource\n' >"${deleted_repo}/go/internal/collector/oldsource/source.go"
printf 'package oldsource\n' >"${deleted_repo}/go/internal/collector/oldsource/doc.go"
cat >"${deleted_repo}/go/internal/collector/oldsource/README.md" <<'MD'
# Old Source

Collector Performance Evidence: baseline fixture only.

Collector Observability Evidence: no runtime path.

Collector Deployment Evidence: no hosted runtime.

No-Observability-Change: baseline fixture only.
MD
printf 'package oldsource\nfunc TestSource(t interface{}) {}\n' >"${deleted_repo}/go/internal/collector/oldsource/source_test.go"
git -C "${deleted_repo}" add .
git -C "${deleted_repo}" commit -q -m 'collector before deletion'
rm -rf "${deleted_repo}/go/internal/collector/oldsource"
git -C "${deleted_repo}" add -A
git -C "${deleted_repo}" commit -q -m 'delete collector package'
expect_pass "${deleted_repo}"

complete_repo="$(init_repo complete)"
mkdir -p "${complete_repo}/go/internal/collector/confluence2" "${complete_repo}/go/internal/telemetry"
printf 'package confluence2\n' >"${complete_repo}/go/internal/collector/confluence2/source.go"
printf 'package confluence2\n' >"${complete_repo}/go/internal/collector/confluence2/doc.go"
cat >"${complete_repo}/go/internal/collector/confluence2/README.md" <<'MD'
# Confluence2

Collector Performance Evidence: smoke fixture scanned 25 pages, emitted 76 facts,
and completed under the documented local budget.

Collector Observability Evidence: source request, parse, fact-emission, and
failure metrics expose the bounded source stage without page IDs or titles.

Collector Deployment Evidence: no hosted runtime in this slice; ServiceMonitor
coverage is deferred until a charted command package lands.
MD
printf 'package confluence2\nfunc TestSource(t interface{}) {}\n' >"${complete_repo}/go/internal/collector/confluence2/source_test.go"
printf 'package telemetry\nconst SpanJiraFetch = "jira.fetch"\n' >"${complete_repo}/go/internal/telemetry/contract_jira.go"
git -C "${complete_repo}" add .
git -C "${complete_repo}" commit -q -m 'complete collector gate evidence'
expect_pass "${complete_repo}"

# Seeded RED/GREEN for the two-file rule (doc.go + README.md; scoped AGENTS.md
# is no longer required). GREEN: complete_repo above has doc.go and README.md
# and no AGENTS.md, and passes. RED: a collector with doc.go and tests but no
# README.md must fail, naming README.md and never AGENTS.md, even when a stray
# AGENTS.md is present.
no_readme_repo="$(init_repo no-readme)"
mkdir -p "${no_readme_repo}/go/internal/collector/confluence4"
printf 'package confluence4\n' >"${no_readme_repo}/go/internal/collector/confluence4/source.go"
printf 'package confluence4\n' >"${no_readme_repo}/go/internal/collector/confluence4/doc.go"
printf '# Stray scoped rules\n' >"${no_readme_repo}/go/internal/collector/confluence4/AGENTS.md"
printf 'package confluence4\nfunc TestSource(t interface{}) {}\n' >"${no_readme_repo}/go/internal/collector/confluence4/source_test.go"
git -C "${no_readme_repo}" add .
git -C "${no_readme_repo}" commit -q -m 'collector without README.md'
expect_fail "${no_readme_repo}"
if ! rg -q 'confluence4 is missing README.md' /tmp/eshu-collector-authoring.err; then
  printf 'expected the failure to name the missing README.md\n' >&2
  exit 1
fi
if rg -q 'missing AGENTS.md' /tmp/eshu-collector-authoring.err; then
  printf 'verifier must not require AGENTS.md\n' >&2
  exit 1
fi

# Nested telemetry contract path (issue #6777): the frozen per-family
# declarations moved out of flat go/internal/telemetry/contract_*.go into
# leaf subpackages such as go/internal/telemetry/contract/thirdparty/*.go.
# is_telemetry_contract_file must recognize a change at that nested path the
# same way it recognizes the old flat contract_jira.go above -- otherwise a
# collector PR that only touches the moved thirdparty/jira.go telemetry
# contract file (no No-Observability-Change marker) fails this gate even
# though it did touch the telemetry contract.
nested_repo="$(init_repo nested)"
mkdir -p "${nested_repo}/go/internal/collector/confluence3" \
  "${nested_repo}/go/internal/telemetry/contract/thirdparty"
printf 'package confluence3\n' >"${nested_repo}/go/internal/collector/confluence3/source.go"
printf 'package confluence3\n' >"${nested_repo}/go/internal/collector/confluence3/doc.go"
cat >"${nested_repo}/go/internal/collector/confluence3/README.md" <<'MD'
# Confluence3

Collector Performance Evidence: smoke fixture scanned 25 pages, emitted 76 facts,
and completed under the documented local budget.

Collector Observability Evidence: source request, parse, fact-emission, and
failure metrics expose the bounded source stage without page IDs or titles.

Collector Deployment Evidence: no hosted runtime in this slice; ServiceMonitor
coverage is deferred until a charted command package lands.
MD
printf 'package confluence3\nfunc TestSource(t interface{}) {}\n' >"${nested_repo}/go/internal/collector/confluence3/source_test.go"
printf 'package thirdparty\nconst SpanJiraFetch = "jira.fetch"\n' >"${nested_repo}/go/internal/telemetry/contract/thirdparty/jira.go"
git -C "${nested_repo}" add .
git -C "${nested_repo}" commit -q -m 'nested telemetry contract path gate evidence'
expect_pass "${nested_repo}"

# Regression: with neither ESHU_COLLECTOR_AUTHORING_BASE nor GITHUB_BASE_REF
# set -- the shape every test above bypasses by pinning HEAD~1 -- the base must
# be the merge base with origin/main. A HEAD~1 default scopes the gate to the
# last commit, so a collector added in an earlier commit of a multi-commit
# branch escapes whenever the tip commit is innocuous.
#
# Gives the fixture a real origin/main to resolve a merge base against: clone
# the repo at its initial commit into a bare origin, then branch away from it.
setup_branch_on_origin() {
  local dir="$1"
  local origin_dir="${dir}-origin"
  git -C "${dir}" branch -M main
  git clone -q --bare "${dir}" "${origin_dir}"
  git -C "${dir}" remote add origin "${origin_dir}"
  git -C "${dir}" fetch -q origin
  git -C "${dir}" checkout -q -b feature
}

run_verifier_local_base() {
  local dir="$1"
  env -u ESHU_COLLECTOR_AUTHORING_BASE -u GITHUB_BASE_REF \
    ESHU_COLLECTOR_AUTHORING_REPO_ROOT="${dir}" \
    "${verifier}" >/tmp/eshu-collector-authoring.out \
    2>/tmp/eshu-collector-authoring.err
}

merge_base_repo="$(init_repo merge-base)"
setup_branch_on_origin "${merge_base_repo}"
# Commit A: a collector with no package docs -- the gate must reject this.
mkdir -p "${merge_base_repo}/go/internal/collector/confluence2"
printf 'package confluence2\n' \
  >"${merge_base_repo}/go/internal/collector/confluence2/source.go"
git -C "${merge_base_repo}" add .
git -C "${merge_base_repo}" commit -q -m 'branch commit A: collector without package docs'
# Commit B: an innocuous tip commit that used to hide commit A from the gate.
printf '# readme\n' >"${merge_base_repo}/README.md"
git -C "${merge_base_repo}" add .
git -C "${merge_base_repo}" commit -q -m 'branch commit B: readme touch'
if run_verifier_local_base "${merge_base_repo}"; then
  printf 'expected the gate to FAIL: the branch adds an undocumented collector\n' >&2
  printf 'in an earlier commit and its tip commit is innocuous. A pass here\n' >&2
  printf 'means the base fell back to HEAD~1 and scoped to the last commit.\n' >&2
  sed -n '1,140p' /tmp/eshu-collector-authoring.out >&2
  exit 1
fi

# The widened window must not fire on a branch with no collector change at all.
merge_base_clean_repo="$(init_repo merge-base-clean)"
setup_branch_on_origin "${merge_base_clean_repo}"
printf '# docs only\n' >"${merge_base_clean_repo}/README.md"
git -C "${merge_base_clean_repo}" add .
git -C "${merge_base_clean_repo}" commit -q -m 'branch commit A: docs only'
printf '# docs only, again\n' >"${merge_base_clean_repo}/README.md"
git -C "${merge_base_clean_repo}" add .
git -C "${merge_base_clean_repo}" commit -q -m 'branch commit B: docs only'
if ! run_verifier_local_base "${merge_base_clean_repo}"; then
  printf 'expected a docs-only branch to PASS under the merge-base window\n' >&2
  sed -n '1,140p' /tmp/eshu-collector-authoring.err >&2
  exit 1
fi

# Regression: the CI base path (GITHUB_BASE_REF -> origin/$GITHUB_BASE_REF),
# which every test above bypasses -- they either pin the base env var or leave
# GITHUB_BASE_REF unset. `git fetch origin <branch>` with no `<src>:<dst>`
# destination refspec only ever updates FETCH_HEAD, never
# refs/remotes/origin/<branch>, so under a shallow actions/checkout
# origin/$GITHUB_BASE_REF failed to resolve, the merge-base branch found no
# origin/main either, and the gate ran against HEAD~1 -- the tip commit alone.
#
# The fixture is that checkout: a real shallow clone, a narrow fetch refspec
# that never names the base branch, and no origin/main. A default `git clone`
# configures the wildcard refspec under which even the old bareword fetch
# creates origin/main, and the fixture would prove nothing.
setup_ci_shaped_clone() {
  local origin_dir="$1"
  local clone_dir="$2"
  git -C "${origin_dir}" branch -M main
  git clone -q --depth=1 "file://${origin_dir}" "${clone_dir}"
  git -C "${clone_dir}" config user.email "test@example.invalid"
  git -C "${clone_dir}" config user.name "Eshu Test"
  git -C "${clone_dir}" config --unset-all remote.origin.fetch
  git -C "${clone_dir}" config --add remote.origin.fetch \
    '+refs/heads/unrelated-pr-branch:refs/remotes/origin/unrelated-pr-branch'
  git -C "${clone_dir}" update-ref -d refs/remotes/origin/main
  git -C "${clone_dir}" checkout -q -b feature
  if git -C "${clone_dir}" rev-parse --verify origin/main >/dev/null 2>&1; then
    printf 'fixture is wrong: origin/main resolves before the gate ever runs\n' >&2
    exit 1
  fi
}

run_verifier_ci_base() {
  local dir="$1"
  env -u ESHU_COLLECTOR_AUTHORING_BASE \
    ESHU_COLLECTOR_AUTHORING_REPO_ROOT="${dir}" \
    GITHUB_BASE_REF=main \
    "${verifier}" >/tmp/eshu-collector-authoring.out \
    2>/tmp/eshu-collector-authoring.err
}

ci_base_repo="${tmp_root}/ci-base"
setup_ci_shaped_clone "$(init_repo ci-base-origin)" "${ci_base_repo}"
# Commit A adds an undocumented collector; commit B is the innocuous tip commit
# that a HEAD~1 base would have scoped the gate to.
mkdir -p "${ci_base_repo}/go/internal/collector/confluence2"
printf 'package confluence2\n' \
  >"${ci_base_repo}/go/internal/collector/confluence2/source.go"
git -C "${ci_base_repo}" add .
git -C "${ci_base_repo}" commit -q -m 'PR commit A: collector without package docs'
printf '# readme\n' >"${ci_base_repo}/README.md"
git -C "${ci_base_repo}" add .
git -C "${ci_base_repo}" commit -q -m 'PR commit B: readme touch'

if run_verifier_ci_base "${ci_base_repo}"; then
  printf 'expected the CI-shaped gate to FAIL: the branch adds an undocumented\n' >&2
  printf 'collector in commit A and ends on an innocuous commit. A pass means the\n' >&2
  printf 'fetch never created origin/main and the base fell back to HEAD~1.\n' >&2
  sed -n '1,140p' /tmp/eshu-collector-authoring.out >&2
  exit 1
fi
# Exit status alone does not say WHICH base the gate used. These two do: only
# the verifier's own fetch could have created origin/main in this clone, and
# that message names the package added in commit A.
if ! git -C "${ci_base_repo}" rev-parse --verify origin/main >/dev/null 2>&1; then
  printf 'expected the verifier fetch to create origin/main (destination refspec)\n' >&2
  exit 1
fi
if ! rg -q 'go/internal/collector/confluence2 is missing doc.go' \
  /tmp/eshu-collector-authoring.err; then
  printf 'the gate failed, but not for commit A -- the CI base was not used\n' >&2
  sed -n '1,140p' /tmp/eshu-collector-authoring.err >&2
  exit 1
fi

# The CI window must not fire on a branch with no collector change at all.
ci_base_clean_repo="${tmp_root}/ci-base-clean"
setup_ci_shaped_clone "$(init_repo ci-base-clean-origin)" "${ci_base_clean_repo}"
printf '# docs only\n' >"${ci_base_clean_repo}/README.md"
git -C "${ci_base_clean_repo}" add .
git -C "${ci_base_clean_repo}" commit -q -m 'PR commit A: docs only'
printf '# docs only, again\n' >"${ci_base_clean_repo}/README.md"
git -C "${ci_base_clean_repo}" add .
git -C "${ci_base_clean_repo}" commit -q -m 'PR commit B: docs only'
if ! run_verifier_ci_base "${ci_base_clean_repo}"; then
  printf 'expected a docs-only branch to PASS under the CI base window\n' >&2
  sed -n '1,140p' /tmp/eshu-collector-authoring.err >&2
  exit 1
fi

printf 'verify-collector-authoring-gate tests passed\n'

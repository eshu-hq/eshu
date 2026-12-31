#!/usr/bin/env bash
# RED/GREEN self-test suite for scripts/verify/public-hygiene.sh.
# Exercises --all, --gates-only, --diff, and --files modes across all four
# public/CI surfaces and verifies every banned token and allowed exception.
#
# Runs under macOS stock bash 3.2 as well as bash 5.x.
set -euo pipefail

repo_root="$(cd "$(dirname "$0")/../.." && pwd)"
verifier="${repo_root}/scripts/verify/public-hygiene.sh"

tmp_root="$(mktemp -d)"
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT

pass_count=0

init_repo() {
  local name="$1"
  local dir="${tmp_root}/${name}"
  mkdir -p \
    "${dir}/docs/public/guides" \
    "${dir}/docs/public/concepts" \
    "${dir}/docs/public/releases" \
    "${dir}/docs/public/decisions" \
    "${dir}/docs/public/reference/generated" \
    "${dir}/docs/dashboards" \
    "${dir}/scripts/lib/common" \
    "${dir}/.github/workflows" \
    "${dir}/specs/ci/gates.d"
  git -C "${dir}" init -q
  git -C "${dir}" config user.email "test@example.invalid"
  git -C "${dir}" config user.name "Eshu Test"
  printf '# Eshu\n\nSelf-hosted context graph.\n' >"${dir}/README.md"
  printf '# Guide\n\nClean guide text.\n' >"${dir}/docs/public/guides/getting-started.md"
  printf '{"title": "Overview", "description": "Clean panel description"}\n' >"${dir}/docs/dashboards/overview.json"
  printf '{"title": "Template", "description": "Clean template description"}\n' >"${dir}/scripts/lib/common/operator-dashboard-panels-1.json.tmpl"
  printf 'name: Build and Test\non: [push]\njobs:\n  test:\n    name: Run tests\n' >"${dir}/.github/workflows/ci.yml"
  printf 'version: v1\ngates:\n  - id: demo-gate\n    name: Demo verification gate\n' >"${dir}/specs/ci/gates.d/gates-01.yaml"
  printf 'version: v1\ngate_fragments:\n  - ci/gates.d/gates-01.yaml\n' >"${dir}/specs/ci-gates.v1.yaml"
  git -C "${dir}" add .
  git -C "${dir}" commit -q -m "initial clean surfaces"
  printf '%s\n' "${dir}"
}

run_case() {
  local label="$1" expected="$2" dir="$3"
  shift 3
  local rc=0
  ESHU_PUBLIC_HYGIENE_REPO_ROOT="${dir}" \
    bash "${verifier}" "$@" >"${tmp_root}/out" 2>"${tmp_root}/err" || rc=$?
  if [ "$rc" -ne "$expected" ]; then
    printf 'FAIL [%s]: expected exit %s, got %s\n' "$label" "$expected" "$rc" >&2
    cat "${tmp_root}/out" "${tmp_root}/err" >&2
    exit 1
  fi
  pass_count=$((pass_count + 1))
  printf 'PASS [%s]\n' "$label"
}

run_diff_case() {
  local label="$1" expected="$2" dir="$3"
  shift 3
  local rc=0
  ESHU_PUBLIC_HYGIENE_REPO_ROOT="${dir}" \
    ESHU_PUBLIC_HYGIENE_BASE=HEAD~1 \
    bash "${verifier}" "$@" >"${tmp_root}/out" 2>"${tmp_root}/err" || rc=$?
  if [ "$rc" -ne "$expected" ]; then
    printf 'FAIL [%s]: expected exit %s, got %s\n' "$label" "$expected" "$rc" >&2
    cat "${tmp_root}/out" "${tmp_root}/err" >&2
    exit 1
  fi
  pass_count=$((pass_count + 1))
  printf 'PASS [%s]\n' "$label"
}

assert_err_contains() {
  local label="$1" needle="$2"
  if ! rg --no-config -Fq -- "$needle" "${tmp_root}/err"; then
    printf 'FAIL [%s]: stderr missing %q\n' "$label" "$needle" >&2
    cat "${tmp_root}/err" >&2
    exit 1
  fi
}

# 1. Clean baseline passes in all modes (GREEN).
clean_dir="$(init_repo clean-baseline)"
run_case "clean repo passes default (--all)" 0 "${clean_dir}"
run_case "clean repo passes explicit --all" 0 "${clean_dir}" --all
run_case "clean repo passes --gates-only" 0 "${clean_dir}" --gates-only

# 2. Allowed exceptions pass (GREEN):
#    - CSS/JSON hex colors (#123456, #fff, color: #333;, "color": "#000")
#    - URL anchors, Markdown link anchors, HTML href anchors, HTML entities
#    - Markdown headings (### 1234 Overview)
#    - Excluded paths: releases/, decisions/, reference/generated/
#    - Non-top-level workflow lines and non-name gate lines
#    - Single 1-sentence historical origin note with Odù on conformance-and-testing.md
exc_dir="$(init_repo allowed-exceptions)"
printf '# Styling\n\nUse `#123456` or `#fff`, `color: #333;`, and `"color": "#000"`.\n' >"${exc_dir}/docs/public/guides/style.md"
printf 'See [section](#1234), [guide](other.md#5678), https://example.com/docs#9012, href="#3456", and &#8212;.\n' >>"${exc_dir}/docs/public/guides/style.md"
printf '\n### 1234 Overview\n\nPlain prose.\n' >>"${exc_dir}/docs/public/guides/style.md"
printf '# Conformance and Testing\n\nThe Conformance Suite checks determinism.\n\nHistorically, Eshu scenarios were called Odù.\n' >"${exc_dir}/docs/public/concepts/conformance-and-testing.md"
printf '# Release v1.0\n\nCovers B-7, C-14, PR-A1, R-15, Ifa P3, Odù, and #8875.\n' >"${exc_dir}/docs/public/releases/v1.0.0.md"
printf '# ADR 001\n\nReferences B-7, C-14, PR-A1, R-15, Ifa P3, Odù, and #8875.\n' >"${exc_dir}/docs/public/decisions/001-adr.md"
printf '# Generated\n\nAuto-generated note (C-14, #8875).\n' >"${exc_dir}/docs/public/reference/generated/replay.md"
printf '{"color": "#123456", "bg": "#fff", "border-color": "#333", "text": "Clean"}\n' >"${exc_dir}/docs/dashboards/overview.json"
printf '# Comment mentioning B-7 #8875 Odù\nname: Clean Workflow\njobs:\n  build:\n    name: Job B-7 #8875\n' >"${exc_dir}/.github/workflows/ci.yml"
printf 'version: v1\ngates:\n  # Comment with B-7 C-14 #8875 Odù\n  - id: ifa-determinism\n    name: Graph determinism matrix\n' >"${exc_dir}/specs/ci/gates.d/gates-01.yaml"
git -C "${exc_dir}" add . && git -C "${exc_dir}" commit -q -m "add allowed exceptions"
run_case "allowed exceptions pass --all" 0 "${exc_dir}" --all
run_diff_case "allowed exceptions pass --diff" 0 "${exc_dir}" --diff
run_diff_case "allowed exceptions pass --files" 0 "${exc_dir}" --files \
  docs/public/guides/style.md \
  docs/public/concepts/conformance-and-testing.md \
  docs/public/releases/v1.0.0.md \
  docs/public/decisions/001-adr.md \
  docs/public/reference/generated/replay.md \
  docs/dashboards/overview.json \
  .github/workflows/ci.yml \
  specs/ci/gates.d/gates-01.yaml

# 3. Every banned token fails on public docs (README.md & docs/public) (RED).
for tok in "B-7" "C-14" "PR-A1" "R-15" "Ifa P3" "Ifá P5" "Odù" "Odu" "#8875"; do
  safe_tok="$(printf '%s' "$tok" | tr -cs '[:alnum:]' '-')"
  d="$(init_repo "pub-${safe_tok}")"
  printf '\nLeaked token %s in public guide.\n' "$tok" >>"${d}/docs/public/guides/getting-started.md"
  git -C "${d}" add . && git -C "${d}" commit -q -m "seed ${tok}"
  run_case "public doc rejects ${tok} (--all)" 1 "${d}" --all
  assert_err_contains "public doc ${tok} prints FIX hint" "FIX:"
  run_diff_case "public doc rejects ${tok} (--diff)" 1 "${d}" --diff
  run_diff_case "public doc rejects ${tok} (--files)" 1 "${d}" --files docs/public/guides/getting-started.md
done

readme_dir="$(init_repo readme-leak)"
printf '\nSee B-7 and #8875 for background.\n' >>"${readme_dir}/README.md"
git -C "${readme_dir}" add . && git -C "${readme_dir}" commit -q -m "seed README"
run_case "README rejects banned tokens (--all)" 1 "${readme_dir}" --all
run_diff_case "README rejects banned tokens (--diff)" 1 "${readme_dir}" --diff
run_diff_case "README rejects banned tokens (--files)" 1 "${readme_dir}" --files README.md

# 4. Odù exception boundaries on conformance-and-testing.md (RED).
odu2_dir="$(init_repo odu-second-mention)"
printf '# Conformance\n\nHistorically called Odù.\nEach Odù runs deterministically.\n' >"${odu2_dir}/docs/public/concepts/conformance-and-testing.md"
git -C "${odu2_dir}" add . && git -C "${odu2_dir}" commit -q -m "seed two Odu mentions"
run_case "conformance-and-testing rejects 2nd Odù mention" 1 "${odu2_dir}" --all
run_diff_case "conformance-and-testing rejects 2nd Odù (--diff)" 1 "${odu2_dir}" --diff

odu_h_dir="$(init_repo odu-heading)"
printf '# Conformance\n\n## Odù origin\n\nClean text.\n' >"${odu_h_dir}/docs/public/concepts/conformance-and-testing.md"
git -C "${odu_h_dir}" add . && git -C "${odu_h_dir}" commit -q -m "seed Odu heading"
run_case "conformance-and-testing rejects Odù in heading" 1 "${odu_h_dir}" --all

# 5. Dashboards (docs/dashboards/*.json and scripts/lib/common/operator-dashboard-*.json.tmpl) (RED).
for tok in "B-7" "C-14" "PR-A1" "R-15" "Ifa P3" "Odù" "#8875"; do
  safe_tok="$(printf '%s' "$tok" | tr -cs '[:alnum:]' '-')"
  d="$(init_repo "dash-${safe_tok}")"
  printf '{"title": "Panel (%s)", "description": "metric"}\n' "$tok" >"${d}/docs/dashboards/overview.json"
  git -C "${d}" add . && git -C "${d}" commit -q -m "seed dashboard ${tok}"
  run_case "dashboard JSON rejects ${tok} (--all)" 1 "${d}" --all
  run_diff_case "dashboard JSON rejects ${tok} (--diff)" 1 "${d}" --diff
done

tmpl_dir="$(init_repo dash-tmpl)"
printf '{"title": "Claim Plane (#8875)", "description": "C-14 check"}\n' >"${tmpl_dir}/scripts/lib/common/operator-dashboard-panels-1.json.tmpl"
git -C "${tmpl_dir}" add . && git -C "${tmpl_dir}" commit -q -m "seed dashboard template"
run_case "dashboard template rejects banned tokens (--all)" 1 "${tmpl_dir}" --all
run_diff_case "dashboard template rejects banned tokens (--files)" 1 "${tmpl_dir}" --files scripts/lib/common/operator-dashboard-panels-1.json.tmpl

# 6. Workflow top-level name: lines (RED).
for tok in "B-7" "C-14" "PR-A1" "R-15" "Ifa P3" "Odù" "#8875"; do
  safe_tok="$(printf '%s' "$tok" | tr -cs '[:alnum:]' '-')"
  d="$(init_repo "wf-${safe_tok}")"
  printf 'name: Workflow %s Gate\non: [push]\n' "$tok" >"${d}/.github/workflows/ci.yml"
  git -C "${d}" add . && git -C "${d}" commit -q -m "seed workflow ${tok}"
  run_case "workflow name rejects ${tok} (--all)" 1 "${d}" --all
  run_diff_case "workflow name rejects ${tok} (--diff)" 1 "${d}" --diff
done

# 7. CI gate display name: lines and --gates-only mode (RED + isolation).
for tok in "B-7" "C-14" "PR-A1" "R-15" "Ifa P3" "Odù" "#8875"; do
  safe_tok="$(printf '%s' "$tok" | tr -cs '[:alnum:]' '-')"
  d="$(init_repo "gate-${safe_tok}")"
  printf 'version: v1\ngates:\n  - id: demo-gate\n    name: Gate %s check\n' "$tok" >"${d}/specs/ci/gates.d/gates-01.yaml"
  git -C "${d}" add . && git -C "${d}" commit -q -m "seed gate ${tok}"
  run_case "gate name rejects ${tok} (--all)" 1 "${d}" --all
  run_case "gate name rejects ${tok} (--gates-only)" 1 "${d}" --gates-only
  run_diff_case "gate name rejects ${tok} (--diff)" 1 "${d}" --diff
done

# --gates-only ignores violations on non-gate surfaces (GREEN).
gates_only_dir="$(init_repo gates-only-isolation)"
printf '\nLegacy B-7 and #8875 in README.\n' >>"${gates_only_dir}/README.md"
git -C "${gates_only_dir}" add . && git -C "${gates_only_dir}" commit -q -m "seed README only"
run_case "--gates-only passes when only README has leaks" 0 "${gates_only_dir}" --gates-only
run_case "--all fails when README has leaks" 1 "${gates_only_dir}" --all

# 8. Non-git directory works in --all mode (RED/GREEN).
nongit_dir="${tmp_root}/nongit"
mkdir -p "${nongit_dir}/docs/public"
printf '# Clean\n' >"${nongit_dir}/docs/public/intro.md"
run_case "non-git directory passes clean --all" 0 "${nongit_dir}" --all
printf 'Mentions R-15.\n' >>"${nongit_dir}/docs/public/intro.md"
run_case "non-git directory rejects R-15 in --all" 1 "${nongit_dir}" --all

# 9. Bare legacy conformance terms, Epic N, cross-repo/PR refs, and semicolon-followed tracker refs (RED).
for tok in "Ifá" "IFA" "Epic 4172" "PR#1234" "eshu-hq/eshu#13676" "fixed in #123; see details"; do
  safe_tok="$(printf '%s' "$tok" | tr -cs '[:alnum:]' '-')"
  d="$(init_repo "extra-${safe_tok}")"
  printf '\nNotes: %s\n' "$tok" >>"${d}/docs/public/guides/getting-started.md"
  git -C "${d}" add . && git -C "${d}" commit -q -m "seed extra ${tok}"
  run_case "public doc rejects ${tok} (--all)" 1 "${d}" --all
  run_diff_case "public doc rejects ${tok} (--diff)" 1 "${d}" --diff
done

# 10. Workflow top-level name rejects bare Ifa/Ifá after Wave 2 workflow consolidation (RED).
wf_ifa_dir="$(init_repo "wf-ifa")"
printf 'name: Ifa Proofs\non: [push]\n' >"${wf_ifa_dir}/.github/workflows/conformance.yml"
git -C "${wf_ifa_dir}" add . && git -C "${wf_ifa_dir}" commit -q -m "seed workflow Ifa name"
run_case "workflow name rejects bare Ifa (--all)" 1 "${wf_ifa_dir}" --all
run_diff_case "workflow name rejects bare Ifa (--diff)" 1 "${wf_ifa_dir}" --diff

printf 'test-verify-public-hygiene: all %d cases passed\n' "$pass_count"

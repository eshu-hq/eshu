#!/usr/bin/env bash
# Regression and seeded-violation tests for scripts/verify/no-ephemeral-docs.sh.
set -euo pipefail

repo_root="$(cd "$(dirname "$0")/../.." && pwd)"
verifier="${repo_root}/scripts/verify/no-ephemeral-docs.sh"

tmp_root="$(mktemp -d)"
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT

init_repo() {
  local name="$1"
  local dir="${tmp_root}/${name}"
  mkdir -p "${dir}/docs/public/decisions" "${dir}/go/internal/demo" "${dir}/docs/internal/evidence"
  git -C "${dir}" init -q
  git -C "${dir}" config user.email "test@example.invalid"
  git -C "${dir}" config user.name "Eshu Test"
  printf '# Demo package\n\nOwns demo logic.\n' >"${dir}/go/internal/demo/README.md"
  printf '# Legacy note\n' >"${dir}/docs/internal/evidence/legacy.md"
  git -C "${dir}" add .
  git -C "${dir}" commit -q -m "initial"
  printf '%s\n' "${dir}"
}

run_case() {
  local label="$1" expected="$2" dir="$3"
  shift 3
  local rc=0
  ESHU_NO_EPHEMERAL_DOCS_REPO_ROOT="${dir}" \
    ESHU_NO_EPHEMERAL_DOCS_BASE=HEAD~1 \
    bash "${verifier}" "$@" >"${tmp_root}/out" 2>"${tmp_root}/err" || rc=$?
  if [ "$rc" -ne "$expected" ]; then
    printf 'FAIL [%s]: expected exit %s, got %s\n' "$label" "$expected" "$rc" >&2
    cat "${tmp_root}/out" "${tmp_root}/err" >&2
    exit 1
  fi
  printf 'PASS [%s]\n' "$label"
}

# 1. Clean architecture README edit and durable ADR pass (GREEN).
clean_dir="$(init_repo clean)"
printf '\n## Invariants\n\nAll writes are idempotent.\n' >>"${clean_dir}/go/internal/demo/README.md"
printf '# ADR 001\n\nDurable decision.\n' >"${clean_dir}/docs/public/decisions/001-demo.md"
git -C "${clean_dir}" add . && git -C "${clean_dir}" commit -q -m "clean docs"
run_case "clean README and ADR pass" 0 "${clean_dir}"
run_case "clean README and ADR pass in --files mode" 0 "${clean_dir}" --files go/internal/demo/README.md docs/public/decisions/001-demo.md

# 2. New file under docs/internal/evidence/ fails (RED).
ev_dir="$(init_repo new-evidence)"
printf '# PR shim\n\n## Summary\n\nMeasured locally.\n' >"${ev_dir}/docs/internal/evidence/1234-shim.md"
git -C "${ev_dir}" add . && git -C "${ev_dir}" commit -q -m "add evidence"
run_case "new docs/internal/evidence file rejected" 1 "${ev_dir}"
run_case "new docs/internal/evidence file rejected in --files mode" 1 "${ev_dir}" --files docs/internal/evidence/1234-shim.md

# 3. New file under docs/internal/arbiter/ fails (RED).
arb_dir="$(init_repo new-arbiter)"
mkdir -p "${arb_dir}/docs/internal/arbiter"
printf '# Ruling\n' >"${arb_dir}/docs/internal/arbiter/1234-ruling.md"
git -C "${arb_dir}" add . && git -C "${arb_dir}" commit -q -m "add arbiter file"
run_case "new docs/internal/arbiter file rejected" 1 "${arb_dir}"
run_case "new docs/internal/arbiter file rejected in --files mode" 1 "${arb_dir}" --files docs/internal/arbiter/1234-ruling.md

# 4. New file under docs/superpowers/ and docs/plans/ fails (RED).
plan_dir="$(init_repo new-plan)"
mkdir -p "${plan_dir}/docs/superpowers" "${plan_dir}/docs/plans"
printf '# Scratch\n' >"${plan_dir}/docs/superpowers/scratch.md"
printf '# Plan\n' >"${plan_dir}/docs/plans/scratch.md"
git -C "${plan_dir}" add . && git -C "${plan_dir}" commit -q -m "add plans"
run_case "new docs/superpowers and docs/plans rejected" 1 "${plan_dir}"

# 5. New go/**/evidence-*.md fails (RED).
go_ev_dir="$(init_repo go-evidence)"
printf '# Local proof\n' >"${go_ev_dir}/go/internal/demo/evidence-1234-proof.md"
git -C "${go_ev_dir}" add . && git -C "${go_ev_dir}" commit -q -m "add go evidence"
run_case "new go/**/evidence-*.md rejected" 1 "${go_ev_dir}"
run_case "new go/**/evidence-*.md rejected in --files mode" 1 "${go_ev_dir}" --files go/internal/demo/evidence-1234-proof.md

# 6. Appending Performance/No-Regression/Observability markers to go/**/README.md fails (RED).
marker_dir="$(init_repo go-markers)"
printf '\nNo-Regression Evidence (#1234): unchanged query shape.\n' >>"${marker_dir}/go/internal/demo/README.md"
git -C "${marker_dir}" add . && git -C "${marker_dir}" commit -q -m "append marker"
run_case "PR marker added to go/**/README.md rejected" 1 "${marker_dir}"
run_case "PR marker added to go/**/README.md rejected in --files mode" 1 "${marker_dir}" --files go/internal/demo/README.md

# 6b. Bolded Markdown PR marker in go/**/README.md also fails (RED).
bold_dir="$(init_repo go-bold-markers)"
printf '\n- **Performance Evidence:** 12ms -> 6ms.\n' >>"${bold_dir}/go/internal/demo/README.md"
git -C "${bold_dir}" add . && git -C "${bold_dir}" commit -q -m "append bold marker"
run_case "bolded PR marker in go/**/README.md rejected" 1 "${bold_dir}"
run_case "bolded PR marker in go/**/README.md rejected in --files mode" 1 "${bold_dir}" --files go/internal/demo/README.md

# 6c. Renaming (git mv) into a banned path or moving a marker file into go/**/README.md fails (RED).
mv_dir="$(init_repo rename-bypass)"
printf '# Scratch note\n' >"${mv_dir}/docs/public/decisions/tmp-note.md"
printf '# Demo\n\nNo-Regression Evidence: old note.\n' >"${mv_dir}/docs/public/decisions/tmp-marker.md"
git -C "${mv_dir}" add . && git -C "${mv_dir}" commit -q -m "seed rename sources"
git -C "${mv_dir}" mv docs/public/decisions/tmp-note.md docs/internal/evidence/9999-moved.md
git -C "${mv_dir}" mv -f docs/public/decisions/tmp-marker.md go/internal/demo/README.md
git -C "${mv_dir}" commit -q -m "rename into banned path and go README"
run_case "git mv into banned path and go README rejected" 1 "${mv_dir}"

# 7. Deleting legacy evidence files passes cleanly (GREEN).
del_dir="$(init_repo delete-legacy)"
git -C "${del_dir}" rm -q docs/internal/evidence/legacy.md
git -C "${del_dir}" commit -q -m "remove legacy evidence"
run_case "deleting legacy evidence file passes" 0 "${del_dir}"

# 8. GitHub pull_request merge ref (2-parent merge commit) catches PR violation (RED).
merge_dir="$(init_repo pr-merge-ref)"
git -C "${merge_dir}" checkout -q -b pr-branch
printf '# PR note\n' >"${merge_dir}/docs/internal/evidence/9999-pr.md"
git -C "${merge_dir}" add . && git -C "${merge_dir}" commit -q -m "pr commit"
git -C "${merge_dir}" checkout -q -
printf 'main moved\n' >"${merge_dir}/main.txt"
git -C "${merge_dir}" add . && git -C "${merge_dir}" commit -q -m "main advances"
git -C "${merge_dir}" merge -q --no-ff pr-branch -m "synthetic merge ref"
rc=0
GITHUB_EVENT_NAME=pull_request \
  ESHU_NO_EPHEMERAL_DOCS_REPO_ROOT="${merge_dir}" \
  bash "${verifier}" >"${tmp_root}/out" 2>"${tmp_root}/err" || rc=$?
if [ "$rc" -ne 1 ]; then
  printf 'FAIL [pull_request merge ref catches new evidence]: expected 1, got %s\n' "$rc" >&2
  cat "${tmp_root}/out" "${tmp_root}/err" >&2
  exit 1
fi
printf 'PASS [pull_request merge ref catches new evidence]\n'

assert_err_contains() {
  local label="$1" needle="$2"
  if ! rg --no-config -Fq -- "$needle" "${tmp_root}/err"; then
    printf 'FAIL [%s]: stderr missing expected substring: %s\n' "$label" "$needle" >&2
    cat "${tmp_root}/err" >&2
    exit 1
  fi
}

# 9. Stray proof/evidence/prep/numbered-issue Markdown files in go/ fail (RED), while testdata/ passes (GREEN).
go_stray_dir="$(init_repo go-stray)"
printf '# Cost\n' >"${go_stray_dir}/go/internal/demo/COST_EVIDENCE.md"
git -C "${go_stray_dir}" add . && git -C "${go_stray_dir}" commit -q -m "add uppercase evidence"
run_case "go COST_EVIDENCE.md rejected" 1 "${go_stray_dir}"
assert_err_contains "go COST_EVIDENCE.md named" "go/internal/demo/COST_EVIDENCE.md"
run_case "go COST_EVIDENCE.md rejected in --files mode" 1 "${go_stray_dir}" --files go/internal/demo/COST_EVIDENCE.md

go_proof_dir="$(init_repo go-proof)"
printf '# Proof\n' >"${go_proof_dir}/go/internal/demo/consolidation-proof.md"
printf '# Prep\n' >"${go_proof_dir}/go/internal/demo/EXTRACTION_PREP.md"
printf '# Issue dump\n' >"${go_proof_dir}/go/internal/demo/10658-failure.md"
git -C "${go_proof_dir}" add . && git -C "${go_proof_dir}" commit -q -m "add proof prep issue dump"
run_case "go proof/prep/numbered dump rejected" 1 "${go_proof_dir}"
assert_err_contains "go proof named" "go/internal/demo/consolidation-proof.md"
assert_err_contains "go prep named" "go/internal/demo/EXTRACTION_PREP.md"
assert_err_contains "go numbered dump named" "go/internal/demo/10658-failure.md"
run_case "go proof rejected in --files mode" 1 "${go_proof_dir}" --files go/internal/demo/consolidation-proof.md
run_case "go prep rejected in --files mode" 1 "${go_proof_dir}" --files go/internal/demo/EXTRACTION_PREP.md
run_case "go numbered dump rejected in --files mode" 1 "${go_proof_dir}" --files go/internal/demo/10658-failure.md

go_td_dir="$(init_repo go-testdata)"
mkdir -p "${go_td_dir}/go/internal/demo/testdata"
printf '# Fixture\n\n## Evidence\n' >"${go_td_dir}/go/internal/demo/testdata/8874-fixture.md"
git -C "${go_td_dir}" add . && git -C "${go_td_dir}" commit -q -m "add testdata fixture"
run_case "go testdata fixture passes" 0 "${go_td_dir}"
run_case "go testdata fixture passes in --files mode" 0 "${go_td_dir}" --files go/internal/demo/testdata/8874-fixture.md

# 10. Raw .sql packets, fork rulings, and implementation plans in docs/internal/ fail (RED).
int_slop_dir="$(init_repo internal-slop)"
mkdir -p "${int_slop_dir}/docs/internal/design"
printf 'SELECT 1;\n' >"${int_slop_dir}/docs/internal/design/11075-a2-packet.sql"
printf '# Fork rulings\n' >"${int_slop_dir}/docs/internal/design/10882-fork-rulings.md"
printf '# Plan\n' >"${int_slop_dir}/docs/internal/security-implementation-plan.md"
git -C "${int_slop_dir}" add . && git -C "${int_slop_dir}" commit -q -m "add internal slop"
run_case "internal sql/fork-ruling/plan rejected" 1 "${int_slop_dir}"
assert_err_contains "internal sql named" "docs/internal/design/11075-a2-packet.sql"
assert_err_contains "internal fork-ruling named" "docs/internal/design/10882-fork-rulings.md"
assert_err_contains "internal plan named" "docs/internal/security-implementation-plan.md"
run_case "internal sql rejected in --files mode" 1 "${int_slop_dir}" --files docs/internal/design/11075-a2-packet.sql
run_case "internal fork-ruling rejected in --files mode" 1 "${int_slop_dir}" --files docs/internal/design/10882-fork-rulings.md
run_case "internal plan rejected in --files mode" 1 "${int_slop_dir}" --files docs/internal/security-implementation-plan.md

# 11. Appending PR-dump H2 headings to go/**/*.md or docs/public/**/*.md fails (RED); generated & durable headings pass (GREEN).
pub_dump_dir="$(init_repo pub-dump)"
mkdir -p "${pub_dump_dir}/docs/public/reference"
printf '# Cypher Perf\n\n## Evidence Notes\n\nIssue #3567 details.\n' >"${pub_dump_dir}/docs/public/reference/cypher.md"
git -C "${pub_dump_dir}" add . && git -C "${pub_dump_dir}" commit -q -m "add public evidence notes"
run_case "docs/public Evidence Notes H2 rejected" 1 "${pub_dump_dir}"
run_case "docs/public Evidence Notes H2 rejected in --files mode" 1 "${pub_dump_dir}" --files docs/public/reference/cypher.md

pub_clean_dir="$(init_repo pub-clean-h2)"
mkdir -p "${pub_clean_dir}/docs/public/reference"
printf '# Model\n\n## Evidence model\n\nDurable explanation.\n' >"${pub_clean_dir}/docs/public/reference/model.md"
git -C "${pub_clean_dir}" add . && git -C "${pub_clean_dir}" commit -q -m "add durable public heading"
run_case "docs/public durable Evidence model H2 passes" 0 "${pub_clean_dir}"
run_case "docs/public durable Evidence model H2 passes in --files mode" 0 "${pub_clean_dir}" --files docs/public/reference/model.md

go_h2_dir="$(init_repo go-issue-h2)"
printf '\n## Deferred backfill tuning (#5096)\n\nRan locally.\n' >>"${go_h2_dir}/go/internal/demo/README.md"
git -C "${go_h2_dir}" add . && git -C "${go_h2_dir}" commit -q -m "add issue H2"
run_case "go issue-numbered H2 rejected" 1 "${go_h2_dir}"
run_case "go issue-numbered H2 rejected in --files mode" 1 "${go_h2_dir}" --files go/internal/demo/README.md

pub_gen_dir="$(init_repo pub-generated)"
mkdir -p "${pub_gen_dir}/docs/public/reference/generated"
printf '# Replay Coverage\n\n## Case (#1234)\n' >"${pub_gen_dir}/docs/public/reference/generated/replay.md"
git -C "${pub_gen_dir}" add . && git -C "${pub_gen_dir}" commit -q -m "add generated reference"
run_case "docs/public/reference/generated passes" 0 "${pub_gen_dir}"
run_case "docs/public/reference/generated passes in --files mode" 0 "${pub_gen_dir}" --files docs/public/reference/generated/replay.md

# 12. Appending PR evidence markers to docs/public/**/*.md fails (RED), while telemetry-coverage tables pass (GREEN).
pub_marker_dir="$(init_repo pub-markers)"
mkdir -p "${pub_marker_dir}/docs/public/reference"
printf '# MCP Reference\n\nNo-Regression Evidence (#7726): benchmark unchanged.\n' >"${pub_marker_dir}/docs/public/reference/mcp-reference.md"
git -C "${pub_marker_dir}" add . && git -C "${pub_marker_dir}" commit -q -m "add public pr marker"
run_case "PR marker added to docs/public rejected" 1 "${pub_marker_dir}"
run_case "PR marker added to docs/public rejected in --files mode" 1 "${pub_marker_dir}" --files docs/public/reference/mcp-reference.md

pub_tel_dir="$(init_repo pub-telemetry-coverage)"
mkdir -p "${pub_tel_dir}/docs/internal/observability"
printf '# Telemetry Coverage\n\n| stage | No-Observability-Change: covered by parent |\n' >"${pub_tel_dir}/docs/internal/observability/telemetry-coverage.md"
git -C "${pub_tel_dir}" add . && git -C "${pub_tel_dir}" commit -q -m "add telemetry coverage table row"
run_case "docs/internal/observability/telemetry-coverage passes" 0 "${pub_tel_dir}"
run_case "docs/internal/observability/telemetry-coverage passes in --files mode" 0 "${pub_tel_dir}" --files docs/internal/observability/telemetry-coverage.md

pub_vacated_tel_dir="$(init_repo pub-vacated-telemetry-coverage)"
mkdir -p "${pub_vacated_tel_dir}/docs/public/observability"
printf '# Stale Telemetry\n\nNo-Observability-Change: leaked into public\nFixed in review round 2.\n' >"${pub_vacated_tel_dir}/docs/public/observability/telemetry-coverage.md"
git -C "${pub_vacated_tel_dir}" add . && git -C "${pub_vacated_tel_dir}" commit -q -m "add marker and review round at vacated telemetry path"
run_case "vacated docs/public/observability/telemetry-coverage rejected" 1 "${pub_vacated_tel_dir}"
assert_err_contains "vacated telemetry path PR marker rejected" "added PR evidence marker"
assert_err_contains "vacated telemetry path review round rejected" "added code-review round annotation"
run_case "vacated docs/public/observability/telemetry-coverage rejected in --files mode" 1 "${pub_vacated_tel_dir}" --files docs/public/observability/telemetry-coverage.md
assert_err_contains "vacated telemetry path PR marker rejected in --files mode" "added PR evidence marker"
assert_err_contains "vacated telemetry path review round rejected in --files mode" "added code-review round annotation"

pub_env_dir="$(init_repo pub-env-registry)"
mkdir -p "${pub_env_dir}/docs/public/reference/env-registry"
printf '# Runtime\n\n| `ESHU_EXAMPLE` | No-Regression Evidence: generated from code |\n' >"${pub_env_dir}/docs/public/reference/env-registry/runtime-and-storage.md"
git -C "${pub_env_dir}" add . && git -C "${pub_env_dir}" commit -q -m "add generated env-registry page with leaked evidence marker"
run_case "docs/public/reference/env-registry with PR evidence marker rejected" 1 "${pub_env_dir}"
run_case "docs/public/reference/env-registry with PR evidence marker rejected in --files mode" 1 "${pub_env_dir}" --files docs/public/reference/env-registry/runtime-and-storage.md

# 13. Adding code-review round annotations (`review round <N>`, case-insensitive) to docs/public/**/*.md fails (RED), while generated/internal docs pass (GREEN).
pub_rr_dir="$(init_repo pub-review-round)"
mkdir -p "${pub_rr_dir}/docs/public/reference"
printf '# Guard\n\nFixed in review round 2 P1 after audit.\n' >"${pub_rr_dir}/docs/public/reference/guard.md"
git -C "${pub_rr_dir}" add . && git -C "${pub_rr_dir}" commit -q -m "add review round shorthand to public doc"
run_case "review round annotation in docs/public rejected" 1 "${pub_rr_dir}"
assert_err_contains "review round file named" "docs/public/reference/guard.md"
run_case "review round annotation in docs/public rejected in --files mode" 1 "${pub_rr_dir}" --files docs/public/reference/guard.md

pub_rr_case_dir="$(init_repo pub-review-round-case)"
mkdir -p "${pub_rr_case_dir}/docs/public/operate"
printf '# Ops\n\nAddressed in Review Round 10.\n' >"${pub_rr_case_dir}/docs/public/operate/ops.md"
git -C "${pub_rr_case_dir}" add . && git -C "${pub_rr_case_dir}" commit -q -m "add uppercase review round shorthand to public doc"
run_case "uppercase Review Round annotation in docs/public rejected" 1 "${pub_rr_case_dir}"
run_case "uppercase Review Round annotation in docs/public rejected in --files mode" 1 "${pub_rr_case_dir}" --files docs/public/operate/ops.md

pub_rr_sep_dir="$(init_repo pub-review-round-separators)"
mkdir -p "${pub_rr_sep_dir}/docs/public/operate"
printf '# Hyphen\n\nAddressed in review-round 2.\n' >"${pub_rr_sep_dir}/docs/public/operate/hyphen.md"
printf '# Underscore\n\nAddressed in review_round 3.\n' >"${pub_rr_sep_dir}/docs/public/operate/underscore.md"
git -C "${pub_rr_sep_dir}" add . && git -C "${pub_rr_sep_dir}" commit -q -m "add hyphen and underscore review round variants to public doc"
run_case "hyphen/underscore review-round variants in docs/public rejected" 1 "${pub_rr_sep_dir}"
assert_err_contains "hyphen review-round file named" "docs/public/operate/hyphen.md"
assert_err_contains "underscore review_round file named" "docs/public/operate/underscore.md"
run_case "hyphen review-round variant rejected in --files mode" 1 "${pub_rr_sep_dir}" --files docs/public/operate/hyphen.md
run_case "underscore review_round variant rejected in --files mode" 1 "${pub_rr_sep_dir}" --files docs/public/operate/underscore.md

pub_rr_ok_dir="$(init_repo pub-review-round-exempt)"
mkdir -p "${pub_rr_ok_dir}/docs/public/reference/generated" "${pub_rr_ok_dir}/docs/internal/design"
printf '# Generated\n\nNotes from review round 2.\n' >"${pub_rr_ok_dir}/docs/public/reference/generated/out.md"
printf '# Internal\n\nNotes from review round 2.\n' >"${pub_rr_ok_dir}/docs/internal/design/note.md"
git -C "${pub_rr_ok_dir}" add . && git -C "${pub_rr_ok_dir}" commit -q -m "add review round note to generated and internal docs"
run_case "review round annotation in generated/internal docs passes" 0 "${pub_rr_ok_dir}"
run_case "review round annotation in generated/internal docs passes in --files mode" 0 "${pub_rr_ok_dir}" --files docs/public/reference/generated/out.md docs/internal/design/note.md

# 14. Raw tracker references added to a public metric catalog fail (RED); the
#     same text elsewhere in docs/public and a Markdown anchor pass (GREEN).
ref_dir="$(init_repo metric-catalog-ref)"
mkdir -p "${ref_dir}/docs/public/reference/telemetry"
printf '# Metrics\n\n| Metric | Use |\n| --- | --- |\n| `eshu_dp_demo_total` | Demo volume. |\n' >"${ref_dir}/docs/public/reference/telemetry/metrics-demo.md"
git -C "${ref_dir}" add . && git -C "${ref_dir}" commit -q -m "seed catalog"
printf '| `eshu_dp_demo_seconds` | Demo latency (#7047). |\n' >>"${ref_dir}/docs/public/reference/telemetry/metrics-demo.md"
git -C "${ref_dir}" add . && git -C "${ref_dir}" commit -q -m "add tracker reference"
run_case "tracker reference in metric catalog rejected" 1 "${ref_dir}"
assert_err_contains "tracker reference file named" "docs/public/reference/telemetry/metrics-demo.md"
run_case "tracker reference in metric catalog rejected in --files mode" 1 "${ref_dir}" --files docs/public/reference/telemetry/metrics-demo.md

ref_q_dir="$(init_repo metric-catalog-qualified-ref)"
mkdir -p "${ref_q_dir}/docs/public/reference/telemetry"
printf '# Metrics\n\nSee eshu-hq/eshu#8877 for the cutover.\n' >"${ref_q_dir}/docs/public/reference/telemetry/metrics.md"
git -C "${ref_q_dir}" add . && git -C "${ref_q_dir}" commit -q -m "add qualified tracker reference"
run_case "qualified tracker reference in metric catalog rejected" 1 "${ref_q_dir}"

ref_ok_dir="$(init_repo metric-catalog-ref-exempt)"
mkdir -p "${ref_ok_dir}/docs/public/reference/telemetry" "${ref_ok_dir}/docs/public/releases" "${ref_ok_dir}/docs/public/decisions"
printf '# Metrics\n\nSee [logs](logs.md#field-1234) for details.\n' >"${ref_ok_dir}/docs/public/reference/telemetry/metrics.md"
printf '# Changelog\n\n- Fixed in #7047.\n' >"${ref_ok_dir}/CHANGELOG.md"
printf '# Release v0.1.0\n\nShipped in #7047.\n' >"${ref_ok_dir}/docs/public/releases/v0.1.0.md"
printf '# ADR 001\n\nDecided in #7047.\n' >"${ref_ok_dir}/docs/public/decisions/adr-001.md"
git -C "${ref_ok_dir}" add . && git -C "${ref_ok_dir}" commit -q -m "anchor and allowlisted changelog/release/decision references"
run_case "anchor and allowlisted changelog/release/decision references pass" 0 "${ref_ok_dir}"
run_case "anchor and allowlisted changelog/release/decision references pass in --files mode" 0 "${ref_ok_dir}" --files docs/public/reference/telemetry/metrics.md CHANGELOG.md docs/public/releases/v0.1.0.md docs/public/decisions/adr-001.md

# 15. Public docs (including env-registry/), root *.md (excluding CHANGELOG.md),
#     and go/**/*.md reject raw tracker references and AI-workflow jargon.
leak_dir="$(init_repo public-and-root-leaks)"
mkdir -p "${leak_dir}/docs/public/reference/env-registry" "${leak_dir}/docs/public/operate"
printf '# Env\n\nFails startup (ruling a9-143.1).\n' >"${leak_dir}/docs/public/reference/env-registry/runtime.md"
printf '# Ops\n\nFixed in #7047 during Wave 2.\n' >"${leak_dir}/docs/public/operate/ops.md"
printf '# Root\n\nSee https://github.com/eshu-hq/eshu/issues/9999 for details.\n' >"${leak_dir}/RELEASING.md"
git -C "${leak_dir}" add . && git -C "${leak_dir}" commit -q -m "add leaks in env-registry, ops, and root doc"
run_case "leaks in env-registry, public ops, and root doc rejected" 1 "${leak_dir}"
assert_err_contains "env-registry leak named" "docs/public/reference/env-registry/runtime.md"
assert_err_contains "ops leak named" "docs/public/operate/ops.md"
assert_err_contains "root doc leak named" "RELEASING.md"
run_case "leaks rejected in --files mode" 1 "${leak_dir}" --files docs/public/reference/env-registry/runtime.md docs/public/operate/ops.md RELEASING.md

# 16. Column-0 tracker refs (`#12345`, `eshu-hq/eshu#12345`), 6-digit refs
#     (`#123456`), and 1-2 digit qualified satellite refs (`eshu-hq/eshu-api#12`)
#     must be rejected in both git-diff mode and --files mode.
col0_dir="$(init_repo col0-and-6digit-refs)"
mkdir -p "${col0_dir}/docs/public/operate"
printf '# Col0 Bare\n\n#12345 tracks this.\n' >"${col0_dir}/docs/public/operate/col0-bare.md"
printf '# Col0 Qual\n\neshu-hq/eshu#12345 tracks this.\n' >"${col0_dir}/docs/public/operate/col0-qual.md"
printf '# Six Digit\n\nTracked in #123456.\n' >"${col0_dir}/docs/public/operate/six-digit.md"
printf '# Short Satellite\n\nTracked in eshu-hq/eshu-api#12.\n' >"${col0_dir}/docs/public/operate/sat-short.md"
git -C "${col0_dir}" add . && git -C "${col0_dir}" commit -q -m "add col0, 6-digit, and short satellite tracker refs"
run_case "col0, 6-digit, and short satellite refs rejected in git-diff mode" 1 "${col0_dir}"
assert_err_contains "col0 bare ref named" "docs/public/operate/col0-bare.md"
assert_err_contains "col0 qualified ref named" "docs/public/operate/col0-qual.md"
assert_err_contains "6-digit ref named" "docs/public/operate/six-digit.md"
assert_err_contains "short satellite ref named" "docs/public/operate/sat-short.md"
run_case "col0 bare ref rejected in --files mode" 1 "${col0_dir}" --files docs/public/operate/col0-bare.md
run_case "col0 qualified ref rejected in --files mode" 1 "${col0_dir}" --files docs/public/operate/col0-qual.md
run_case "6-digit ref rejected in --files mode" 1 "${col0_dir}" --files docs/public/operate/six-digit.md
run_case "short satellite ref rejected in --files mode" 1 "${col0_dir}" --files docs/public/operate/sat-short.md

# 17. Public-hygiene enforcement wired via verify-public-hygiene.sh:
#     newly added internal codes (B-7, C-14, PR-A1, R-15, Ifa P3, Odù) and raw
#     #8875 tracker refs fail on public docs, dashboards, workflow name: lines,
#     and CI gate name: lines in both diff and --files modes.
hyg_pub_dir="$(init_repo public-hygiene-codes)"
mkdir -p \
  "${hyg_pub_dir}/docs/public/guides" \
  "${hyg_pub_dir}/docs/dashboards" \
  "${hyg_pub_dir}/.github/workflows" \
  "${hyg_pub_dir}/specs/ci/gates.d"
printf '# Guide\n\nCovers B-7, C-14, PR-A1, R-15, Ifa P3, Odù, and #8875.\n' >"${hyg_pub_dir}/docs/public/guides/codes.md"
printf '{"title": "Panel (C-14, #8875)"}\n' >"${hyg_pub_dir}/docs/dashboards/overview.json"
printf 'name: Ifa P3 Workflow\non: [push]\n' >"${hyg_pub_dir}/.github/workflows/ci.yml"
printf 'version: v1\ngates:\n  - id: demo\n    name: B-7 Odù Gate (#8875)\n' >"${hyg_pub_dir}/specs/ci/gates.d/gates-01.yaml"
git -C "${hyg_pub_dir}" add . && git -C "${hyg_pub_dir}" commit -q -m "add cryptic codes across public surfaces"
run_case "public-hygiene leaks rejected in git-diff mode" 1 "${hyg_pub_dir}"
assert_err_contains "public doc leak named" "docs/public/guides/codes.md"
assert_err_contains "dashboard leak named" "docs/dashboards/overview.json"
assert_err_contains "workflow name leak named" ".github/workflows/ci.yml"
assert_err_contains "gate name leak named" "specs/ci/gates.d/gates-01.yaml"
run_case "public doc cryptic codes rejected in --files mode" 1 "${hyg_pub_dir}" --files docs/public/guides/codes.md
run_case "dashboard cryptic codes rejected in --files mode" 1 "${hyg_pub_dir}" --files docs/dashboards/overview.json
run_case "workflow name cryptic codes rejected in --files mode" 1 "${hyg_pub_dir}" --files .github/workflows/ci.yml
run_case "gate name cryptic codes rejected in --files mode" 1 "${hyg_pub_dir}" --files specs/ci/gates.d/gates-01.yaml

# 18. Public-hygiene allowed exceptions pass (GREEN):
#     CSS hex colors, releases/, decisions/, and a single 1-sentence Odù
#     historical origin note on docs/public/concepts/conformance-and-testing.md.
hyg_ok_dir="$(init_repo public-hygiene-allowed)"
mkdir -p \
  "${hyg_ok_dir}/docs/public/concepts" \
  "${hyg_ok_dir}/docs/public/guides" \
  "${hyg_ok_dir}/docs/public/releases" \
  "${hyg_ok_dir}/docs/public/decisions" \
  "${hyg_ok_dir}/docs/dashboards" \
  "${hyg_ok_dir}/.github/workflows" \
  "${hyg_ok_dir}/specs/ci/gates.d"
printf '# Style\n\nPalette: `color: #123456;`, `#fff`, `color: #333;`.\n' >"${hyg_ok_dir}/docs/public/guides/style.md"
printf '# Conformance and Testing\n\nHistorically, scenarios were called Odù.\n' >"${hyg_ok_dir}/docs/public/concepts/conformance-and-testing.md"
printf '# Release v1.0\n\nMentions B-7, C-14, Odù, #8875.\n' >"${hyg_ok_dir}/docs/public/releases/v1.0.md"
printf '# ADR 002\n\nMentions PR-A1, R-15, Ifa P3, #8875.\n' >"${hyg_ok_dir}/docs/public/decisions/002-adr.md"
printf '{"color": "#123456", "title": "Overview"}\n' >"${hyg_ok_dir}/docs/dashboards/overview.json"
printf 'name: Clean CI\non: [push]\n' >"${hyg_ok_dir}/.github/workflows/ci.yml"
printf 'version: v1\ngates:\n  - id: demo\n    name: Clean verification gate\n' >"${hyg_ok_dir}/specs/ci/gates.d/gates-01.yaml"
git -C "${hyg_ok_dir}" add . && git -C "${hyg_ok_dir}" commit -q -m "add clean surfaces and allowed exceptions"
run_case "public-hygiene clean surfaces and exceptions pass in diff mode" 0 "${hyg_ok_dir}"
run_case "public-hygiene clean surfaces and exceptions pass in --files mode" 0 "${hyg_ok_dir}" --files \
  docs/public/guides/style.md \
  docs/public/concepts/conformance-and-testing.md \
  docs/public/releases/v1.0.md \
  docs/public/decisions/002-adr.md \
  docs/dashboards/overview.json \
  .github/workflows/ci.yml \
  specs/ci/gates.d/gates-01.yaml

printf 'test-verify-no-ephemeral-docs: all cases passed\n'

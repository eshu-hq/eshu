#!/usr/bin/env bash
# Regression and seeded-violation tests for scripts/verify-performance-evidence.sh
# (PR-body enforcement; tracked files must NOT satisfy the gate).
set -euo pipefail

repo_root="$(cd "$(dirname "$0")/../.." && pwd)"
verifier="${repo_root}/scripts/verify-performance-evidence.sh"

tmp_root="$(mktemp -d)"
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES
unset ESHU_PERFORMANCE_EVIDENCE_BASE ESHU_PERFORMANCE_EVIDENCE_PR_BODY ESHU_PERFORMANCE_EVIDENCE_PR_BODY_FILE GITHUB_EVENT_NAME GITHUB_BASE_REF
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT

init_repo() {
  local dir="${tmp_root}/$1"
  mkdir -p "${dir}/go/internal/reducer" "${dir}/docs/internal/evidence"
  git -C "${dir}" init -q
  git -C "${dir}" config user.email "test@example.invalid"
  git -C "${dir}" config user.name "Eshu Test"
  cat >"${dir}/go/internal/reducer/worker.go" <<'GO'
package reducer

func Run() int { return 1 }
GO
  git -C "${dir}" add .
  git -C "${dir}" commit -q -m "initial"
  printf '%s\n' "${dir}"
}

expect_rc() {
  local label="$1" want="$2"
  shift 2
  local rc=0
  "$@" >"${tmp_root}/out" 2>"${tmp_root}/err" || rc=$?
  if [ "$rc" -ne "$want" ]; then
    printf 'FAIL [%s]: want exit %s, got %s\n' "$label" "$want" "$rc" >&2
    cat "${tmp_root}/out" "${tmp_root}/err" >&2
    exit 1
  fi
  printf 'PASS [%s]\n' "$label"
}

# 1. Hot-path change with empty PR body fails (RED).
hot_dir="$(init_repo hot)"
cat >"${hot_dir}/go/internal/reducer/worker.go" <<'GO'
package reducer

func Run() int { return 2 }
GO
git -C "${hot_dir}" add . && git -C "${hot_dir}" commit -q -m "change reducer"
empty_body="${tmp_root}/empty.md"
printf 'Refs #1234.\n\nJust a summary.\n' >"${empty_body}"
expect_rc "hot change with empty PR body fails" 1 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${hot_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~1 \
  bash "${verifier}" --pr-body "${empty_body}"

# 2. Hot-path change with markers ONLY in tracked markdown file still fails when PR body lacks them (RED).
printf 'Performance Evidence: 10ms -> 5ms\nObservability Evidence: metric x\n' >"${hot_dir}/go/internal/reducer/README.md"
git -C "${hot_dir}" add . && git -C "${hot_dir}" commit -q -m "add tracked marker"
expect_rc "tracked markdown marker does not satisfy PR-body gate" 1 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${hot_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~2 \
  bash "${verifier}" --pr-body "${empty_body}"

# 3. Hot-path change with both markers in --pr-body passes (GREEN).
good_body="${tmp_root}/good.md"
cat >"${good_body}" <<'MD'
Refs #1234.

No-Regression Evidence: unit bench unchanged at 1.2ms on Postgres 16.
No-Observability-Change: existing eshu_dp_reducer_items_total covers this path.
MD
expect_rc "hot change with both markers in --pr-body passes" 0 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${hot_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~2 \
  bash "${verifier}" --pr-body "${good_body}"

# 4. Hot-path change with both markers in ESHU_PERFORMANCE_EVIDENCE_PR_BODY env var passes (GREEN).
expect_rc "hot change with env PR body passes" 0 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${hot_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~2 \
  ESHU_PERFORMANCE_EVIDENCE_PR_BODY="$(cat "${good_body}")" \
  bash "${verifier}"

# 5. Missing observability marker fails (RED).
perf_only="${tmp_root}/perf-only.md"
printf 'Performance Evidence: 10ms -> 4ms\n' >"${perf_only}"
expect_rc "missing observability marker fails" 1 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${hot_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~2 \
  bash "${verifier}" --pr-body "${perf_only}"

# 6. Non-PR event (push to main) with empty env PR body skips cleanly (GREEN).
expect_rc "non-PR event with empty env PR body skips cleanly" 0 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${hot_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~2 \
  GITHUB_EVENT_NAME=push ESHU_PERFORMANCE_EVIDENCE_PR_BODY="" \
  bash "${verifier}"

# 7. PR event with empty env PR body fails closed (RED).
expect_rc "PR event with empty env PR body fails closed" 1 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${hot_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~2 \
  GITHUB_EVENT_NAME=pull_request ESHU_PERFORMANCE_EVIDENCE_PR_BODY="" \
  bash "${verifier}"

# 8. Bolded Markdown markers in PR body pass (GREEN).
bold_body="${tmp_root}/bold.md"
cat >"${bold_body}" <<'MD'
Refs #1234.

- **Performance Evidence:** 12ms -> 6ms on Postgres 16.
- **No-Observability-Change**: existing reducer counters cover this path.
MD
expect_rc "bolded Markdown markers in PR body pass" 0 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${hot_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~2 \
  bash "${verifier}" --pr-body "${bold_body}"

# 9. Comment-only change passes even with empty PR body (GREEN).
comment_dir="$(init_repo comment-only)"
cat >"${comment_dir}/go/internal/reducer/worker.go" <<'GO'
// Clarify comment only.
package reducer

func Run() int { return 1 }
GO
git -C "${comment_dir}" add . && git -C "${comment_dir}" commit -q -m "comment only"
expect_rc "comment-only hot file passes" 0 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${comment_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~1 \
  bash "${verifier}" --pr-body "${empty_body}"

# 10. PR merge ref with stale base SHA does not blame PR for hot commits on main (GREEN).
merge_dir="$(init_repo merge-ref-stale-base)"
stale_base="$(git -C "${merge_dir}" rev-parse HEAD)"
git -C "${merge_dir}" checkout -q -b docs-pr
printf '# Docs only\n' >"${merge_dir}/README.md"
git -C "${merge_dir}" add . && git -C "${merge_dir}" commit -q -m "docs only PR"
git -C "${merge_dir}" checkout -q -
cat >"${merge_dir}/go/internal/reducer/worker.go" <<'GO'
package reducer

func Run() int { return 99 }
GO
git -C "${merge_dir}" add . && git -C "${merge_dir}" commit -q -m "main hot commit"
git -C "${merge_dir}" merge -q --no-ff docs-pr -m "synthetic GitHub merge ref"
expect_rc "PR merge ref ignores hot commits landed on main after stale base SHA" 0 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${merge_dir}" \
  ESHU_PERFORMANCE_EVIDENCE_BASE="${stale_base}" \
  GITHUB_EVENT_NAME=pull_request \
  ESHU_PERFORMANCE_EVIDENCE_PR_BODY="plain docs PR body" \
  bash "${verifier}"

# 11. Retired go/internal/storage/neo4j/*.go path no longer triggers hot-path gate (GREEN).
neo4j_dir="$(init_repo retired-neo4j-dir)"
mkdir -p "${neo4j_dir}/go/internal/storage/neo4j"
cat >"${neo4j_dir}/go/internal/storage/neo4j/stub.go" <<'GO'
package neo4j
GO
git -C "${neo4j_dir}" add . && git -C "${neo4j_dir}" commit -q -m "add retired neo4j path"
expect_rc "retired go/internal/storage/neo4j path does not trigger hot-path gate" 0 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${neo4j_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~1 \
  bash "${verifier}" --pr-body "${empty_body}"

# 12. Moved reducer wiring under go/internal/app/reducer/** triggers hot-path gate (RED without markers, GREEN with markers).
app_reducer_dir="$(init_repo app-reducer-hot)"
mkdir -p "${app_reducer_dir}/go/internal/app/reducer/handlers"
cat >"${app_reducer_dir}/go/internal/app/reducer/handlers/read_models_wiring.go" <<'GO'
package handlers

func WireReadModels() int { return 1 }
GO
git -C "${app_reducer_dir}" add . && git -C "${app_reducer_dir}" commit -q -m "add app/reducer handler wiring"
expect_rc "go/internal/app/reducer subpackage fails without performance/observability markers" 1 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${app_reducer_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~1 \
  bash "${verifier}" --pr-body "${empty_body}"
expect_rc "go/internal/app/reducer subpackage passes with performance and observability markers" 0 \
  env ESHU_PERFORMANCE_EVIDENCE_REPO_ROOT="${app_reducer_dir}" ESHU_PERFORMANCE_EVIDENCE_BASE=HEAD~1 \
  bash "${verifier}" --pr-body "${good_body}"

printf 'test-verify-performance-evidence: all cases passed\n'

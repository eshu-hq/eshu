#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# End-to-end proof for the review-attest pre-push hook (#12130). It runs a REAL
# `git push` from a LINKED worktree to a local bare remote, with
# scripts/dev/pre-push-review-attest.sh installed directly as the clone's
# pre-push hook (pre-commit is not needed), and covers:
#   - RED: no receipt is refused, and the branch never reaches the remote;
#   - GREEN: a flagless capture lets the push through;
#   - RED: a commit made after the capture makes the receipt stale.
# It then repeats the three cases with the adapter in its pre-commit mode, with
# the PRE_COMMIT_* variables set as pre-commit sets them.
#
# The agent class is forced through ESHU_REVIEW_ATTEST_FORCE_AGENT=1, which can
# only make a push stricter, so the test never depends on the process tree it
# runs in. Every push log line must say it was forced. The whole run happens
# under a symlinked temp path, so the agent's capture (its own cwd) and the
# hook's `pwd -P` must agree on the worktree hash.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
adapter="${repo_root}/scripts/dev/pre-push-review-attest.sh"
failures=0
note() { printf 'test-pre-push-review-attest: %s\n' "$*"; }
fail() { printf 'test-pre-push-review-attest: FAIL: %s\n' "$*" >&2; failures=$((failures + 1)); }
check() { # check <description> <command...>
  local description="$1"
  shift
  if "$@"; then note "ok   ${description}"; else fail "${description}"; fi
}
contains() { printf '%s' "$1" | rg --quiet --fixed-strings -- "$2"; }

command -v rg >/dev/null 2>&1 || { echo "test-pre-push-review-attest: rg is required" >&2; exit 2; }
command -v go >/dev/null 2>&1 || { echo "test-pre-push-review-attest: go is required" >&2; exit 2; }

# Keep the Go caches where they are before HOME moves, so the build stays warm.
GOCACHE="$(go env GOCACHE)"
GOMODCACHE="$(go env GOMODCACHE)"
export GOCACHE GOMODCACHE

real_work="$(mktemp -d)"
trap 'rm -rf "${real_work}"' EXIT
real_work="$(cd "${real_work}" && pwd -P)"
work="${real_work}-link"
ln -s "${real_work}" "${work}"
trap 'rm -rf "${real_work}"; rm -f "${work}"' EXIT

# Hermetic git: no global hooks path, identity, or signing from the host.
mkdir -p "${real_work}/home"
export HOME="${real_work}/home"
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=e2e GIT_AUTHOR_EMAIL=e2e@example.invalid
export GIT_COMMITTER_NAME=e2e GIT_COMMITTER_EMAIL=e2e@example.invalid
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
export ESHU_REVIEW_ATTEST_FORCE_AGENT=1

note "building ci-gates for the agent's own capture"
go -C "${repo_root}/go" build -buildvcs=false -o "${real_work}/ci-gates" ./cmd/ci-gates
ci_gates="${real_work}/ci-gates"

git init -q --bare "${work}/remote.git"
git init -q -b main "${work}/main"
git -C "${work}/main" commit -q --allow-empty -m base
git -C "${work}/main" remote add origin "${work}/remote.git"
git -C "${work}/main" push -q origin main
git -C "${work}/main" fetch -q origin
git -C "${work}/main" worktree add -q -b feat/e2e "${work}/wt"

cat >"${work}/main/.git/hooks/pre-push" <<EOF
#!/bin/sh
exec bash "${adapter}" "\$@"
EOF
chmod +x "${work}/main/.git/hooks/pre-push"

wt="${work}/wt"
git -C "${wt}" commit -q --allow-empty -m feature
review_dir="$(git -C "${wt}" rev-parse --path-format=absolute --absolute-git-dir)/eshu-review/feat/e2e"
log="$(git -C "${wt}" rev-parse --path-format=absolute --git-common-dir)/eshu-review/push-log.jsonl"
remote_head() { git --git-dir="${real_work}/remote.git" rev-parse -q --verify refs/heads/feat/e2e 2>/dev/null || true; }

write_inputs() {
  mkdir -p "${review_dir}"
  printf 'title\0body\n' >"${review_dir}/claims.md"
  printf 'review packet\n' >"${review_dir}/packet.txt"
  printf 'P0=0 P1=0 P2-blocking=0\n' >"${review_dir}/verdict.md"
}
capture() { (cd "${wt}" && "${ci_gates}" review-attest capture >/dev/null); }

# Native mode: a real git push through the installed hook.
note "native mode: real git push from a linked worktree"
write_inputs
out="$(cd "${wt}" && git push -q -u origin HEAD 2>&1)" && rc=0 || rc=$?
check "no receipt: push is refused" test "${rc}" -ne 0
check "no receipt: message names the missing receipt" contains "${out}" "no receipt at ${review_dir}/receipt.json"
check "no receipt: message gives the flagless capture command" contains "${out}" "review-attest capture"
check "no receipt: the branch never reached the remote" test -z "$(remote_head)"

capture
out="$(cd "${wt}" && git push -q -u origin HEAD 2>&1)" && rc=0 || rc=$?
check "matching receipt: push passes" test "${rc}" -eq 0
check "matching receipt: remote holds the pushed commit" test "$(remote_head)" = "$(git -C "${wt}" rev-parse HEAD)"

git -C "${wt}" commit -q --allow-empty -m "after review"
out="$(cd "${wt}" && git push -q origin HEAD 2>&1)" && rc=0 || rc=$?
check "stale receipt: push is refused" test "${rc}" -ne 0
check "stale receipt: message names the changed binding" contains "${out}" "head_commit changed"
check "stale receipt: the remote did not move" test "$(remote_head)" != "$(git -C "${wt}" rev-parse HEAD)"

check "push log: one agent line per decision, all forced" test "$(rg --count --fixed-strings '"signal":"forced-agent"' "${log}")" -eq 3
check "push log: two refusals and one pass" test "$(rg --count --fixed-strings '"result":"refused"' "${log}")" -eq 2
check "push log: the pass names the receipt lane" rg --quiet --fixed-strings '"lane":"receipt","result":"pass"' "${log}"
log_has_no_remote_url() { ! rg --quiet --fixed-strings remote.git "${log}"; }
check "push log: no remote URL is recorded" log_has_no_remote_url

# pre-commit mode: the same adapter, with the variables pre-commit sets.
note "pre-commit mode: PRE_COMMIT_* variables, as pre-commit sets them"
run_precommit() { # run_precommit <local branch> <to ref or empty>
  (
    cd "${wt}"
    export GIT_DIR
    GIT_DIR="$(git rev-parse --path-format=absolute --absolute-git-dir)"
    export PRE_COMMIT_REMOTE_NAME=origin PRE_COMMIT_REMOTE_URL="${work}/remote.git"
    export PRE_COMMIT_LOCAL_BRANCH="$1" PRE_COMMIT_REMOTE_BRANCH=refs/heads/feat/e2e
    if [ -n "$2" ]; then export PRE_COMMIT_TO_REF="$2"; else unset PRE_COMMIT_TO_REF; fi
    export PRE_COMMIT_FROM_REF=0000000000000000000000000000000000000001
    bash "${adapter}" </dev/null 2>&1
  )
}
head_sha="$(git -C "${wt}" rev-parse HEAD)"
out="$(run_precommit refs/heads/feat/e2e "${head_sha}")" && rc=0 || rc=$?
check "pre-commit mode, stale receipt: refused" test "${rc}" -ne 0
check "pre-commit mode, stale receipt: names the changed binding" contains "${out}" "head_commit changed"

capture
out="$(run_precommit refs/heads/feat/e2e "${head_sha}")" && rc=0 || rc=$?
check "pre-commit mode, matching receipt: passes" test "${rc}" -eq 0
out="$(run_precommit HEAD "")" && rc=0 || rc=$?
check "pre-commit mode, no to-ref (root-commit push): resolves HEAD and passes" test "${rc}" -eq 0

rm -f "${review_dir}/receipt.json"
out="$(run_precommit refs/heads/feat/e2e "${head_sha}")" && rc=0 || rc=$?
check "pre-commit mode, no receipt: refused" test "${rc}" -ne 0
check "pre-commit mode, no receipt: names the receipt path" contains "${out}" "no receipt at ${review_dir}/receipt.json"

if [ "${failures}" -ne 0 ]; then
  fail "${failures} check(s) failed"
  exit 1
fi
note "all checks passed"

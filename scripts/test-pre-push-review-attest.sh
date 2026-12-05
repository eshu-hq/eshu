#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# End-to-end proof for the review-attest pre-push hook (#12130). It runs a REAL
# `git push` from a LINKED worktree to a local bare remote, with
# scripts/dev/pre-push-review-attest.sh installed directly as the clone's
# pre-push hook (pre-commit is not needed), and covers:
#   - RED: no receipt is refused, and the branch never reaches the remote;
#   - GREEN: a flagless capture lets the push through (lane receipt);
#   - GREEN: a small doc commit after the capture passes tier S (lane tier-s);
#   - RED: a tier S commit over the cumulative line cap is refused;
#   - RED: a code commit makes the receipt stale and fits no lane;
#   - GREEN once, then RED on reuse: an owner-order token (lane owner-order);
#   - RED: an agent push that deletes main, and a terminal mint under the
#     agent override.
# It then repeats the receipt cases with the adapter in its pre-commit mode,
# with the PRE_COMMIT_* variables set as pre-commit sets them.
#
# The terminal mint cannot run GREEN here: it refuses any caller with an agent
# ancestor, and no variable, flag or PATH route may make a process count as
# human. So the test writes a kind=terminal token fixture directly, in the
# format of the owner-order token contract, and the Go tests cover the mint's
# GREEN path through the process-table seam.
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
mkdir -p "${work}/main/specs"
cp "${repo_root}/specs/review-lanes.v1.yaml" "${work}/main/specs/review-lanes.v1.yaml"
git -C "${work}/main" add specs/review-lanes.v1.yaml
git -C "${work}/main" commit -q -m base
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

last_log_has() { tail -n 40 "${log}" | rg --quiet --fixed-strings -- "$1"; }

sha256_hex() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum | cut -d' ' -f1; else shasum -a 256 | cut -d' ' -f1; fi
}
fmt_epoch() { date -u -d "@$1" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$1" +%Y-%m-%dT%H:%M:%SZ; }

wt_phys="$(cd "${wt}" && pwd -P)"
orders_dir="$(git -C "${wt_phys}" rev-parse --path-format=absolute --git-common-dir)/eshu-review/owner-orders"
token_a="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
# The worktree hash a receipt and a terminal token bind: sha256(toplevel NUL gitdir).
worktree_hash="$(printf '%s\0%s' "$(git -C "${wt_phys}" rev-parse --path-format=absolute --show-toplevel)" "$(git -C "${wt_phys}" rev-parse --path-format=absolute --absolute-git-dir)" | sha256_hex)"

# write_token <id>: a kind=terminal owner-order token in the contract format.
write_token() {
  local id="$1" now
  now="$(date -u +%s)"
  mkdir -p "${orders_dir}"
  chmod 700 "${orders_dir}"
  cat >"${orders_dir}/${id}.json" <<TOKEN
{
  "schema": "eshu.owner-order.v1",
  "id": "${id}",
  "kind": "terminal",
  "order_line": "push it, the e2e rebase",
  "minted_at": "$(fmt_epoch $((now - 60)))",
  "expires_at": "$(fmt_epoch $((now + 3000)))",
  "session_id": "",
  "prompt_sha256": "",
  "harness_pid": 0,
  "harness_start": "",
  "harness_comm": "",
  "branch": "feat/e2e",
  "worktree_sha256": "${worktree_hash}",
  "note": "push it, the e2e rebase"
}
TOKEN
  chmod 600 "${orders_dir}/${id}.json"
}

# The real binary refuses to mint for an agent. ESHU_REVIEW_ATTEST_FORCE_AGENT=1
# is exported for the whole run, so this also proves the override cannot open a mint.
mint_refused() {
  local out
  out="$("${ci_gates}" review-attest owner-order --repo-root "${wt_phys}" --branch feat/e2e --note "push it" 2>&1)" && return 1
  contains "${out}" "agent ancestor"
}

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
check "no receipt: message gives the owner-order phrase and terminal command" contains "${out}" "review-attest owner-order"
check "no receipt: the branch never reached the remote" test -z "$(remote_head)"

capture
out="$(cd "${wt}" && git push -q -u origin HEAD 2>&1)" && rc=0 || rc=$?
check "matching receipt: push passes" test "${rc}" -eq 0
check "matching receipt: remote holds the pushed commit" test "$(remote_head)" = "$(git -C "${wt}" rev-parse HEAD)"
check "matching receipt: logged as lane receipt" last_log_has '"lane":"receipt","result":"pass"'

# Tier S: a small doc commit after the review passes without a new receipt.
mkdir -p "${wt}/docs"
printf 'one line\n' >"${wt}/docs/note.md"
git -C "${wt}" add docs/note.md
git -C "${wt}" commit -q -m "docs: note"
out="$(cd "${wt}" && git push -q origin HEAD 2>&1)" && rc=0 || rc=$?
check "tier S: a small doc commit passes" test "${rc}" -eq 0
check "tier S: remote holds the pushed commit" test "$(remote_head)" = "$(git -C "${wt}" rev-parse HEAD)"
check "tier S: logged as lane tier-s with the unenforced list" last_log_has '"lane":"tier-s","result":"pass"'
check "tier S: the unenforced list is logged" last_log_has '"unenforced":["open-findings","claims","checks","pr-comment"]'

# Tier S over the cap: cumulative from the receipted head, 1 + 61 lines.
seq 1 61 | sed 's/^/echo /' >"${wt}/scripts-big.sh"
git -C "${wt}" add scripts-big.sh
git -C "${wt}" commit -q -m "big script"
pushed="$(remote_head)"
out="$(cd "${wt}" && git push -q origin HEAD 2>&1)" && rc=0 || rc=$?
check "tier S over the cap: push is refused" test "${rc}" -ne 0
check "tier S over the cap: message names the cumulative count" contains "${out}" "62 changed lines since the anchor, cap 60"
check "tier S over the cap: the remote did not move" test "$(remote_head)" = "${pushed}"

# A code commit makes the receipt stale and fits no lane.
git -C "${wt}" reset -q --hard HEAD~1
printf 'package x\n' >"${wt}/x.go"
git -C "${wt}" add x.go
git -C "${wt}" commit -q -m "code"
pushed="$(remote_head)"
out="$(cd "${wt}" && git push -q origin HEAD 2>&1)" && rc=0 || rc=$?
check "stale receipt: push is refused" test "${rc}" -ne 0
check "stale receipt: message names the changed binding" contains "${out}" "head_commit changed"
check "stale receipt: message names the failing lane criterion" contains "${out}" "lane tier-s: file class: x.go"
check "stale receipt: the remote did not move" test "$(remote_head)" = "${pushed}"

# Owner order: a terminal token spends once. The token is a fixture in the
# contract format; see the header for why the mint is not run here.
check "terminal mint: refused under the agent override" mint_refused
write_token "${token_a}"
out="$(cd "${wt}" && git push -q origin HEAD 2>&1)" && rc=0 || rc=$?
check "owner order: push passes once" test "${rc}" -eq 0
check "owner order: remote holds the pushed commit" test "$(remote_head)" = "$(git -C "${wt}" rev-parse HEAD)"
check "owner order: logged as lane owner-order with the order line" last_log_has '"lane":"owner-order","result":"pass","reason":"owner order: push it, the e2e rebase"'
check "owner order: the token moved to used/" test -f "${orders_dir}/used/${token_a}.json"
printf 'package y\n' >"${wt}/y.go"
git -C "${wt}" add y.go
git -C "${wt}" commit -q -m "more code"
pushed="$(remote_head)"
out="$(cd "${wt}" && git push -q origin HEAD 2>&1)" && rc=0 || rc=$?
check "owner order: reuse is refused" test "${rc}" -ne 0
check "owner order: reuse names the phrase" contains "${out}" "begins \`push it\`"
check "owner order: the remote did not move on reuse" test "$(remote_head)" = "${pushed}"

# An agent never deletes main.
out="$(cd "${wt}" && git push origin :main 2>&1)" && rc=0 || rc=$?
check "agent delete of main: refused" test "${rc}" -ne 0
check "agent delete of main: message names the ref" contains "${out}" "refs/heads/main"
check "agent delete of main: main is still on the remote" git --git-dir="${real_work}/remote.git" rev-parse -q --verify refs/heads/main >/dev/null

all_forced() { test "$(rg --count --fixed-strings '"signal":"forced-agent"' "${log}")" -eq "$(wc -l <"${log}" | tr -d ' ')"; }
check "push log: every line is a forced agent decision" all_forced
check "push log: refusals carry the anchor head" rg --quiet '"result":"refused".*"anchor_head":"[0-9a-f]{40}"' "${log}"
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

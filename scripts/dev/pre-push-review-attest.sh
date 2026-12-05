#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# pre-push-review-attest.sh: the pre-push hook that makes an agent push carry a
# review receipt (#12130). A thin adapter: it builds ci-gates from this
# checkout, turns the hook's input into git's native pre-push stdin, and runs
# `ci-gates review-attest pre-push`. The decision logic is Go
# (go/internal/review/attestation); read its README for the rules.
#
# Two ways in:
#   - Under pre-commit (.pre-commit-config.yaml, stage pre-push), PRE_COMMIT_REMOTE_NAME
#     is set. pre-commit hands the hook ONE ref through PRE_COMMIT_LOCAL_BRANCH,
#     PRE_COMMIT_REMOTE_BRANCH and PRE_COMMIT_TO_REF (the pushed sha). This script
#     rebuilds the one stdin line from them. It never uses PRE_COMMIT_FROM_REF: for
#     a new branch that is the parent of the first new commit, not the remote sha.
#   - Installed as a plain git hook (.git/hooks/pre-push), git passes the remote
#     name and URL as arguments and one line per ref on stdin, which pass through.
#
# NOT_COVERED: under pre-commit only the FIRST qualifying ref of a push is
# checked. pre-commit skips deletes and refs with no new commits, and it stops
# at the first ref left (pre_commit/commands/hook_impl.py, _pre_push_ns). A push
# of several refs at once (`git push --all`, several refspecs) is therefore
# checked for one ref only. The Go command checks every line it is given, so a
# native hook covers them all. CI stays the gate nobody can skip.
#
# Fails closed: a missing go toolchain, a failed build, or an unresolvable ref
# stops the push with a message. There is no environment variable or flag that
# skips the check or chooses a different binary.
set -euo pipefail

# The hook runs from the worktree root. Resolve it physically so the receipt
# worktree hash matches what the agent's own capture computed under a symlinked
# path, then drop the ambient repository pointers git exports to hooks (GIT_DIR
# is set in a linked worktree); every git call below uses this cwd.
repo_root="$(pwd -P)"
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY \
  GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_NAMESPACE

fail() { printf 'pre-push-review-attest: %s\n' "$*" >&2; exit 1; }

# The checkout this script belongs to supplies the Go source. A symlinked hook
# resolves to its real location first.
src="${BASH_SOURCE[0]}"
while [ -h "${src}" ]; do
  src_dir="$(cd -P "$(dirname "${src}")" && pwd)"
  src="$(readlink "${src}")"
  case "${src}" in /*) ;; *) src="${src_dir}/${src}" ;; esac
done
script_root="$(cd -P "$(dirname "${src}")/../.." && pwd)"

# Build the one stdin line and the remote arguments for the chosen mode.
stdin_line=""
if [ -n "${PRE_COMMIT_REMOTE_NAME:-}" ]; then
  remote_name="${PRE_COMMIT_REMOTE_NAME}"
  remote_url="${PRE_COMMIT_REMOTE_URL:-}"
  local_ref="${PRE_COMMIT_LOCAL_BRANCH:-}"
  remote_ref="${PRE_COMMIT_REMOTE_BRANCH:-}"
  local_sha="${PRE_COMMIT_TO_REF:-}"
  [ -n "${local_ref}" ] && [ -n "${remote_ref}" ] || fail "pre-commit gave no local or remote branch for this push"
  if [ -z "${local_sha}" ]; then
    # pre-commit sets no to-ref when the push includes the root commit.
    local_sha="$(git rev-parse --verify -q "${local_ref}^{commit}")" \
      || fail "cannot resolve ${local_ref} to a commit"
  fi
  zeros="$(printf '%*s' "${#local_sha}" '' | tr ' ' '0')"
  remote_sha="${zeros}"
  if found="$(git rev-parse --verify -q "refs/remotes/${remote_name}/${remote_ref#refs/heads/}^{commit}")"; then
    remote_sha="${found}"
  fi
  stdin_line="${local_ref} ${local_sha} ${remote_ref} ${remote_sha}"
else
  [ "$#" -ge 2 ] || fail "usage: pre-push-review-attest.sh <remote-name> <remote-url>  (git pre-push stdin)"
  remote_name="$1"
  remote_url="$2"
fi

command -v go >/dev/null 2>&1 || fail "go is not on PATH; it builds the review-attest hook (install Go, then push again)"

# Build from this checkout's own source, always: Go's build cache makes an
# unchanged tree a relink, and keying a cached binary on the tree would run a
# stale one. The binary lives under the git common dir, as the other Go hooks'
# tools do (scripts/dev/precommit-go.sh); a per-process temp name and an atomic
# rename keep two simultaneous pushes from reading a half-written file.
# shellcheck source=../lib/go-toolchain.sh
. "${script_root}/scripts/lib/go-toolchain.sh"
eshu_export_go_toolchain "${script_root}"
git_common="$(git rev-parse --path-format=absolute --git-common-dir)"
cache_dir="${git_common}/eshu-precommit"
mkdir -p "${cache_dir}"
bin="${cache_dir}/ci-gates-review-attest-$(printf '%s' "${script_root}" | cksum | cut -d' ' -f1)"
tmp_bin="${bin}.$$"
if ! go -C "${script_root}/go" build -buildvcs=false -o "${tmp_bin}" ./cmd/ci-gates; then
  rm -f "${tmp_bin}"
  fail "go build of ci-gates failed; fix the build, then push again"
fi
mv -f "${tmp_bin}" "${bin}"

if [ -n "${PRE_COMMIT_REMOTE_NAME:-}" ]; then
  printf '%s\n' "${stdin_line}" \
    | "${bin}" review-attest pre-push --repo-root "${repo_root}" "${remote_name}" "${remote_url}"
else
  "${bin}" review-attest pre-push --repo-root "${repo_root}" "${remote_name}" "${remote_url}"
fi

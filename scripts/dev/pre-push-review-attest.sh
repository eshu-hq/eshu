#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# pre-push-review-attest.sh: the pre-push hook that makes an agent push carry a
# review receipt (#12130). A thin adapter: it builds ci-gates from this
# checkout, turns the hook's input into git's native pre-push stdin, and runs
# `ci-gates review-attest pre-push`. The decision logic is Go
# (go/tools/internal/review/attestation); read its README for the rules.
#
# Two ways in, chosen by ARGUMENT COUNT and never by environment:
#   - Two arguments (<remote-name> <remote-url>): git's native pre-push hook.
#     Git writes one line per ref on stdin; they pass through untouched, so every
#     ref of the push is checked.
#   - No arguments: pre-commit (.pre-commit-config.yaml, stage pre-push, with
#     pass_filenames: false). pre-commit hands the hook ONE ref through
#     PRE_COMMIT_REMOTE_NAME, PRE_COMMIT_REMOTE_URL, PRE_COMMIT_LOCAL_BRANCH and
#     PRE_COMMIT_REMOTE_BRANCH. This script resolves the pushed sha from
#     PRE_COMMIT_LOCAL_BRANCH with `git rev-parse --verify`, which keeps an
#     annotated tag's own object name. It never reads PRE_COMMIT_TO_REF or
#     PRE_COMMIT_FROM_REF: a stray pair in the environment must not become the
#     pushed sha, and FROM_REF is not the remote sha (for a new branch it is the
#     parent of the first new commit).
# A native hook never reads PRE_COMMIT_*, so a process that sets them cannot
# swap the refs git is pushing for one it chose.
#
# NOT_COVERED: under pre-commit only the FIRST qualifying ref of a push is
# checked. pre-commit skips deletes and refs with no new commits, and it stops
# at the first ref left (pre_commit/commands/hook_impl.py, _pre_push_ns). A push
# of several refs at once (`git push --all`, several refspecs) is therefore
# checked for one ref only. The Go command checks every line it is given, so a
# native hook covers them all. CI stays the gate nobody can skip.
#
# NOT_COVERED (#12130; tag-publish backstop in #12181): under pre-commit an
# agent tag push is checked only when pre-commit runs the hook, and it does not
# for a tag on a commit the remote already has or for any tag delete. The native
# hook sees every tag ref: an agent may create a tag only on a commit already
# on origin/main, and never moves or deletes one. The same gap covers the
# main/master delete refusal (pre-commit skips deletes). A v* tag that reaches
# GitHub still cannot publish without a person: the Publish Image workflow
# gates every v* tag publish job on the `release-publish` GitHub Environment
# approval (#12181).
#
# The Go hook decides every push it can run, in two stages:
#   1. Build ci-gates OFFLINE (GOPROXY=off, fixed in this script). A warm cache
#      costs about as much as any build; a cold toolchain or module cache fails
#      at once and never waits on a network that may not answer. If it builds, Go
#      decides.
#   2. If stage 1 fails, a shell ancestry walk
#      (scripts/lib/common/review-attest-fallback.sh, the same basename list Go embeds in
#      go/tools/internal/review/attestation/agent-executables.txt) classifies the push.
#      No agent ancestor: the push passes, with the stage 1 cause in the log and
#      no network call. An agent ancestor: a normal networked build with no timer
#      (the caller's own Go settings); if it builds, Go decides, and if not the
#      push is refused with the build error. A process table the walk cannot read
#      is refused.
# With no hook binary there is no receipt check, so an agent push always needs the
# binary.
#
# Otherwise it fails closed: an unresolvable ref stops the push with a message.
# No environment variable or flag skips the check, chooses a different binary,
# or chooses the class. ESHU_REVIEW_ATTEST_FORCE_AGENT=1 can only force "agent".
set -euo pipefail

# The hook runs from the worktree root. Resolve it physically so the receipt
# worktree hash matches what the agent's own capture computed under a symlinked
# path, then drop the ambient repository pointers git exports to hooks (GIT_DIR
# is set in a linked worktree); every git call below uses this cwd.
repo_root="$(pwd -P)"
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY \
	GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_NAMESPACE

fail() {
	printf 'pre-push-review-attest: %s\n' "$*" >&2
	exit 1
}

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
mode=""
if [ "$#" -eq 2 ]; then
	mode="native"
	remote_name="$1"
	remote_url="$2"
elif [ "$#" -eq 0 ]; then
	mode="pre-commit"
	remote_name="${PRE_COMMIT_REMOTE_NAME:-}"
	remote_url="${PRE_COMMIT_REMOTE_URL:-}"
	local_ref="${PRE_COMMIT_LOCAL_BRANCH:-}"
	remote_ref="${PRE_COMMIT_REMOTE_BRANCH:-}"
	[ -n "${remote_name}" ] && [ -n "${local_ref}" ] && [ -n "${remote_ref}" ] ||
		fail "pre-commit gave no remote, local branch or remote branch for this push"
	local_sha="$(git rev-parse --verify -q "${local_ref}")" ||
		fail "cannot resolve ${local_ref} to an object"
	zeros="$(printf '%*s' "${#local_sha}" '' | tr ' ' '0')"
	remote_sha="${zeros}"
	if found="$(git rev-parse --verify -q "refs/remotes/${remote_name}/${remote_ref#refs/heads/}^{commit}")"; then
		remote_sha="${found}"
	fi
	stdin_line="${local_ref} ${local_sha} ${remote_ref} ${remote_sha}"
else
	fail "usage: pre-push-review-attest.sh <remote-name> <remote-url>  (git pre-push stdin), or no arguments under pre-commit"
fi

# shellcheck source=../lib/common/review-attest-fallback.sh
. "${script_root}/scripts/lib/common/review-attest-fallback.sh"
git_common="$(git rev-parse --path-format=absolute --git-common-dir)"

# degraded_decision <result> <cause>: the Go hook cannot run for this push, so the
# shell walk's result (human | agent:NAME | error:REASON, from
# review_attest_classify) decides it. A human push passes with a logged line; an
# agent ancestor or a process table the walk cannot read is refused and logged.
# With no hook binary there is no receipt check, so an agent push always needs
# the binary. It exits; it never returns.
degraded_decision() {
	local result="$1" cause="$2" class signal lane outcome reason line ref sha
	# review_attest_decide owns the mapping from the walk's result to the outcome,
	# class, signal and lane (scripts/tests/test-review-attest-fallback.sh tests it).
	IFS=$'\t' read -r outcome class signal lane <<<"$(review_attest_decide "${result}")"
	case "${class}" in
	human)
		reason="no agent ancestor; hook binary unavailable: ${cause}"
		printf 'review-attest: human push (no agent ancestor; hook binary unavailable: %s); receipt not required\n' "${cause}"
		;;
	agent)
		outcome="refused"
		reason="agent push needs the review-attest hook binary; ${cause}"
		;;
	*)
		outcome="refused"
		reason="${result%%$'\n'*}; hook binary unavailable: ${cause}"
		reason="${reason/#error:/}"
		;;
	esac
	if [ "${outcome}" = "refused" ]; then
		printf 'review-attest: refused: %s\n' "${reason}" >&2
		if [ -n "${build_output}" ]; then printf '%s\n' "${build_output}" >&2; fi
		printf '  an agent push is checked by the Go hook; make the build work (%s), then push again\n' "${cause}" >&2
	fi
	local branch entries=""
	branch="$(git symbolic-ref --quiet --short HEAD 2>/dev/null || true)"
	if [ "${mode}" = "pre-commit" ]; then
		entries="${stdin_line}"
	else
		entries="$(cat || true)"
	fi
	mkdir -p "${git_common}/eshu-review" 2>/dev/null || true
	local logged=""
	while IFS= read -r line || [ -n "${line}" ]; do
		[ -n "${line}" ] || continue
		read -r _ sha ref _ <<<"${line}"
		logged="yes"
		review_attest_log_line "${class}" "${signal}" "${branch}" "${sha}" "${remote_name}" "${ref}" "${lane}" "${outcome}" "${reason}" \
			>>"${git_common}/eshu-review/push-log.jsonl" || printf 'review-attest: warning: could not append to the push log\n' >&2
	done <<<"${entries}"
	if [ -z "${logged}" ]; then
		review_attest_log_line "${class}" "${signal}" "${branch}" "" "${remote_name}" "" "${lane}" "${outcome}" "${reason}" \
			>>"${git_common}/eshu-review/push-log.jsonl" || printf 'review-attest: warning: could not append to the push log\n' >&2
	fi
	[ "${outcome}" = "pass" ] && exit 0
	exit 1
}

# build_hook <offline|online> builds ci-gates from this checkout's own source,
# always: Go's build cache makes an unchanged tree a relink, and keying a cached
# binary on the tree would run a stale one. The binary lives under the git common
# dir, as the other Go hooks' tools do (scripts/dev/precommit-go.sh); a
# per-process temp name and an atomic rename keep two simultaneous pushes from
# reading a half-written file. "offline" sets GOPROXY=off for this one command,
# fixed here and chosen by no variable: a cold toolchain or module cache then
# fails at once instead of waiting on a network that may not answer. "online"
# uses the caller's Go settings with no timer. On failure it sets build_cause
# (the build's last non-empty line, which is the error) and build_output (the build's own text) and returns 1.
build_hook() {
	local stage="$1" tmp_bin
	build_cause="" build_output=""
	command -v go >/dev/null 2>&1 || {
		build_cause="go is not on PATH"
		return 1
	}
	[ -r "${script_root}/scripts/lib/common/go-toolchain.sh" ] || {
		build_cause="scripts/lib/common/go-toolchain.sh is missing"
		return 1
	}
	# shellcheck source=../lib/common/go-toolchain.sh
	. "${script_root}/scripts/lib/common/go-toolchain.sh"
	eshu_export_go_toolchain "${script_root}"
	local cache_dir="${git_common}/eshu-precommit"
	mkdir -p "${cache_dir}" || {
		build_cause="cannot create ${cache_dir}"
		return 1
	}
	bin="${cache_dir}/ci-gates-review-attest-$(printf '%s' "${script_root}" | cksum | cut -d' ' -f1)"
	tmp_bin="${bin}.$$"
	if [ "${stage}" = "offline" ]; then
		build_output="$(GOPROXY=off go -C "${script_root}/go/tools" build -buildvcs=false -o "${tmp_bin}" ./internal/devcmd/ci-gates 2>&1)" || {
			rm -f "${tmp_bin}"
			build_cause="offline build failed: $(printf '%s\n' "${build_output}" | awk 'NF { last = $0 } END { print last }')"
			return 1
		}
	else
		build_output="$(go -C "${script_root}/go/tools" build -buildvcs=false -o "${tmp_bin}" ./internal/devcmd/ci-gates 2>&1)" || {
			rm -f "${tmp_bin}"
			build_cause="build failed: $(printf '%s\n' "${build_output}" | awk 'NF { last = $0 } END { print last }')"
			return 1
		}
	fi
	mv -f "${tmp_bin}" "${bin}" || {
		build_cause="cannot install the hook binary"
		return 1
	}
}

# Stage 1 builds offline. If it works, Go decides the push, as it always did. If
# it fails, the shell walk classifies the push: a human passes without any
# network call; an agent goes on to stage 2, a normal networked build with no
# timer, and Go decides if that works; an unreadable process table is refused.
bin="" build_cause="" build_output=""
if ! build_hook offline; then
	cause="${build_cause}"
	list="${script_root}/go/tools/internal/review/attestation/agent-executables.txt"
	walk="$(review_attest_classify "$(review_attest_ps_path)" "$$" "${list}")"
	go_decides=""
	if [ "$(review_attest_walk_kind "${walk}")" = "agent" ]; then
		if build_hook online; then
			go_decides="yes"
		else
			cause="${build_cause}"
		fi
	else
		build_output=""
	fi
	# One call site for every non-Go decision, so a branch cannot hand it a
	# different result than the walk gave.
	[ -n "${go_decides}" ] || degraded_decision "${walk}" "${cause}"
fi

if [ "${mode}" = "pre-commit" ]; then
	printf '%s\n' "${stdin_line}" |
		"${bin}" review-attest pre-push --repo-root "${repo_root}" "${remote_name}" "${remote_url}"
else
	"${bin}" review-attest pre-push --repo-root "${repo_root}" "${remote_name}" "${remote_url}"
fi

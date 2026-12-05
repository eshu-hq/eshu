#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
# shellcheck disable=SC2034 # check_shape_error and CHECK_SHAPE are read by the sourcing script.
#
# PR-body shape and closing-keyword arms for scripts/dev/pre-enqueue-check.sh
# (#12129). Sourced, not run. The root AGENTS.md no longer states these two
# rules, so the check carries them.
#
# shape: the publish skill's check-shape.sh --pr runs on the PR body and any
# FAIL line fails the arm. The skill comes from the eshu-agent-kit and is
# installed, not committed; a missing install exits 2 with the install
# command, never a silent skip, the way scripts/verify-agent-canon.sh handles
# a missing installed role manifest.
#
# closing: a closing reference in the PR title, the PR body, or any commit
# message on the branch fails unless the first line of the PR body declares
# it. GitHub closes an issue on any of nine keywords (close, closes, closed,
# fix, fixes, fixed, resolve, resolves, resolved) followed by an issue
# reference, optionally after a colon, in the PR description or a commit
# message (docs.github.com, "Linking a pull request to an issue"). It also
# closes on a parenthesis between keyword and number: on PR #7679 GitHub listed
# #7212 in closingIssuesReferences for a subject ending "resolved (#7212)" (the
# issue was closed by hand later, so the list is evidence of a link, not of a
# close), and GitHub ignores negation, so "does not close #7212" in a body is
# read as a closing reference too. The pattern below is
# deliberately a little wider than the documented syntax (any run of colons,
# spaces and "(" between keyword and reference, a GH-N or owner/repo#N form):
# a fail-closed check should over-match, and the author rewords.
#
# The declaration is the body's first line. The publish skill already requires
# that line to be "Refs #N." or "Fixes #N.", so "Fixes #N." as line 1 is the
# author saying, on the line every reader sees first, that this PR closes N.
# It declares N only: any other closing reference, in the body or in a commit,
# still fails. A cross-repo "Fixes owner/repo#N" is declarable only by writing
# it on that first line, which check-shape's first-line rule rejects, so
# cross-repo closes fail closed.

# CLOSING_REFERENCE_PATTERN matches one closing keyword with its reference.
# \b before the keyword keeps "unresolved" and "prefix" from matching.
CLOSING_REFERENCE_PATTERN='\b(close[sd]?|fix(e[sd])?|resolve[sd]?)\b[:[:space:](]*([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#[0-9]+|GH-[0-9]+|#[0-9]+)'

# closing_refs reads text on stdin and prints each closing reference
# normalized to "#N" or "owner/repo#N", one per line, sorted and unique.
# rg exits 1 for no match; only exit 2 or more is an error, and it returns 2.
closing_refs() {
	local hits rc=0
	hits="$(rg -oi -e "${CLOSING_REFERENCE_PATTERN}")" || rc=$?
	[[ "${rc}" -le 1 ]] || return 2
	[[ -n "${hits}" ]] || return 0
	# Drop the keyword and separators, then fold GH-N into #N.
	sed -E 's/^[A-Za-z]+[:[:space:](]*//; s/^[Gg][Hh]-/#/' <<<"${hits}" | sort -u
}

# resolve_check_shape <repo-root>: set CHECK_SHAPE to the installed publish
# skill's check-shape.sh and return 0, or return 1 with check_shape_error set.
# PRE_ENQUEUE_CHECK_SHAPE overrides the lookup (the self-test's fake). Without
# it the kit installer's layouts are tried in this checkout and in the main
# checkout a linked worktree shares its git directory with (installed skills
# are untracked, so a worktree has none of its own).
resolve_check_shape() {
	local root="$1" override="${PRE_ENQUEUE_CHECK_SHAPE:-}" common main candidate rel
	local -a roots=("${root}")
	check_shape_error=""
	if [[ -n "${override}" ]]; then
		if [[ -f "${override}" ]]; then
			CHECK_SHAPE="${override}"
			return 0
		fi
		check_shape_error="PRE_ENQUEUE_CHECK_SHAPE=${override} is not a file"
		return 1
	fi
	if common="$("${GIT}" -C "${root}" rev-parse --git-common-dir 2>/dev/null)" && [[ -n "${common}" ]]; then
		case "${common}" in /*) ;; *) common="${root}/${common}" ;; esac
		main="$(cd "${common}/.." 2>/dev/null && pwd)" || main=""
		[[ -z "${main}" || "${main}" == "${root}" ]] || roots+=("${main}")
	fi
	for candidate in "${roots[@]}"; do
		for rel in .claude/skills/eshu-publish .codex/skills/eshu-publish .agents/skills/eshu-publish .agents/skills/publish; do
			if [[ -f "${candidate}/${rel}/scripts/check-shape.sh" ]]; then
				CHECK_SHAPE="${candidate}/${rel}/scripts/check-shape.sh"
				return 0
			fi
		done
	done
	check_shape_error="the publish skill's check-shape.sh is not installed under .claude/skills/eshu-publish or .agents/skills in ${roots[*]}; install the eshu-agent-kit this repo pins (scripts/ci/install-eshu-agent-kit.sh, or the kit's install.sh --repo --aliases) or set PRE_ENQUEUE_CHECK_SHAPE to a check-shape.sh"
	return 1
}

# run_shape_arm <pr-body>: the shape arm. Needs CHECK_SHAPE from
# resolve_check_shape and the caller's pass/fail/note helpers.
run_shape_arm() {
	local body_file out rc=0 fails
	body_file="$(mktemp)" || {
		fail shape "cannot create a temp file for the body"
		return
	}
	printf '%s\n' "$1" >"${body_file}"
	out="$(bash "${CHECK_SHAPE}" --pr "${body_file}" 2>&1)" || rc=$?
	rm -f "${body_file}"
	fails="$(rg '^FAIL ' <<<"${out}" | head -5 | paste -sd';' - | sed 's/;/; /g')"
	if [[ -n "${fails}" ]]; then
		fail shape "${fails}"
	elif [[ "${rc}" -ne 0 ]]; then
		fail shape "check-shape.sh --pr exited ${rc} with no FAIL line; the body was not verified"
	else
		pass shape "check-shape.sh --pr: no FAIL line"
	fi
}

# run_closing_arm <title> <body> <merge-base> <head> [<base-tip>]: the closing
# arm. The commit range is <base-tip>..<head> (falling back to
# <merge-base>..<head>), so commits already on the base branch, such as those
# a merge of main brings in, are not read: they cannot be reworded and GitHub
# does not treat them as PR commits. Commits from other branches merged into
# the PR stay in range. An empty merge base is noted (merge-main already
# fails); an unreadable log fails the arm, because an unread commit could
# close an issue.
run_closing_arm() {
	local title="$1" body="$2" mbase="$3" tip="$4" from="${5:-$3}"
	local first declared="" decl_text undeclared=() msgs record msg sha subject n=0 rc=0
	first="$(rg -m1 '[^[:space:]]' <<<"${body}")" || first=""
	declared="$(closing_refs <<<"${first}")" || rc=$?
	if [[ "${rc}" -ne 0 ]]; then
		fail closing "closing-reference scan failed (rg exit ${rc}); not verified"
		return
	fi
	# is_declared <ref>: whether the first line declares it.
	is_declared() { [[ -n "${declared}" ]] && rg -Fxq -e "$1" <<<"${declared}"; }
	scan_source() { # <label> <text>
		local label="$1" refs r
		refs="$(closing_refs <<<"$2")" || {
			undeclared+=("scan failed for ${label}")
			return
		}
		while IFS= read -r r; do
			[[ -n "${r}" ]] || continue
			is_declared "${r}" || undeclared+=("${r} in ${label}")
		done <<<"${refs}"
	}
	scan_source "the PR title" "${title}"
	scan_source "the PR body" "${body}"
	if [[ -z "${mbase}" ]]; then
		# merge-main fails whenever the merge base or the head is missing, so
		# the verdict is already FAIL; a second FAIL line would name one cause twice.
		note closing "no merge base: the branch commit messages were not read (merge-main fails for the same cause)"
		return
	fi
	if ! msgs="$("${GIT}" log --format='%H%x1f%B%x1e' "${from}..${tip}" 2>/dev/null)"; then
		fail closing "git log ${from}..${tip} failed; the branch commit messages were not read"
		return
	fi
	while IFS= read -r -d $'\x1e' record; do
		record="${record#$'\n'}"
		[[ -n "${record}" ]] || continue
		sha="${record%%$'\x1f'*}"
		msg="${record#*$'\x1f'}"
		subject="$(head -n1 <<<"${msg}")"
		n=$((n + 1))
		scan_source "commit ${sha:0:9} (${subject:0:50})" "${msg}"
	done <<<"${msgs}"
	decl_text="${declared//$'\n'/,}"
	if [[ ${#undeclared[@]} -gt 0 ]]; then
		fail closing "$(printf '%s; ' "${undeclared[@]}")closes on merge unless declared; make it Refs, or put Fixes #N. on the first body line"
	else
		pass closing "no undeclared closing reference in the title, the body or ${n} commit(s) (declared by line 1: ${decl_text:-none})"
	fi
}

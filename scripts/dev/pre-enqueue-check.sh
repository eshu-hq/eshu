#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# pre-enqueue-check.sh -- read-only, fail-closed check a coordinator runs
# immediately before asking the arbiter to approve a merge (#7332). It was
# written for a merge-queue enqueue; main has had no merge queue since
# 2026-10-16 (#8288), so the merge-queue arm reads no queue and passes with
# "queue empty". It re-derives, mechanically, the facts an arbiter used to re-derive
# by hand: the reviewed head, merge-tree cleanliness against origin/main AND
# the merge-queue tip, check completion, review threads, and PR-body hygiene.
# Each arm prints one PASS/FAIL line; any FAIL exits 1.
#
# It never writes to GitHub and never touches a branch, the index, or the
# worktree. `git fetch <remote> main` advances the remote-tracking ref
# <remote>/main; the head and queue-tip commits are fetched by SHA, which
# stores objects only; `git merge-tree --write-tree` writes loose objects only.
#
# Hermetic testing: every gh and git call goes through $GH and $GIT (default
# `gh`, `git`), and scripts/dev/test-pre-enqueue-check.sh puts a fake `gh` on
# PATH next to a local bare "origin" repository.
set -uo pipefail
export LC_ALL=C

# usage prints with printf, not a heredoc: a heredoc body over 512 bytes can
# hang bash >= 5.1 (#5019; the heredoc-budget gate enforces it).
usage() {
	# shellcheck disable=SC2016 # literal $(...) in the usage text.
	printf '%s\n' \
		'usage: scripts/dev/pre-enqueue-check.sh [--dispositioned <context>=<issue-or-reason>]... <pr-number> <expected-head-sha>' \
		'' \
		'Read-only, fail-closed pre-enqueue check. Arms (each prints PASS or FAIL):' \
		'  pr-state        PR is OPEN, not draft, headRefOid == <expected-head-sha>' \
		'  merge-main      git merge-tree --write-tree origin/main <head> is clean;' \
		'                  notes base drift (commits past the merge base, files' \
		'                  both sides changed)' \
		'  merge-queue     clean against the main merge-queue tip (the last queued' \
		'                  entry that is not this PR); prints file overlap per queued' \
		'                  PR; an empty or absent queue (main has none) passes with' \
		'                  "queue empty"' \
		'  checks          check runs for the head, read with gh api (REST) because gh' \
		'                  2.46.0 has no gh pr checks --json. The merge rule: every' \
		'                  context in `ci-gates contexts --ruleset-only` (check run or' \
		'                  commit status, including reviewd) == success; a non-required' \
		'                  check is a note while pending or absent; any latest-attempt' \
		'                  completed red check run (failure/cancelled/timed_out/' \
		'                  action_required), unclassified conclusion, failure/error' \
		'                  commit status, or pending/expected reviewd or reviewd/*' \
		'                  commit status FAILS and cannot be waived with --dispositioned;' \
		'                  an unreadable commit-status read fails closed; at least one' \
		'                  check row; mergeStateStatus == CLEAN (or UNKNOWN/CLEAN when' \
		'                  already IN-GROUP in a merge queue); a superseded red attempt' \
		'                  of a non-ruleset, non-reviewd check whose latest attempt on' \
		'                  HEAD is green fails unless --dispositioned names it with a' \
		'                  linked root-cause or flake issue' \
		'  threads         unresolved review threads == 0 and the latest non-dismissed' \
		'                  reviewd review on HEAD (authored by ESHU_REVIEWD_AUTHORS)' \
		'                  is not blocking (body-only P0/P1 or missing-proof verdicts' \
		'                  fail even with 0 inline threads)' \
		'  body            at least one issue reference (#N) or closing keyword' \
		'                  (Closes/Fixes/Resolves #N), labeled for the caller to' \
		'                  confirm, no AI attribution' \
		'                  (scripts/lib/ai-attribution-pattern.sh, shared with the' \
		'                  no-ai-attribution gate; prose about attribution passes),' \
		'                  and no environment or organization identifier' \
		'                  (scripts/lib/private-identifier-pattern.sh, shared with the' \
		'                  no-private-identifiers gate)' \
		'  shape           the publish skill'\''s check-shape.sh --pr on the body prints no' \
		'                  FAIL line (#12129); a missing install exits 2, never skips' \
		'  closing         no closing keyword (close/fix/resolve and their -s/-d forms,' \
		'                  then an issue reference, any case, optional colon or "(")' \
		'                  in the PR title, body or any branch commit message unless' \
		'                  line 1 of the body declares that issue (Fixes #N.); "Refs #N"' \
		'                  never closes (scripts/lib/pre-enqueue-check-body.sh)' \
		'' \
		'This script performs ONE read. The two-consecutive-stable-reads rule for CI' \
		'completion stays with the caller'\''s watcher: run it only after that watcher' \
		'has seen the full check set stable twice.' \
		'' \
		'--dispositioned <context>=<issue-or-reason> accepts ONLY a superseded-red' \
		'attempt of a non-ruleset, non-reviewd check whose latest attempt on HEAD is' \
		'green; repeat it per check. Never waives reviewd, ruleset-required checks,' \
		'or any currently red check. Each use is printed as applied, unused, or ignored.' \
		'' \
		'Exit: 0 all arms PASS; 1 any arm FAIL; 2 usage, missing tool, or ci-gates unreadable.' \
		'' \
		'Environment:' \
		'  GH_TOKEN              gh auth; callers on a machine whose active gh account cannot' \
		'                        read the repo prefix it, e.g.' \
		'                        GH_TOKEN=$(gh auth token --user <account>) scripts/dev/pre-enqueue-check.sh ...' \
		'  ESHU_REVIEWD_AUTHORS  comma-separated GitHub logins trusted to post reviewd' \
		'                        verdict markers (default: linuxdynasty,reviewd[bot],eshu-reviewd[bot])' \
		'  PRE_ENQUEUE_REPO      owner/name override (default: gh repo view)' \
		'  PRE_ENQUEUE_REMOTE    git remote to fetch from (default: origin)' \
		'  PRE_ENQUEUE_CI_GATES  ci-gates command, split on whitespace with no quoting' \
		'                        (default: go -C <repo>/go run ./internal/devcmd/ci-gates)' \
		'  PRE_ENQUEUE_REGISTRY  registry path (default: <repo>/specs/ci-gates.v1.yaml)' \
		'  PRE_ENQUEUE_CHECK_SHAPE  check-shape.sh path (default: the kit-installed' \
		'                        .claude/skills/eshu-publish or .agents/skills copy in this' \
		'                        checkout or the main checkout of a linked worktree)' \
		'  GH, GIT               command overrides for testing (default: gh, git)'
}

# shellcheck source=scripts/lib/ai-attribution-pattern.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/lib/ai-attribution-pattern.sh"
# shellcheck source=scripts/lib/private-identifier-pattern.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/lib/private-identifier-pattern.sh"
# shellcheck source=scripts/lib/pre-enqueue-check-contexts.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/lib/pre-enqueue-check-contexts.sh"
# shellcheck source=scripts/lib/pre-enqueue-check-attempts.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/lib/pre-enqueue-check-attempts.sh"
# shellcheck source=scripts/lib/pre-enqueue-check-checks.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/lib/pre-enqueue-check-checks.sh"
# shellcheck source=scripts/lib/pre-enqueue-check-body.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/lib/pre-enqueue-check-body.sh"

GH="${GH:-gh}"
GIT="${GIT:-git}"
REMOTE="${PRE_ENQUEUE_REMOTE:-origin}"

# Options come before or between the two positionals. --dispositioned repeats.
positional=()
while [[ $# -gt 0 ]]; do
	case "$1" in
	--dispositioned | --dispositioned=*)
		if [[ "$1" == --dispositioned ]]; then
			[[ $# -ge 2 ]] || {
				usage >&2
				exit 2
			}
			disposition_value="$2"
			shift 2
		else
			disposition_value="${1#--dispositioned=}"
			shift
		fi
		if ! add_disposition "${disposition_value}"; then
			echo "pre-enqueue-check: --dispositioned wants <context>=<issue-or-reason>, got '${disposition_value}'" >&2
			usage >&2
			exit 2
		fi
		;;
	-*)
		usage >&2
		exit 2
		;;
	*)
		positional+=("$1")
		shift
		;;
	esac
done
set -- ${positional[@]+"${positional[@]}"}
if [[ $# -ne 2 ]]; then
	usage >&2
	exit 2
fi
pr="$1"
want="$2"
if ! [[ "${pr}" =~ ^[0-9]+$ ]]; then
	echo "pre-enqueue-check: pr-number must be numeric, got '${pr}'" >&2
	exit 2
fi
if ! [[ "${want}" =~ ^[0-9a-f]{40}$ ]]; then
	echo "pre-enqueue-check: expected-head-sha must be a full 40-hex SHA, got '${want}'" >&2
	exit 2
fi
for tool in jq "${GH}" "${GIT}"; do
	command -v "${tool}" >/dev/null 2>&1 || {
		echo "pre-enqueue-check: ${tool} is required" >&2
		exit 2
	}
done

failed=()
pass() { printf 'PASS %-11s %s\n' "$1" "$2"; }
fail() {
	printf 'FAIL %-11s %s\n' "$1" "$2"
	failed+=("$1")
}
note() { printf '     %-11s %s\n' "$1" "$2"; }

repo="${PRE_ENQUEUE_REPO:-}"
if [[ -z "${repo}" ]]; then
	repo="$("${GH}" repo view --json nameWithOwner 2>/dev/null | jq -r '.nameWithOwner // empty' 2>/dev/null)"
fi
if [[ -z "${repo}" || "${repo}" != */* ]]; then
	echo "pre-enqueue-check: cannot resolve the repo slug (set PRE_ENQUEUE_REPO=owner/name)" >&2
	exit 2
fi
owner="${repo%%/*}"
name="${repo#*/}"

# The ruleset-required set comes from the gate registry (#9094), never a list here.
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
contexts_error=""
if ! load_contexts "${repo_root}"; then
	echo "pre-enqueue-check: cannot read the ruleset-required contexts (${contexts_error}); set PRE_ENQUEUE_CI_GATES or run from a checkout with Go" >&2
	exit 2
fi

# The publish skill's shape check is installed by the eshu-agent-kit, not
# committed. A missing install is a setup error (exit 2) with the fix, never a
# silent skip: a skipped shape check would read as a clean body (#12129).
check_shape_error=""
if ! resolve_check_shape "${repo_root}"; then
	echo "pre-enqueue-check: ${check_shape_error}" >&2
	exit 2
fi

# ensure_commit <sha>: make <sha> present locally, fetching it by SHA from the
# remote when missing. GitHub serves any reachable SHA (PR heads via
# refs/pull/N/head, merge groups via gh-readonly-queue refs).
ensure_commit() {
	"${GIT}" cat-file -e "$1^{commit}" 2>/dev/null && return 0
	"${GIT}" fetch --quiet --no-tags "${REMOTE}" "$1" >/dev/null 2>&1 || return 1
	"${GIT}" cat-file -e "$1^{commit}" 2>/dev/null
}

# --- arm 1: pr-state ---------------------------------------------------------
pr_json="$("${GH}" pr view "${pr}" --repo "${repo}" \
	--json state,isDraft,headRefOid,mergeStateStatus,title,body,files,reviews 2>/dev/null)"
if ! jq -e 'type == "object"' >/dev/null 2>&1 <<<"${pr_json}"; then
	fail pr-state "gh pr view ${pr} returned no PR JSON"
	pr_json='{}'
else
	state="$(jq -r '.state // "?"' <<<"${pr_json}")"
	draft="$(jq -r '.isDraft | tostring' <<<"${pr_json}")"
	head="$(jq -r '.headRefOid // "?"' <<<"${pr_json}")"
	if [[ "${state}" != OPEN ]]; then
		fail pr-state "state=${state}, want OPEN"
	elif [[ "${draft}" != false ]]; then
		fail pr-state "isDraft=${draft}, want false"
	elif [[ "${head}" != "${want}" ]]; then
		fail pr-state "headRefOid=${head} != expected ${want}"
	else
		pass pr-state "OPEN, ready, head ${want}"
	fi
fi
pr_files="$(jq -r '.files[]?.path' <<<"${pr_json}" | sort -u)"

# --- arm 2: merge-main -------------------------------------------------------
head_ok=1
mb=""
base=""
ensure_commit "${want}" || head_ok=0
if ! "${GIT}" fetch --quiet --no-tags "${REMOTE}" main >/dev/null 2>&1; then
	fail merge-main "git fetch ${REMOTE} main failed"
elif [[ "${head_ok}" -eq 0 ]]; then
	fail merge-main "head ${want} not fetchable from ${REMOTE}"
else
	base="$("${GIT}" rev-parse "${REMOTE}/main" 2>/dev/null)"
	# The merge base comes first: with none there is nothing to merge-tree or
	# measure drift against, and the arm reports that one cause, not two.
	mb="$("${GIT}" merge-base "${base}" "${want}" 2>/dev/null)"
	if [[ -z "${mb}" ]]; then
		fail merge-main "no merge base between ${REMOTE}/main and ${want}"
	else
		if out="$("${GIT}" merge-tree --write-tree --name-only "${base}" "${want}" 2>&1)"; then
			pass merge-main "clean against ${REMOTE}/main ${base}"
		else
			fail merge-main "conflict against ${REMOTE}/main ${base}: $(sed -n '2,6p' <<<"${out}" | tr '\n' ' ')"
		fi
		# Base drift: how far main has moved past the merge base, and which
		# files both sides changed. A clean merge-tree can still hide a
		# regenerated artifact (ci-gates.md) that must be rebuilt, so the
		# arbiter needs this even when the merge is clean. Each git call is
		# checked: a failed diff must not print "none".
		if ahead="$("${GIT}" rev-list --count "${mb}..${base}" 2>/dev/null)" &&
			main_files="$("${GIT}" diff --name-only "${mb}" "${base}" 2>/dev/null)" &&
			head_files="$("${GIT}" diff --name-only "${mb}" "${want}" 2>/dev/null)"; then
			both="$(comm -12 <(sort -u <<<"${main_files}") <(sort -u <<<"${head_files}") | sed '/^$/d' | paste -sd, -)"
			note merge-main "base drift: ${ahead} commit(s) on ${REMOTE}/main since the merge base; files changed on both sides: ${both:-none}"
		else
			fail merge-main "base drift could not be computed from merge base ${mb}"
		fi
	fi
fi

# --- arm 3: merge-queue ------------------------------------------------------
# in_group records whether this PR is already a merge-queue entry; the checks
# arm reads it (GitHub reports mergeStateStatus UNKNOWN for a queued PR).
# main has no merge queue (#8288): GraphQL returns mergeQueue null, the entries
# read as empty, and the arm passes with "queue empty".
in_group=0
# shellcheck disable=SC2016 # GraphQL variables, not shell expansions.
queue_query='query($owner:String!,$name:String!){repository(owner:$owner,name:$name){mergeQueue(branch:"main"){entries(first:100){pageInfo{hasNextPage} nodes{position headCommit{oid} pullRequest{number}}}}}}'
queue_json="$("${GH}" api graphql -f query="${queue_query}" -F owner="${owner}" -F name="${name}" 2>/dev/null)"
if ! jq -e '.data.repository' >/dev/null 2>&1 <<<"${queue_json}"; then
	fail merge-queue "merge-queue GraphQL read failed"
elif [[ "$(jq -r '.data.repository.mergeQueue.entries.pageInfo.hasNextPage // false' <<<"${queue_json}")" == true ]]; then
	fail merge-queue "queue has more than 100 entries; cannot see the tip"
else
	others="$(jq -c --argjson pr "${pr}" '[.data.repository.mergeQueue.entries.nodes // [] | .[]
		| select(.pullRequest.number != $pr)] | sort_by(.position)' <<<"${queue_json}")"
	if jq -e --argjson pr "${pr}" '[.data.repository.mergeQueue.entries.nodes // [] | .[]
		| select(.pullRequest.number == $pr)] | length > 0' >/dev/null <<<"${queue_json}"; then
		note merge-queue "PR #${pr} is already queued"
		in_group=1
	fi
	if [[ "$(jq 'length' <<<"${others}")" -eq 0 ]]; then
		pass merge-queue "queue empty"
	else
		while IFS=$'\t' read -r qpr qpos; do
			qfiles="$("${GH}" pr view "${qpr}" --repo "${repo}" --json files 2>/dev/null |
				jq -r '.files[]?.path' 2>/dev/null | sort -u)"
			overlap="$(comm -12 <(printf '%s\n' "${pr_files}") <(printf '%s\n' "${qfiles}") | sed '/^$/d' | paste -sd, -)"
			note merge-queue "queued #${qpr} (position ${qpos}) file overlap: ${overlap:-none}"
		done < <(jq -r '.[] | [.pullRequest.number, .position] | @tsv' <<<"${others}")
		# An entry's headCommit is the GitHub-built merge-group commit (main
		# plus every PR up to that entry), not the PR's own head. #7311's
		# entry 26a514a55 has parent main 98394122f; its PR head was
		# f9992c17f. So merging against the last entry covers the whole queue.
		tip="$(jq -r '.[-1].headCommit.oid // empty' <<<"${others}")"
		tip_pr="$(jq -r '.[-1].pullRequest.number' <<<"${others}")"
		if [[ -z "${tip}" ]]; then
			fail merge-queue "queue tip (#${tip_pr}) has no headCommit"
		elif ! ensure_commit "${tip}"; then
			fail merge-queue "queue tip ${tip} (#${tip_pr}) not fetchable from ${REMOTE}"
		elif [[ "${head_ok}" -eq 0 ]]; then
			fail merge-queue "head ${want} not fetchable from ${REMOTE}"
		elif out="$("${GIT}" merge-tree --write-tree --name-only "${tip}" "${want}" 2>&1)"; then
			pass merge-queue "clean against queue tip ${tip} (#${tip_pr})"
		else
			fail merge-queue "conflict against queue tip ${tip} (#${tip_pr}): $(sed -n '2,6p' <<<"${out}" | tr '\n' ' ')"
		fi
	fi
fi

# --- arm 4: checks -----------------------------------------------------------
# The merge rule, not "every row green" (#9094): see
# scripts/lib/pre-enqueue-check-checks.sh. The required set comes from ci-gates.
run_checks_arm

# --- arm 5: threads ----------------------------------------------------------
# shellcheck disable=SC2016 # GraphQL variables, not shell expansions.
threads_query='query($owner:String!,$name:String!,$pr:Int!){repository(owner:$owner,name:$name){pullRequest(number:$pr){reviewThreads(first:100){totalCount pageInfo{hasNextPage} nodes{isResolved}}}}}'
threads_json="$("${GH}" api graphql -f query="${threads_query}" -F owner="${owner}" -F name="${name}" -F pr="${pr}" 2>/dev/null)"
rt='.data.repository.pullRequest.reviewThreads'
if ! jq -e "${rt} | type == \"object\"" >/dev/null 2>&1 <<<"${threads_json}"; then
	fail threads "reviewThreads GraphQL read failed"
elif [[ "$(jq -r "${rt}.pageInfo.hasNextPage" <<<"${threads_json}")" == true ]]; then
	fail threads "more than 100 review threads; cannot verify all resolved"
else
	unresolved="$(jq "[${rt}.nodes[] | select(.isResolved | not)] | length" <<<"${threads_json}")"
	total_threads="$(jq "${rt}.totalCount" <<<"${threads_json}")"
	# Check the latest non-dismissed reviewd review on HEAD from an authorized
	# posting identity (ESHU_REVIEWD_AUTHORS, default
	# linuxdynasty,reviewd[bot],eshu-reviewd[bot]). Match head and verdict
	# markers on trimmed full lines (stripping \r) so prose quoting a marker or
	# another author forging a clean marker never cancels a real blocking
	# verdict; fail closed on jq or allowlist errors.
	reviewd_authors_csv="${ESHU_REVIEWD_AUTHORS:-linuxdynasty,reviewd[bot],eshu-reviewd[bot]}"
	# shellcheck disable=SC2016 # jq variables, not shell expansions.
	reviewd_verdict="$(jq -r \
		--arg m "<!-- reviewd:head=${want} -->" \
		--arg authors_csv "${reviewd_authors_csv}" '
		($authors_csv | split(",") | map(gsub("^[[:space:]]+|[[:space:]]+$"; "") | ascii_downcase | select(length > 0))) as $authors |
		if ($authors | length) == 0 then "unreadable"
		else
			[.reviews // [] | .[]
			 | select((.state // "") != "DISMISSED")
			 | ((.author.login // "") | ascii_downcase | if startswith("app/") then (.[4:] + "[bot]") else . end) as $login
			 | select($login | IN($authors[]))
			 | (.body // "")
			 | select(split("\n") | map(sub("\r$"; "")) | any(. == $m))] | last // "" |
			if . == "" then "none"
			else
				([split("\n")[] | sub("\r$"; "") | select(startswith("<!-- reviewd:verdict="))] | last // "") as $v |
				if ($v | startswith("<!-- reviewd:verdict=blocking ") or . == "<!-- reviewd:verdict=blocking-->") then "blocking"
				elif ($v | startswith("<!-- reviewd:verdict=clean ") or . == "<!-- reviewd:verdict=clean-->") then "clean"
				elif test("Missing required proof|\\*\\*P0\\*\\* [1-9]|\\*\\*P1\\*\\* [1-9]") then "blocking"
				else "clean" end
			end
		end' <<<"${pr_json}" 2>/dev/null)" || reviewd_verdict="unreadable"
	if [[ "${unresolved}" -gt 0 ]]; then
		fail threads "${unresolved} unresolved of ${total_threads}"
	elif [[ "${reviewd_verdict}" == unreadable ]]; then
		fail threads "reviewd verdict parse failed on ${want}"
	elif [[ "${reviewd_verdict}" == blocking ]]; then
		fail threads "blocking reviewd verdict on ${want} (0 unresolved of ${total_threads} inline threads; fix findings and re-push)"
	else
		pass threads "0 unresolved of ${total_threads}"
	fi
fi

# --- arm 6: body -------------------------------------------------------------
body="$(jq -r '.body // ""' <<<"${pr_json}")"
closes="$(rg -oi '\b(close[sd]?|fix(e[sd])?|resolve[sd]?):?[[:space:]]+#[0-9]+' <<<"${body}" | paste -sd, -)"
references="$(rg -oi '#[0-9]+' <<<"${body}" | sort -fu | paste -sd, -)"
closing_references="$(rg -oi '#[0-9]+' <<<"${closes}" | sort -fu | paste -sd, -)"
non_closing_references="${references}"
while IFS= read -r closing_reference; do
	[[ -n "${closing_reference}" ]] || continue
	non_closing_references="$(tr ',' '\n' <<<"${non_closing_references}" |
		rg -Fvx -- "${closing_reference}" | paste -sd, -)"
done <<<"$(tr ',' '\n' <<<"${closing_references}")"
# rg exits 1 for "no match" and 2+ for an error (e.g. an invalid pattern); an
# error must fail the arm, never read as a clean body.
attrib_hits="$(rg -oi -e "${AI_ATTRIBUTION_PATTERN}" <<<"${body}")"
attrib_rc=$?
attrib="$(sort -fu <<<"${attrib_hits}" | sed '/^$/d' | paste -sd, -)"
# The private-identifier scan follows the same exit-code rule. The report names
# the body line numbers only: the failure text reaches a terminal, a PR comment
# and CI logs, and must not repeat the identifier it refuses.
private_rc=0
private_hits="$(rg -n -e "${PRIVATE_IDENTIFIER_PATTERN}" <<<"${body}")" || private_rc=$?
private_lines="$(cut -d: -f1 <<<"${private_hits}" | sed '/^$/d' | paste -sd, -)"
body_bad=()
[[ -n "${closes}" || -n "${references}" ]] || body_bad+=("no issue reference (#N or Closes/Fixes/Resolves #N)")
if [[ "${attrib_rc}" -gt 1 ]]; then
	body_bad+=("attribution scan failed (rg exit ${attrib_rc}); body not verified")
elif [[ -n "${attrib}" ]]; then
	body_bad+=("AI attribution: ${attrib}")
fi
if [[ "${private_rc}" -gt 1 ]]; then
	body_bad+=("private-identifier scan failed (rg exit ${private_rc}); body not verified")
elif [[ -n "${private_lines}" ]]; then
	body_bad+=("environment or organization identifier on body line(s) ${private_lines}")
fi
if [[ ${#body_bad[@]} -eq 0 ]]; then
	body_note=""
	if [[ -n "${closes}" ]]; then
		body_note="closing keywords: ${closes} (confirm each is meant to close)"
	fi
	if [[ -n "${non_closing_references}" ]]; then
		[[ -z "${body_note}" ]] || body_note+="; "
		body_note+="non-closing references: ${non_closing_references} (do not close on merge)"
	fi
	pass body "${body_note}"
else
	fail body "$(printf '%s; ' "${body_bad[@]}")"
fi

# --- arm 7: shape ------------------------------------------------------------
run_shape_arm "${body}"

# --- arm 8: closing ----------------------------------------------------------
run_closing_arm "$(jq -r '.title // ""' <<<"${pr_json}")" "${body}" "${mb}" "${want}" "${base:-}"

if [[ ${#failed[@]} -eq 0 ]]; then
	echo "pre-enqueue-check: PASS #${pr} @ ${want}"
	exit 0
fi
echo "pre-enqueue-check: FAIL #${pr} @ ${want} (failed: ${failed[*]})"
exit 1

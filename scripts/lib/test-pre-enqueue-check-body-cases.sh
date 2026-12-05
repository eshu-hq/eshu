#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
# shellcheck disable=SC2154 # the parent self-test defines work, target and repo_root.
#
# Shape and closing-keyword cases for scripts/dev/test-pre-enqueue-check.sh
# (#12129). Sourced, not run: it uses the parent's new_case, edit, run,
# expect_red and check helpers and its ${FIXTURES}, ${OUT}, ${RC}, ${CLONE},
# ${HEAD_SHA}, ${work}, ${repo_root} and ${target} state, and the head commits
# the parent seeds: HEAD_RESOLVED (subject ends "resolved (#7332)"),
# HEAD_TRAILER (a "Fixes #7332" line in the message body), HEAD_REFS
# (a "Refs #7332 and refs #7088" message body).

# set_head <sha>: point the fixture PR at a different head commit.
set_head() {
	# shellcheck disable=SC2016 # jq variable, not a shell expansion.
	edit pr.json '.headRefOid = $h' --arg h "$1"
}
# body_edit <text>: replace the PR body.
body_edit() {
	# shellcheck disable=SC2016 # jq variable, not a shell expansion.
	edit pr.json '.body = $b' --arg b "$1"
}

# --- shape arm ---------------------------------------------------------------
new_case shape-clean
run
ok=0
rg -q '^PASS shape +check-shape.sh --pr: no FAIL line$' <<<"${OUT}" || ok=1
rg -q '^--pr ' "${FIXTURES}/shape-calls.log" || ok=1
check "GREEN the shape arm runs check-shape.sh --pr and passes a clean body" "${ok}"

new_case shape-fail
body_edit $'Fixes #7332.\n\nSHAPE-FAIL\n'
expect_red "check-shape FAIL line" shape
ok=0
rg -q '^FAIL shape +FAIL lead: ' <<<"${OUT}" || ok=1
check "RED the shape FAIL names the rule check-shape reported" "${ok}"

new_case shape-quiet-fail
body_edit $'Fixes #7332.\n\nSHAPE-QUIET-FAIL\n'
expect_red "check-shape exits 1 with no FAIL line" shape

new_case shape-usage
body_edit $'Fixes #7332.\n\nSHAPE-USAGE\n'
expect_red "check-shape exits 2 (body not verified)" shape

# A missing install is a setup error with the fix, never a silent skip.
new_case shape-missing
set +e
OUT="$(cd "${CLONE}" && PRE_ENQUEUE_CHECK_SHAPE="${work}/no-such-check-shape.sh" "${target}" "${FAKE_PR}" "${HEAD_SHA}" 2>&1)"
RC=$?
set -e
ok=0
[[ "${RC}" -eq 2 ]] || ok=1
rg -q 'no-such-check-shape.sh is not a file' <<<"${OUT}" || ok=1
if rg -q '^(PASS|FAIL) ' <<<"${OUT}"; then ok=1; fi
check "RED a missing check-shape.sh exits 2 before any arm runs" "${ok}"

# Default lookup: a kit-installed copy under .claude/skills/eshu-publish in the
# checkout the script lives in, and the missing-install message names the fix.
# The script is copied with the libs it sources so its repo root is the fixture.
install_root="${work}/installed"
mkdir -p "${install_root}/scripts/dev" "${install_root}/scripts/lib" "${install_root}/specs"
cp "${target}" "${install_root}/scripts/dev/"
cp "${repo_root}"/scripts/lib/pre-enqueue-check-*.sh "${repo_root}"/scripts/lib/ai-attribution-pattern.sh \
	"${repo_root}"/scripts/lib/private-identifier-pattern.sh "${install_root}/scripts/lib/"
git -C "${install_root}" init -q
new_case shape-default-lookup
set +e
OUT="$(cd "${CLONE}" && env -u PRE_ENQUEUE_CHECK_SHAPE "${install_root}/scripts/dev/pre-enqueue-check.sh" "${FAKE_PR}" "${HEAD_SHA}" 2>&1)"
RC=$?
set -e
ok=0
[[ "${RC}" -eq 2 ]] || ok=1
rg -q 'check-shape.sh is not installed .*install the eshu-agent-kit' <<<"${OUT}" || ok=1
check "RED no installed publish skill exits 2 and names the installer" "${ok}"
mkdir -p "${install_root}/.claude/skills/eshu-publish/scripts"
cp "${work}/bin/check-shape.sh" "${install_root}/.claude/skills/eshu-publish/scripts/check-shape.sh"
set +e
OUT="$(cd "${CLONE}" && env -u PRE_ENQUEUE_CHECK_SHAPE "${install_root}/scripts/dev/pre-enqueue-check.sh" "${FAKE_PR}" "${HEAD_SHA}" 2>&1)"
RC=$?
set -e
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
rg -q '^PASS shape ' <<<"${OUT}" || ok=1
check "GREEN the kit-installed .claude/skills/eshu-publish copy is found without the override" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'

# --- closing arm: REDs --------------------------------------------------------
new_case closing-undeclared-body
body_edit $'Refs #7332.\n\nTightens the gate.\n\nThis fixes #7088 too.\n'
expect_red "closing keyword in the body that line 1 does not declare" closing
ok=0
rg -q '^FAIL closing +#7088 in the PR body; ' <<<"${OUT}" || ok=1
check "RED the closing FAIL names the issue and where it was found" "${ok}"

new_case closing-undeclared-second
body_edit $'Fixes #7332.\n\nTightens the gate.\n\nCloses #7088\n'
expect_red "line 1 declares #7332 only, #7088 is another close" closing

new_case closing-title
edit pr.json '.title = "Resolves #7088 in the gate"'
expect_red "closing keyword in the PR title" closing

# These two bodies say Refs on line 1, so nothing declares #7332 and a commit
# that closes it must fail.
new_case closing-subject-resolved
body_edit $'Refs #7332.\n\nTightens the gate.\n'
set_head "${HEAD_RESOLVED}"
expect_red "commit subject ending 'resolved (#7332)'" closing "${HEAD_RESOLVED}"
ok=0
rg -q '^FAIL closing +#7332 in commit [0-9a-f]{9} \(Record how requests resolved \(#7332\)\); ' <<<"${OUT}" || ok=1
check "RED the commit finding names the commit and subject" "${ok}"

new_case closing-trailer
body_edit $'Refs #7332.\n\nTightens the gate.\n'
set_head "${HEAD_TRAILER}"
expect_red "Fixes #7332 on a commit body line" closing "${HEAD_TRAILER}"

# GitHub closes on a keyword in any case, after a colon, and ignores negation.
for text in 'CLOSES #7088' 'closed: #7088' 'Resolved #7088' 'fix (#7088)' 'This does not close #7088.' 'Fixes owner/repo#7088' 'resolves GH-7088'; do
	new_case "closing-form-$(tr -c 'A-Za-z0-9' '-' <<<"${text}")"
	body_edit "$(printf 'Refs #7332.\n\nTightens the gate.\n\n%s\n' "${text}")"
	expect_red "closing form '${text}'" closing
done

# --- closing arm: GREENs ------------------------------------------------------
# The base fixture's body is "Fixes #7332." on line 1: declared, passes.
new_case closing-declared
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
rg -q '^PASS closing +no undeclared closing reference .*declared by line 1: #7332\)$' <<<"${OUT}" || ok=1
check "GREEN a close declared on line 1 passes" "${ok}"

new_case closing-declared-in-commit
set_head "${HEAD_TRAILER}"
run "${HEAD_TRAILER}"
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
check "GREEN a commit that closes the issue line 1 declares passes" "${ok}"

new_case closing-refs-only
body_edit $'Refs #7332.\n\nTightens the gate. Related: #7088, see also refs #7090.\n'
set_head "${HEAD_REFS}"
run "${HEAD_REFS}"
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
rg -q '^PASS closing +no undeclared closing reference .*declared by line 1: none\)$' <<<"${OUT}" || ok=1
check "GREEN Refs #N in the body and in a commit never closes" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'

# Words that only contain a keyword are not keywords.
new_case closing-lookalikes
body_edit $'Refs #7332.\n\nAn unresolved #7088 thread, a prefix #7090 fix list, the fixture #7091 and the enclosed #7092 note.\n'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
check "GREEN unresolved, prefix, fixture and enclosed are not closing keywords" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'

# A main commit that merging main brings into the branch is not a PR commit:
# it is already on main, so its "Fixes #7999" neither fails the arm nor needs
# declaring.
new_case closing-merged-main "${work}/origin-main-fixes.git"
set_head "${HEAD_MERGED_MAIN}"
run "${HEAD_MERGED_MAIN}"
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
rg -q '^PASS closing ' <<<"${OUT}" || ok=1
check "GREEN a closing keyword in a main commit the branch merged is not the PR's" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'
# The arm itself, called with the fork point as its merge base (a criss-cross
# history can make git pick such a base): main's tip still bounds the range.
closing_direct="$(
	cd "${work}/seed" || exit 1
	# GIT and the three reporters are read and called by the sourced body lib.
	# shellcheck disable=SC2034
	GIT=git
	# shellcheck disable=SC2329
	pass() { printf 'PASS %s\n' "$1"; }
	# shellcheck disable=SC2329
	fail() { printf 'FAIL %s %s\n' "$1" "$2"; }
	# shellcheck disable=SC2329
	note() { :; }
	# shellcheck source=scripts/lib/pre-enqueue-check-body.sh
	. "${repo_root}/scripts/lib/pre-enqueue-check-body.sh"
	run_closing_arm "Tighten the gate" $'Fixes #7332.\n' "$(git merge-base main feature)" \
		"${HEAD_MERGED_MAIN}" "$(git rev-parse main-fixes)"
)"
ok=0
rg -q '^PASS closing$' <<<"${closing_direct}" || ok=1
check "GREEN the closing arm ranges from main's tip, not an older merge base" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '    | %s\n' "${closing_direct}"
# The same history through the real entry point: a git whose merge-base answers
# with the fork point, as a criss-cross history can. Only the call site passing
# the fetched main tip keeps the merged "Fixes #7999" out of the range.
fork_point="$(git -C "${work}/seed" merge-base main feature)"
mkdir -p "${work}/oldbase"
# shellcheck disable=SC2016 # the wrapper's own variables expand when it runs
printf '%s\n' '#!/usr/bin/env bash' \
	'if [ "$1" = merge-base ] && [ "$#" -eq 3 ]; then printf "%s\n" "${OLDBASE_FORK}"; exit 0; fi' \
	'exec git "$@"' >"${work}/oldbase/git"
chmod +x "${work}/oldbase/git"
new_case closing-old-merge-base "${work}/origin-main-fixes.git"
set_head "${HEAD_MERGED_MAIN}"
OLDBASE_FORK="${fork_point}" GIT="${work}/oldbase/git" run "${HEAD_MERGED_MAIN}"
ok=0
# The range main-tip..head holds the feature commit and the merge: 2 commits.
# The head as the tip scans none, and the fork point adds the merged main commit.
rg -q '^PASS closing +no undeclared closing reference in the title, the body or 2 commit\(s\) ' <<<"${OUT}" || ok=1
rg -q '^FAIL closing ' <<<"${OUT}" && ok=1
check "GREEN pre-enqueue-check passes main's tip to the closing arm when git picks an older merge base" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'

# Without a merge base merge-main already fails closed; the closing arm adds a
# note instead of a second FAIL for the same cause.
new_case closing-no-merge-base "${work}/origin-unrelated.git"
run
ok=0
[[ "${RC}" -eq 1 ]] || ok=1
[[ "$(fail_lines)" == 1 ]] || ok=1
rg -q '^FAIL merge-main ' <<<"${OUT}" || ok=1
rg -q '^     closing +no merge base: the branch commit messages were not read' <<<"${OUT}" || ok=1
check "RED no merge base fails once (merge-main) and the closing arm notes why it did not run" "${ok}"

# --- the real check-shape.sh (optional) ---------------------------------------
# PRE_ENQUEUE_REAL_CHECK_SHAPE=<path to the kit's check-shape.sh> runs the same
# two cases through the real script. The CI job that runs this file has no kit
# installed, so the cases above carry the proof there.
if [[ -n "${PRE_ENQUEUE_REAL_CHECK_SHAPE:-}" ]]; then
	real_good=$'Fixes #7332. Tightens the pre-merge check.\n\n**The pre-merge check now runs the publish skill'\''s shape check and fails on any FAIL line. A body that breaks the shape rules no longer reaches review.**\n\n| At a glance | |\n|---|---|\n| Behavior change | A bad body fails the check. |\n| Size | One script. |\n| Proof | The self-test. |\n| Review | Pending. |\n'
	new_case real-shape-green
	body_edit "${real_good}"
	PRE_ENQUEUE_CHECK_SHAPE="${PRE_ENQUEUE_REAL_CHECK_SHAPE}" run
	ok=0
	[[ "${RC}" -eq 0 ]] || ok=1
	check "GREEN (real check-shape.sh) a shape-valid body passes" "${ok}"
	[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'
	new_case real-shape-red
	body_edit $'No reference on line one.\n\nTightens the gate.\n'
	ok=0
	set +e
	OUT="$(cd "${CLONE}" && PRE_ENQUEUE_CHECK_SHAPE="${PRE_ENQUEUE_REAL_CHECK_SHAPE}" "${target}" "${FAKE_PR}" "${HEAD_SHA}" 2>&1)"
	RC=$?
	set -e
	[[ "${RC}" -eq 1 ]] || ok=1
	rg -q '^FAIL shape +FAIL ref: ' <<<"${OUT}" || ok=1
	check "RED (real check-shape.sh) a body with no Refs line fails the shape arm" "${ok}"
	[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'
fi

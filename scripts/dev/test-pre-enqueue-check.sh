#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Hermetic self-test for scripts/dev/pre-enqueue-check.sh (#7332). No GitHub,
# no network: a fake `gh` on PATH (scripts/lib/test-pre-enqueue-check-fake-gh.sh)
# serves per-case JSON fixtures, and a local bare repository stands in for
# origin so the merge-tree arms run real `git merge-tree` over real conflicts,
# fetching the head and queue-tip commits by SHA the way they are fetched from
# GitHub.
#
# One all-green case must exit 0; each seeded RED must exit 1 with exactly one
# FAIL line, naming the arm it seeds.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
target="${repo_root}/scripts/dev/pre-enqueue-check.sh"
work="$(mktemp -d)"
# #8673: keep fixture repos out of the host git-ai daemon's Trace2 tracking.
# The daemon keys on its Trace2 socket env; any git process that emits to it
# teaches the daemon the fixture path (fixtures and their gate runs inherit
# this env). GIT_TRACE2_EVENT=0 disables the event stream (same convention as
# test-verify-moved-file-refs.sh); PERF likewise. Teardown retries stay as
# belt-and-braces.
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -rf "${work}"' EXIT

for tool in jq rg git; do
	command -v "${tool}" >/dev/null || {
		echo "test-pre-enqueue-check: ${tool} is required" >&2
		exit 1
	}
done
[[ -x "${target}" ]] || {
	echo "test-pre-enqueue-check: missing executable ${target}" >&2
	exit 1
}

# Isolate git from the caller: hooks export GIT_DIR into worktrees, and user
# config (signing, hooksPath) must not leak into the fixture repositories.
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.invalid
export GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.invalid

pass=0
fail=0
check() {
	if [[ "$2" -eq 0 ]]; then
		printf 'PASS: %s\n' "$1"
		pass=$((pass + 1))
	else
		printf 'FAIL: %s\n' "$1"
		fail=$((fail + 1))
	fi
}

# --- git fixture -------------------------------------------------------------
g() { git -C "$1" "${@:2}" >/dev/null 2>&1; }
seed="${work}/seed"
git init -q -b main "${seed}"
printf 'a1\n' >"${seed}/a.txt"
printf 'b1\n' >"${seed}/b.txt"
g "${seed}" add -A && g "${seed}" commit -qm base
# commit_on <branch> <file> <content> [message]: one commit on a branch cut
# from base; the message defaults to the branch name.
commit_on() {
	g "${seed}" checkout -q -B "$1" main
	printf '%s\n' "$3" >"${seed}/$2"
	g "${seed}" commit -qam "${4:-$1}"
	git -C "${seed}" rev-parse HEAD
}
HEAD_SHA="$(commit_on feature a.txt head)"
TIP_OK="$(commit_on q-ok b.txt tip)"
TIP_BAD="$(commit_on q-bad a.txt tip)"
# Heads for the closing-keyword cases (scripts/lib/test-pre-enqueue-check-body-cases.sh).
# GitHub closed #7212 on PR #7679 for a subject ending "resolved (#7212)".
HEAD_RESOLVED="$(commit_on feature-resolved a.txt head 'Record how requests resolved (#7332)')"
HEAD_TRAILER="$(commit_on feature-trailer a.txt head $'Tighten the gate\n\nFixes #7332')"
HEAD_REFS="$(commit_on feature-refs a.txt head $'Tighten the gate\n\nRefs #7332 and refs #7088')"
g "${seed}" checkout -q main
new_origin() {
	git clone -q --bare "${seed}" "$1"
	git -C "$1" config uploadpack.allowAnySHA1InWant true
}
new_origin "${work}/origin.git"
# origin-conflict.git: main moved on and now conflicts with the PR head.
new_origin "${work}/origin-conflict.git"
g "${seed}" checkout -q -B main-moved main
printf 'main2\n' >"${seed}/a.txt"
g "${seed}" commit -qam moved
g "${seed}" push -q "${work}/origin-conflict.git" main-moved:main
# origin-drift.git: main moved on TWO commits (b.txt, then a new c.txt), so the
# PR head (a.txt, one commit) still merges cleanly, shares no file with the
# drift, and the drift count differs from the PR's own commit count.
new_origin "${work}/origin-drift.git"
g "${seed}" checkout -q -B main-drift main
printf 'b2\n' >"${seed}/b.txt"
g "${seed}" commit -qam drift
printf 'c1\n' >"${seed}/c.txt"
g "${seed}" add c.txt && g "${seed}" commit -qm drift2
g "${seed}" push -q "${work}/origin-drift.git" main-drift:main
# origin-unrelated.git: holds the PR head, but its main shares no history with
# it, so there is no merge base at all.
new_origin "${work}/origin-unrelated.git"
g "${seed}" checkout -q --orphan unrelated
g "${seed}" rm -rfq .
printf 'z1\n' >"${seed}/z.txt"
g "${seed}" add z.txt && g "${seed}" commit -qm unrelated
g "${seed}" push -q -f "${work}/origin-unrelated.git" unrelated:main
g "${seed}" checkout -q -f main
# origin-main-fixes.git: main gained a commit whose body says "Fixes #7999",
# and HEAD_MERGED_MAIN is the PR head after merging that main into itself.
new_origin "${work}/origin-main-fixes.git"
g "${seed}" checkout -q -B main-fixes main
printf 'm1\n' >"${seed}/m.txt"
g "${seed}" add m.txt && g "${seed}" commit -qm $'Ship m\n\nFixes #7999'
g "${seed}" checkout -q -B feature-merged "${HEAD_SHA}"
g "${seed}" merge -q --no-edit main-fixes
# shellcheck disable=SC2034 # read by scripts/lib/test-pre-enqueue-check-body-cases.sh
HEAD_MERGED_MAIN="$(git -C "${seed}" rev-parse HEAD)"
g "${seed}" push -q "${work}/origin-main-fixes.git" main-fixes:main feature-merged:feature-merged
g "${seed}" checkout -q -f main

# --- fake gh and case fixtures ----------------------------------------------
export FAKE_PR=100 PRE_ENQUEUE_REPO=eshu-hq/eshu
mkdir -p "${work}/bin"
cp "${repo_root}/scripts/lib/test-pre-enqueue-check-fake-gh.sh" "${work}/bin/gh"
chmod +x "${work}/bin/gh"
cp "${repo_root}/scripts/lib/test-pre-enqueue-check-fake-ci-gates.sh" "${work}/bin/ci-gates"
chmod +x "${work}/bin/ci-gates"
# The check script reads the ruleset-required set from ci-gates (#9094); the
# fake serves the per-case lists. One case below unsets this to run the real
# `go run ./internal/devcmd/ci-gates` against specs/ci-gates.v1.yaml.
export PRE_ENQUEUE_CI_GATES="${work}/bin/ci-gates"
# The publish skill's check-shape.sh is installed by the eshu-agent-kit and is
# not present where this runs in CI, so a fake serves the same contract
# (#12129). The cases file below also runs the real one when
# PRE_ENQUEUE_REAL_CHECK_SHAPE names it.
cp "${repo_root}/scripts/lib/test-pre-enqueue-check-fake-check-shape.sh" "${work}/bin/check-shape.sh"
chmod +x "${work}/bin/check-shape.sh"
export PRE_ENQUEUE_CHECK_SHAPE="${work}/bin/check-shape.sh"
export PATH="${work}/bin:${PATH}"

# new_case <name> [origin]: green fixtures plus a fresh single-branch clone,
# so the head and queue tip are absent locally and must be fetched by SHA.
new_case() {
	FIXTURES="${work}/case-$1"
	CLONE="${FIXTURES}/clone"
	export FIXTURES
	RUN_ARGS=()
	mkdir -p "${FIXTURES}"
	git clone -q --single-branch --branch main "${2:-${work}/origin.git}" "${CLONE}"
	jq -n --arg h "${HEAD_SHA}" '{state:"OPEN",isDraft:false,headRefOid:$h,
		mergeStateStatus:"CLEAN",title:"Tighten the gate",
		body:"Fixes #7332.\n\nTightens the gate.\n",
		files:[{path:"a.txt"},{path:"docs/x.md"}]}' >"${FIXTURES}/pr.json"
	jq -n --arg t "${TIP_OK}" '{data:{repository:{mergeQueue:{entries:{
		pageInfo:{hasNextPage:false},
		nodes:[{position:1,headCommit:{oid:"0000000000000000000000000000000000000001"},pullRequest:{number:201}},
		       {position:2,headCommit:{oid:$t},pullRequest:{number:202}}]}}}}}' >"${FIXTURES}/queue.json"
	jq -n '{files:[{path:"docs/x.md"}]}' >"${FIXTURES}/files-201.json"
	jq -n '{files:[{path:"b.txt"}]}' >"${FIXTURES}/files-202.json"
	# One page of `gh api repos/.../commits/<sha>/check-runs`. A passing check
	# NAMED like a failure proves counting uses status and conclusion, not the
	# name. skipped and neutral are allowed; the three ruleset-required
	# contexts that are check runs (go-core-complete, go-race-complete) are
	# present and green.
	jq -n '{total_count:6,check_runs:[
		{name:"lint",status:"completed",conclusion:"success"},
		{name:"fail-closed-guard pending-rows",status:"completed",conclusion:"success"},
		{name:"docs",status:"completed",conclusion:"skipped"},
		{name:"notes",status:"completed",conclusion:"neutral"},
		{name:"go-core-complete",status:"completed",conclusion:"success"},
		{name:"go-race-complete",status:"completed",conclusion:"success"}]}' >"${FIXTURES}/check-runs.json"
	jq -n '{state:"success",statuses:[{context:"required-gates-complete",state:"success"}]}' >"${FIXTURES}/status.json"
	# The manifest: the two Go umbrellas are ruleset-required, the aggregate
	# publisher is not (specs/ci-gates.v1.yaml, #9089).
	printf 'go-core-complete\ngo-race-complete\nrequired-gates-complete\n' >"${FIXTURES}/contexts-full.txt"
	printf 'go-core-complete\ngo-race-complete\n' >"${FIXTURES}/contexts-ruleset.txt"
	jq -n '{data:{repository:{pullRequest:{reviewThreads:{totalCount:2,
		pageInfo:{hasNextPage:false},nodes:[{isResolved:true},{isResolved:true}]}}}}}' >"${FIXTURES}/threads.json"
}
# edit <fixture> <jq-filter> [jq args...]
edit() {
	local f="${FIXTURES}/$1" filter="$2"
	shift 2
	jq "$@" "${filter}" "${f}" >"${f}.tmp" && mv "${f}.tmp" "${f}"
}
run() {
	set +e
	OUT="$(cd "${CLONE}" && "${target}" ${RUN_ARGS[@]+"${RUN_ARGS[@]}"} "${FAKE_PR}" "${1:-${HEAD_SHA}}" 2>&1)"
	RC=$?
	set -e
	printf '%s\n' "${OUT}" >"${FIXTURES}/out.txt"
}
fail_lines() { rg -c '^FAIL ' <<<"${OUT}" || echo 0; }
# expect_red <desc> <arm>: exit 1, exactly one FAIL line, and it names <arm>.
expect_red() {
	run "${3:-}"
	local ok=0
	[[ "${RC}" -eq 1 ]] || ok=1
	[[ "$(fail_lines)" == 1 ]] || ok=1
	rg -q "^FAIL $2 " <<<"${OUT}" || ok=1
	rg -q "^pre-enqueue-check: FAIL .*\(failed: $2\)$" <<<"${OUT}" || ok=1
	check "RED ${1} -> FAIL ${2}" "${ok}"
	printf '  %s\n' "$(rg "^FAIL " <<<"${OUT}" || echo "(no FAIL line; rc=${RC})")"
	[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'
}

# --- GREEN -------------------------------------------------------------------
new_case green
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
[[ "$(fail_lines)" == 0 ]] || ok=1
[[ "$(rg -c '^PASS ' <<<"${OUT}")" == 8 ]] || ok=1
rg -q "clean against queue tip ${TIP_OK} \(#202\)" <<<"${OUT}" || ok=1
rg -q 'queued #201 \(position 1\) file overlap: docs/x.md$' <<<"${OUT}" || ok=1
rg -q 'queued #202 \(position 2\) file overlap: none$' <<<"${OUT}" || ok=1
rg -q 'closing keywords: Fixes #7332 ' <<<"${OUT}" || ok=1
rg -q 'merge-main  base drift: 0 commit\(s\) on origin/main since the merge base; files changed on both sides: none$' <<<"${OUT}" || ok=1
if rg -q 'non-closing references:' <<<"${OUT}"; then ok=1; fi
check "GREEN all eight arms pass, exit 0" "${ok}"
printf '%s\n' "${OUT}" | sed 's/^/    | /'
ok=0
if rg -v '^(pr view|api graphql|api repos/eshu-hq/eshu/commits/[0-9a-f]{40}/status|api --paginate repos/eshu-hq/eshu/commits/[0-9a-f]{40}/check-runs\?per_page=100(&filter=all)? )' \
	"${FIXTURES}/calls.log" >/dev/null; then ok=1; fi
check "GREEN issues only read calls to gh" "${ok}"

new_case empty-queue
edit queue.json '.data.repository.mergeQueue.entries.nodes = []'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
rg -q '^PASS merge-queue +queue empty$' <<<"${OUT}" || ok=1
check "GREEN empty queue passes with 'queue empty'" "${ok}"

new_case self-queued
edit queue.json '.data.repository.mergeQueue.entries.nodes = [{position:1,headCommit:{oid:"x"},pullRequest:{number:100}}]'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
rg -q 'PR #100 is already queued' <<<"${OUT}" || ok=1
rg -q '^PASS merge-queue +queue empty$' <<<"${OUT}" || ok=1
check "GREEN a queue holding only this PR counts as empty" "${ok}"

# A PR already inside a merge group reads mergeStateStatus UNKNOWN on GitHub
# (PR #8000, ruling a9-135.2). The checks arm then prints IN-GROUP and judges
# the rows (pending, fail, unknown) and required-gates-complete instead of
# requiring CLEAN. queue_self puts this PR in the queue after another entry.
queue_self() {
	edit queue.json '.data.repository.mergeQueue.entries.nodes = [{position:1,headCommit:{oid:"x"},pullRequest:{number:100}}]'
	edit pr.json '.mergeStateStatus = "UNKNOWN"'
}
new_case in-group
queue_self
edit check-runs.json '.check_runs = ([range(124) | {name:("check-\(.)"),status:"completed",conclusion:"success"}]
	+ [{name:"go-core-complete",status:"completed",conclusion:"success"},
	   {name:"go-race-complete",status:"completed",conclusion:"success"},
	   {name:"docs",status:"completed",conclusion:"skipped"}])'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
[[ "$(fail_lines)" == 0 ]] || ok=1
rg -q '^PASS checks +IN-GROUP: complete; go-core-complete,go-race-complete=success; mergeStateStatus=UNKNOWN \(PR is in a merge group\)$' <<<"${OUT}" || ok=1
rg -q 'checks +rows=127 pending=0 fail=0 unknown=0$' <<<"${OUT}" || ok=1
check "GREEN a queued PR with mergeStateStatus UNKNOWN prints IN-GROUP and passes" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'
new_case in-group-pending
queue_self
edit check-runs.json '.check_runs += [{name:"go-race",status:"in_progress",conclusion:null}]'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
rg -q '^     checks +pending=1: go-race' <<<"${OUT}" || ok=1
rg -q '^PASS checks +IN-GROUP: complete; ' <<<"${OUT}" || ok=1
check "GREEN a queued PR with a pending non-required check passes with a note (#9094)" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'
new_case in-group-failing
queue_self
edit check-runs.json '.check_runs += [{name:"go-core",status:"completed",conclusion:"failure"}]'
expect_red "queued PR with a failing check" checks
# A queued PR accepts only UNKNOWN or CLEAN (ruling a9-139.2): any other merge
# state still fails, labeled IN-GROUP and naming the value.
new_case in-group-clean
queue_self
edit pr.json '.mergeStateStatus = "CLEAN"'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
rg -q '^PASS checks +IN-GROUP: complete; go-core-complete,go-race-complete=success; mergeStateStatus=CLEAN ' <<<"${OUT}" || ok=1
check "GREEN a queued PR with mergeStateStatus CLEAN passes" "${ok}"
for state in BLOCKED DIRTY BEHIND; do
	new_case "in-group-${state}"
	queue_self
	# shellcheck disable=SC2016 # jq variable, not a shell expansion.
	edit pr.json '.mergeStateStatus = $m' --arg m "${state}"
	expect_red "queued PR with mergeStateStatus ${state}" checks
	ok=0
	rg -q "^FAIL checks +IN-GROUP: mergeStateStatus=${state}; \$" <<<"${OUT}" || ok=1
	check "RED the queued ${state} row names the merge state" "${ok}"
done
new_case unknown-not-queued
edit pr.json '.mergeStateStatus = "UNKNOWN"'
expect_red "mergeStateStatus UNKNOWN on a PR that is not queued" checks
ok=0
rg -q '^FAIL checks +mergeStateStatus=UNKNOWN; $' <<<"${OUT}" || ok=1
check "RED a non-queued UNKNOWN still names mergeStateStatus" "${ok}"

new_case issue-marker
edit pr.json '.body = "Tightens the gate.\n\nIssue: #7088\n"'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
[[ "$(fail_lines)" == 0 ]] || ok=1
rg -q 'non-closing references: #7088 \(do not close on merge\)' <<<"${OUT}" || ok=1
check "GREEN Issue marker keeps #7088 open" "${ok}"

new_case bare-reference
edit pr.json '.body = "Tightens the gate.\n\n#7088\n"'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
[[ "$(fail_lines)" == 0 ]] || ok=1
rg -q 'non-closing references: #7088 \(do not close on merge\)' <<<"${OUT}" || ok=1
check "GREEN bare issue reference keeps #7088 open" "${ok}"

new_case mixed-references
edit pr.json '.body = "Fixes #7360.\n\nTightens the gate.\n\nIssue: #7088\n"'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
[[ "$(fail_lines)" == 0 ]] || ok=1
rg -q 'closing keywords: Fixes #7360 \(confirm each is meant to close\)' <<<"${OUT}" || ok=1
rg -q 'non-closing references: #7088 \(do not close on merge\)' <<<"${OUT}" || ok=1
check "GREEN mixed references label closure independently" "${ok}"

# --- seeded REDs, one per arm ------------------------------------------------
new_case head-mismatch
expect_red "head moved past the reviewed SHA" pr-state "${TIP_OK}"
new_case draft
edit pr.json '.isDraft = true'
expect_red "draft PR" pr-state
new_case closed
edit pr.json '.state = "MERGED"'
expect_red "PR not open" pr-state
new_case main-conflict "${work}/origin-conflict.git"
expect_red "merge-tree conflict vs origin/main" merge-main
ok=0
rg -q 'merge-main  base drift: 1 commit\(s\) on origin/main since the merge base; files changed on both sides: a\.txt$' <<<"${OUT}" || ok=1
check "drift note names the file main and the PR both changed" "${ok}"
# Drift that shares no file with the PR is reported but does not fail.
new_case main-drift "${work}/origin-drift.git"
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
rg -q 'merge-main  base drift: 2 commit\(s\) on origin/main since the merge base; files changed on both sides: none$' <<<"${OUT}" || ok=1
check "GREEN drift with no shared file is reported, not failed" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'
new_case no-merge-base "${work}/origin-unrelated.git"
expect_red "main shares no history with the head" merge-main
ok=0
rg -q '^FAIL merge-main +no merge base' <<<"${OUT}" || ok=1
check "no-merge-base FAIL names the missing merge base" "${ok}"
# A drift computation that errors must fail the arm, never print "none". The
# wrapper fails exactly ONE drift call per mode, so each check is proven on
# its own: the main-side diff ends at origin/main, the head-side diff does not.
mkdir -p "${work}/badgit"
real_git="$(command -v git)"
printf '%s\n' '#!/usr/bin/env bash' "real='${real_git}'" \
	'[[ "${BADGIT_MODE}" == rev-list && "$1" == rev-list ]] && exit 128' \
	'if [[ "$1" == diff && "$2" == --name-only ]]; then' \
	'	main="$("${real}" rev-parse origin/main)"' \
	'	[[ "${BADGIT_MODE}" == diff-main && "$4" == "${main}" ]] && exit 128' \
	'	[[ "${BADGIT_MODE}" == diff-head && "$4" != "${main}" ]] && exit 128' \
	'fi' 'exec "${real}" "$@"' >"${work}/badgit/git"
chmod +x "${work}/badgit/git"
for mode in rev-list diff-main diff-head; do
	new_case "drift-${mode}-error" "${work}/origin-drift.git"
	BADGIT_MODE="${mode}" GIT="${work}/badgit/git" expect_red "drift ${mode} call that errors" merge-main
done
new_case queue-conflict
edit queue.json '.data.repository.mergeQueue.entries.nodes[1].headCommit.oid = $t' --arg t "${TIP_BAD}"
expect_red "merge-tree conflict vs queue tip" merge-queue
new_case queue-tip-missing
edit queue.json '.data.repository.mergeQueue.entries.nodes[1].headCommit.oid = "1111111111111111111111111111111111111111"'
expect_red "queue tip not fetchable" merge-queue
# The checks arm cases (check runs read through gh api, #8381) live in a
# sibling so this file stays under the 500-line cap.
source "${repo_root}/scripts/lib/test-pre-enqueue-check-checks-cases.sh"
source "${repo_root}/scripts/lib/test-pre-enqueue-check-suite-cases.sh"
source "${repo_root}/scripts/lib/test-pre-enqueue-check-attempts-cases.sh"
source "${repo_root}/scripts/lib/test-pre-enqueue-check-reviewd-cases.sh"
source "${repo_root}/scripts/lib/test-pre-enqueue-check-body-cases.sh"
new_case unresolved
edit threads.json '.data.repository.pullRequest.reviewThreads.nodes[1].isResolved = false'
expect_red "unresolved review thread" threads
new_case threads-truncated
edit threads.json '.data.repository.pullRequest.reviewThreads.pageInfo.hasNextPage = true'
expect_red "more threads than one page" threads
new_case queue-truncated
edit queue.json '.data.repository.mergeQueue.entries.pageInfo.hasNextPage = true'
expect_red "more queue entries than one page" merge-queue
new_case no-reference
edit pr.json '.body = "Tightens the gate.\n"'
expect_red "missing issue reference" body
# The body arm shares scripts/lib/ai-attribution-pattern.sh with the
# no-ai-attribution gate. Tool names and the robot emoji are assembled at run
# time so this file never matches that gate's own content scan.
ai_tool="$(printf 'Cla%s' 'ude')"
robot="$(printf '\xF0\x9F\xA4\x96')"
new_case attribution-footer
edit pr.json '.body += "\n" + $f + "\n"' --arg f "${robot} Generated with [${ai_tool} Code](https://example.invalid)"
expect_red "AI tool footer in body" body
new_case attribution-trailer
edit pr.json '.body += "\n" + $t + "\n"' --arg t "Co-Authored-By: ${ai_tool} <x@example.invalid>"
expect_red "AI Co-Authored-By trailer in body" body
# A broken scan must fail the body arm, not read as "no attribution": this
# rg stub exits 2 only for the attribution pattern (e.g. an invalid ERE).
new_case attribution-scan-error
mkdir -p "${work}/badrg"
real_rg="$(command -v rg)"
printf '#!/usr/bin/env bash\nfor a in "$@"; do case "$a" in *co-authored-by:*) exit 2 ;; esac; done\nexec "%s" "$@"\n' "${real_rg}" >"${work}/badrg/rg"
chmod +x "${work}/badrg/rg"
saved_path="${PATH}"
PATH="${work}/badrg:${PATH}"
expect_red "attribution scan that errors" body
PATH="${saved_path}"
new_case attribution-trailer-no-email
edit pr.json '.body += "\n" + $t + "\n"' --arg t "Co-Authored-By: ${ai_tool}"
expect_red "AI Co-Authored-By trailer with no email in body" body
# A body that only DESCRIBES attribution, or credits a human co-author, is
# not attribution: #7332's own PR body names the trailer it removes.
new_case attribution-prose
edit pr.json '.body += "\nThe harness added a `Co-Authored-By` trailer and a generated-with footer; this removes both.\nCo-authored-by: Jane Doe <jane@example.invalid>\nGenerated with a coding assistant in mind.\n"'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
[[ "$(fail_lines)" == 0 ]] || ok=1
check "GREEN prose about attribution and a human co-author pass the body arm" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'

# The body arm also shares scripts/lib/private-identifier-pattern.sh with the
# no-private-identifiers gate. The token is assembled at run time so this file
# never matches that gate's own content scan.
env_token="$(printf 'ops%s' '-qa')"
new_case private-identifier
edit pr.json '.body += "\nMeasured on the " + $e + " cluster.\n"' --arg e "${env_token}"
expect_red "environment identifier in body" body
# The failure text reaches a terminal, a PR comment and CI logs, so it names
# the body line and never repeats the identifier.
ok=0
rg -q 'environment or organization identifier on body line\(s\) [0-9]+; *$' <<<"${OUT}" || ok=1
if rg -qiF -e "${env_token}" <<<"${OUT}"; then ok=1; fi
check "RED the body arm names the line and does not echo the identifier" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'
new_case private-identifier-two-lines
edit pr.json '.body += "\nFirst on the " + $e + " cluster.\nclean line\nSecond on the " + $e + " host.\n"' --arg e "${env_token}"
expect_red "environment identifier on two body lines" body
ok=0
rg -q 'on body line\(s\) [0-9]+,[0-9]+; *$' <<<"${OUT}" || ok=1
if rg -qiF -e "${env_token}" <<<"${OUT}"; then ok=1; fi
check "RED two hits are listed as two comma-separated line numbers" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'
new_case private-identifier-clean
edit pr.json '.body += "\nMeasured on the QA environment; r_0a1b2c3d is a fixture id.\n"'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
[[ "$(fail_lines)" == 0 ]] || ok=1
check "GREEN a body with no environment identifier passes the body arm" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'

# --- usage -------------------------------------------------------------------
set +e
"${target}" 100 abc123 >/dev/null 2>&1
rc=$?
usage_out="$("${target}" 2>&1)"
usage_rc=$?
set -e
check "short SHA is a usage error (exit 2)" "$([[ "${rc}" -eq 2 ]] && echo 0 || echo 1)"

ok=0
[[ "${usage_rc}" -eq 2 ]] || ok=1
rg -qF '(default: reviewd[bot],eshu-reviewd[bot])' <<<"${usage_out}" || ok=1
rg -qF 'ESHU_REVIEWD_AUTHORS:-reviewd[bot],eshu-reviewd[bot]}' "${target}" || ok=1
check "GREEN default ESHU_REVIEWD_AUTHORS is bot-only in usage and runtime" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${usage_out}" | rg 'ESHU_REVIEWD_AUTHORS|verdict markers' | sed 's/^/    | /'
check "GREEN pre-enqueue-check cites docs/internal/gates/registry.md" "$(rg -qF 'docs/internal/gates/registry.md' "${target}" && echo 0 || echo 1)"

printf '\ntest-pre-enqueue-check: %d passed, %d failed\n' "${pass}" "${fail}"
[[ "${fail}" -eq 0 ]]

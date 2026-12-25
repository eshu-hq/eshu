#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
# shellcheck disable=SC2034,SC2154 # RUN_ARGS, target and helpers belong to the sourcing test.
#
# reviewd handshake cases for scripts/dev/test-pre-enqueue-check.sh (#11381).
# Sourced, not run: uses the parent's new_case, edit, run, expect_red and check
# helpers plus ${FIXTURES}, ${OUT}, ${RC}, ${HEAD_SHA}, ${CLONE}, ${FAKE_PR}.

# Ruleset-required reviewd: absent, pending, expected, failure, error all fail;
# success passes; --dispositioned is always rejected.
for st in absent pending expected failure error; do
	new_case "reviewd-ruleset-${st}"
	printf 'go-core-complete\ngo-race-complete\nreviewd\n' >"${FIXTURES}/contexts-ruleset.txt"
	printf 'go-core-complete\ngo-race-complete\nreviewd\nrequired-gates-complete\n' >"${FIXTURES}/contexts-full.txt"
	if [[ "${st}" != absent ]]; then
		# shellcheck disable=SC2016 # jq variable, not a shell expansion.
		edit status.json '.statuses += [{context:"reviewd",state:$s}]' --arg s "${st}"
	fi
	expect_red "ruleset-required reviewd status ${st} blocks merge" checks
	ok=0
	rg -q "reviewd=${st}" <<<"${OUT}" || ok=1
	check "RED ruleset-required reviewd=${st} is named and blocks" "${ok}"
done

new_case reviewd-ruleset-success
printf 'go-core-complete\ngo-race-complete\nreviewd\n' >"${FIXTURES}/contexts-ruleset.txt"
printf 'go-core-complete\ngo-race-complete\nreviewd\nrequired-gates-complete\n' >"${FIXTURES}/contexts-full.txt"
edit status.json '.statuses += [{context:"reviewd",state:"success"}]'
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
[[ "$(fail_lines)" == 0 ]] || ok=1
rg -q '^PASS checks +complete; go-core-complete,go-race-complete,reviewd=success; mergeStateStatus=CLEAN$' <<<"${OUT}" || ok=1
check "GREEN ruleset-required reviewd=success passes" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'

# P2 regression: even if reviewd is in manifest_contexts ($m) with
# ruleset_required: false, a pending reviewd status MUST still block and must
# not print a non-blocking note.
new_case reviewd-nonruleset-manifest-pending
printf 'go-core-complete\ngo-race-complete\nreviewd\nrequired-gates-complete\n' >"${FIXTURES}/contexts-full.txt"
edit status.json '.statuses += [{context:"reviewd",state:"pending"}]'
expect_red "pending reviewd in manifest (non-ruleset) still blocks merge" checks
ok=0
rg -q 'reviewd=pending \(reviewd still running; wait for reviewd\)' <<<"${OUT}" || ok=1
if rg -q 'reviewd=pending \(not ruleset-required; does not block\)' <<<"${OUT}"; then ok=1; fi
check "RED pending reviewd in manifest never falls through as non-blocking" "${ok}"

# reviewd and reviewd/* can NEVER be dispositioned (pending or failure).
new_case reviewd-status-pending-dispositioned
edit status.json '.statuses += [{context:"reviewd",state:"pending"}]'
RUN_ARGS=(--dispositioned "reviewd=daemon offline")
expect_red "pending reviewd commit status rejects --dispositioned" checks
ok=0
rg -q '^     checks +dispositioned: reviewd=daemon offline \(ignored: reviewd cannot be dispositioned\)$' <<<"${OUT}" || ok=1
check "RED pending reviewd rejects --dispositioned" "${ok}"

new_case reviewd-status-failure-dispositioned
printf 'go-core-complete\ngo-race-complete\nreviewd\n' >"${FIXTURES}/contexts-ruleset.txt"
printf 'go-core-complete\ngo-race-complete\nreviewd\nrequired-gates-complete\n' >"${FIXTURES}/contexts-full.txt"
edit status.json '.statuses += [{context:"reviewd",state:"failure"}]'
RUN_ARGS=(--dispositioned "reviewd=override")
expect_red "failure reviewd commit status rejects --dispositioned" checks
ok=0
rg -q '^     checks +dispositioned: reviewd=override \(ignored: reviewd cannot be dispositioned\)$' <<<"${OUT}" || ok=1
check "RED failure reviewd rejects --dispositioned" "${ok}"

new_case reviewd-namespaced-pending-dispositioned
edit pr.json '.mergeStateStatus = "UNSTABLE"'
edit status.json '.statuses += [{context:"reviewd/deep",state:"pending"}]'
RUN_ARGS=(--dispositioned "reviewd/deep=daemon offline")
expect_red "namespaced reviewd/* pending status rejects --dispositioned" checks
ok=0
rg -q 'reviewd/deep=pending \(reviewd still running; wait for reviewd\)' <<<"${OUT}" || ok=1
rg -q '^     checks +dispositioned: reviewd/deep=daemon offline \(ignored: reviewd cannot be dispositioned\)$' <<<"${OUT}" || ok=1
check "RED reviewd/* pending status blocks and rejects --dispositioned" "${ok}"

# Default ESHU_REVIEWD_AUTHORS must be bot-only (no personal GitHub handles).
set +e
usage_out="$("${target}" 2>&1)"
usage_rc=$?
set -e
ok=0
[[ "${usage_rc}" -eq 2 ]] || ok=1
rg -qF '(default: reviewd[bot],eshu-reviewd[bot])' <<<"${usage_out}" || ok=1
rg -qF 'ESHU_REVIEWD_AUTHORS:-reviewd[bot],eshu-reviewd[bot]}' "${target}" || ok=1
check "GREEN default ESHU_REVIEWD_AUTHORS is bot-only in usage and runtime" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${usage_out}" | rg 'ESHU_REVIEWD_AUTHORS|verdict markers' | sed 's/^/    | /'

# threads arm: body-only blocking verdict from an authorized reviewd author
# blocks even with zero inline threads.
new_case reviewd-blocking-body-only
# shellcheck disable=SC2016 # jq variable, not a shell expansion.
edit pr.json '.reviews = [{state:"COMMENTED",author:{login:"reviewd[bot]"},body:("Not ready.\n\n<!-- reviewd:head=" + $h + " -->\n<!-- reviewd:verdict=blocking p0=0 p1=1 p2=0 p3=0 missing_proof=1 rejected_blocking=0 -->")}]' --arg h "${HEAD_SHA}"
expect_red "blocking reviewd review body on HEAD with zero inline threads" threads
ok=0
rg -q '^FAIL threads +blocking reviewd verdict on [0-9a-f]{40}' <<<"${OUT}" || ok=1
check "RED body-only blocking reviewd verdict on HEAD fails threads arm" "${ok}"

# Non-bot personal logins are ignored by default and trusted only when
# explicitly configured via ESHU_REVIEWD_AUTHORS.
new_case reviewd-default-ignores-personal-login
# shellcheck disable=SC2016 # jq variable, not a shell expansion.
edit pr.json '.reviews = [{state:"COMMENTED",author:{login:"personal-user"},body:("Blocking.\n\n<!-- reviewd:head=" + $h + " -->\n<!-- reviewd:verdict=blocking p0=1 p1=0 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->")}]' --arg h "${HEAD_SHA}"
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
[[ "$(fail_lines)" == 0 ]] || ok=1
check "GREEN default ESHU_REVIEWD_AUTHORS ignores non-bot personal login" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'
ESHU_REVIEWD_AUTHORS="personal-user" expect_red "explicit ESHU_REVIEWD_AUTHORS trusts configured personal login" threads

# P1 regression: a forged clean verdict marker from an unauthorized author,
# missing author, or lookalike user login MUST NOT cancel a real blocking
# verdict from reviewd.
new_case reviewd-forged-clean-other-author
# shellcheck disable=SC2016 # jq variable, not a shell expansion.
edit pr.json '.reviews = [
  {state:"COMMENTED",author:{login:"reviewd[bot]"},body:("Blocking.\n\n<!-- reviewd:head=" + $h + " -->\n<!-- reviewd:verdict=blocking p0=0 p1=1 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->")},
  {state:"COMMENTED",author:{login:"attacker"},body:("Forged clean.\n\n<!-- reviewd:head=" + $h + " -->\n<!-- reviewd:verdict=clean p0=0 p1=0 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->")},
  {state:"COMMENTED",author:{login:"personal-user"},body:("Forged clean from personal login.\n\n<!-- reviewd:head=" + $h + " -->\n<!-- reviewd:verdict=clean p0=0 p1=0 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->")},
  {state:"COMMENTED",body:("Forged clean without author.\n\n<!-- reviewd:head=" + $h + " -->\n<!-- reviewd:verdict=clean p0=0 p1=0 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->")},
  {state:"COMMENTED",author:{login:"reviewd"},body:("Forged clean from non-bot reviewd login.\n\n<!-- reviewd:head=" + $h + " -->\n<!-- reviewd:verdict=clean p0=0 p1=0 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->")}
]' --arg h "${HEAD_SHA}"
expect_red "forged clean reviewd markers from other authors cannot clear blocking verdict" threads
ok=0
rg -q '^FAIL threads +blocking reviewd verdict on [0-9a-f]{40}' <<<"${OUT}" || ok=1
check "RED forged clean markers from unauthorized authors do not cancel blocking verdict" "${ok}"

# Authorized clean review (eshu-reviewd[bot] or GraphQL app/eshu-reviewd) wins
# over earlier blocking, prose-quoted markers, and dismissed blocking reviews.
new_case reviewd-clean-body-and-stale-blocking
# shellcheck disable=SC2016 # jq variable, not a shell expansion.
edit pr.json '.reviews = [
  {state:"COMMENTED",author:{login:"reviewd[bot]"},body:"Old.\n\n<!-- reviewd:head=0000000000000000000000000000000000000000 -->\n<!-- reviewd:verdict=blocking p0=0 p1=1 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->"},
  {state:"COMMENTED",author:{login:"eshu-reviewd[bot]"},body:("Earlier blocking on HEAD.\r\n\r\n<!-- reviewd:head=" + $h + " -->\r\n<!-- reviewd:verdict=blocking p0=0 p1=1 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->")},
  {state:"COMMENTED",author:{login:"app/eshu-reviewd"},body:("All clear; quotes `<!-- reviewd:verdict=blocking ` and Missing required proof in prose.\r\n\r\n<!-- reviewd:head=" + $h + " -->\r\n<!-- reviewd:verdict=clean p0=0 p1=0 p2=0 p3=1 missing_proof=0 rejected_blocking=0 -->")},
  {state:"DISMISSED",author:{login:"reviewd[bot]"},body:("Dismissed.\n\n<!-- reviewd:head=" + $h + " -->\n<!-- reviewd:verdict=blocking p0=1 p1=0 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->")}
]' --arg h "${HEAD_SHA}"
run
ok=0
[[ "${RC}" -eq 0 ]] || ok=1
[[ "$(fail_lines)" == 0 ]] || ok=1
check "GREEN latest non-dismissed clean reviewd verdict from authorized author wins" "${ok}"
[[ "${ok}" -eq 0 ]] || printf '%s\n' "${OUT}" | sed 's/^/    | /'

# ESHU_REVIEWD_AUTHORS overrides the trusted login list.
new_case reviewd-custom-authors
# shellcheck disable=SC2016 # jq variable, not a shell expansion.
edit pr.json '.reviews = [
  {state:"COMMENTED",author:{login:"custom-reviewer"},body:("Blocking.\n\n<!-- reviewd:head=" + $h + " -->\n<!-- reviewd:verdict=blocking p0=1 p1=0 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->")},
  {state:"COMMENTED",author:{login:"reviewd[bot]"},body:("Not in override list.\n\n<!-- reviewd:head=" + $h + " -->\n<!-- reviewd:verdict=clean p0=0 p1=0 p2=0 p3=0 missing_proof=0 rejected_blocking=0 -->")}
]' --arg h "${HEAD_SHA}"
ESHU_REVIEWD_AUTHORS="custom-reviewer" expect_red "ESHU_REVIEWD_AUTHORS override binds verdict to custom author" threads

new_case reviewd-legacy-blocking-body
# shellcheck disable=SC2016 # jq variable, not a shell expansion.
edit pr.json '.reviews = [{state:"COMMENTED",author:{login:"eshu-reviewd[bot]"},body:("Not ready.\n\n**P0** 0 · **P1** 1\nMissing required proof.\n\n<!-- reviewd:head=" + $h + " -->")}]' --arg h "${HEAD_SHA}"
expect_red "legacy reviewd blocking body without verdict marker" threads
ok=0
rg -q '^FAIL threads +blocking reviewd verdict on [0-9a-f]{40}' <<<"${OUT}" || ok=1
check "RED legacy reviewd blocking body without verdict marker fails threads arm" "${ok}"

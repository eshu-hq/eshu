#!/usr/bin/env bash
# Behavioural mirror for .claude/hooks/goal-refresh.sh (UserPromptSubmit).
#
# This hook does two jobs, and the second one is why it exists:
#   PRODUCER   -- `/goal <text>` writes the goal file. Nothing else did, which
#                 is why the Stop hook shipped inert to every machine.
#   REFRESHER  -- every prompt re-injects the goal as additionalContext, so a
#                 long session cannot drift off it and compaction cannot
#                 summarize it away.
#
# The end-to-end case at the bottom is the one that matters: producer output
# must actually satisfy the consumer. Testing the two halves separately is what
# let a consumer-with-no-producer pass review in the first place.
set -uo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
REFRESH="${repo_root}/.claude/hooks/goal-refresh.sh"
CONTINUE="${repo_root}/.claude/hooks/goal-continue.sh"

work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
mkdir -p "${work}/.claude" "${work}/tmp"
# The kit's hooks resolve the repo by the kit version pin, so the fixture
# checkout must carry one or the hook stays silent and every case below
# would pass for the wrong reason.
printf 'v0.1.0\n' >"${work}/.agent-kit-version"
# The Stop hook's nudge counters live in ${TMPDIR:-/tmp}; this suite points
# them at its own tmp, so a run leaves nothing behind and a stale counter from
# an earlier PID-reused run cannot change the result. The shared dir is kept
# only for the seeded-stale-counter case and the end-of-suite leak check.
real_tmpdir="${TMPDIR:-/tmp}"
export TMPDIR="${work}/tmp"
export ESHU_SKILLS_TELEMETRY_OFF=1
# Hermeticity (#8278): the hook under test resolves $HOME/.claude/active-goal
# and honors $CLAUDE_GOAL_FILE/$CLAUDE_GOAL_OFF, so ambient session state
# leaks into this suite's expectations (seeded: a fake $HOME quoted seeded
# text; a scratch $CLAUDE_GOAL_FILE was honored and overwritten). A per-run
# fake $HOME and no ambient goal switches, the test-cursor-hooks.sh precedent.
mkdir -p "${work}/home/.claude"
export HOME="${work}/home"
unset CLAUDE_GOAL_FILE CLAUDE_GOAL_OFF CLAUDE_GOAL_CONSENT CLAUDE_GOAL_MAX_NUDGES
passed=0
failed=0
sid="refresh-$$"
sid_files() { # -> count of this run's sid files in the shared dir
	local _f _n=0
	for _f in "${real_tmpdir}"/claude-goal-nudge-"${sid}"-*; do
		[[ -e "${_f}" ]] || continue
		_n=$((_n + 1))
	done
	printf '%s' "${_n}"
}
sid_files_before="$(sid_files)"

ok() { printf 'ok - %s\n' "$1"; passed=$((passed + 1)); }
no() { printf 'not ok - %s\n' "$1"; failed=$((failed + 1)); }

# Payload built by python so a cwd containing a space is JSON-escaped properly.
submit() { # session_id prompt cwd
	SID="$1" PROMPT="$2" CWD="$3" python3 -c '
import json, os
print(json.dumps({"session_id": os.environ["SID"], "prompt_id": "p1",
                  "cwd": os.environ["CWD"], "prompt": os.environ["PROMPT"],
                  "hook_event_name": "UserPromptSubmit"}))
' | bash "${REFRESH}" 2>/dev/null
}

injected() { # output -> prints the additionalContext, or nothing
	printf '%s' "$1" | python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    raise SystemExit(0)
print(d.get("hookSpecificOutput", {}).get("additionalContext", ""))
' 2>/dev/null
}

[[ -f "${REFRESH}" ]] || { printf 'not ok - hook missing at %s\n' "${REFRESH}"; exit 1; }
# if/else rather than `|| no`, so a PASS increments the tally too -- otherwise
# the printed count silently under-reports what was actually checked.
if [[ -x "${REFRESH}" ]]; then ok "hook is executable"; else no "hook is executable"; fi
if bash -n "${REFRESH}" 2>/dev/null; then ok "hook parses"; else no "hook parses"; fi

# The producer writes THIS session's goal file, not the checkout-shared one:
# concurrent sessions in one clone must not overwrite each other.
goal_file="${work}/.claude/active-goal.${sid}"

# ── producer ───────────────────────────────────────────────────────────────

rm -f "${goal_file}"
out="$(submit "${sid}" '/goal ship the refresh hook' "${work}")"
if [[ -f "${goal_file}" ]]; then
	ok "/goal writes the goal file"
else
	no "/goal writes the goal file"
fi

if [[ "$(head -1 "${goal_file}" 2>/dev/null)" == "SESSION: ${sid}" ]]; then
	ok "the goal file carries a SESSION header"
else
	no "the goal file carries a SESSION header (got: $(head -1 "${goal_file}" 2>/dev/null))"
fi

if rg -q 'ship the refresh hook' "${goal_file}" 2>/dev/null; then
	ok "the goal text is stored"
else
	no "the goal text is stored"
fi

rm -f "${goal_file}"
submit "${sid}" 'just a normal question' "${work}" >/dev/null
if [[ -f "${goal_file}" ]]; then
	no "a non-goal prompt must not create a goal file"
else
	ok "a non-goal prompt creates no goal file"
fi

rm -f "${goal_file}"
submit "${sid}" 'GOAL: use the alternate prefix' "${work}" >/dev/null
if rg -q 'use the alternate prefix' "${goal_file}" 2>/dev/null; then
	ok "the GOAL: prefix also sets a goal"
else
	no "the GOAL: prefix also sets a goal"
fi

# ── refresher: the anti-staleness core ─────────────────────────────────────

rm -f "${goal_file}"
submit "${sid}" '/goal keep the objective alive' "${work}" >/dev/null
ctx="$(injected "$(submit "${sid}" 'a later, unrelated prompt' "${work}")")"
if rg -q 'keep the objective alive' <<<"${ctx}"; then
	ok "a later prompt re-injects the goal (this is the staleness fix)"
else
	no "a later prompt re-injects the goal"
fi

if rg -q 'Deep-tier|do not ask the owner|Do not ask' <<<"${ctx}"; then
	ok "the injected context carries the do-not-ask-the-owner rule"
else
	no "the injected context carries the do-not-ask-the-owner rule"
fi

# Ten turns later it must still be there — staleness is a function of turns.
for i in 1 2 3 4 5 6 7 8 9 10; do
	late="$(injected "$(submit "${sid}" "turn ${i}" "${work}")")"
done
if rg -q 'keep the objective alive' <<<"${late}"; then
	ok "still injected after ten further turns"
else
	no "still injected after ten further turns"
fi

# ── scope and retirement ───────────────────────────────────────────────────

other="$(submit "someone-else" 'what next?' "${work}")"
if [[ -z "${other}" ]]; then
	ok "a different session gets no injection (no cross-session leak)"
else
	no "a different session gets no injection (no cross-session leak)"
fi

submit "${sid}" '/goal done' "${work}" >/dev/null
if [[ "$(head -1 "${goal_file}" 2>/dev/null)" == DONE* ]]; then
	ok "/goal done retires the goal"
else
	no "/goal done retires the goal"
fi
after="$(submit "${sid}" 'anything' "${work}")"
if [[ -z "${after}" ]]; then
	ok "a retired goal stops being injected"
else
	no "a retired goal stops being injected"
fi

# ── a cwd containing a space ───────────────────────────────────────────────

spacey="${work}/My Projects/eshu"
mkdir -p "${spacey}/.claude"
submit "${sid}" '/goal survive a spacey path' "${spacey}" >/dev/null
if rg -q 'survive a spacey path' "${spacey}/.claude/active-goal.${sid}" 2>/dev/null; then
	ok "a cwd containing a space still gets its own goal file"
else
	no "a cwd containing a space still gets its own goal file"
fi

# ── fail-open ──────────────────────────────────────────────────────────────

printf 'not json' | bash "${REFRESH}" >/dev/null 2>&1
[[ $? -eq 0 ]] && ok "malformed JSON exits 0" || no "malformed JSON exits 0"
printf '' | bash "${REFRESH}" >/dev/null 2>&1
[[ $? -eq 0 ]] && ok "empty stdin exits 0" || no "empty stdin exits 0"
out_off="$(SID="${sid}" PROMPT='anything' CWD="${work}" CLAUDE_GOAL_OFF=1 python3 -c '
import json, os
print(json.dumps({"session_id": os.environ["SID"], "prompt_id": "p1",
                  "cwd": os.environ["CWD"], "prompt": os.environ["PROMPT"],
                  "hook_event_name": "UserPromptSubmit"}))
' | CLAUDE_GOAL_OFF=1 bash "${REFRESH}" 2>/dev/null)"
[[ -z "${out_off}" ]] && ok "CLAUDE_GOAL_OFF=1 silences it" || no "CLAUDE_GOAL_OFF=1 silences it"

# ── END TO END: producer output must satisfy the consumer ──────────────────
#
# The bug this whole change exists to fix was that these two halves never met.
# Testing them separately is exactly what let that ship.

e2e="${work}/e2e"
mkdir -p "${e2e}/.claude"
submit "${sid}" '/goal finish the end to end wiring' "${e2e}" >/dev/null
stop_out="$(SID="${sid}" CWD="${e2e}" python3 -c '
import json, os
print(json.dumps({"session_id": os.environ["SID"], "prompt_id": "e2e",
                  "stop_hook_active": False, "cwd": os.environ["CWD"],
                  "hook_event_name": "Stop"}))
' | bash "${CONTINUE}" 2>/dev/null)"
if rg -q '"decision"[[:space:]]*:[[:space:]]*"block"' <<<"${stop_out}"; then
	ok "END TO END: a goal set by /goal makes the Stop hook block"
else
	no "END TO END: a goal set by /goal makes the Stop hook block"
fi
if rg -q 'finish the end to end wiring' <<<"${stop_out}"; then
	ok "END TO END: the Stop hook hands back the goal the producer wrote"
else
	no "END TO END: the Stop hook hands back the goal the producer wrote"
fi

# Same stale-counter immunity as the Stop mirror: a leftover for this sid in
# the shared dir must not release the stop. The plant uses its own prompt id
# so it cannot disturb the budget of any other case.
seed_plant="${real_tmpdir}/claude-goal-nudge-${sid}-seedstop"
printf '3 0' >"${seed_plant}"
seed_stop_out="$(SID="${sid}" CWD="${e2e}" python3 -c '
import json, os
print(json.dumps({"session_id": os.environ["SID"], "prompt_id": "seedstop",
                  "stop_hook_active": False, "cwd": os.environ["CWD"],
                  "hook_event_name": "Stop"}))
' | bash "${CONTINUE}" 2>/dev/null)"
rm -f "${seed_plant}"
if rg -q '"decision"[[:space:]]*:[[:space:]]*"block"' <<<"${seed_stop_out}"; then
	ok "SEEDED: a stale counter for this sid does not release the Stop hook"
else
	no "SEEDED: a stale counter for this sid does not release the Stop hook"
fi

# The Stop hook falls back to ${HOME}/.claude/active-goal. If this hook does not
# look there too, such a goal is ENFORCED but never REFRESHED -- blocking turns
# while going stale, the worst of both halves. Uses a fake HOME so the real one
# is never touched.
fake_home="${work}/fakehome"
mkdir -p "${fake_home}/.claude"
printf 'SESSION: %s\nHome-scoped objective.\n' "${sid}" >"${fake_home}/.claude/active-goal"
empty_cwd="${work}/no-goal-here"
mkdir -p "${empty_cwd}/.claude"
home_out="$(SID="${sid}" PROMPT='a plain prompt' CWD="${empty_cwd}" HOME="${fake_home}" python3 -c '
import json, os
print(json.dumps({"session_id": os.environ["SID"], "prompt_id": "homeonly",
                  "cwd": os.environ["CWD"], "prompt": os.environ["PROMPT"],
                  "hook_event_name": "UserPromptSubmit"}))
' | HOME="${fake_home}" bash "${REFRESH}" 2>/dev/null)"
if rg -q 'Home-scoped objective' <<<"$(injected "${home_out}")"; then
	ok "a \$HOME-only goal is still refreshed (lookup matches the Stop hook)"
else
	no "a \$HOME-only goal is still refreshed (lookup matches the Stop hook)"
fi

# The later suites -- consent, parallel sessions, and everything the reviews
# turned up -- live in a sourced companion, because this file reached the
# repo's 500-line cap.
# shellcheck source=scripts/tests/test-goal-refresh-hook-cases.sh
. "${repo_root}/scripts/tests/test-goal-refresh-hook-cases.sh"
# shellcheck source=scripts/tests/test-goal-refresh-hook-guard-cases.sh
. "${repo_root}/scripts/tests/test-goal-refresh-hook-guard-cases.sh"
# shellcheck source=scripts/tests/test-goal-refresh-hook-parity-cases.sh
. "${repo_root}/scripts/tests/test-goal-refresh-hook-parity-cases.sh"
# shellcheck source=scripts/tests/test-goal-refresh-hook-skill-nudge-cases.sh
. "${repo_root}/scripts/tests/test-goal-refresh-hook-skill-nudge-cases.sh"
# shellcheck source=scripts/tests/test-goal-refresh-hook-atomic-consent-cases.sh
. "${repo_root}/scripts/tests/test-goal-refresh-hook-atomic-consent-cases.sh"
# shellcheck source=scripts/tests/test-goal-refresh-hook-oneline-consent-cases.sh
. "${repo_root}/scripts/tests/test-goal-refresh-hook-oneline-consent-cases.sh"
# shellcheck source=scripts/tests/test-goal-refresh-hook-hermetic-cases.sh
. "${repo_root}/scripts/tests/test-goal-refresh-hook-hermetic-cases.sh"
if [[ "${goal_refresh_cases_loaded:-0}" == "1" ]]; then
	ok "the sourced case file loaded"
else
	no "the sourced case file did NOT load -- most of this suite did not run"
fi
if [[ "${goal_refresh_guard_cases_loaded:-0}" == "1" ]]; then
	ok "the sourced guard-case file loaded"
else
	no "the sourced guard-case file did NOT load -- most of this suite did not run"
fi
if [[ "${goal_refresh_parity_cases_loaded:-0}" == "1" ]]; then
	ok "the sourced parity-case file loaded"
else
	no "the sourced parity-case file did NOT load -- the cross-hook matrix did not run"
fi
if [[ "${goal_refresh_skill_nudge_cases_loaded:-0}" == "1" ]]; then
	ok "the sourced skill-nudge-case file loaded"
else
	no "the sourced skill-nudge-case file did NOT load -- the skill-nudge cases did not run"
fi
if [[ "${goal_refresh_atomic_consent_cases_loaded:-0}" == "1" ]]; then
	ok "the sourced atomic-consent-case file loaded"
else
	no "the sourced atomic-consent-case file did NOT load -- the atomic-consent cases did not run"
fi
if [[ "${goal_refresh_oneline_consent_cases_loaded:-0}" == "1" ]]; then
	ok "the sourced oneline-consent-case file loaded"
else
	no "the sourced oneline-consent-case file did NOT load -- the oneline-consent cases did not run"
fi
if [[ "${goal_refresh_hermetic_cases_loaded:-0}" == "1" ]]; then
	ok "the sourced hermetic-case file loaded"
else
	no "the sourced hermetic-case file did NOT load -- the hermeticity cases did not run"
fi

# The suite must leave no state outside its own temp dir: no MORE of this
# run's sid files in the shared dir than PID reuse left there beforehand.
sid_files_after="$(sid_files)"
if [[ "${sid_files_after}" -eq "${sid_files_before}" ]]; then
	ok "the suite left no nudge counters in the shared TMPDIR"
else
	no "the suite left no nudge counters in the shared TMPDIR (before ${sid_files_before}, after ${sid_files_after})"
fi

printf '\ngoal-refresh hook mirror: %s passed, %s failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]

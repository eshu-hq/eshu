#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# test-main-health-workflow.sh -- static mirror assertions for
# .github/workflows/health-alarms.yml and the write discipline of
# scripts/ci/main-health.sh. Split out of scripts/tests/test-main-health.sh to keep
# it under the repo's 500-line file cap.
#
# Sourced by scripts/tests/test-main-health.sh after its behavioral cases; expects
# `repo_root`, `target`, and `check` to be defined.

# gh_call_sites prints "<enclosing-function> <line>" for every line of the
# watcher script that invokes `gh` (comments skipped). The only permitted
# enclosing functions are the two readers and the one guarded writer.
gh_call_sites() {
	awk '
		/^[A-Za-z_][A-Za-z0-9_]*\(\) *\{/ { fn = $1; sub(/\(\).*/, "", fn) }
		/^[ \t]*#/ { next }
		/(^|[^A-Za-z0-9_.-])["\047]?gh["\047]?[ \t]/ { print (fn == "" ? "<top-level>" : fn) " " NR }
		/^\}/ || /^[A-Za-z_][A-Za-z0-9_]*\(\) *\{.*\} *$/ { fn = "" }' "$1"
}

# gh_if_eval <if-expression> <context-json> prints true or false: the job
# `if:` evaluated against a `github` context. The expression language subset
# the guard uses (==, !=, &&, ||, parentheses, 'string' literals, github.*
# paths) is transliterated to jq, whose and/or/== precedence matches Actions.
# Any other construct makes jq fail, which fails the check instead of
# silently passing.
gh_if_eval() {
	local expr
	expr="$(printf '%s' "$1" | tr '\n' ' ' |
		sed -E -e 's/^[[:space:]]*\$\{\{//' -e 's/\}\}[[:space:]]*$//' \
			-e "s/'([^']*)'/\"\\1\"/g" -e 's/&&/ and /g' -e 's/\|\|/ or /g' \
			-e 's/(^|[^.A-Za-z0-9_])github\./\1.github./g' \
			-e 's/(^|[^.A-Za-z0-9_])inputs\./\1.inputs./g')"
	jq -n --argjson ctx "$2" "\$ctx | (${expr})"
}

# wr_ctx <workflow-name> <workflow_run.event> [head-repo]: a workflow_run
# context for the watcher's job guard. head_branch is always main here: GitHub
# reports a run's head_branch as the branch it ran on, and a workflow_run-,
# schedule- or push-triggered run of main runs on main. (A workflow_run run
# fired by a PR's run also reports main, the default branch; see N3 in the
# watcher doc.)
wr_ctx() {
	jq -cn --arg n "$1" --arg e "$2" --arg r "${3:-eshu-hq/eshu}" \
		'{github:{event_name:"workflow_run",repository:"eshu-hq/eshu",
		  event:{workflow_run:{name:$n,event:$e,head_branch:"main",head_repository:{full_name:$r}}}},inputs:{}}'
}

watcher_wf="${repo_root}/.github/workflows/health-alarms.yml"
if [ ! -f "${watcher_wf}" ]; then
	check "workflow: .github/workflows/health-alarms.yml exists" 1
	return 0
fi

# N1: the watcher judges its declared MAIN_HEALTH_WORKFLOWS list on a 15-minute
# schedule (no workflow_run completion storm) and never includes Required Gates.
ruleset_wf="${repo_root}/.github/workflows/required-gates.yml"
want="$(MAIN_HEALTH_REPO_ROOT="${repo_root}" "${target}" --print-required | sort -u)"
have="$(yq '.env.MAIN_HEALTH_WORKFLOWS // ""' "${watcher_wf}" | awk 'NF && $0 != "null"' | sort -u)"
check "N1: the judged list is non-empty" "$([ -n "${want}" ] && echo 0 || echo 1)"
check "N1: MAIN_HEALTH_WORKFLOWS == the workflows the script judges" "$([ -n "${want}" ] && [ "${want}" = "${have}" ] && echo 0 || echo 1)"
names="$(for f in "${repo_root}"/.github/workflows/*.yml "${repo_root}"/.github/workflows/*.yaml; do [[ -f "${f}" ]] || continue; yq '.name' "${f}"; done | sort -u)"
check "N1: every judged name resolves to a real workflow file's .name" "$([ -z "$(printf '%s\n' "${want}" | rg -vxF -f <(printf '%s\n' "${names}"))" ] && echo 0 || echo 1)"
check "N1: the sentinel Build Test is judged" "$(printf '%s\n' "${want}" | rg -qx 'Build Test' && echo 0 || echo 1)"
check "N1: Required Gates itself is never in the judged list" \
	"$(printf '%s\n' "${have}" | rg -qxF -- "$(yq '.name' "${ruleset_wf}")" && echo 1 || echo 0)"
check "N1: workflow_run fires only for Build Test (the alarm lane; F6 proves watch ignores it)" "$([ "$(yq -r '.on.workflow_run.workflows | join(",")' "${watcher_wf}")" = "Build Test" ] && echo 0 || echo 1)"
check "N1: no workflow-level concurrency (a guard-skipped run would hold it)" "$([ "$(yq '.concurrency' "${watcher_wf}")" = "null" ] && echo 0 || echo 1)"
check "N1: the watch job owns the concurrency group" "$([ "$(yq '.jobs.watch.concurrency.group // ""' "${watcher_wf}")" != "" ] && echo 0 || echo 1)"
check "workflow: has a 15-minute schedule" "$([ "$(yq '.on.schedule[0].cron' "${watcher_wf}")" = "*/15 * * * *" ] && echo 0 || echo 1)"
check "workflow: workflow_dispatch has a dry_run input" "$([ "$(yq '.on.workflow_dispatch.inputs.dry_run.type' "${watcher_wf}")" = "boolean" ] && echo 0 || echo 1)"
perms="$(yq -o=json -I=0 '.jobs.watch.permissions' "${watcher_wf}")"
check "workflow: least-privilege watch job permissions" "$([ "${perms}" = '{"actions":"read","contents":"read","issues":"write","statuses":"write"}' ] && echo 0 || echo 1)"
check "workflow: top-level permissions stay empty" "$([ "$(yq -o=json -I=0 '.permissions' "${watcher_wf}")" = '{}' ] && echo 0 || echo 1)"
check "workflow: serialised, never cancelled mid-write" "$([ "$(yq '.jobs.watch.concurrency.cancel-in-progress' "${watcher_wf}")" = "false" ] && echo 0 || echo 1)"
unpinned="$(yq '.jobs[].steps[].uses | select(. != null)' "${watcher_wf}" | rg -v '^actions/(checkout)@v[0-9]+$|@[0-9a-f]{40}$' || true)"
check "workflow: every action is first-party checkout or SHA-pinned" "$([ -z "${unpinned}" ] && echo 0 || echo 1)"
check "workflow: never interpolates untrusted context into run:" "$(! yq '.jobs[].steps[].run | select(. != null)' "${watcher_wf}" | rg -q '\$\{\{ *github\.event\.' && echo 0 || echo 1)"

# F4: a dry-run dispatch must never share a concurrency group with a live
# evaluation. GitHub keeps one pending run per group, so a shared group lets a
# queued dry run evict the queued live run whose trigger will not repeat. The
# group is keyed on the same predicate that sets MAIN_HEALTH_DRY_RUN.
dry_pred="github.event_name == 'workflow_dispatch' && inputs.dry_run"
group="$(yq '.jobs.watch.concurrency.group' "${watcher_wf}")"
dry_env="$(yq '.jobs.watch.steps[] | select(.env.MAIN_HEALTH_DRY_RUN != null) | .env.MAIN_HEALTH_DRY_RUN' "${watcher_wf}")"
check "F4: concurrency group splits dry runs from live runs" \
	"$([ "${group}" = "main-health-\${{ ${dry_pred} && 'dry' || 'live' }}" ] && echo 0 || echo 1)"
check "F4: MAIN_HEALTH_DRY_RUN uses the same dry-run predicate as the group" \
	"$([ "${dry_env}" = "\${{ ${dry_pred} && 'true' || 'false' }}" ] && echo 0 || echo 1)"

# F6: the job guard is an allow-list. Every context below is evaluated against
# the real `if:`; a deny-list (or a deleted guard) lets the hostile ones run.
guard="$(yq '.jobs.watch.if // ""' "${watcher_wf}")"
check "F6: the watch job has an if: guard" "$([ -n "${guard}" ] && echo 0 || echo 1)"
guard_is() { # <want true|false> <description> <context-json>
	local got
	got="$(gh_if_eval "${guard}" "$3" 2>/dev/null || echo error)"
	check "F6: guard $1 for $2" "$([ "${got}" = "$1" ] && echo 0 || echo 1)"
}
guard_is true "the 15m schedule" '{"github":{"event_name":"schedule","repository":"eshu-hq/eshu","event":{"schedule":"*/15 * * * *"}},"inputs":{}}'
guard_is false "a foreign schedule cron" '{"github":{"event_name":"schedule","repository":"eshu-hq/eshu","event":{"schedule":"0 0 * * *"}},"inputs":{}}'
guard_is true "a manual dispatch" '{"github":{"event_name":"workflow_dispatch","repository":"eshu-hq/eshu"},"inputs":{"task":"all"}}'
guard_is false "a dirgate-only manual dispatch" '{"github":{"event_name":"workflow_dispatch","repository":"eshu-hq/eshu"},"inputs":{"task":"dirgate-alarm"}}'
guard_is false "a workflow_run event" "$(wr_ctx 'Build Test' push)"
guard_is false "a fork pull_request run" "$(wr_ctx 'Build Test' pull_request 'fork/eshu')"
guard_is false "a same-repo pull_request run" "$(wr_ctx 'Build Test' pull_request)"
guard_is false "a pull_request_target run" "$(wr_ctx 'Build Test' pull_request_target)"
guard_is false "an issue_comment run" "$(wr_ctx 'Build Test' issue_comment)"
guard_is false "a merge_group run" "$(wr_ctx 'Build Test' merge_group)"
guard_is false "a push run from a fork repository" "$(wr_ctx 'Build Test' push 'fork/eshu')"
guard_is false "a push of the watcher itself" '{"github":{"event_name":"push","repository":"eshu-hq/eshu"},"inputs":{}}'

# P3 (N3): Security Scan stamps its triggering run into the run name, the only
# place a run listing carries it; the watcher parses "triggered by <branch> @
# <sha>". Empty for other events, so their default run names are unchanged.
scan_wf="${repo_root}/.github/workflows/security-scan.yml"
check "P3: security-scan.yml stamps the triggering branch and sha into run-name" \
	"$(yq '.run-name // ""' "${scan_wf}" | rg -qF "format('Security Scan: triggered by {0} @ {1}', github.event.workflow_run.head_branch, github.event.workflow_run.head_sha)" && echo 0 || echo 1)"

# P3-1: the call-site detector itself sees quoted and `command` forms.
probe="$(mktemp)"
printf 'f() {\n\t"gh" api -X POST x\n}\ng() {\n\tcommand gh api -X POST y\n}\n' >"${probe}"
check "P3-1: the gh call-site detector sees \"gh\" and command gh" "$([ "$(gh_call_sites "${probe}" | wc -l | tr -d ' ')" -eq 2 ] && echo 0 || echo 1)"
rm -f "${probe}"

# F3: every gh call in the watcher goes through gh_get / gh_list / gh_log
# (reads) or write (the one dry-run-guarded mutator). A raw `gh api` anywhere
# else is a write path the dry-run cases cannot see.
sites="$(gh_call_sites "${target}")"
bypass="$(printf '%s\n' "${sites}" | awk 'NF && $1 != "gh_get" && $1 != "gh_list" && $1 != "gh_log" && $1 != "write" { print $1 "@line" $2 }')"
policy_lib="${repo_root}/scripts/lib/common/main-health-policy.sh"
check "F3: the gh-free policy helpers make no gh call" "$([ -f "${policy_lib}" ] && [ -z "$(gh_call_sites "${policy_lib}")" ] && echo 0 || echo 1)"
check "F3: every gh call goes through gh_get, gh_list, gh_log, or write" "$([ -z "${bypass}" ] && echo 0 || echo 1)"
[ -z "${bypass}" ] || printf '%s\n' "${bypass}" | sed 's/^/    gh call outside the guarded helpers: /' >&2
reader_writes="$(awk '/^gh_(get|list|log)\(\)/ && /-X|graphql|--method|--input|-f |-F /' "${target}")"
check "F3: the read helpers cannot mutate (no method, graphql or fields)" "$([ -z "${reader_writes}" ] && echo 0 || echo 1)"
check "F3: write() is the only gh call site that can mutate" \
	"$([ "$(printf '%s\n' "${sites}" | awk '$1 == "write"' | wc -l | tr -d ' ')" -eq 1 ] && echo 0 || echo 1)"
write_body="$(awk '/^write\(\) *\{/,/^\}/' "${target}")"
check "F3: write() returns before calling gh in dry-run" \
	"$(printf '%s\n' "${write_body}" | awk '/dry_run.*== "true"/ { g = NR } /return 0/ && g { r = NR } /gh api/ { a = NR } END { exit !(g && r && a && g < r && r < a) }' && echo 0 || echo 1)"

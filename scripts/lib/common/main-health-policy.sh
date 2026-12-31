#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
# shellcheck disable=SC2154 # repo_root, watcher_yml, and registry_yml are set by the sourcing script.
#
# main-health-policy.sh -- the gh-free helpers of scripts/ci/main-health.sh:
# policy derivation from the repo's own files (required workflows from the
# watcher's wake list, their workflow_run files, the sentinel from the
# registry's required-status workflow, registry gate blocking-ness, the
# ruleset workflow) and the text sanitisers for log lines. Split out to keep
# the watcher under the repo's 500-line file cap. It makes no GitHub call;
# the watcher's mirror (scripts/tests/test-main-health-workflow.sh) fails if
# one appears here.
#
# Sourced by scripts/ci/main-health.sh; expects repo_root, watcher_yml and
# registry_yml to be set.

# required_workflows prints the display names of every workflow whose verdict
# on main counts, one per line: the watcher's own MAIN_HEALTH_WORKFLOWS list.
required_workflows() {
	yq '.env.MAIN_HEALTH_WORKFLOWS // ""' "${watcher_yml}" | awk 'NF && $0 != "null"' | sort -u
}

# sentinel_workflow prints the display name of the sentinel workflow that
# anchors the source-has-a-verdict pending check: the registry's
# required-status workflow file (specs/ci-gates.v1.yaml
# required_status_checks[].workflow, the Go umbrellas' workflow) resolved
# through that file's own `.name`. Prints nothing when underivable; the
# watcher fails closed on that.
sentinel_workflow() {
	local wf f
	wf="$(yq '.required_status_checks[] | select(.workflow != null and .workflow != "" and (.external // false) == false) | .workflow' "${registry_yml}" | head -1)"
	[[ -n "${wf:-}" && "${wf}" != "null" ]] || return 0
	f="${repo_root}/.github/workflows/${wf}"
	[[ -f "${f}" ]] || return 0
	yq '.name' "${f}" | awk 'NF && $0 != "null"'
}

# workflow_run_files prints the file name of every required workflow whose
# `on:` declares a workflow_run trigger. Their workflow_run runs are listed per
# workflow file: a repo-wide workflow_run listing for one commit is dominated
# by hundreds of Required Gates publisher runs.
workflow_run_files() {
	local files=("${repo_root}"/.github/workflows/*.yml "${repo_root}"/.github/workflows/*.yaml)
	local existing=() f
	for f in "${files[@]}"; do [[ -f "${f}" ]] && existing+=("${f}"); done
	[[ ${#existing[@]} -gt 0 ]] || return 0
	# The tab joins name and file through strenv, not a "\t" literal in the
	# expression: yq < 4.49 does not interpret string escapes (#8354), so the
	# literal made this list empty and the watcher skipped every workflow_run
	# listing.
	TAB=$'\t' yq -N 'select((.on | tag) == "!!map" and (.on | has("workflow_run"))) | .name + strenv(TAB) + filename' "${existing[@]}" |
		awk -F'\t' 'NR == FNR { want[$0] = 1; next } ($1 in want) { n = split($2, p, "/"); print p[n] }' \
			<(required_workflows) -
}

# blocking_gates prints the registry's gates as a JSON array of
# {workflow, job, checks, prefixes, blocking}; a gate without `blocking: false`
# is blocking. Dynamic matrix jobs whose YAML `name:` contains ` (${{` are
# resolved from their job key to their static display prefix in `prefixes`.
blocking_gates() {
	local files=("${repo_root}"/.github/workflows/*.yml "${repo_root}"/.github/workflows/*.yaml)
	local existing=() f pmap='{}'
	for f in "${files[@]}"; do [[ -f "${f}" ]] && existing+=("${f}"); done
	if [[ ${#existing[@]} -gt 0 ]]; then
		pmap="$(yq -N -o=json -I=0 '(.jobs // {}) | to_entries | map(select((.value.name // "") | contains(" (${{")) | {"wf": filename, "key": .key, "prefix": (.value.name | split(" (${{")[0])})' "${existing[@]}" |
			jq -sc '[.[][] | {((.wf | split("/") | last) + "/" + .key): .prefix}] | add // {}')"
	fi
	yq -o=json -I=0 '[.gates[]? | {"workflow": .ci.workflow, "job": .ci.job,
		"checks": (.ci.check_names // []), "blocking": (.blocking != false)}]' "${registry_yml}" |
		jq -c --argjson pm "${pmap}" 'map(. as $g | . + {prefixes: (([$g.job] + ($g.checks // [])) | map(select(. != null) | $pm[($g.workflow // "") + "/" + .] // empty) | unique)})'
}

# ruleset_workflow_file prints the file name of the workflow that owns the
# scheduled ruleset verification: the workflow whose jobs contain
# verify-live-ruleset.
ruleset_workflow_file() {
	local f
	for f in "${repo_root}"/.github/workflows/*.yml "${repo_root}"/.github/workflows/*.yaml; do
		[[ -f "${f}" ]] || continue
		if [[ "$(yq '.jobs // {} | has("verify-live-ruleset")' "${f}")" == "true" ]]; then
			basename "${f}"
			return 0
		fi
	done
	return 0
}

# clean makes untrusted log text safe to embed in an issue: control characters
# and ANSI removed, no @mentions, no backticks, bounded length.
clean() {
	sed -e $'s/\x1b\\[[0-9;]*[A-Za-z]//g' | tr -d '\000-\010\013-\037' |
		awk '{ gsub(/@/, "(at)"); gsub(/`/, "\x27"); print }' | cut -c1-300
}

# verdict_of prints the single most useful line from a job log: the first Go
# test failure or panic if there is one, else the last line before the first
# Actions error annotation, else that annotation.
verdict_of() {
	sed -E 's/^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:.]+Z //' |
		awk '
			/^(--- FAIL:|FAIL[ \t]|FAIL$|panic: )/ { if (!fail) fail = $0 }
			/^##\[error\]/ { if (!err) { err = $0; sub(/^##\[error\]/, "", err); before = prev } }
			NF && !/^##\[/ { prev = $0 }
			END {
				if (fail) print fail
				else if (err ~ /^Process completed with exit code/ && before != "") print before
				else if (err != "") print err
			}' | clean
}

# collect_events <branch> <tip> <req-json> reduces raw workflow runs on stdin to
# one latest decisive entry per (required workflow, event).
collect_events() {
	jq -c --arg branch "$1" --arg tip "$2" --argjson req "$3" '
		def trigger: (.display_title // "") | [match("triggered by (.+) @ ([0-9a-f]{40})$").captures | map(.string)] | first;
		def classify: .conclusion as $c
			| if .status != "completed" then "pending"
			elif (["failure","timed_out","startup_failure"] | index([$c])) then "red"
			elif (["success","neutral","skipped"] | index([$c])) then "ok"
			else "unknown" end;
		[.[] | select(.head_sha != null and .head_branch == $branch
			and (.event as $e | ["push","schedule","workflow_run"] | index([$e]))
			and (.event != "workflow_run" or (trigger | . == null or . == [$branch, $tip])))] as $runs
		| [$req[] as $name
		   | [$runs[] | select(.name == $name)] | group_by(.event)[]
		   | (map(select(.conclusion != "skipped")) | if length > 0 then . else null end) as $decisive
		   | ($decisive // .) | sort_by([.run_number, .run_attempt]) | last
		   | {workflow: $name, event, run_id: .id, file: ((.path // "") | split("/") | last),
		      url: .html_url, verdict: classify}]'
}

# multi_cron_non_ok_workflows <branch> <tip> <req-json> prints one workflow name
# per line for required workflows that have >=2 schedule runs on tip and at
# least one run that is not cleanly ok (red, pending, or unknown/cancelled), so
# a later unrelated passing cron cannot silently clear it.
multi_cron_non_ok_workflows() {
	jq -r --arg branch "$1" --arg tip "$2" --argjson req "$3" '
		[.[] | select(.head_sha != null and .head_branch == $branch and .event == "schedule")] as $runs
		| $req[] as $name
		| [$runs[] | select(.name == $name)] as $wf
		| select(($wf | length) >= 2 and any($wf[]; .conclusion as $c | .status != "completed" or (["success","neutral","skipped"] | index([$c])) == null))
		| $name'
}

# reconcile_schedule_jobs <workflow-name> <gates-json> reads an array of
# {run:{id,file,url,status,conclusion,run_number,run_attempt}, jobs:[...]}
# sorted oldest-to-newest on stdin and returns a JSON array of
# {workflow,event,run_id,file,url,verdict,preclassified} objects where each job
# keeps its latest non-skipped status across cron ticks (precedence: blocking
# red > pending > unknown > advisory > ok). When multiple distinct blocking
# schedule runs remain red on tip, one red entry is emitted per distinct
# failing run_id so every failing run is reported in the issue body.
reconcile_schedule_jobs() {
	jq -c --arg wf "$1" --argjson gates "$2" '
		def is_red_concl: . as $c | ["failure","timed_out","startup_failure"] | index([$c]) != null;
		def is_ok_concl: . as $c | ["success","neutral"] | index([$c]) != null;
		def job_blocking($f; $n):
			[$gates[] | select(.workflow == $f and .job != null) | .job as $j
			 | select($j == $n or (.checks | index([$n])) != null or ($n | startswith($j + " (")) or any(.prefixes[]?; . as $p | $n | startswith($p + " (")))]
			| if length == 0 then true else any(.blocking) end;
		sort_by([.run.run_number, .run.run_attempt]) as $items
		| ($items | last.run) as $newest
		| (reduce $items[] as $it ({};
			($it.jobs // []) as $js
			| ($it.run) as $r
			| (reduce $js[] as $j (.;
				if $j.conclusion == "skipped" then .
				elif ($j.status != "completed" and $j.conclusion == null) then
					.[$j.name] = {status:"pending", run_id:$r.id, file:$r.file, url:$r.url, synthetic:false}
				elif ($j.conclusion | is_red_concl) then
					.[$j.name] = {status:"red", run_id:$r.id, file:$r.file, url:$r.url, synthetic:false}
				elif ($j.conclusion | is_ok_concl) then
					.[$j.name] = {status:"ok", run_id:$r.id, file:$r.file, url:$r.url, synthetic:false}
				else
					.[$j.name] = {status:"unknown", run_id:$r.id, file:$r.file, url:$r.url, synthetic:false}
				end))
			| if ($r.status == "completed" and ($r.conclusion | is_red_concl)
			      and ([($js[]) | select(.conclusion | is_red_concl)] | length) == 0) then
				.["__run_failure__:" + ($r.id | tostring)] = {status:"red", run_id:$r.id, file:$r.file, url:$r.url, synthetic:true}
			  elif ($r.status != "completed"
			      and ([($js[]) | select(.status != "completed" and .conclusion == null)] | length) == 0) then
				.["__run_pending__:" + ($r.id | tostring)] = {status:"pending", run_id:$r.id, file:$r.file, url:$r.url, synthetic:true}
			  elif ($r.status == "completed"
			      and (($r.conclusion | is_red_concl) | not)
			      and (($r.conclusion | is_ok_concl) | not)
			      and $r.conclusion != "skipped"
			      and ([($js[]) | select(.conclusion != "skipped" and ((.conclusion | is_red_concl) | not) and ((.conclusion | is_ok_concl) | not) and .conclusion != null)] | length) == 0) then
				.["__run_unknown__:" + ($r.id | tostring)] = {status:"unknown", run_id:$r.id, file:$r.file, url:$r.url, synthetic:true}
			  else . end
		  )) as $by_job
		| [$by_job | to_entries[] | select(.value.status == "red")] as $reds
		| [$reds[] | select(.value.synthetic or job_blocking(.value.file; .key))] as $blks
		| ([$by_job | to_entries[] | select(.value.status == "pending")] | last) as $pend
		| ([$by_job | to_entries[] | select(.value.status == "unknown")] | last) as $unk
		| if ($blks | length) > 0 then
			[$blks | unique_by(.value.run_id)[]
			 | {workflow:$wf, event:"schedule", run_id:.value.run_id, file:.value.file, url:.value.url, verdict:"red", preclassified:"blocking"}]
		  elif ($newest.status != "completed" or $pend != null) then
			[{workflow:$wf, event:"schedule", run_id:($pend.value.run_id // $newest.id), file:($pend.value.file // $newest.file), url:($pend.value.url // $newest.url), verdict:"pending", preclassified:""}]
		  elif $unk != null then
			[{workflow:$wf, event:"schedule", run_id:$unk.value.run_id, file:$unk.value.file, url:$unk.value.url, verdict:"unknown", preclassified:""}]
		  elif ($reds | length) > 0 then
			[$reds | unique_by(.value.run_id)[]
			 | {workflow:$wf, event:"schedule", run_id:.value.run_id, file:.value.file, url:.value.url, verdict:"advisory", preclassified:"advisory"}]
		  else
			[{workflow:$wf, event:"schedule", run_id:$newest.id, file:$newest.file, url:$newest.url, verdict:"ok", preclassified:""}]
		  end'
}

# compute_verdicts <req-json> reduces per-(workflow, event) entries on stdin to
# one winning verdict per required workflow (red > pending > unknown > advisory > ok).
compute_verdicts() {
	jq -c --argjson req "$1" '
		def rank: {"red": 0, "pending": 1, "unknown": 2, "advisory": 3, "ok": 4}[.];
		. as $ev
		| [$req[] as $name
		   | [$ev[] | select(.workflow == $name)] | sort_by(.verdict | rank) | first as $w
		   | {workflow: $name, event: ($w.event // null), run_id: ($w.run_id // null),
		      url: ($w.url // null), verdict: ($w.verdict // "absent")}]'
}

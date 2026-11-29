#!/usr/bin/env bash
# Read-only predicates and the refusal gates for scripts/collector-cutover-
# rollback.sh. Sourced by the step library, which supplies exec_cmd, quiet_cmd,
# psql_run, wait_until, refuse, step_failed, and the XOUT/XRC result variables.
#
# A predicate reads the real world (pods, claim rows, the registry, grants) and
# never remembers what this process did earlier, so every gate can be re-run on
# a resume. A predicate that cannot read its source answers "not satisfied": a
# failed or unreadable check never looks like a clear one.

# The option variables, command builders, and exit codes come from the main script;
# GRANT_ROWS and LAST_DRAIN_REPORT are read by the step library.
# shellcheck disable=SC2154,SC2034

# --- predicates ---------------------------------------------------------------

# worker_stopped is true when the extension worker is provably stopped: no pod
# matches the selector AND the Deployment is at zero replicas or absent. The
# second condition matters because a selector that matches nothing (custom pod
# labels, the wrong namespace) would otherwise pass while a worker still runs.
POD_NOTE=""
worker_pods_gone() {
	build_worker_pods
	quiet_cmd
	if [[ "$XRC" -ne 0 ]]; then
		POD_NOTE="listing worker pods failed with exit ${XRC}: ${XOUT}"
		return 1
	fi
	# `-o name` prints one "pod/<name>" line per pod. Other output (kubectl's "No
	# resources found" notice goes to stderr, which quiet_cmd merges) is not a pod.
	if [[ -n "$(printf '%s\n' "$XOUT" | awk '/^pod\//')" ]]; then
		POD_NOTE="worker pod(s) still exist"
		return 1
	fi
	build_worker_replicas
	quiet_cmd
	if [[ "$XRC" -eq 0 ]]; then
		if [[ "$XOUT" != "0" ]]; then
			POD_NOTE="deployment/${worker_deployment} still wants '${XOUT}' replica(s), so no pod matching the selector does not prove it stopped"
			return 1
		fi
	elif ! is_not_found "$XOUT"; then
		POD_NOTE="reading deployment/${worker_deployment} failed with exit ${XRC}: ${XOUT}"
		return 1
	fi
	POD_NOTE=""
	return 0
}

# is_not_found is true when kubectl output reports a missing object.
is_not_found() { [[ "$1" == *"(NotFound)"* ]]; }

# DRAIN_CLAIMED and DRAIN_ACTIVE hold the last drain query result.
DRAIN_CLAIMED=""
DRAIN_ACTIVE=""

# read_drain queries the claim table. An unreadable or malformed answer aborts:
# a database that cannot be read must never look like an empty claim table.
read_drain() { # step
	psql_run drain -v "kind=${collector_kind}" -v "in_tree=${in_tree_instances}"
	if [[ "$XRC" -ne 0 || ! "$XOUT" =~ ^[0-9]+\|[0-9]+$ ]]; then
		step_failed "$1" "could not read the claim table (exit ${XRC}); treating the drain as unknown"
	fi
	DRAIN_CLAIMED="${XOUT%%|*}"
	DRAIN_ACTIVE="${XOUT##*|}"
}

drain_clear() { [[ "$DRAIN_CLAIMED" == "0" && "$DRAIN_ACTIVE" == "0" ]]; }

# drain_poll refreshes the counts for wait_until, reporting each change once.
LAST_DRAIN_REPORT=""
drain_poll() {
	read_drain 2
	local now="${DRAIN_CLAIMED}|${DRAIN_ACTIVE}"
	if [[ "$now" != "$LAST_DRAIN_REPORT" ]]; then
		printf '  claimed_work_items=%s active_claims=%s\n' "$DRAIN_CLAIMED" "$DRAIN_ACTIVE"
		LAST_DRAIN_REPORT="$now"
	fi
	drain_clear
}

# read_registry sets REGISTRY_COUNT to how many activations of the component
# remain enabled, summed over its installed versions, or "unknown" when the
# listing is unreadable or malformed. Only `eshu component list`'s tab-separated
# "activations=N" column is read.
REGISTRY_NOTE=""
REGISTRY_COUNT=""
read_registry() {
	build_component_list
	quiet_cmd
	if [[ "$XRC" -ne 0 ]]; then
		REGISTRY_NOTE="listing the component registry failed with exit ${XRC}: ${XOUT}"
		REGISTRY_COUNT="unknown"
		return 0
	fi
	REGISTRY_NOTE=""
	REGISTRY_COUNT="$(printf '%s\n' "$XOUT" | awk -F'\t' -v id="$component_id" '
		$1 == id {
			if ($NF ~ /^activations=[0-9]+$/) { sub(/^activations=/, "", $NF); total += $NF } else { bad = 1 }
		}
		END { if (bad) print "unknown"; else print total + 0 }')"
}

# registry_clear is true when the component has no enabled activation. A
# mistyped --external-instance leaves the real activation enabled, so this
# check, not the caller's list, decides whether step 1 reached its goal.
registry_clear() {
	read_registry
	if [[ "$REGISTRY_COUNT" == "0" ]]; then
		return 0
	fi
	if [[ "$REGISTRY_COUNT" == "unknown" ]]; then
		REGISTRY_NOTE="${REGISTRY_NOTE:-the registry listing for ${component_id} could not be parsed}"
	else
		REGISTRY_NOTE="component ${component_id} still has ${REGISTRY_COUNT} enabled activation(s) after disabling ${external_instances}; the instance ID may be mistyped or the component may run more instances than you named. List them with 'eshu component list' and pass every one"
	fi
	return 1
}

# grants_revoked is true when every granted kind shows revoked=true and no live
# twin remains. A missing row is not a revocation. GRANT_NOTE explains a failure.
GRANT_NOTE=""
GRANT_ROWS=""
grants_revoked() {
	build_grants
	quiet_cmd
	GRANT_ROWS="$XOUT"
	if [[ "$XRC" -ne 0 ]]; then
		GRANT_NOTE="listing grants failed with exit ${XRC}"
		return 1
	fi
	local kind verdict
	for kind in "${grant_kinds[@]}"; do
		verdict="$(printf '%s\n' "$XOUT" | awk -F'\t' -v version="$component_version" -v kind="$kind" -v scope="scope=${grant_scope}" '
			function norm(v) { sub(/^v/, "", v); return v }
			$3 == kind && $4 == scope && norm($2) == norm(version) {
				seen = 1
				if ($NF != "revoked=true") live = 1
			}
			END { if (!seen) print "missing"; else if (live) print "live"; else print "revoked" }')"
		if [[ "$verdict" != "revoked" ]]; then
			GRANT_NOTE="grant for kind ${kind} is ${verdict}"
			return 1
		fi
	done
	return 0
}

# --- activations/GitOps mode predicates ------------------------------------------
#
# On an activations-mode topology the component registry is pod-local and
# re-seeded from the activations ConfigMap on every pod start, so a disable or
# revoke-grant is a file-local write the next start undoes. The GitOps removal
# commit is the durable act; these predicates prove it instead of mutating.

# REMOVAL_SHOW holds the removal commit text; REMOVAL_NOTE explains a failure.
REMOVAL_SHOW=""
REMOVAL_NOTE=""
read_removal_commit() {
	build_git_show_removal
	quiet_cmd
	REMOVAL_SHOW="$XOUT"
	if [[ "$XRC" -ne 0 ]]; then
		REMOVAL_NOTE="reading the removal commit ${removal_commit} failed with exit ${XRC}: ${XOUT}"
		return 1
	fi
	REMOVAL_NOTE=""
	return 0
}

# removal_deletes_activation is true when the removal commit exists and its
# diff mentions every external instance. A mistyped instance ID is absent from
# the diff, so it must not read as removed.
removal_deletes_activation() {
	read_removal_commit || return 1
	local instance
	local -a externals
	IFS=, read -r -a externals <<<"$external_instances"
	for instance in "${externals[@]}"; do
		if [[ "$REMOVAL_SHOW" != *"$instance"* ]]; then
			REMOVAL_NOTE="the removal commit ${removal_commit} does not mention instance ${instance}; the instance ID may be mistyped or the commit may be the wrong one"
			return 1
		fi
	done
	return 0
}

# CONFIGMAP_NOTE explains a ConfigMap proof failure.
CONFIGMAP_NOTE=""
# activations_configmap_clear is true when the live activations ConfigMap no
# longer mentions any external instance. An unreadable ConfigMap is unknown,
# never clear: the seed source must be readable to prove the removal synced. A
# shared substring refuses fail-closed; name entries distinctly.
activations_configmap_clear() {
	build_activations_configmap
	quiet_cmd
	if [[ "$XRC" -ne 0 ]]; then
		CONFIGMAP_NOTE="reading configmap/${activations_configmap} failed with exit ${XRC}: ${XOUT}"
		return 1
	fi
	local instance
	local -a externals
	IFS=, read -r -a externals <<<"$external_instances"
	for instance in "${externals[@]}"; do
		if [[ "$XOUT" == *"$instance"* ]]; then
			CONFIGMAP_NOTE="configmap/${activations_configmap} still mentions instance ${instance}; the GitOps removal has not synced"
			return 1
		fi
	done
	CONFIGMAP_NOTE=""
	return 0
}

# grants_absent is the activations-mode step 3 proof: no grant row remains for
# the producer, the component has no enabled activation, and the removal commit
# diff shows the activation deleted. Zero rows alone prove nothing: a mistyped
# producer ID also reads zero rows, so the registry and the diff guard it.
grants_absent() {
	build_grants
	quiet_cmd
	GRANT_ROWS="$XOUT"
	if [[ "$XRC" -ne 0 ]]; then
		GRANT_NOTE="listing grants failed with exit ${XRC}"
		return 1
	fi
	# The CLI prints "no producer grants" instead of an empty listing when
	# nothing remains (RunGrants in go/internal/cli/component/grants.go), so
	# only a tab-separated row counts as a remaining row. A future message that
	# contains a tab refuses fail-closed.
	if [[ -n "$(printf '%s\n' "$XOUT" | awk -F'\t' 'NF > 1 { print }')" ]]; then
		GRANT_NOTE="grant rows still exist for producer ${producer_id}"
		return 1
	fi
	if ! registry_clear; then
		GRANT_NOTE="grants read zero rows but ${REGISTRY_NOTE}"
		return 1
	fi
	if ! removal_deletes_activation; then
		GRANT_NOTE="grants read zero rows but ${REMOVAL_NOTE}"
		return 1
	fi
	return 0
}

# GITOPS_CONFIRM_NOTE explains a step 1G proof failure.
GITOPS_CONFIRM_NOTE=""
# confirm_step1_gitops returns 0 when the GitOps removal provably stopped new
# claims: the removal commit deletes the activation, the registry and the live
# ConfigMap no longer carry it, the worker is stopped, and the post-sync
# coordinator rollout completed. Nothing here writes.
confirm_step1_gitops() {
	if ! removal_deletes_activation; then
		GITOPS_CONFIRM_NOTE="$REMOVAL_NOTE"
		return 1
	fi
	if ! registry_clear; then
		GITOPS_CONFIRM_NOTE="$REGISTRY_NOTE"
		return 1
	fi
	if ! activations_configmap_clear; then
		GITOPS_CONFIRM_NOTE="$CONFIGMAP_NOTE"
		return 1
	fi
	build_worker_pods
	show_cmd
	if ! wait_until "$step_timeout" worker_pods_gone; then
		GITOPS_CONFIRM_NOTE="the worker is not confirmed stopped after ${step_timeout}s${POD_NOTE:+ ($POD_NOTE)}"
		return 1
	fi
	build_coordinator_status
	show_cmd
	quiet_cmd
	if [[ "$XRC" -ne 0 ]]; then
		GITOPS_CONFIRM_NOTE="coordinator deployment/${coordinator_deployment} rollout did not complete: ${XOUT}"
		return 1
	fi
	GITOPS_CONFIRM_NOTE="${XOUT}"
	return 0
}

# IN_TREE_NOTE explains why the restored Deployment does not count as rolled out.
IN_TREE_NOTE=""
# in_tree_rolled_out is true when the restored Deployment finished rolling out
# with at least one desired replica. `kubectl rollout status` reports success
# for a Deployment at zero replicas, so the replica read shared with the
# direct-producer authority check (read_direct_running) guards the gate in
# both modes. An unreadable count fails closed. The load-bearing value is the
# desired count: a scale-down in flight (desired zero, pods still terminating)
# must not read as restored even though the authority OR still counts it live.
in_tree_rolled_out() {
	IN_TREE_NOTE=""
	read_direct_running
	if [[ "$DIRECT_LIVE" == "unknown" ]]; then
		IN_TREE_NOTE="deployment/${in_tree_deployment} replica counts could not be read: ${DIRECT_NOTE}"
		return 1
	fi
	if [[ "$DIRECT_LIVE" == "no" ]]; then
		local desired="${XOUT%%|*}" observed="${XOUT##*|}"
		IN_TREE_NOTE="deployment/${in_tree_deployment} reports ${desired} desired and ${observed:-0} observed replica(s): no replica is running"
		return 1
	fi
	local desired_replicas="${XOUT%%|*}" observed_replicas="${XOUT##*|}"
	if [[ ! "$desired_replicas" =~ ^[0-9]+$ ]] || ((10#$desired_replicas == 0)); then
		IN_TREE_NOTE="deployment/${in_tree_deployment} reports desired=${desired_replicas} (observed ${observed_replicas:-0}): the restore is not in effect"
		return 1
	fi
	build_in_tree_status
	quiet_cmd
	if [[ "$XRC" -ne 0 ]]; then
		IN_TREE_NOTE="deployment/${in_tree_deployment} rollout did not complete: ${XOUT}"
		return 1
	fi
	return 0
}

# read_direct_running sets DIRECT_LIVE to yes, no, or unknown for the direct
# collector Deployment. It is running when spec.replicas or status.replicas is
# above zero, so a pod still stopping after a scale-down counts. An unreadable,
# missing, or malformed answer is unknown, and authority callers treat unknown
# as running (the restore gate below instead refuses on unknown):
# a mistyped Deployment name must never read as "no producer is live".
DIRECT_LIVE="unknown"
DIRECT_NOTE=""
read_direct_running() {
	build_in_tree_replicas
	quiet_cmd
	DIRECT_NOTE=""
	if [[ "$XRC" -ne 0 || ! "$XOUT" =~ ^[0-9]+\|[0-9]*$ ]]; then
		# Trim in the shell, not with `printf | head -c`: head exits after its
		# bytes, SIGPIPE kills printf on a long answer, and under pipefail and
		# errexit the whole script would exit 141 (#11758).
		local nl=$'\n' snippet="${XOUT:0:200}"
		DIRECT_LIVE="unknown"
		DIRECT_NOTE="deployment/${in_tree_deployment} could not be read (exit ${XRC}): ${snippet//"$nl"/ }"
		return 0
	fi
	local desired="${XOUT%%|*}" observed="${XOUT##*|}"
	if ((10#${desired} > 0 || 10#${observed:-0} > 0)); then
		DIRECT_LIVE="yes"
	else
		DIRECT_LIVE="no"
	fi
}

# --- gates (refuse when a precondition does not hold) --------------------------

# confirm_step1 returns 0 when new claims are provably stopped: the component has
# no enabled activation, the worker is stopped, and the coordinator rollout
# (which re-reads the registry) completed.
CONFIRM_NOTE=""
confirm_step1() {
	if ! registry_clear; then
		CONFIRM_NOTE="$REGISTRY_NOTE"
		return 1
	fi
	build_worker_pods
	show_cmd
	if ! wait_until "$step_timeout" worker_pods_gone; then
		CONFIRM_NOTE="the worker is not confirmed stopped after ${step_timeout}s${POD_NOTE:+ ($POD_NOTE)}"
		return 1
	fi
	build_coordinator_status
	show_cmd
	quiet_cmd
	if [[ "$XRC" -ne 0 ]]; then
		CONFIRM_NOTE="coordinator deployment/${coordinator_deployment} rollout did not complete: ${XOUT}"
		return 1
	fi
	CONFIRM_NOTE="${XOUT}"
	return 0
}

gate_step1() { # for-step
	if [[ "$activations_mode" == "true" ]]; then
		printf 'GATE before step %s: step 1G (GitOps removal proved) must be confirmed\n' "$1"
		confirm_step1_gitops || refuse "$1" "step 1 is not confirmed: ${GITOPS_CONFIRM_NOTE}. Do not wait for a drain while the external producer can still claim."
		return 0
	fi
	printf 'GATE before step %s: step 1 (new claims stopped) must be confirmed\n' "$1"
	confirm_step1 || refuse "$1" "step 1 is not confirmed: ${CONFIRM_NOTE}. Do not wait for a drain while the external producer can still claim."
}

gate_step2() { # for-step
	printf 'GATE before step %s: no non-in-tree instance of the kind may hold claimed work\n' "$1"
	read_drain "$1"
	if ! drain_clear; then
		refuse "$1" "instance(s) of kind ${collector_kind} other than the in-tree set still hold ${DRAIN_CLAIMED} claimed work item(s) and ${DRAIN_ACTIVE} active claim(s). Two producers must never hold authority for one scope; finish step 2 first."
	fi
	printf '  claimed_work_items=0 active_claims=0\n'
}

# gate_step3 also runs the dual-authority check: it is the last gate before the
# in-tree producer is restored, so an in-tree producer that GitOps restored too
# early (claiming beside a live external one) is caught here, not at step 6.
gate_step3() { # for-step
	if [[ "$activations_mode" == "true" ]]; then
		printf 'GATE before step %s: no grant may remain for the external producer\n' "$1"
		if ! grants_absent; then
			refuse "$1" "${GRANT_NOTE}. The GitOps removal must delete the activation (step 1G) before restoring the in-tree producer."
		fi
		printf '  no grant rows remain for %s\n' "$producer_id"
		check_authority "$1"
		return 0
	fi
	printf 'GATE before step %s: the external producer grants must be revoked\n' "$1"
	if ! grants_revoked; then
		refuse "$1" "${GRANT_NOTE}. Revoke the external producer grant (step 3) before restoring the in-tree producer."
	fi
	printf '  all %s grant(s) revoked\n' "${#grant_kinds[@]}"
	check_authority "$1"
}

gate_step4() { # for-step
	printf 'GATE before step %s: the in-tree producer must be restored\n' "$1"
	in_tree_rolled_out || refuse "$1" "deployment/${in_tree_deployment} is not rolled out${IN_TREE_NOTE:+ (${IN_TREE_NOTE})}; restore the in-tree producer (step 4) first."
	printf '  deployment/%s rolled out\n' "$in_tree_deployment"
}

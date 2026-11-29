#!/usr/bin/env bash
# Fake `kubectl` for test-collector-cutover-rollback.sh. State lives in
# $FAKE_STATE: worker_name (the worker Deployment name, exact match), worker_pods
# (count), worker_replicas (count), intree_replicas (count). Marker files make a scenario fail:
#   worker_stuck           the worker never scales down (pods and replicas stay)
#   worker_absent          the worker Deployment does not exist (NotFound)
#   scale_fail_worker      scaling the worker fails with a Forbidden error
#   rollout_fail           every `rollout status` fails
#   intree_rollout_fail    `rollout status` fails for every Deployment but the coordinator
#   kubectl_fail_get       `get pods` fails with a server error
#   kubectl_fail_get_deploy  `get deployment/...` fails with a server error
#   intree_get_missing     `get` of the in-tree Deployment fails NotFound
#   intree_get_garbage     `get` of the in-tree Deployment prints no replica counts
#   intree_get_flood       `get` of the in-tree Deployment prints many lines of
#                          garbage, more than a pipe buffer holds
#   intree_status_pods     (count) status.replicas of the in-tree Deployment, apart
#                          from its desired replicas (a scale-down still in flight)
#   kubectl_cmd_missing    `get deployment/...` fails as a missing binary would
set -euo pipefail

state="${FAKE_STATE:?FAKE_STATE is required}"
printf 'kubectl %s\n' "$*" >>"${state}/calls.log"

if [[ "${1:-}" == "-n" ]]; then
	shift 2
fi

worker_name="$(cat "${state}/worker_name")"

not_found() {
	printf 'Error from server (NotFound): deployments.apps "%s" not found\n' "$1" >&2
	exit 1
}

case "${1:-}" in
scale)
	target="${2#deployment/}"
	replicas="${3#--replicas=}"
	case "${target}" in
	"${worker_name}")
		[[ ! -e "${state}/worker_absent" ]] || not_found "${target}"
		if [[ -e "${state}/scale_fail_worker" ]]; then
			printf 'Error from server (Forbidden): deployments.apps "%s" is forbidden\n' "${target}" >&2
			exit 1
		fi
		if [[ ! -e "${state}/worker_stuck" ]]; then
			printf '%s\n' "${replicas}" >"${state}/worker_pods"
			printf '%s\n' "${replicas}" >"${state}/worker_replicas"
		fi
		;;
	*)
		printf '%s\n' "${replicas}" >"${state}/intree_replicas"
		;;
	esac
	printf 'deployment.apps/%s scaled\n' "${target}"
	;;
rollout)
	target="${3#deployment/}"
	if [[ "${2}" == "status" ]]; then
		if [[ -e "${state}/rollout_fail" ]]; then
			printf 'error: timed out waiting for the condition\n' >&2
			exit 1
		fi
		if [[ -e "${state}/intree_rollout_fail" && "${target}" != *coordinator* ]]; then
			printf 'error: timed out waiting for the condition\n' >&2
			exit 1
		fi
		printf 'deployment "%s" successfully rolled out\n' "${target}"
	else
		# An activations-mode collector is re-seeded from the ConfigMap on every
		# pod start: a restart reinstalls whatever the ConfigMap still holds,
		# undoing any pod-local registry write. Marker reseed_on_restart models
		# that by restoring the activations file from seed_activations.
		if [[ -e "${state}/reseed_on_restart" && -f "${state}/seed_activations" ]]; then
			cp "${state}/seed_activations" "${state}/activations"
		fi
		printf 'deployment.apps/%s restarted\n' "${target}"
	fi
	;;
get)
	case "${2:-}" in
	pods)
		if [[ -e "${state}/kubectl_fail_get" ]]; then
			printf 'Error from server (InternalError): etcdserver: request timed out\n' >&2
			exit 1
		fi
		count="$(cat "${state}/worker_pods")"
		# Real kubectl may print this notice on stderr when nothing matches.
		((count > 0)) || printf 'No resources found in default namespace.\n' >&2
		i=0
		while ((i < count)); do
			printf 'pod/worker-%d\n' "${i}"
			i=$((i + 1))
		done
		;;
	deployment/*)
		target="${2#deployment/}"
		if [[ "${target}" == "${worker_name}" ]]; then
			[[ ! -e "${state}/worker_absent" ]] || not_found "${target}"
		else
			[[ ! -e "${state}/intree_get_missing" ]] || not_found "${target}"
		fi
		if [[ -e "${state}/kubectl_cmd_missing" ]]; then
			printf 'kubectl: command not found\n' >&2
			exit 127
		fi
		if [[ -e "${state}/kubectl_fail_get_deploy" ]]; then
			printf 'Error from server (InternalError): etcdserver: request timed out\n' >&2
			exit 1
		fi
		if [[ "${target}" == "${worker_name}" ]]; then
			cat "${state}/worker_replicas"
		elif [[ -e "${state}/intree_get_garbage" ]]; then
			printf 'not-a-replica-count\n'
		elif [[ -e "${state}/intree_get_flood" ]]; then
			for ((i = 0; i < 4000; i++)); do printf 'not-a-replica-count line %06d\n' "${i}"; done
		else
			# The in-tree read prints spec.replicas|status.replicas. A Deployment at
			# zero replicas has no status.replicas field, so the second value is empty.
			count="$(cat "${state}/intree_replicas")"
			live="${count}"
			[[ ! -e "${state}/intree_status_pods" ]] || live="$(cat "${state}/intree_status_pods")"
			if ((live > 0)); then printf '%s|%s\n' "${count}" "${live}"; else printf '%s|\n' "${count}"; fi
		fi
		;;
	configmap/*)
		name="${2#configmap/}"
		if [[ -e "${state}/configmap_missing" ]]; then
			printf 'Error from server (NotFound): configmaps "%s" not found\n' "${name}" >&2
			exit 1
		fi
		if [[ -e "${state}/configmap_fail" ]]; then
			printf 'Error from server (InternalError): etcdserver: request timed out\n' >&2
			exit 1
		fi
		cat "${state}/configmap_entries"
		;;
	*)
		printf 'fake kubectl: unsupported get %s\n' "$*" >&2
		exit 64
		;;
	esac
	;;
*)
	printf 'fake kubectl: unsupported command %s\n' "$*" >&2
	exit 64
	;;
esac

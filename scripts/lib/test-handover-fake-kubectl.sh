#!/usr/bin/env bash
# Fake `kubectl` for test-claim-plane-cutover-handover.sh. A Deployment at
# zero replicas has no .status.replicas field, so the frozen shape is "0|"
# (empty status), exactly like the real jsonpath output. State lives in
# $STUB_STATE_DIR: spec (written by scale), scale.log (appended by scale).
set -euo pipefail

state_dir="${STUB_STATE_DIR:?}"
# Scan the arguments in-shell: piping them into an early-exiting `grep -q` lets
# SIGPIPE kill the writer once the verb matches, and pipefail then reads that
# as "not a get" when the remaining arguments outgrow the pipe buffer (#11775).
is_get=0
for arg in "$@"; do
	[[ "${arg}" == "get" ]] && is_get=1
done
if [[ "${is_get}" == "1" ]]; then
	if [[ -f "${state_dir}/spec" ]]; then
		printf '%s|\n' "$(cat "${state_dir}/spec")"
	else
		printf '%s|%s\n' "${STUB_SPEC:-2}" "${STUB_STATUS-2}"
	fi
	exit 0
fi
for arg in "$@"; do
	case "${arg}" in
	--replicas=*) printf '%s' "${arg#--replicas=}" >"${state_dir}/spec" ;;
	esac
done
printf '%s\n' "$*" >>"${STUB_SCALE_LOG:?}"

#!/usr/bin/env bash
# Run Go tests with the race detector in either scoped changed-tests mode
# (single runner for go/**/*_test.go-only PRs) or full sharded mode.
set -euo pipefail

event_name="${GITHUB_EVENT_NAME:-}"
scope="${GO_RACE_SCOPE:-full}"
packages_str="${GO_RACE_PACKAGES:-}"
script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="${GO_RACE_REPO_ROOT:-$(cd "${script_dir}/../.." && pwd)}"

if [[ -z "${ESHU_PAGINATION_LEDGER_BASE:-}" && "${event_name}" == "pull_request" ]]; then
	# shellcheck source=scripts/lib/common/gate-diff-base.sh
	. "${script_dir}/../lib/common/gate-diff-base.sh"
	ledger_base="$(eshu_gate_merge_ref_parent "${repo_root}")"
	if [[ -z "${ledger_base}" ]]; then
		eshu_gate_resolve_diff_base "go-race-pagination-ledger" "${repo_root}" ""
		ledger_base="${eshu_gate_diff_base}"
	fi
	if [[ -z "${ledger_base}" ]]; then
		printf 'go-race: FAIL: unable to resolve pagination ledger base commit on pull_request\n' >&2
		printf 'FIX: check out with fetch-depth >= 2 or set ESHU_PAGINATION_LEDGER_BASE explicitly.\n' >&2
		exit 1
	fi
	export ESHU_PAGINATION_LEDGER_BASE="${ledger_base}"
fi

if [[ "${event_name}" == "pull_request" && "${scope}" == "changed-tests" ]]; then
	if [[ -z "${packages_str}" ]]; then
		printf 'go-race: scope=changed-tests requires non-empty GO_RACE_PACKAGES\n' >&2
		exit 1
	fi
	read -r -a pkgs < <(printf '%s\n' "${packages_str}")
	if [[ "${#pkgs[@]}" -eq 0 ]]; then
		printf 'go-race: scope=changed-tests parsed zero packages\n' >&2
		exit 1
	fi
	main_pkgs=()
	tools_pkgs=()
	for pkg in "${pkgs[@]}"; do
		# `tools:`-prefixed selectors belong to the nested go/tools module and
		# must run from go/tools; they never resolve from go/.
		target="main"
		selector="${pkg}"
		if [[ "${pkg}" == tools:* ]]; then
			target="tools"
			selector="${pkg#tools:}"
		fi
		if [[ "${selector}" != "." && ! "${selector}" =~ ^\./[A-Za-z0-9._/-]+$ ]]; then
			printf 'go-race: refusing unsafe package selector %q\n' "${pkg}" >&2
			exit 1
		fi
		case "${selector}/" in
		*/../*)
			printf 'go-race: refusing parent traversal selector %q\n' "${pkg}" >&2
			exit 1
			;;
		esac
		if [[ "${target}" == "tools" ]]; then
			tools_pkgs+=("${selector}")
		else
			main_pkgs+=("${selector}")
		fi
	done
	printf 'go-race (changed-tests): %d package(s): %s\n' "${#pkgs[@]}" "${pkgs[*]}"
	if [[ "${#main_pkgs[@]}" -gt 0 ]]; then
		go test -count=1 -race -timeout 900s -p 2 "${main_pkgs[@]}"
	fi
	if [[ "${#tools_pkgs[@]}" -gt 0 ]]; then
		if [[ ! -f tools/go.mod ]]; then
			printf 'go-race: tools packages selected but go/tools module not found from %s\n' "$(pwd)" >&2
			exit 1
		fi
		(cd tools && go test -count=1 -race -timeout 900s -p 2 "${tools_pkgs[@]}")
	fi
	exit 0
fi

shard_index="${SHARD_INDEX:?SHARD_INDEX is required in full mode}"
shard_total="${SHARD_TOTAL:?SHARD_TOTAL is required in full mode}"
shard_module="${SHARD_MODULE:?SHARD_MODULE (main or tools) is required in full mode}"
weights_file="${GO_RACE_WEIGHTS_FILE:-${repo_root}/specs/baselines/go-race-shard-weights.tsv}"

run_shard() {
	local label="$1"
	local shard_pkgs count
	shard_pkgs="$(go list ./... | python3 "${script_dir}/select-go-race-shard.py" \
		--weights "${weights_file}" \
		--shard-index "${shard_index}" \
		--shard-total "${shard_total}")"
	if [[ -z "${shard_pkgs}" ]]; then
		printf 'shard %s/%s (%s): no packages selected — nothing to test\n' "${shard_index}" "${shard_total}" "${label}"
		return 0
	fi
	count="$(printf '%s\n' "${shard_pkgs}" | wc -l | tr -d ' ')"
	printf 'shard %s/%s (%s): %s package(s)\n' "${shard_index}" "${shard_total}" "${label}" "${count}"
	printf '%s\n' "${shard_pkgs}" | xargs go test -count=1 -race -timeout 900s -p 2
}

# Each module has its own LPT space: SHARD_INDEX/SHARD_TOTAL partition only the
# packages of SHARD_MODULE, so the totals must come from the matrix cell, never
# from the job count. The nested go/tools module is invisible to `go list ./...`
# from go/, so its shards run from their own directory.
case "${shard_module}" in
main)
	run_shard "go"
	;;
tools)
	if [[ ! -f tools/go.mod ]]; then
		printf 'go-race: SHARD_MODULE=tools but go/tools module not found from %s\n' "$(pwd)" >&2
		exit 1
	fi
	(cd tools && run_shard "go/tools")
	;;
*)
	printf 'go-race: unknown SHARD_MODULE %q (want main or tools)\n' "${shard_module}" >&2
	exit 1
	;;
esac

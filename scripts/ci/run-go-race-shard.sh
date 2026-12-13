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
	# shellcheck source=scripts/lib/gate-diff-base.sh
	. "${script_dir}/../lib/gate-diff-base.sh"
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
	for pkg in "${pkgs[@]}"; do
		if [[ "${pkg}" != "." && ! "${pkg}" =~ ^\./[A-Za-z0-9._/-]+$ ]]; then
			printf 'go-race: refusing unsafe package selector %q\n' "${pkg}" >&2
			exit 1
		fi
		case "${pkg}/" in
		*/../*)
			printf 'go-race: refusing parent traversal selector %q\n' "${pkg}" >&2
			exit 1
			;;
		esac
	done
	printf 'go-race (changed-tests): %d package(s): %s\n' "${#pkgs[@]}" "${pkgs[*]}"
	go test -count=1 -race -timeout 900s -p 2 "${pkgs[@]}"
	exit 0
fi

shard_index="${SHARD_INDEX:?SHARD_INDEX is required in full mode}"
shard_total="${SHARD_TOTAL:?SHARD_TOTAL is required in full mode}"
weights_file="${GO_RACE_WEIGHTS_FILE:-${repo_root}/specs/go-race-shard-weights.tsv}"

shard_pkgs="$(go list ./... | python3 "${script_dir}/select-go-race-shard.py" \
	--weights "${weights_file}" \
	--shard-index "${shard_index}" \
	--shard-total "${shard_total}")"
if [[ -z "${shard_pkgs}" ]]; then
	printf 'shard %s/%s: no packages selected — nothing to test\n' "${shard_index}" "${shard_total}"
	exit 0
fi
count="$(printf '%s\n' "${shard_pkgs}" | wc -l | tr -d ' ')"
printf 'shard %s/%s: %s package(s)\n' "${shard_index}" "${shard_total}" "${count}"
printf '%s\n' "${shard_pkgs}" | xargs go test -count=1 -race -timeout 900s -p 2

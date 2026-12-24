#!/bin/sh
# Docker entrypoint for the Eshu release image (#11453, #13260).
#
# Contract:
# - `eshu-api` (or `*/eshu-api`) runs standalone with no --core-base-url flag
#   required (standalone satellite build 43c84204 removed --core-base-url).
# - Retired ESHU_CORE_BASE_URL is ignored (never appended as a flag).
# - Retired --core-base-url / -core-base-url flags passed to `eshu-api` are
#   stripped with a stderr notice so legacy callers still boot cleanly, while
#   preserving every other flag (such as -addr).
# - Every other command (including `eshu-mcp-server`) execs untouched.
set -eu

case "${1:-}" in
	eshu-api | */eshu-api)
		bin="$1"
		shift
		n=$#
		set -- "$@" "$bin"
		skip_next=0
		stop_strip=0
		stripped=0
		i=0
		while [ "$i" -lt "$n" ]; do
			arg="$1"
			shift
			i=$((i + 1))
			if [ "$skip_next" -eq 1 ]; then
				skip_next=0
				continue
			fi
			if [ "$stop_strip" -eq 0 ]; then
				case "${arg}" in
					--)
						stop_strip=1
						set -- "$@" "${arg}"
						continue
						;;
					--core-base-url | -core-base-url)
						skip_next=1
						stripped=1
						continue
						;;
					--core-base-url=* | -core-base-url=*)
						stripped=1
						continue
						;;
				esac
			fi
			set -- "$@" "${arg}"
		done
		if [ "$stripped" -eq 1 ]; then
			printf 'docker-entrypoint: ignoring retired --core-base-url flag for standalone eshu-api\n' >&2
		fi
		;;
esac

exec "$@"

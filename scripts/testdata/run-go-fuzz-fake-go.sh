#!/usr/bin/env bash
# Fake go for scripts/ci/test-run-go-fuzz.sh. It answers `env` and `list` for the
# synthetic toolchain in FAKE_GOROOT, records every call in FAKE_GO_DIR/calls
# (each `test` call also records its GOROOT/GOTOOLCHAIN environment, so the
# test can prove the runner used the relocated toolchain's bin/go), and keeps
# the -overlay JSON and the replacement file a `test` call carried.
# FAKE_OVERLAY_BUILDID overrides the BuildID reported for an overlaid list.
# FAKE_GOMODCACHE is the GOMODCACHE `env` reports (default: a path no synthetic
# GOROOT sits under, so only a case that sets it looks module-cache hosted).
set -euo pipefail
printf '%s\n' "$*" >>"${FAKE_GO_DIR}/calls"
case "$1" in
	env)
		shift
		for v in "$@"; do
			case "${v}" in
				GOROOT) printf '%s\n' "${FAKE_GOROOT}" ;;
				GOVERSION) printf 'go1.26.11-fake\n' ;;
				GOMODCACHE) printf '%s\n' "${FAKE_GOMODCACHE:-/nonexistent-fake-modcache}" ;;
				*) exit 2 ;;
			esac
		done
		;;
	list)
		if [[ " $* " == *" -overlay "* ]]; then
			printf '%s\n' "${FAKE_OVERLAY_BUILDID:-overlaid-id}"
		else
			printf 'base-id\n'
		fi
		;;
	test)
		printf 'test GOROOT=%s GOTOOLCHAIN=%s\n' "${GOROOT:-}" "${GOTOOLCHAIN:-}" >>"${FAKE_GO_DIR}/calls"
		ov=""
		while [[ $# -gt 0 ]]; do
			[[ "$1" == "-overlay" ]] && ov="$2"
			shift
		done
		if [[ -n "${ov}" ]]; then
			cp "${ov}" "${FAKE_GO_DIR}/overlay.json"
			cp "$(sed -E 's/.*":"([^"]*)"\}\}$/\1/' "${ov}")" "${FAKE_GO_DIR}/patched.go"
		fi
		printf 'ok fake\n'
		;;
	*) exit 2 ;;
esac

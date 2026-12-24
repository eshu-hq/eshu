#!/usr/bin/env bash
# test-docker-entrypoint.sh — hermetic tests for scripts/docker-entrypoint.sh
# (#11453, #13260). Exercises POSIX /bin/sh execution with a stub binary in
# PATH so no Docker daemon or real eshu-api binary is needed.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
entrypoint="${repo_root}/scripts/docker-entrypoint.sh"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

fail() {
	printf 'test-docker-entrypoint: FAIL: %s\n' "$*" >&2
	exit 1
}

sh -n "${entrypoint}" || fail "scripts/docker-entrypoint.sh failed sh -n"

mkdir -p "${work}/bin"
for name in eshu-api eshu-mcp-server eshu-core-api; do
	cat >"${work}/bin/${name}" <<'STUB'
#!/bin/sh
printf '%s' "$0"
for arg in "$@"; do
	printf '|%s' "$arg"
done
printf '\n'
STUB
	chmod +x "${work}/bin/${name}"
done

run_ep() {
	PATH="${work}/bin:${PATH}" /bin/sh "${entrypoint}" "$@"
}

# 1. Bare eshu-api boots standalone without ESHU_CORE_BASE_URL or --core-base-url.
out="$(env -u ESHU_CORE_BASE_URL PATH="${work}/bin:${PATH}" /bin/sh "${entrypoint}" eshu-api)"
[[ "${out}" == "${work}/bin/eshu-api" ]] || fail "bare eshu-api must exec standalone, got: ${out}"

# 2. eshu-api preserves -addr / --addr flags untouched.
out="$(env -u ESHU_CORE_BASE_URL PATH="${work}/bin:${PATH}" /bin/sh "${entrypoint}" eshu-api -addr=127.0.0.1:18080)"
[[ "${out}" == "${work}/bin/eshu-api|-addr=127.0.0.1:18080" ]] || fail "eshu-api -addr must pass through, got: ${out}"

# 3. Retired ESHU_CORE_BASE_URL is ignored and never appended as --core-base-url.
out="$(ESHU_CORE_BASE_URL="http://core:8080" PATH="${work}/bin:${PATH}" /bin/sh "${entrypoint}" eshu-api -addr=:8080)"
[[ "${out}" == "${work}/bin/eshu-api|-addr=:8080" ]] || fail "ESHU_CORE_BASE_URL must be ignored, got: ${out}"

# 4. Explicit legacy --core-base-url=X and --core-base-url X are stripped with stderr notice.
err_file="${work}/stderr.txt"
out="$(run_ep eshu-api --core-base-url=http://core:8080 -addr=:9090 2>"${err_file}")"
[[ "${out}" == "${work}/bin/eshu-api|-addr=:9090" ]] || fail "--core-base-url=X must be stripped, got: ${out}"
rg -qF 'ignoring retired --core-base-url' "${err_file}" || fail "expected deprecation notice on stderr, got: $(cat "${err_file}")"

out="$(run_ep "${work}/bin/eshu-api" --core-base-url http://core:8080 -addr=:9091 2>"${err_file}")"
[[ "${out}" == "${work}/bin/eshu-api|-addr=:9091" ]] || fail "full-path eshu-api --core-base-url X must be stripped, got: ${out}"

out="$(run_ep eshu-api -core-base-url=http://core:8080 2>"${err_file}")"
[[ "${out}" == "${work}/bin/eshu-api" ]] || fail "single-dash -core-base-url=X must be stripped, got: ${out}"

# 5. Non-eshu-api commands (such as eshu-mcp-server) keep --core-base-url / -core-base-url untouched.
out="$(run_ep eshu-mcp-server -addr=:8081 -core-base-url=http://eshu:8080)"
[[ "${out}" == "${work}/bin/eshu-mcp-server|-addr=:8081|-core-base-url=http://eshu:8080" ]] || fail "eshu-mcp-server args must pass untouched, got: ${out}"

out="$(run_ep eshu-core-api --addr=127.0.0.1:8080)"
[[ "${out}" == "${work}/bin/eshu-core-api|--addr=127.0.0.1:8080" ]] || fail "eshu-core-api args must pass untouched, got: ${out}"

printf 'PASS: scripts/test-docker-entrypoint.sh\n'

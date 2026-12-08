#!/usr/bin/env bash
# Companion test for scripts/lib/precommit-go-plugins.sh (custom golangci-lint
# plugin build+cache, #12384): pins plugin_gotoolchain's contract — a usable
# `go` reports the toolchain release it built the host binary with, and an
# unparseable `go version` line is rejected through die() instead of seeding
# the plugin cache key with garbage.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
lib="${repo_root}/scripts/lib/precommit-go-plugins.sh"

fail() {
	echo "test-precommit-go-plugins: FAIL: $*" >&2
	exit 1
}

[[ -f "${lib}" ]] || fail "missing library under test at ${lib}"

# The library is sourced, never executed: it only defines functions.
# shellcheck disable=SC1090
source "${lib}"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}"' EXIT
die_marker="${tmp_root}/die_calls"
# die() runs inside command substitutions (a subshell), so it records through
# a marker file rather than a shell variable the parent cannot see.
die() { printf '%s\n' "$*" >> "${die_marker}"; return 1; }
note() { :; }
die_count() { [[ -f "${die_marker}" ]] && wc -l < "${die_marker}" || printf '0'; }

# A stub `go` that reports a fixed toolchain release for any host binary.
mkdir -p "${tmp_root}/goodbin"
printf '%s\n' '#!/usr/bin/env bash' 'echo "$1: go1.99.0"' > "${tmp_root}/goodbin/go"
chmod +x "${tmp_root}/goodbin/go"

got="$(PATH="${tmp_root}/goodbin:${PATH}" plugin_gotoolchain "${tmp_root}/hostbin")"
[[ "${got}" == "go1.99.0" ]] || fail "plugin_gotoolchain(stub go) = ${got}, want go1.99.0"
[[ "$(die_count)" -eq 0 ]] || fail "plugin_gotoolchain usable toolchain must not call die"

# An unparseable version line must be rejected through die(), not returned.
mkdir -p "${tmp_root}/badbin"
printf '%s\n' '#!/usr/bin/env bash' 'echo "this is not a version"' > "${tmp_root}/badbin/go"
chmod +x "${tmp_root}/badbin/go"

got="$(PATH="${tmp_root}/badbin:${PATH}" plugin_gotoolchain "${tmp_root}/hostbin")"
[[ "$(die_count)" -eq 1 ]] || fail "plugin_gotoolchain(garbage version) did not call die (output was ${got})"

echo "test-precommit-go-plugins: PASS"

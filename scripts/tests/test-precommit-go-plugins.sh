#!/usr/bin/env bash
# Companion test for scripts/lib/common/precommit-go-plugins.sh (custom golangci-lint
# plugin build+cache, #12384): pins plugin_gotoolchain's contract — a usable
# `go` reports the toolchain release it built the host binary with, and an
# unparseable `go version` line is rejected through die() instead of seeding
# the plugin cache key with garbage.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
lib="${repo_root}/scripts/lib/common/precommit-go-plugins.sh"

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

# resolve_golangci_bin: prefers a PATH golangci-lint only when version AND Go
# build match the repo pin; otherwise falls back to ensure_golangci.
golangci_version="v2.13.0"
ensure_marker="${tmp_root}/ensure_calls"
ensure_golangci() { printf '1\n' >> "${ensure_marker}"; printf '%s/cached-golangci\n' "${tmp_root}"; }
ensure_count() { [[ -f "${ensure_marker}" ]] && wc -l < "${ensure_marker}" || printf '0'; }

mkdir -p "${tmp_root}/matchbin"
printf '%s\n' '#!/usr/bin/env bash' 'echo "2.13.0"' > "${tmp_root}/matchbin/golangci-lint"
printf '%s\n' '#!/usr/bin/env bash' 'echo "$2: go1.26.12"' > "${tmp_root}/matchbin/go"
chmod +x "${tmp_root}/matchbin/golangci-lint" "${tmp_root}/matchbin/go"

# Case 1: PATH matches version + Go build -> returns PATH binary, skips ensure_golangci.
got="$(PATH="${tmp_root}/matchbin:${PATH}" GOTOOLCHAIN=go1.26.12 resolve_golangci_bin)"
[[ "${got}" == "${tmp_root}/matchbin/golangci-lint" ]] || fail "resolve_golangci_bin(exact match) = ${got}, want ${tmp_root}/matchbin/golangci-lint"
[[ "$(ensure_count)" -eq 0 ]] || fail "resolve_golangci_bin(exact match) must not call ensure_golangci"

# Case 2: PATH Go build differs -> falls back to ensure_golangci.
got="$(PATH="${tmp_root}/matchbin:${PATH}" GOTOOLCHAIN=go1.26.11 resolve_golangci_bin)"
[[ "${got}" == "${tmp_root}/cached-golangci" ]] || fail "resolve_golangci_bin(go build skew) = ${got}, want cached"
[[ "$(ensure_count)" -eq 1 ]] || fail "resolve_golangci_bin(go build skew) did not call ensure_golangci"

# Case 3: GOTOOLCHAIN unset -> falls back to ensure_golangci.
got="$( unset GOTOOLCHAIN; PATH="${tmp_root}/matchbin:${PATH}" resolve_golangci_bin )"
[[ "${got}" == "${tmp_root}/cached-golangci" ]] || fail "resolve_golangci_bin(unset GOTOOLCHAIN) = ${got}, want cached"
[[ "$(ensure_count)" -eq 2 ]] || fail "resolve_golangci_bin(unset GOTOOLCHAIN) did not call ensure_golangci"

# Case 4: PATH version differs -> falls back to ensure_golangci.
mkdir -p "${tmp_root}/oldbin"
printf '%s\n' '#!/usr/bin/env bash' 'echo "2.12.2"' > "${tmp_root}/oldbin/golangci-lint"
cp "${tmp_root}/matchbin/go" "${tmp_root}/oldbin/go"
chmod +x "${tmp_root}/oldbin/golangci-lint"
got="$(PATH="${tmp_root}/oldbin:${PATH}" GOTOOLCHAIN=go1.26.12 resolve_golangci_bin)"
[[ "${got}" == "${tmp_root}/cached-golangci" ]] || fail "resolve_golangci_bin(version skew) = ${got}, want cached"
[[ "$(ensure_count)" -eq 3 ]] || fail "resolve_golangci_bin(version skew) did not call ensure_golangci"

echo "test-precommit-go-plugins: PASS"

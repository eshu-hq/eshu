#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="${repo_root}/scripts/install-local-binaries.sh"

bash -n "${script}"

if ! rg -q 'eshu-derived-planner.*./cmd/derived-planner' "${script}"; then
	echo "FAIL: install-local-binaries.sh must build eshu-derived-planner from ./cmd/derived-planner" >&2
	exit 1
fi

if rg -q 'eshu-workflow-coordinator' "${script}"; then
	echo "FAIL: install-local-binaries.sh must not reference retired eshu-workflow-coordinator" >&2
	exit 1
fi

# The satellite pins track current releases: eshu-mcp by tag, eshu-api by the
# commit its current release tag points at. Both satellites are pure Go, so
# every satellite build in the installer must stay CGO_ENABLED=0.
if ! rg -q -F ': "${ESHU_MCP_REF:=v0.3.1}"' "${script}"; then
	echo "FAIL: install-local-binaries.sh must pin ESHU_MCP_REF to v0.3.1" >&2
	exit 1
fi

if ! rg -q -F ': "${ESHU_API_REF:=42782a9bdac252c42d288357aba4fdd6b58541cf}"' "${script}"; then
	echo "FAIL: install-local-binaries.sh must pin ESHU_API_REF to the current eshu-api release-tag commit" >&2
	exit 1
fi

if rg -q 'CGO_ENABLED=1 go' "${script}"; then
	echo "FAIL: install-local-binaries.sh must not build any pure-Go binary with CGO_ENABLED=1" >&2
	exit 1
fi

if ! rg -q -F 'source "$REPO_ROOT/scripts/lib/common/cgo-cflags.sh"' "${script}"; then
	echo "FAIL: install-local-binaries.sh must source scripts/lib/common/cgo-cflags.sh" >&2
	exit 1
fi

echo "PASS: test-install-local-binaries"

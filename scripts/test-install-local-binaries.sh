#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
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

echo "PASS: test-install-local-binaries"

#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Pins the #13258 workflow-path retarget in
# golden-corpus-mirror-workflow-paths.sh: the "MCP tool surface (#5538)"
# assertion must trigger the golden-corpus gate on the toolcatalog package
# that succeeded the retired go/internal/mcp tree, never on the retired
# path. The lib chunk itself is sourced by the mirror with its own harness,
# so this standalone test asserts the retargeted line and the on-disk tree
# it names instead of re-sourcing the chunk.

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
lib="${repo_root}/scripts/lib/golden-corpus-mirror-workflow-paths.sh"

fail() { printf 'test-golden-corpus-mirror-workflow-paths: %s\n' "$*" >&2; exit 1; }

[[ -f "${lib}" ]] || fail "missing ${lib}"
bash -n "${lib}" || fail "golden-corpus-mirror-workflow-paths.sh has a syntax error"

rg --fixed-strings --quiet -- 'require_workflow_path()' "${lib}" ||
	fail "lib must define require_workflow_path()"

surface_lines="$(rg --count --fixed-strings -- 'require_workflow_path "MCP tool surface (#5538)"' "${lib}" || true)"
[[ "${surface_lines:-0}" == 1 ]] ||
	fail "expected exactly one MCP tool surface workflow-path assertion, found ${surface_lines:-0}"

rg --quiet -- 'require_workflow_path "MCP tool surface \(#5538\)"[[:space:]]+"go/internal/query/toolcatalog/\*\*"' "${lib}" ||
	fail "MCP tool surface assertion must name go/internal/query/toolcatalog/** (#13258)"

if rg --quiet -- 'require_workflow_path[^"]*"[^"]*"[[:space:]]+"go/internal/mcp/' "${lib}"; then
	fail "no workflow-path assertion may name the retired go/internal/mcp tree (#13258)"
fi

[[ -d "${repo_root}/go/internal/query/toolcatalog" ]] ||
	fail "go/internal/query/toolcatalog must exist for the retargeted workflow path"
[[ ! -e "${repo_root}/go/internal/mcp" ]] ||
	fail "go/internal/mcp must stay retired; restore the toolcatalog workflow path instead"

[[ -f "${repo_root}/go/internal/status/tfstate/sdk_alias.go" ]] ||
	fail "go/internal/status/tfstate/sdk_alias.go must exist for the tfstatewarning workflow-path comment"
if rg --fixed-strings --quiet -- 'internal/status/tfstate/tfstate.go' "${lib}"; then
	fail "golden-corpus-mirror-workflow-paths.sh must not reference retired internal/status/tfstate/tfstate.go"
fi

printf 'test-golden-corpus-mirror-workflow-paths: pass\n'

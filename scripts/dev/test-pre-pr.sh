#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
prepr="${repo_root}/scripts/dev/pre-pr.sh"

bash -n "${prepr}"
if rg -q 'storage/nornicdb' "${prepr}"; then
  echo "test-pre-pr: scripts/dev/pre-pr.sh still references retired storage/nornicdb" >&2
  exit 1
fi
echo "test-pre-pr: OK"

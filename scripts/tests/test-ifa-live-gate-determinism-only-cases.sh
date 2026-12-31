#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
# Focused shell checks for scripts/lib/ifa/live-gate-determinism-only-cases.sh.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
lib="${repo_root}/scripts/lib/ifa/live-gate-determinism-only-cases.sh"

bash -n "${lib}"
rg -Fq 'test-ifa-family-registry-derived-pins-cases.sh' "${lib}"
if rg -Fq 'scripts/lib/ifa_family_registry_pins/' "${lib}"; then
  echo "stale scripts/lib/ifa_family_registry_pins/ seam remained in ${lib}" >&2
  exit 1
fi

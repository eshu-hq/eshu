#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Focused check for submodule_pin_edges in specs/ifa-family-registry.v1.yaml:
# verifies the declarative row loads cleanly through scripts/lib/ifa/family-registry.sh
# and its expected-edges fixture resolves under go/tools/internal/ifa/testdata/submodulepin/.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source=scripts/lib/ifa/family-registry.sh
source "${repo_root}/scripts/lib/ifa/family-registry.sh"
# shellcheck source=scripts/lib/ifa/family-fixtures.sh
source "${repo_root}/scripts/lib/ifa/family-fixtures.sh"

[[ "$(ifa_family_blocker_kind submodule_pin_edges)" == "table_lock:fact_records" ]]
[[ "$(ifa_family_wait_key submodule_pin_edges)" == "submodule_pin" ]]
[[ "${submodule_pin_expected_edges:-}" == "${repo_root}/go/tools/internal/ifa/testdata/submodulepin/ifa-submodule-pin-family-expected-edges.json" ]]
[[ -f "${submodule_pin_expected_edges}" ]]
echo "test-ifa-submodule-pin-edges: PASS"

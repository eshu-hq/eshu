#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Focused check for scripts/lib/ifa_family_registry_pins/submodule_pin_edges.sh:
# verifies the hand-derived pin loads cleanly and its expected-edges fixture
# resolves under go/tools/internal/ifa/testdata/submodulepin/.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source=/dev/null
source "${repo_root}/scripts/lib/ifa_family_registry_pins/submodule_pin_edges.sh"
# shellcheck source=/dev/null
source "${repo_root}/scripts/lib/ifa_family_fixtures.sh"

[[ "${IFA_FAMILY_PIN_BLOCKER_KIND:-}" == "table_lock:fact_records" ]]
[[ "${IFA_FAMILY_PIN_WAIT_KEY:-}" == "submodule_pin" ]]
[[ "${submodule_pin_expected_edges:-}" == "${repo_root}/go/tools/internal/ifa/testdata/submodulepin/ifa-submodule-pin-family-expected-edges.json" ]]
[[ -f "${submodule_pin_expected_edges}" ]]
echo "test-ifa-submodule-pin-edges: PASS"

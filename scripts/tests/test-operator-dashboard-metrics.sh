#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Focused unit test for scripts/lib/common/operator-dashboard-metrics.sh: verifies
# that retired in-tree API metric variables remain absent and that every
# declared variable in OPERATOR_DASHBOARD_METRIC_VARS resolves to a non-empty
# eshu_dp_* metric name.

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib/common/operator-dashboard-metrics.sh
source "${script_dir}/../lib/common/operator-dashboard-metrics.sh"

for retired in API_REQUEST_DURATION API_REQUEST_ERRORS; do
	if [[ -n "${!retired:-}" ]]; then
		echo "FAIL: retired metric variable ${retired} must not be defined" >&2
		exit 1
	fi
done

count=0
read -r -a metric_vars <<< "${OPERATOR_DASHBOARD_METRIC_VARS}"
for var_name in "${metric_vars[@]}"; do
	val="${!var_name:-}"
	if [[ -z "${val}" ]]; then
		echo "FAIL: metric variable ${var_name} is empty or unset" >&2
		exit 1
	fi
	if [[ "${val}" != eshu_dp_* ]]; then
		echo "FAIL: metric variable ${var_name}=${val} must start with eshu_dp_" >&2
		exit 1
	fi
	count=$((count + 1))
done

if (( count == 0 )); then
	echo "FAIL: OPERATOR_DASHBOARD_METRIC_VARS is empty" >&2
	exit 1
fi

echo "test-operator-dashboard-metrics: PASS (${count} metric variables verified)"

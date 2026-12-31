#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# verify-dashboard-metrics.sh — validate that every Grafana dashboard under
# docs/dashboards/*.json references only metrics registered by compiled
# non-test Go code under go/ and never references a histogram by its bare
# name (without _bucket, _count, or _sum).
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="${ESHU_DASHBOARD_METRICS_REPO_ROOT:-$(cd "${script_dir}/../.." && pwd)}"

# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "${script_dir}/../lib/common/gate-fix-hint.sh"

python3 "${script_dir}/../lib/verify_dashboard_metrics.py" "${repo_root}" || \
  gate_fail_with_fix \
    "dashboard metric validation failed" \
    "update the offending dashboard under docs/dashboards/ (or run bash scripts/generate/operator-dashboard.sh) and re-run bash scripts/verify/dashboard-metrics.sh"

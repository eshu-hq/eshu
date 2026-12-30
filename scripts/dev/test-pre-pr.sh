#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
for script in "${repo_root}/scripts/dev/pre-pr.sh" "${repo_root}/scripts/dev/pre-push.sh"; do
  bash -n "${script}"
  if rg -q 'storage/nornicdb' "${script}"; then
    echo "test-pre-pr: ${script} still references retired storage/nornicdb" >&2
    exit 1
  fi
done
if ! rg -q 'workflows/(\([^)]*\b)?replay(\||\\?\.yml|\))' "${repo_root}/scripts/dev/pre-pr.sh"; then
  echo "test-pre-pr: pre-pr.sh replay-tier trigger must watch consolidated replay.yml" >&2
  exit 1
fi
if rg -q 'workflows/(\([^)]*\b)?verify-replay-tier\b|verify-replay-tier\\?\.yml' "${repo_root}/scripts/dev/pre-pr.sh"; then
  echo "test-pre-pr: pre-pr.sh still references retired verify-replay-tier.yml" >&2
  exit 1
fi
echo "test-pre-pr: OK"

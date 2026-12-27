#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Focused regression test for scripts/resnapshot-localgraph-parity-oracle.sh.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="${REPO_ROOT}/scripts/resnapshot-localgraph-parity-oracle.sh"

# 1. Valid bash syntax.
bash -n "${SCRIPT}"

# 2. Unknown argument fails closed with exit code 2.
rc=0
bash "${SCRIPT}" --unknown-flag >/dev/null 2>&1 || rc=$?
if [[ "${rc}" -ne 2 ]]; then
  echo "FAIL: unknown flag exited ${rc}, want 2" >&2
  exit 1
fi

# 3. Mismatched ESHU_PARSER_DIR HEAD fails closed against pinned commit.
TMP_REPO="$(mktemp -d)"
trap 'rm -rf "${TMP_REPO}"' EXIT
git -C "${TMP_REPO}" init --quiet
git -C "${TMP_REPO}" config user.email "test@example.com"
git -C "${TMP_REPO}" config user.name "Test"
touch "${TMP_REPO}/README.md"
git -C "${TMP_REPO}" add README.md
git -C "${TMP_REPO}" commit --quiet -m "init"

rc=0
ESHU_PARSER_DIR="${TMP_REPO}" bash "${SCRIPT}" --verify >/dev/null 2>&1 || rc=$?
if [[ "${rc}" -eq 0 ]]; then
  echo "FAIL: mismatched eshu-parser HEAD succeeded, want non-zero" >&2
  exit 1
fi

echo "PASS: test-resnapshot-localgraph-parity-oracle.sh"

#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Focused test for scripts/generate-docs-truth-surface.sh: verifies the
# committed specs/docs-truth-surface.v1.json matches live core rootCmd +
# openapispec and that regenerating twice produces identical bytes.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SPEC="$ROOT/specs/docs-truth-surface.v1.json"

before="$(sha256sum "$SPEC" | awk '{print $1}')"
bash "$ROOT/scripts/generate-docs-truth-surface.sh"
after1="$(sha256sum "$SPEC" | awk '{print $1}')"
bash "$ROOT/scripts/generate-docs-truth-surface.sh"
after2="$(sha256sum "$SPEC" | awk '{print $1}')"

if [ "$before" != "$after1" ] || [ "$after1" != "$after2" ]; then
  echo "FAIL: generate-docs-truth-surface.sh drifted or is not idempotent ($before -> $after1 -> $after2)" >&2
  exit 1
fi

echo "PASS: scripts/tests/test-generate-docs-truth-surface.sh (sha256=$after2)"

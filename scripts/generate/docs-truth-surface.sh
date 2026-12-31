#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Regenerate specs/docs-truth-surface.v1.json from the live core Cobra command
# tree (go/cmd/eshu-admin) and the embedded OpenAPI snapshot. Idempotent: a second
# run produces identical bytes.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

(
	cd "${repo_root}/go"
	ESHU_UPDATE_DOCS_TRUTH_SURFACE=1 go test -count=1 \
		-run '^TestDocsTruthSurfaceMatchesCommittedSpec$' \
		./cmd/eshu-admin
)

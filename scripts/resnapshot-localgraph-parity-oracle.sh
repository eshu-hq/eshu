#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Reproducibly regenerates or verifies the canonical eshu-parser raw payloads,
# provenance digests, and projected parser_declarations under
# go/internal/storage/localgraph/testdata/parity/ against a pinned
# eshu-hq/eshu-parser commit.
#
# Usage:
#   bash scripts/resnapshot-localgraph-parity-oracle.sh [--verify]
#
# Environment overrides:
#   ESHU_PARSER_DIR     Existing local checkout of eshu-hq/eshu-parser (optional)
#   ESHU_PARSER_REPO    Git URL when cloning (default: https://github.com/eshu-hq/eshu-parser.git)
#   ESHU_PARSER_COMMIT  Pinned eshu-parser commit SHA (default below)

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PARITY_DIR="${REPO_ROOT}/go/internal/storage/localgraph/testdata/parity"
HARNESS_TMPL="${REPO_ROOT}/scripts/resnapshot-localgraph-parity-oracle.go.tmpl"
ESHU_PARSER_REPO="${ESHU_PARSER_REPO:-https://github.com/eshu-hq/eshu-parser.git}"
ESHU_PARSER_COMMIT="${ESHU_PARSER_COMMIT:-cdbff40c5238626741fe3b9d314d5aa27d06d360}"
VERIFY_ONLY=0

if [[ "${1:-}" == "--verify" ]]; then
  VERIFY_ONLY=1
elif [[ -n "${1:-}" ]]; then
  echo "usage: $0 [--verify]" >&2
  exit 2
fi

TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "${TMP_ROOT}"' EXIT

if [[ -n "${ESHU_PARSER_DIR:-}" ]]; then
  PARSER_SRC="${ESHU_PARSER_DIR}"
else
  PARSER_SRC="${TMP_ROOT}/eshu-parser"
  git clone --quiet "${ESHU_PARSER_REPO}" "${PARSER_SRC}"
  git -C "${PARSER_SRC}" fetch --quiet origin "${ESHU_PARSER_COMMIT}"
  git -C "${PARSER_SRC}" checkout --quiet --detach "${ESHU_PARSER_COMMIT}"
fi

ACTUAL_SHA="$(git -C "${PARSER_SRC}" rev-parse HEAD)"
if [[ "${ACTUAL_SHA}" != "${ESHU_PARSER_COMMIT}" ]]; then
  echo "error: eshu-parser HEAD is ${ACTUAL_SHA}, want pinned ${ESHU_PARSER_COMMIT}" >&2
  exit 1
fi

HARNESS="${TMP_ROOT}/resnapshot.go"
PROJECT_SRC="${REPO_ROOT}/go/internal/storage/localgraph/parity_oracle_project_test.go"
PROJECT_DST="${TMP_ROOT}/project.go"
cp "${HARNESS_TMPL}" "${HARNESS}"
sed 's/^package localgraph$/package main/' "${PROJECT_SRC}" > "${PROJECT_DST}"

(
  cd "${PARSER_SRC}"
  CGO_ENABLED=1 CGO_CFLAGS="-O2 -g -std=gnu17" \
    go run "${HARNESS}" "${PROJECT_DST}" "${PARITY_DIR}" "${ESHU_PARSER_REPO}" "${ESHU_PARSER_COMMIT}" "${VERIFY_ONLY}"
)

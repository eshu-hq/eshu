#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# verify-exported-doc-comments.sh -- every new or changed exported Go
# identifier has a useful doc comment (#12129). The root AGENTS.md used to say
# so; this is the check. Two parts, both scoped to lines added since the base:
#
#   1. revive's exported rule (go/.golangci-exported.yml) through
#      golangci-lint --new-from-rev: a missing doc comment, or one that does
#      not start with the identifier's name.
#   2. go/tools/internal/devcmd/doc-comment-lint: a placeholder comment (empty, "// TODO",
#      "// Foo ...", only the identifier), which revive accepts.
#
# The base is, in order: ESHU_EXPORTED_DOCS_BASE; the first parent of a
# pull-request merge ref (CI checks out with fetch-depth 2); origin/$GITHUB_BASE_REF
# when CI sets it; the merge base with origin/main, unless that is HEAD itself;
# then HEAD~1 (scripts/lib/common/gate-diff-base.sh). With none of those the gate fails
# closed: it cannot tell new code from old.
#
# revive's exported rule skips package main, so exported names under go/cmd/ get
# no missing-comment check from it; doc-comment-lint still checks their
# placeholders.
#
# Test seams (scripts/tests/test-exported-doc-comments.sh): ESHU_EXPORTED_DOCS_REPO_ROOT
# is the git repository to check (default: this script's repository) and
# GOLANGCI_LINT the binary. The config and the placeholder tool always come
# from this script's own repository.
#
# Exit: 0 clean; 1 a finding; 2 tool or base missing.
set -euo pipefail

script_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# Physical path: golangci-lint matches its findings to the git diff by path,
# and through a symlinked checkout (macOS /tmp, /var) the paths differ, so every
# finding is dropped as "not new" and the gate passes without checking anything.
repo_root="$(cd "${ESHU_EXPORTED_DOCS_REPO_ROOT:-${script_root}}" && pwd -P)"
config="${script_root}/go/.golangci-exported.yml"

# shellcheck source=scripts/lib/common/gate-diff-base.sh
. "${script_root}/scripts/lib/common/gate-diff-base.sh"

# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "${script_root}/scripts/lib/common/gate-fix-hint.sh"

lint_bin="${GOLANGCI_LINT:-}"
if [ -z "${lint_bin}" ]; then
  lint_bin="$(command -v golangci-lint || true)"
fi
if [ -z "${lint_bin}" ] || [ ! -x "${lint_bin}" ]; then
  printf 'verify-exported-doc-comments: golangci-lint not found; run scripts/dev/precommit-go.sh lint to install the pinned version, or set GOLANGCI_LINT\n' >&2
  exit 2
fi

base="${ESHU_EXPORTED_DOCS_BASE:-$(eshu_gate_merge_ref_parent "${repo_root}")}"
eshu_gate_resolve_diff_base "verify-exported-doc-comments" "${repo_root}" "${base}"
base="${eshu_gate_diff_base}"
if [ -z "${base}" ]; then
  printf 'verify-exported-doc-comments: no base commit; cannot tell new code from old, failing closed\n' >&2
  exit 2
fi

status=0
# unset GOROOT: a stale GOROOT breaks the toolchain the module pins.
(cd "${repo_root}/go" && env -u GOROOT "${lint_bin}" run --config "${config}" \
  --new-from-rev="${base}" ./...) || status=1
# go/tools is a nested module: revive must run there too or its exported
# identifiers escape the doc-comment rule.
if [ -f "${repo_root}/go/tools/go.mod" ]; then
  (cd "${repo_root}/go/tools" && env -u GOROOT "${lint_bin}" run --config "${config}" \
    --new-from-rev="${base}" ./...) || status=1
fi
env -u GOROOT go -C "${script_root}/go/tools" run ./internal/devcmd/doc-comment-lint \
  -root "${repo_root}" -base "${base}" || status=1

if [ "${status}" -eq 0 ]; then
  printf 'verify-exported-doc-comments: PASS (base %s)\n' "${base}"
else
  gate_fail_with_fix "new/changed exported identifier(s) lack a useful doc comment" \
    "give every listed identifier a doc comment starting with its name (no placeholders), then re-run bash scripts/verify/exported-doc-comments.sh"
fi
exit "${status}"

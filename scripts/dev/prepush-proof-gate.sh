#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Local sub-second static pre-push proof gate wrapper.
# Delegates to scripts/dev/prepush-proof-gate.py with zero builds, zero test
# execution, and zero DB connections.
set -euo pipefail

if [[ "${ESHU_PREPUSH_PROOF_GATE_OFF:-}" == "1" ]]; then
  echo "prepush-proof-gate: SKIP | ESHU_PREPUSH_PROOF_GATE_OFF=1 set" >&2
  exit 0
fi

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
has_repo=0
has_base=0
for arg in "$@"; do
  case "${arg}" in
    --repo | --repo=*) has_repo=1 ;;
    --base | --base=*) has_base=1 ;;
  esac
done

extra_args=()
if [[ "${has_repo}" -eq 0 ]]; then
  if [[ -n "${ESHU_PREPUSH_PROOF_GATE_REPO:-}" ]]; then
    extra_args+=(--repo "${ESHU_PREPUSH_PROOF_GATE_REPO}")
  else
    repo_root="$(cd "${script_dir}/../.." && pwd)"
    extra_args+=(--repo "${repo_root}")
  fi
fi

if [[ "${has_base}" -eq 0 && -n "${ESHU_PREPUSH_PROOF_GATE_BASE_REF:-}" ]]; then
  extra_args+=(--base "${ESHU_PREPUSH_PROOF_GATE_BASE_REF}")
fi

exec python3 "${script_dir}/prepush-proof-gate.py" "${extra_args[@]}" "$@"

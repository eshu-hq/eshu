#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# require-named-branch.sh: pre-commit check that HEAD is a named branch other
# than main or master. A commit on a detached HEAD is easy to lose, and work
# never lands on main directly (every change goes through a PR).
set -euo pipefail
if ! ref="$(git symbolic-ref -q HEAD)"; then
  printf 'require-named-branch: HEAD is detached; create a feature branch first\n' >&2
  exit 1
fi
case "${ref#refs/heads/}" in
  main|master)
    printf 'require-named-branch: refusing a commit on %s; create a feature branch first\n' "${ref#refs/heads/}" >&2
    exit 1 ;;
esac

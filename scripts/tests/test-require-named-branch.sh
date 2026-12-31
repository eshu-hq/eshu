#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Seeded RED/GREEN tests for scripts/dev/require-named-branch.sh.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
gate="$here/../dev/require-named-branch.sh"
fails=0
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
git -C "$tmp" init -q -b main
git -C "$tmp" -c user.name=t -c user.email=t@example.invalid commit -q --allow-empty -m seed

expect() { # name want_rc
  local rc; (cd "$tmp" && bash "$gate" >/dev/null 2>&1); rc=$?
  if [ "$rc" -eq "$2" ]; then echo "ok   $1"; else echo "FAIL $1 (rc=$rc, want $2)"; fails=$((fails+1)); fi
}
expect "RED: a commit on main is refused" 1
git -C "$tmp" checkout -q -b master; expect "RED: a commit on master is refused" 1
git -C "$tmp" checkout -q --detach; expect "RED: a commit on a detached HEAD is refused" 1
git -C "$tmp" checkout -q -b feat/x; expect "GREEN: a commit on a named feature branch passes" 0
[ "$fails" -eq 0 ] && echo PASS || { echo "$fails case(s) failed"; exit 1; }

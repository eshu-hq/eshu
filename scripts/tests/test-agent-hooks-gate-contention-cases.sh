#!/usr/bin/env bash
# shellcheck shell=bash
# Companion cases for scripts/tests/test-agent-hooks.sh: the guard-live-gate
# contention cases (pass-through with a live backend, bound-port blocking,
# the residual Bolt collision, and the degraded no-interpreter path). The
# BLOCKING-path companion is sourced mid-sequence so the gate's refusal
# cases run in the same order they read in the mirror. Sourced by the
# mirror, which owns passed, failed, skipped, sid, repo_root and hooks_dir
# plus the port-listener, payload, blocks and quiet helpers; split out to
# keep the mirror at or under the 500-line cap.
# shellcheck disable=SC2154  # the mirror defines the counters and paths.
# --- guard-live-gate ---------------------------------------------------------
# This is the ONE pass-through case that reaches the port probes, so it is the
# only one needing a live-backend skip. Measured with Bolt bound: this case
# returns 2, while CLAUDE_HOOK_ALLOW (early exit) and `go test` (not a guarded
# command) both still return 0. Guarding those two as well would be cargo.
#
# The skip matters because a developer box with a live stack is exactly the
# machine this guard was written for -- without it the mirror red-lines during
# `make pre-pr` for the wrong reason, on the one machine most likely to run it.
sid=$((sid + 1))
probed_bound=""
# The process check belongs in the skip predicate too, not just the ports. This
# mirror is itself run by the gate runner during `make pre-pr`, so a `ci-gates`
# process can be alive while the case executes -- and the guard blocks on that
# unconditionally, by design. Verified directly: with ci-gates alive, this exact
# payload returns 2.
#
# It has not actually red-lined a run: two consecutive `make pre-pr` runs passed
# this case, so the timing currently works out. That is the point. The case was
# depending on an accident of when the runner happens to be alive, and a skip
# predicate that only knows about ports cannot see the signal most likely to
# fire here.
if pgrep -x ci-gates >/dev/null 2>&1; then
  probed_bound="ci-gates process"
else
  for p in 15432 7687 7474 18080 18091; do
    lsof -nP -iTCP:"$p" -sTCP:LISTEN >/dev/null 2>&1 && { probed_bound="port $p"; break; }
  done
fi
if [ -n "$probed_bound" ]; then
  printf 'skip - override pass-through: %s in flight\n' "$probed_bound"
  skipped=$((skipped + 1))
else
  out=$(printf '{"tool_input":{"command":"ESHU_POSTGRES_PORT=15532 make pre-pr"}}' \
    | bash "$hooks_dir/guard-live-gate.sh" 2>&1)
  rc=$?
  if [ "$rc" -eq 0 ]; then
    printf 'ok - explicit port override is allowed through\n'
    passed=$((passed + 1))
  else
    printf 'FAIL - port-override run should pass; exit=%s out=%s\n' "$rc" "$out" >&2
    failed=$((failed + 1))
  fi
fi

sid=$((sid + 1))
out=$(printf '{"tool_input":{"command":"CLAUDE_HOOK_ALLOW=1 make pre-pr"}}' \
  | bash "$hooks_dir/guard-live-gate.sh" 2>&1)
rc=$?
if [ "$rc" -eq 0 ]; then
  printf 'ok - CLAUDE_HOOK_ALLOW=1 escape hatch works\n'
  passed=$((passed + 1))
else
  printf 'FAIL - override should pass; exit=%s out=%s\n' "$rc" "$out" >&2
  failed=$((failed + 1))
fi

sid=$((sid + 1))
out=$(printf '{"tool_input":{"command":"go test ./..."}}' \
  | bash "$hooks_dir/guard-live-gate.sh" 2>&1)
rc=$?
if [ "$rc" -eq 0 ] && [ -z "$out" ]; then
  printf 'ok - unrelated command is untouched\n'
  passed=$((passed + 1))
else
  printf 'FAIL - unrelated command should pass silently; exit=%s out=%s\n' "$rc" "$out" >&2
  failed=$((failed + 1))
fi

sid=$((sid + 1))
out=$(printf '{"cwd":"/tmp/not-eshu","tool_input":{"command":"make pre-pr"}}' \
  | bash "$hooks_dir/guard-live-gate.sh" 2>&1)
rc=$?
if [ "$rc" -eq 0 ] && [ -z "$out" ]; then
  printf 'ok - live-gate guard ignores make pre-pr outside an Eshu checkout\n'
  passed=$((passed + 1))
else
  printf 'FAIL - outside-repo make pre-pr should pass silently; exit=%s out=%s\n' "$rc" "$out" >&2
  failed=$((failed + 1))
fi

# The BLOCKING-path cases against a fake running gate live in a companion file
# so the mirror stays under the 500-line scripts cap.
# shellcheck source=scripts/tests/test-agent-hooks-gate-process-cases.sh
. "$repo_root/scripts/tests/test-agent-hooks-gate-process-cases.sh"

# The residual collision. A Postgres-only override waives the 15432 probe, but
# the live lane also binds Bolt, HTTP, API and MCP, and `pgrep -x ci-gates`
# matches nothing while that lane runs (it is driven straight from pre-pr.sh and
# spawns no ci-gates process). Before the per-port waiver, a second gate started
# this way was caught by neither signal.
sid=$((sid + 1))
if pgrep -x ci-gates >/dev/null 2>&1 || lsof -nP -iTCP:7687 -sTCP:LISTEN >/dev/null 2>&1; then
  printf 'skip - bolt-bound case: a gate or 7687 is already in use\n'
  skipped=$((skipped + 1))
else
  start_port_listener 7687
  wait_for_bind 7687
  bind_rc=$?
  if [ "$bind_rc" -ne 0 ]; then
    stop_port_listener
    if [ "$bind_rc" -eq 2 ]; then
      printf 'FAIL - lsof is not on PATH, so this case could not observe port 7687 at all; install it or add /usr/sbin (not a guard-live-gate defect)\n' >&2
    else
      printf 'FAIL - the listener never bound 7687, so this case never ran; the mirror could not set it up (not a guard-live-gate defect)\n' >&2
    fi
    failed=$((failed + 1))
  else
    out=$(printf '{"cwd":"%s","tool_input":{"command":"ESHU_POSTGRES_PORT=15532 make pre-pr"}}' "$repo_root" \
      | bash "$hooks_dir/guard-live-gate.sh" 2>&1)
    rc=$?
    stop_port_listener
    if [ "$rc" -eq 2 ] && rg -Fq '7687' <<<"$out"; then
      printf 'ok - a Postgres-only override still blocks when Bolt is bound\n'
      passed=$((passed + 1))
    else
      printf 'FAIL - Postgres-only override should not waive the Bolt probe; exit=%s out=%s\n' \
        "$rc" "$out" >&2
      failed=$((failed + 1))
    fi
  fi
fi

# lsof branch: bind 15432 briefly. Skipped rather than failed if something is
# already listening, since that is a real backend and not this suite's to kill.
sid=$((sid + 1))
if pgrep -x ci-gates >/dev/null 2>&1 || lsof -nP -iTCP:15432 -sTCP:LISTEN >/dev/null 2>&1; then
  printf 'skip - port-bound case: a gate or 15432 is already in use\n'
  skipped=$((skipped + 1))
else
  start_port_listener 15432
  wait_for_bind 15432
  bind_rc=$?
  if [ "$bind_rc" -ne 0 ]; then
    stop_port_listener
    if [ "$bind_rc" -eq 2 ]; then
      printf 'FAIL - lsof is not on PATH, so this case could not observe port 15432 at all; install it or add /usr/sbin (not a guard-live-gate defect)\n' >&2
    else
      printf 'FAIL - the listener never bound 15432, so this case never ran; the mirror could not set it up (not a guard-live-gate defect)\n' >&2
    fi
    failed=$((failed + 1))
  else
    out=$(printf '{"cwd":"%s","tool_input":{"command":"make pre-pr"}}' "$repo_root" \
      | bash "$hooks_dir/guard-live-gate.sh" 2>&1)
    rc=$?
    stop_port_listener
    if [ "$rc" -eq 2 ] && rg -Fq '15432' <<<"$out"; then
      printf 'ok - a bound port 15432 blocks the gate\n'
      passed=$((passed + 1))
    else
      printf 'FAIL - bound 15432 should block(2); exit=%s out=%s\n' "$rc" "$out" >&2
      failed=$((failed + 1))
    fi
  fi
fi

# A missing interpreter must DEGRADE, not fail closed. An earlier revision
# hard-blocked on absent rg/python3 before any scope check, so on a machine
# without them every Bash call in every repository was refused -- the exact
# interference this hook claims not to cause. PATH is emptied to simulate it.
# Build a PATH that provably lacks python3 instead of naming a directory and
# hoping. Two earlier attempts got this wrong in opposite directions:
# PATH=/nonexistent also removed `cat`, so the hook exited before reaching the
# guard and the case passed without testing it; PATH=/bin works on macOS but
# not on the Linux runner, where /bin is merged into /usr/bin and python3 is
# right there — one case then failed in CI and the other passed for the wrong
# reason. A directory holding only the binaries the hook needs before its guard
# is deterministic on both.
nopy="$(mktemp -d)"
ln -s "$(command -v cat)" "$nopy/cat" 2>/dev/null
ln -s "$(command -v dirname)" "$nopy/dirname" 2>/dev/null
if command -v python3 >/dev/null 2>&1 && PATH="$nopy" command -v python3 >/dev/null 2>&1; then
  printf 'FAIL - no-python3 PATH fixture still resolves python3; cases below would be vacuous\n' >&2
  failed=$((failed + 1))
fi

sid=$((sid + 1))
out=$(printf '{"cwd":"%s","tool_input":{"command":"make pre-pr"}}' "$repo_root" \
  | PATH="$nopy" /bin/bash "$hooks_dir/guard-live-gate.sh" 2>&1)
rc=$?
if [ "$rc" -eq 0 ] && [ -z "$out" ]; then
  printf 'ok - guard-live-gate degrades silently without python3\n'
  passed=$((passed + 1))
else
  printf 'FAIL - missing interpreter must not block or print; exit=%s out=%s\n' "$rc" "$out" >&2
  failed=$((failed + 1))
fi

# Same for on-compact, the last of the four to get the guard.
sid=$((sid + 1))
out=$(printf '{"cwd":"%s"}' "$repo_root" \
  | PATH="$nopy" /bin/bash "$hooks_dir/on-compact.sh" 2>&1)
rc=$?
if [ "$rc" -eq 0 ] && [ -z "$out" ]; then
  printf 'ok - on-compact degrades silently without python3\n'
  passed=$((passed + 1))
else
  printf 'FAIL - on-compact must not print without python3; exit=%s out=%s\n' "$rc" "$out" >&2
  failed=$((failed + 1))
fi
rm -rf "$nopy"

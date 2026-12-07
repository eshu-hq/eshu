#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Standalone focused test for the suppression sequencing cases (#7740, #10473,
# #10834). Sources the REAL suppression proof libs plus
# golden-corpus-suppression-sequencing-cases.sh exactly as
# scripts/test-verify-golden-corpus-gate.sh does, runs all 6 simulated-drain
# cases, and asserts the completion sentinel — so lane work can re-run the
# sequencing proof without the Docker-backed full gate and without scratch
# harnesses. Needs no live backends or network: the cases stub the clock,
# pg, curl, and start_bg, and clean their own per-case temp dirs.
#
# Executed, never sourced: this file defines its own fail(), like the other
# standalone scripts/lib/test-golden-corpus-*.sh helpers run via
# `bash ... || fail` from golden-corpus-pipeline-cases.sh.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# GOLDEN_SUPPRESSION_LIB_DIR exists only so sensitivity probes can point the
# suite at scratch copies (e.g. a 300s window proving the 319s case can still
# fail); CI and the gate always use the default.
lib_dir="${GOLDEN_SUPPRESSION_LIB_DIR:-${repo_root}/scripts/lib}"

fail() { printf 'test-golden-corpus-suppression-sequencing: %s\n' "$*" >&2; exit 1; }

suppression_lib="${lib_dir}/golden-corpus-vulnerability-suppression.sh"
suppression_window_leg_lib="${lib_dir}/golden-corpus-suppression-window-leg.sh"
suppression_seq_cases_lib="${lib_dir}/golden-corpus-suppression-sequencing-cases.sh"
[[ -f "${suppression_lib}" ]] || fail "missing suppression proof lib: ${suppression_lib}"
[[ -f "${suppression_window_leg_lib}" ]] || fail "missing suppression window-leg lib: ${suppression_window_leg_lib}"
[[ -f "${suppression_seq_cases_lib}" ]] || fail "missing suppression sequencing cases lib: ${suppression_seq_cases_lib}"
bash -n "${suppression_lib}" || fail "golden-corpus-vulnerability-suppression.sh has a syntax error"
bash -n "${suppression_window_leg_lib}" || fail "golden-corpus-suppression-window-leg.sh has a syntax error"
bash -n "${suppression_seq_cases_lib}" || fail "golden-corpus-suppression-sequencing-cases.sh has a syntax error"
# shellcheck source=scripts/lib/golden-corpus-suppression-sequencing-cases.sh
. "${suppression_seq_cases_lib}"
[[ "${suppression_sequencing_cases_completed:-0}" -eq 1 ]] ||
	fail "golden-corpus-suppression-sequencing-cases.sh did not run to completion (gutted, or returned early)"

printf 'PASS: golden suppression sequencing cases (6/6 simulated drains)\n'

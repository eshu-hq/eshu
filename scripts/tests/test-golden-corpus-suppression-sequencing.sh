#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Standalone focused test for the suppression sequencing cases (#7740, #10473,
# #10834). Sources the REAL suppression proof libs plus
# golden-corpus-suppression-sequencing-cases.sh exactly as
# scripts/tests/test-verify-golden-corpus-gate.sh does, runs all 6 simulated-drain
# cases, and asserts the completion sentinel — so lane work can re-run the
# sequencing proof without the Docker-backed full gate and without scratch
# harnesses. Needs no live backends or network: the cases stub the clock,
# pg, curl, and start_bg, and clean their own per-case temp dirs.
#
# Executed, never sourced: this file defines its own fail(), like the other
# standalone scripts/tests/test-golden-corpus-*.sh helpers run via
# `bash ... || fail` from golden-corpus-pipeline-cases.sh.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# Sensitivity probes copy this file to scratch; it always uses the real libs.
lib_dir="${repo_root}/scripts/lib"

fail() { printf 'test-golden-corpus-suppression-sequencing: %s\n' "$*" >&2; exit 1; }

suppression_lib="${lib_dir}/golden/corpus-vulnerability-suppression.sh"
suppression_window_leg_lib="${lib_dir}/golden/corpus-suppression-window-leg.sh"
suppression_seq_cases_lib="${lib_dir}/golden/corpus-suppression-sequencing-cases.sh"
[[ -f "${suppression_lib}" ]] || fail "missing suppression proof lib: ${suppression_lib}"
[[ -f "${suppression_window_leg_lib}" ]] || fail "missing suppression window-leg lib: ${suppression_window_leg_lib}"
[[ -f "${suppression_seq_cases_lib}" ]] || fail "missing suppression sequencing cases lib: ${suppression_seq_cases_lib}"
bash -n "${suppression_lib}" || fail "golden-corpus-vulnerability-suppression.sh has a syntax error"
grep -q "domain_family" "${suppression_lib}" ||
	fail "golden-corpus-vulnerability-suppression.sh raw fact_records INSERT must populate domain_family (#13109)"
grep -q "fact_domain_family('vulnerability.suppression')" "${suppression_lib}" ||
	fail "golden-corpus-vulnerability-suppression.sh must derive domain_family via fact_domain_family('vulnerability.suppression') (#13109)"
bash -n "${suppression_window_leg_lib}" || fail "golden-corpus-suppression-window-leg.sh has a syntax error"
bash -n "${suppression_seq_cases_lib}" || fail "golden-corpus-suppression-sequencing-cases.sh has a syntax error"
# The cases resolve their input snapshot relatively
# (testdata/golden/e2e-20repo-snapshot.json), so run from the repo root
# wherever the caller invoked us from.
cd "${repo_root}" || fail "cannot cd to repo root: ${repo_root}"
# shellcheck source=scripts/lib/golden/corpus-suppression-sequencing-cases.sh
. "${suppression_seq_cases_lib}"
[[ "${suppression_sequencing_cases_completed:-0}" -eq 1 ]] ||
	fail "golden-corpus-suppression-sequencing-cases.sh did not run to completion (gutted, or returned early)"
[[ "${suppression_sequencing_cases_run:-0}" -eq 6 ]] ||
	fail "golden-corpus-suppression-sequencing-cases.sh ran ${suppression_sequencing_cases_run:-0}/6 cases (a case was deleted or added without updating the count)"

printf 'PASS: golden suppression sequencing cases (%s/6 simulated drains)\n' "${suppression_sequencing_cases_run}"

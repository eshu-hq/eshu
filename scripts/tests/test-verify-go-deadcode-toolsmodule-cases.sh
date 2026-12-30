#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Two-module (go/ + nested go/tools) seeded cases for
# scripts/tests/test-verify-go-deadcode.sh. Sourced by that harness before its
# assertion-count check, so verdict/assert_* and tmp_root/out/verifier are
# the harness's own. Each run sets ESHU_DEADCODE_REPO_ROOT only, so the
# verifier takes its default scope (parent ./cmd/... + go/tools pass).
# shellcheck disable=SC2154,SC2034

two_root="${tmp_root}/twomod"
mkdir -p "${two_root}/specs/baselines" "${two_root}/go/cmd/app" "${two_root}/go/internal/shared" \
  "${two_root}/go/tools/cmd/tool" "${two_root}/go/tools/internal/devcmd/gate"
: >"${two_root}/specs/baselines/go-deadcode-baseline.v1.txt"
printf 'module example.test/two\n\ngo 1.22\n' >"${two_root}/go/go.mod"
printf 'module example.test/two/tools\n\ngo 1.22\n\nrequire example.test/two v0.0.0\n\nreplace example.test/two => ../\n' >"${two_root}/go/tools/go.mod"
printf 'package shared\n\nfunc FromParent() {}\nfunc FromTools() {}\n' >"${two_root}/go/internal/shared/shared.go"
printf 'package main\n\nimport "example.test/two/internal/shared"\n\nfunc main() { shared.FromParent() }\n' >"${two_root}/go/cmd/app/main.go"
printf 'package main\n\nimport "example.test/two/internal/shared"\n\nfunc main() { shared.FromTools(); shared.FromParent() }\n' >"${two_root}/go/tools/cmd/tool/main.go"
printf 'package main\n\nfunc main() {}\n' >"${two_root}/go/tools/internal/devcmd/gate/main.go"

# run_two_case <want-exit> <name> [pattern]: default-scope verifier run
# over the two-module scratch tree against its empty baseline.
run_two_case() {
  local want="$1" name="$2" pattern="${3:-}"
  rc=0
  ESHU_DEADCODE_REPO_ROOT="${two_root}" bash "${verifier}" >"${out}" 2>&1 || rc=$?
  assert_run "${name}" "${want}" "${pattern}"
}

# (a) FromTools is unreachable from the parent roots but called by the
# go/tools command, so the cross-module merge must keep it live.
run_two_case 0 "GREEN two-module: parent func called only by go/tools stays live" "PASS"

# (b) ponly is loaded by the parent roots only (never by go/tools), and
# the tools pass reports no dead parent funcs (empty tools-parent-raw):
# the Pass 1 finding must survive the merge, not be swallowed with it.
mkdir -p "${two_root}/go/internal/ponly"
printf 'package ponly\n\nfunc Live() {}\nfunc DeadPOnly() {}\n' >"${two_root}/go/internal/ponly/ponly.go"
printf 'package main\n\nimport (\n\t"example.test/two/internal/ponly"\n\t"example.test/two/internal/shared"\n)\n\nfunc main() { shared.FromParent(); ponly.Live() }\n' >"${two_root}/go/cmd/app/main.go"
run_two_case 1 "RED two-module: dead func in tools-unloaded parent package fails with empty tools-parent-raw" "DeadPOnly"
assert_not_contains "RED two-module: tools-only-called FromTools is not flagged" "${out}" "unreachable func: FromTools"

# (c) toolsonly is loaded only by the go/tools roots, so only the tools
# pass can see its dead func; the tools-only union must surface it.
mkdir -p "${two_root}/go/internal/toolsonly"
printf 'package toolsonly\n\nfunc Live() {}\nfunc DeadToolsOnly() {}\n' >"${two_root}/go/internal/toolsonly/toolsonly.go"
printf 'package main\n\nimport (\n\t"example.test/two/internal/shared"\n\t"example.test/two/internal/toolsonly"\n)\n\nfunc main() { shared.FromTools(); shared.FromParent(); toolsonly.Live() }\n' >"${two_root}/go/tools/cmd/tool/main.go"
run_two_case 1 "RED two-module: dead func in tools-only-loaded parent package fails" "DeadToolsOnly"

# (d) A dead func inside the go/tools module itself must fail too.
mkdir -p "${two_root}/go/tools/internal/tlib"
printf 'package tlib\n\nfunc Live() {}\nfunc DeadTlib() {}\n' >"${two_root}/go/tools/internal/tlib/tlib.go"
printf 'package main\n\nimport (\n\t"example.test/two/internal/shared"\n\t"example.test/two/internal/toolsonly"\n\t"example.test/two/tools/internal/tlib"\n)\n\nfunc main() { shared.FromTools(); shared.FromParent(); toolsonly.Live(); tlib.Live() }\n' >"${two_root}/go/tools/cmd/tool/main.go"
run_two_case 1 "RED two-module: dead func in go/tools module fails" "DeadTlib"

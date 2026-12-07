#!/usr/bin/env bash
# test-run-go-fuzz.sh - seeded RED/GREEN mirror for scripts/ci/run-go-fuzz.sh
# (#12040). Builds throwaway Go modules in a temp dir and asserts:
#
#   1. discovery keeps real targets and drops look-alikes: FuzzySymbolSupport
#      (a *testing.T test whose name starts with "Fuzz"), a Fuzz helper in a
#      non-test file, and a lowercase-continued FuzzyThing(*testing.F);
#   2. GREEN: a target that holds passes, exit 0;
#   3. RED: in a git repo with a tracked seed, a target that fails on any
#      non-empty input exits 1 and the new untracked crasher (not the tracked
#      seed) is copied, with the log, to the failures dir;
#   4. a tree with zero targets fails closed;
#   5. ESHU_FUZZ_CHANGED_FROM selects only targets whose package changed,
#      selects all on a go.mod change, and fails closed on an unknown base;
#   6. names Go accepts after "Fuzz" (a digit, an underscore, nothing),
#      aliased testing imports, comments in parameter lists, and signatures
#      gofmt splits over lines are discovered (matching go test -list) and
#      really fuzzed;
#   7. the workflow's "Choose fuzz scope" step, run as written, rejects a
#      fuzz_time that is not a positive duration before it writes GITHUB_ENV;
#   8. the workflow's concurrency group names the event, so a push to main
#      never cancels the nightly scheduled run;
#   9. on the real repository and a multi-package fixture, discovery agrees
#      with an independent stdlib go/parser AST census (no hardcoded list on
#      either side, and no shared regex with the runner);
#  10. the golang/go#82362 overlay: go/go.mod still pins go 1.26.11 (else the
#      overlay block is stale); a fake `go` serves synthetic fuzz.go files and
#      the runner overlays the unfixed one on every `go test`, leaves the
#      fixed one alone, copies a GOROOT that sits under GOMODCACHE (where the
#      go command refuses -overlay) outside it before overlaying, and exits 1
#      before any target runs on an ambiguous file, an unsafe GOROOT path, an
#      overlay that does not change the internal/fuzz BuildID, or a
#      module-cache GOROOT it cannot copy into a runnable toolchain;
#  11. on the live toolchain the runner takes the branch an independent
#      reading of its fuzz.go predicts, and the RED crasher above was
#      captured through the overlay whenever that toolchain is unfixed.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
runner="${repo_root}/scripts/ci/run-go-fuzz.sh"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

fail() {
	printf 'test-run-go-fuzz: FAIL: %s\n' "$*" >&2
	exit 1
}

new_module() {
	local dir="$1"
	mkdir -p "${dir}/pkg"
	printf 'module fuzzfixture\n\ngo 1.22\n' >"${dir}/go.mod"
	printf 'package pkg\n\n// FuzzHelper is not a test; discovery must skip non-test files.\nfunc FuzzHelper() {}\n' >"${dir}/pkg/helper.go"
}

# --- discovery and GREEN ---------------------------------------------------
green="${work}/green"
new_module "${green}"
cat >"${green}/pkg/pkg_test.go" <<'EOF'
package pkg

import "testing"

func FuzzHolds(f *testing.F) {
	f.Add([]byte("seed"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<20 {
			t.Fatal("impossible")
		}
	})
}

func FuzzySymbolSupport(t *testing.T) {}
EOF

# The decoy tree is listed, never built: go vet rejects FuzzyThing(*testing.F)
# as a malformed fuzz name, which is exactly why discovery must skip it.
decoy="${work}/decoy"
new_module "${decoy}"
cp "${green}/pkg/pkg_test.go" "${decoy}/pkg/pkg_test.go"
printf '\ntype otherF struct{}\nfunc FuzzyThing(f *testing.F) {}\nfunc FuzzOther(f *otherF) {}\nfunc FuzzReturns(f *testing.F) error { return nil }\n' >>"${decoy}/pkg/pkg_test.go"
for tree in "${green}" "${decoy}"; do
	listed="$(ESHU_FUZZ_ROOT="${tree}" bash "${runner}" --list)"
	[[ "$(printf '%s\n' "${listed}" | wc -l | tr -d ' ')" == "1" ]] || fail "discovery listed the wrong set: ${listed}"
	[[ "${listed}" == *" FuzzHolds" ]] || fail "discovery missed FuzzHolds: ${listed}"
done

status=0
ESHU_FUZZ_ROOT="${green}" ESHU_FUZZ_TIME=2s ESHU_FUZZ_FAILURES_DIR="${work}/green-failures" \
	bash "${runner}" >"${work}/green.log" 2>&1 || status=$?
[[ "${status}" -eq 0 ]] || { cat "${work}/green.log" >&2; fail "GREEN target exited ${status}, want 0"; }
[[ ! -d "${work}/green-failures" ]] || fail "GREEN run wrote a failures dir"

# --- RED: a crasher is reported and its input saved ------------------------
# Run inside a git repository (matching CI) with a tracked passing seed so
# untracked_inputs takes its git ls-files --others branch and copies only the
# new crasher, never the committed seed corpus.
red="${work}/red"
new_module "${red}"
cat >"${red}/pkg/pkg_test.go" <<'EOF'
package pkg

import "testing"

func FuzzCrashes(f *testing.F) {
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 0 {
			t.Fatalf("planted failure on %q", b)
		}
	})
}
EOF
mkdir -p "${red}/pkg/testdata/fuzz/FuzzCrashes"
printf 'go test fuzz v1\n[]byte("")\n' >"${red}/pkg/testdata/fuzz/FuzzCrashes/seed"
git -C "${red}" init -q
git -C "${red}" add -A
git -C "${red}" -c user.email=t@example.invalid -c user.name=t -c commit.gpgsign=false commit -qm base
status=0
ESHU_FUZZ_ROOT="${red}" ESHU_FUZZ_TIME=30s ESHU_FUZZ_FAILURES_DIR="${work}/red-failures" \
	bash "${runner}" >"${work}/red.log" 2>&1 || status=$?
[[ "${status}" -eq 1 ]] || { cat "${work}/red.log" >&2; fail "RED target exited ${status}, want 1"; }
rg -q 'FAIL \./pkg FuzzCrashes' "${work}/red.log" || fail "RED run did not name the failing target"
saved="${work}/red-failures/pkg/FuzzCrashes"
[[ -f "${saved}/fuzz.log" ]] || fail "RED run saved no log under ${saved}"
[[ ! -f "${saved}/seed" ]] || fail "RED run copied a tracked seed corpus file into ${saved}"
inputs="$(rg --files "${saved}" | rg -v '/fuzz\.log$' || true)"
[[ -n "${inputs}" ]] || fail "RED run saved no crasher input under ${saved}"
first_input="$(head -n 1 <<<"${inputs}")"
rg -q 'go test fuzz v1' "${first_input}" || fail "saved input is not a Go fuzz corpus file"

# --- zero targets fail closed ----------------------------------------------
empty="${work}/empty"
new_module "${empty}"
status=0
ESHU_FUZZ_ROOT="${empty}" bash "${runner}" --list >"${work}/empty.log" 2>&1 || status=$?
[[ "${status}" -eq 1 ]] || fail "empty tree exited ${status}, want 1"
rg -q 'no fuzz targets found' "${work}/empty.log" || fail "empty tree did not explain the refusal"

# --- changed-set selection (ESHU_FUZZ_CHANGED_FROM) -------------------------
repo="${work}/repo"
new_module "${repo}"
cp "${green}/pkg/pkg_test.go" "${repo}/pkg/pkg_test.go"
mkdir -p "${repo}/other"
printf 'package other\n' >"${repo}/other/other.go"
git -C "${repo}" init -q
git -C "${repo}" -c user.email=t@example.invalid -c user.name=t add -A
git -C "${repo}" -c user.email=t@example.invalid -c user.name=t -c commit.gpgsign=false commit -qm base
commit() { git -C "${repo}" -c user.email=t@example.invalid -c user.name=t -c commit.gpgsign=false commit -qam "$1"; }

printf '// touched\n' >>"${repo}/other/other.go"
commit unrelated
out="$(ESHU_FUZZ_ROOT="${repo}" ESHU_FUZZ_CHANGED_FROM=HEAD~1 bash "${runner}" --list)"
[[ "${out}" == *"nothing to fuzz"* && "${out}" != *FuzzHolds* ]] || fail "an unrelated change selected targets: ${out}"

printf '// touched\n' >>"${repo}/pkg/helper.go"
commit package
out="$(ESHU_FUZZ_ROOT="${repo}" ESHU_FUZZ_CHANGED_FROM=HEAD~1 bash "${runner}" --list)"
[[ "${out}" == *" FuzzHolds" ]] || fail "a change in the target's package did not select it: ${out}"

printf '\n' >>"${repo}/go.mod"
commit gomod
out="$(ESHU_FUZZ_ROOT="${repo}" ESHU_FUZZ_CHANGED_FROM=HEAD~1 bash "${runner}" --list)"
[[ "${out}" == *" FuzzHolds" ]] || fail "a go.mod change did not select every target: ${out}"

status=0
ESHU_FUZZ_ROOT="${repo}" ESHU_FUZZ_CHANGED_FROM=no-such-rev bash "${runner}" --list >"${work}/badrev.log" 2>&1 || status=$?
[[ "${status}" -eq 1 ]] || fail "an unknown base revision exited ${status}, want 1"

# --- every name Go accepts is discovered and fuzzed ---------------------------
names="${work}/names"
new_module "${names}"
{
	printf 'package pkg\n\nimport "testing"\n'
	for name in Fuzz Fuzz1 Fuzz_Under; do
		printf '\nfunc %s(f *testing.F) {\n\tf.Add("seed")\n\tf.Fuzz(func(t *testing.T, s string) {})\n}\n' "${name}"
	done
} >"${names}/pkg/pkg_test.go"
listed="$(ESHU_FUZZ_ROOT="${names}" bash "${runner}" --list | awk '{print $2}' | tr '\n' ' ')"
[[ "${listed}" == "Fuzz Fuzz1 Fuzz_Under " ]] || fail "discovery missed an accepted fuzz name: ${listed}"
status=0
ESHU_FUZZ_ROOT="${names}" ESHU_FUZZ_TIME=1s ESHU_FUZZ_FAILURES_DIR="${work}/names-failures" \
	bash "${runner}" >"${work}/names.log" 2>&1 || status=$?
[[ "${status}" -eq 0 ]] || { cat "${work}/names.log" >&2; fail "accepted fuzz names exited ${status}, want 0"; }
for name in Fuzz Fuzz1 Fuzz_Under; do
	rg -qx "run-go-fuzz: PASS \./pkg ${name}" "${work}/names.log" || fail "${name} was not fuzzed"
done
! rg -q 'no fuzz tests to fuzz' "${work}/names.log" || fail "go matched no fuzz test for a discovered name"

# --- a signature gofmt splits over lines, aliased imports, and comments -------
multi="${work}/multi"
new_module "${multi}"
cat >"${multi}/pkg/pkg_test.go" <<'EOF'
package pkg

import fz "testing"

func FuzzMultiline(
	f *fz.F,
) {
	f.Add("seed")
	f.Fuzz(func(t *fz.T, s string) {})
}

func FuzzComment(
	// comment inside parameter list
	f /* inline */ *fz.F,
) {
	f.Add("seed")
	f.Fuzz(func(t *fz.T, s string) {})
}

func FuzzyMultiline(t *fz.T) {}
EOF
listed="$(ESHU_FUZZ_ROOT="${multi}" bash "${runner}" --list | awk '{print $2}' | tr '\n' ' ')"
[[ "${listed}" == "FuzzComment FuzzMultiline " ]] || fail "discovery mishandled multiline/alias/comment signatures: ${listed}"
got_go_list="$(cd "${multi}" && go test -list '^Fuzz' ./pkg | rg '^Fuzz' | LC_ALL=C sort -u | tr '\n' ' ')"
[[ "${listed}" == "${got_go_list}" ]] || fail "discovery (${listed}) disagrees with go test -list (${got_go_list})"
status=0
ESHU_FUZZ_ROOT="${multi}" ESHU_FUZZ_TIME=1s ESHU_FUZZ_FAILURES_DIR="${work}/multi-failures" \
	bash "${runner}" >"${work}/multi.log" 2>&1 || status=$?
[[ "${status}" -eq 0 ]] || { cat "${work}/multi.log" >&2; fail "multiline/alias/comment fuzz targets exited ${status}, want 0"; }
for name in FuzzComment FuzzMultiline; do
	rg -q "^run-go-fuzz: PASS \./pkg ${name}\$" "${work}/multi.log" || fail "${name} was not fuzzed"
done

# --- the workflow validates fuzz_time before GITHUB_ENV ------------------------
workflow="${repo_root}/.github/workflows/go-fuzz.yml"
scope="${work}/scope.sh"
awk '
	/^      - name: Choose fuzz scope$/ { step = 1; next }
	step && /^      - name: / { exit }
	step && /^        run: \|$/ { body = 1; next }
	body { sub(/^          /, ""); print }
' "${workflow}" >"${scope}"
[[ -s "${scope}" ]] || fail "could not extract the Choose fuzz scope step from go-fuzz.yml"
run_scope() { # fuzz_time; sets status, writes ${work}/env
	: >"${work}/env"
	: >"${work}/output"
	status=0
	(cd "${repo_root}" && EVENT_NAME=workflow_dispatch DISPATCH_FUZZ_TIME="$1" \
		GITHUB_ENV="${work}/env" GITHUB_OUTPUT="${work}/output" bash "${scope}") >"${work}/scope.log" 2>&1 || status=$?
}
for good in 90s 2m 1h30m 500ms 1.5h; do
	run_scope "${good}"
	[[ "${status}" -eq 0 ]] || { cat "${work}/scope.log" >&2; fail "fuzz_time ${good} exited ${status}, want 0"; }
	[[ "$(<"${work}/env")" == "ESHU_FUZZ_TIME=${good}" ]] || fail "fuzz_time ${good} wrote: $(<"${work}/env")"
done
run_scope ""
[[ "$(<"${work}/env")" == "ESHU_FUZZ_TIME=2m" ]] || fail "an empty fuzz_time (nightly) did not default to 2m"
# shellcheck disable=SC2016 # '$(id)' is a literal payload, not to be expanded.
for bad in $'2m\nESHU_FUZZ_ROOT=/tmp' $'x\n2m' '2m ' 'abc' '10' '100x' '0s' '-1s' '$(id)'; do
	run_scope "${bad}"
	[[ "${status}" -ne 0 ]] || fail "invalid fuzz_time $(printf '%q' "${bad}") was accepted"
	[[ ! -s "${work}/env" ]] || fail "invalid fuzz_time $(printf '%q' "${bad}") reached GITHUB_ENV: $(<"${work}/env")"
	rg -q 'invalid fuzz_time' "${work}/scope.log" || fail "invalid fuzz_time $(printf '%q' "${bad}") was not explained"
done

# --- a push never cancels the scheduled run ------------------------------------
# Push cancels in progress, and push and schedule share refs/heads/main.
# shellcheck disable=SC2016 # GitHub expressions, not to be expanded.
rg -qxF '  group: ci-leaf-go-fuzz-${{ github.event_name }}-${{ github.ref }}' "${workflow}" ||
	fail "go-fuzz.yml concurrency group does not separate events, so a push cancels the nightly run"

# --- real repository: discovery equals an independent Go AST census --------
# Run scripts/testdata/run-go-fuzz-ast-census.go (stdlib go/parser + go/ast,
# zero external modules) from a throwaway module dir so discovery's awk parser
# is checked against Go's own AST parser on both the fixture and the real tree.
ast_mod="${work}/astmod"
mkdir -p "${ast_mod}"
printf 'module astcensus\n\ngo 1.22\n' >"${ast_mod}/go.mod"
ast_census() {
	(cd "${ast_mod}" && go run "${repo_root}/scripts/testdata/run-go-fuzz-ast-census.go" "$1") | LC_ALL=C sort -u
}
census_repo="${work}/census"
mkdir -p "${census_repo}/go/pkg" "${census_repo}/go/pkg2"
cp "${multi}/pkg/pkg_test.go" "${census_repo}/go/pkg/multi_test.go"
cp "${names}/pkg/pkg_test.go" "${census_repo}/go/pkg/names_test.go"
cp "${decoy}/pkg/pkg_test.go" "${census_repo}/go/pkg/decoy_test.go"
cp "${decoy}/pkg/helper.go" "${census_repo}/go/pkg/helper.go"
cp "${green}/pkg/pkg_test.go" "${census_repo}/go/pkg2/dup_test.go"
census_pkg="$(cd "${census_repo}/go/pkg" && pwd -P)"
census_pkg2="$(cd "${census_repo}/go/pkg2" && pwd -P)"
want_census="$(printf '%s\n' \
	"${census_pkg} Fuzz" \
	"${census_pkg} Fuzz1" \
	"${census_pkg} FuzzComment" \
	"${census_pkg} FuzzHolds" \
	"${census_pkg} FuzzMultiline" \
	"${census_pkg} Fuzz_Under" \
	"${census_pkg2} FuzzHolds" | LC_ALL=C sort -u)"
got_census="$(ast_census "${census_repo}/go")"
[[ "${got_census}" == "${want_census}" ]] ||
	fail "AST census mishandled the fixture repository:
want:
${want_census}
got:
${got_census}"
got_disc="$(ESHU_FUZZ_ROOT="${census_repo}/go" bash "${runner}" --list | LC_ALL=C sort -u)"
[[ "${got_disc}" == "${got_census}" ]] ||
	fail "discovery disagrees with AST census on fixture:
census:
${got_census}
discovered:
${got_disc}"

census="$(ast_census "${repo_root}/go")"
discovered="$(bash "${runner}" --list | LC_ALL=C sort -u)"
[[ -n "${census}" ]] || fail "AST census found no fuzz targets in the repository"
[[ "${census}" == "${discovered}" ]] || fail "discovery disagrees with the Go AST census:
census:
${census}
discovered:
${discovered}"

# --- golang/go#82362 overlay: expiry -----------------------------------------
# The overlay patches one line of go1.26.11's internal/fuzz (upstream
# c51f95634bfc, milestoned for go1.26.12, unreleased as of #12040). It is scoped
# to that exact toolchain.
go_line="$(awk '$1 == "go" { print $2; exit }' "${repo_root}/go/go.mod")"
[[ "${go_line}" == "1.26.11" ]] || fail "go/go.mod now says go ${go_line}, not 1.26.11. The golang/go#82362 overlay in run-go-fuzz.sh exists only for go1.26.11: delete the overlay block there and this test, then revisit the fuzz budgets, because from go1.27 the fuzzer reports a hang after one input runs 60s, not 10s."

unfixed_line='if err == fuzzCtx.Err() || isInterruptError(err) {'
fixed_line='if err == ctx.Err() || err == fuzzCtx.Err() || isInterruptError(err) {'

# --- golang/go#82362 overlay: synthetic fuzz.go behind a fake go -------------
# The fake go (scripts/testdata/run-go-fuzz-fake-go.sh) answers `env` and `list`
# itself and records every call, so the runner's classification is tested on files
# no real toolchain ships.
fake="${work}/fakego"
mkdir -p "${fake}/bin"
cp "${repo_root}/scripts/testdata/run-go-fuzz-fake-go.sh" "${fake}/bin/go"
chmod +x "${fake}/bin/go"

# synthetic_goroot dir line...: writes dir/src/internal/fuzz/fuzz.go holding a
# fragment of the real function with each given line, tab-indented.
synthetic_goroot() {
	local dir="$1"
	shift
	mkdir -p "${dir}/src/internal/fuzz"
	{
		printf 'package fuzz\n\nfunc stop(err error) {\n'
		for line in "$@"; do printf '\t\t%s\n' "${line}"; done
		printf '\t\t\terr = nil\n\t\t}\n}\n'
	} >"${dir}/src/internal/fuzz/fuzz.go"
}

run_fake() { # goroot [extra env...]; runs the runner on ${names}, sets status
	local goroot="$1"
	shift
	rm -rf "${fake}/out"
	mkdir -p "${fake}/out"
	status=0
	env "$@" PATH="${fake}/bin:${PATH}" FAKE_GO_DIR="${fake}/out" FAKE_GOROOT="${goroot}" \
		ESHU_FUZZ_ROOT="${names}" ESHU_FUZZ_TIME=1s ESHU_FUZZ_FAILURES_DIR="${fake}/failures" \
		bash "${runner}" >"${fake}/out/runner.log" 2>&1 || status=$?
	touch "${fake}/out/calls"
}

expect_refusal() { # case-name want-log-pattern
	[[ "${status}" -eq 1 ]] || { cat "${fake}/out/runner.log" >&2; fail "$1: runner exited ${status}, want 1"; }
	! rg -q '^test ' "${fake}/out/calls" || fail "$1: a fuzz target ran before the refusal"
	rg -q -- "$2" "${fake}/out/runner.log" || { cat "${fake}/out/runner.log" >&2; fail "$1: refusal did not say ${2}"; }
}

# Unfixed: every `go test` carries the overlay, keyed on the GOROOT file, and
# the replacement differs from it in exactly the one suppression line.
synthetic_goroot "${fake}/unfixed" "${unfixed_line}"
run_fake "${fake}/unfixed"
[[ "${status}" -eq 0 ]] || { cat "${fake}/out/runner.log" >&2; fail "unfixed fuzz.go: runner exited ${status}, want 0"; }
[[ "$(rg -c '^test -run ' "${fake}/out/calls")" == "3" ]] || fail "unfixed fuzz.go: want 3 go test calls, got: $(<"${fake}/out/calls")"
[[ "$(rg -c '^test .* -overlay ' "${fake}/out/calls")" == "3" ]] || fail "unfixed fuzz.go: a go test call ran without -overlay: $(<"${fake}/out/calls")"
[[ "$(sed -E 's/^\{"Replace":\{"([^"]*)":.*/\1/' "${fake}/out/overlay.json")" == "${fake}/unfixed/src/internal/fuzz/fuzz.go" ]] ||
	fail "overlay is not keyed on the GOROOT fuzz.go: $(<"${fake}/out/overlay.json")"
[[ "$(rg -c -x -F -e $'\t\t'"${fixed_line}" "${fake}/out/patched.go")" == "1" ]] ||
	fail "overlay replacement does not hold the fixed line once"
! rg -q -F "${unfixed_line}" "${fake}/out/patched.go" || fail "overlay replacement still holds the unfixed line"
[[ "$(diff "${fake}/unfixed/src/internal/fuzz/fuzz.go" "${fake}/out/patched.go" | rg -c '^[<>]')" == "2" ]] ||
	fail "overlay replacement differs from fuzz.go in more than one line"
rg -q '^run-go-fuzz: toolchain .*GOVERSION=go1\.26\.11-fake .*fuzz\.go=unfixed overlay=on internal/fuzz BuildID base-id -> overlaid-id \(upstream c51f95634bfc / golang/go#82362\)$' \
	"${fake}/out/runner.log" || { cat "${fake}/out/runner.log" >&2; fail "unfixed fuzz.go: no toolchain line naming both BuildIDs"; }

# Fixed: no overlay anywhere.
synthetic_goroot "${fake}/fixed" "${fixed_line}"
run_fake "${fake}/fixed"
[[ "${status}" -eq 0 ]] || { cat "${fake}/out/runner.log" >&2; fail "fixed fuzz.go: runner exited ${status}, want 0"; }
[[ "$(rg -c '^test -run ' "${fake}/out/calls")" == "3" ]] || fail "fixed fuzz.go: want 3 go test calls"
! rg -q -- '-overlay' "${fake}/out/calls" || fail "fixed fuzz.go: the runner passed -overlay"
rg -q '^run-go-fuzz: toolchain .*fuzz\.go=fixed overlay=none internal/fuzz BuildID base-id \(upstream c51f95634bfc / golang/go#82362\)$' \
	"${fake}/out/runner.log" || { cat "${fake}/out/runner.log" >&2; fail "fixed fuzz.go: no toolchain line"; }

# Unfixed under GOMODCACHE (a GOTOOLCHAIN-switched toolchain, as the #9098 gate
# pin produces on a host without a real go1.26.11 install): the go command
# refuses -overlay for files there, so the runner copies the GOROOT outside
# GOMODCACHE and keys the overlay on the copy, running the copy's go. The
# synthetic GOROOT carries bin/go (this fake) so the copy is runnable.
modcache_goroot="${fake}/modcache/golang.org/toolchain@v0.0.1-go1.26.11.linux-arm64"
synthetic_goroot "${modcache_goroot}" "${unfixed_line}"
mkdir -p "${modcache_goroot}/bin"
cp "${fake}/bin/go" "${modcache_goroot}/bin/go"
run_fake "${modcache_goroot}" FAKE_GOMODCACHE="${fake}/modcache"
[[ "${status}" -eq 0 ]] || { cat "${fake}/out/runner.log" >&2; fail "module-cache GOROOT: runner exited ${status}, want 0"; }
[[ "$(rg -c '^test -run ' "${fake}/out/calls")" == "3" ]] || fail "module-cache GOROOT: want 3 go test calls, got: $(<"${fake}/out/calls")"
[[ "$(rg -c '^test .* -overlay ' "${fake}/out/calls")" == "3" ]] || fail "module-cache GOROOT: a go test call ran without -overlay: $(<"${fake}/out/calls")"
overlay_key="$(sed -E 's/^\{"Replace":\{"([^"]*)":.*/\1/' "${fake}/out/overlay.json")"
[[ "${overlay_key}" != "${fake}/modcache/"* ]] || fail "module-cache GOROOT: overlay still keys on a file under GOMODCACHE: ${overlay_key}"
[[ "${overlay_key}" == */goroot-*/src/internal/fuzz/fuzz.go ]] || fail "module-cache GOROOT: overlay is not keyed on a copied fuzz.go: ${overlay_key}"
[[ "$(rg -c -x -F -e $'\t\t'"${fixed_line}" "${fake}/out/patched.go")" == "1" ]] ||
	fail "module-cache GOROOT: overlay replacement does not hold the fixed line once"
rg -q '^run-go-fuzz: toolchain .*is under GOMODCACHE .*using a copy at ' "${fake}/out/runner.log" ||
	{ cat "${fake}/out/runner.log" >&2; fail "module-cache GOROOT: no relocation line"; }
rg -q '^run-go-fuzz: toolchain .*fuzz\.go=unfixed overlay=on internal/fuzz BuildID base-id -> overlaid-id \(upstream c51f95634bfc / golang/go#82362\)$' \
	"${fake}/out/runner.log" || { cat "${fake}/out/runner.log" >&2; fail "module-cache GOROOT: no toolchain line naming both BuildIDs"; }
# Every `go test` ran through the copy's bin/go pinned to it: the fake
# records GOROOT/GOTOOLCHAIN per test call, and each must name the copied
# GOROOT with GOTOOLCHAIN=local. A run loop that calls plain `go test`
# records an empty GOROOT here and fails this assertion.
copy_dir="${overlay_key%/src/internal/fuzz/fuzz.go}"
[[ "$(rg -c -x -F -e "test GOROOT=${copy_dir} GOTOOLCHAIN=local" "${fake}/out/calls")" == "3" ]] ||
	fail "module-cache GOROOT: want every go test call on the copied toolchain (GOROOT=${copy_dir} GOTOOLCHAIN=local), got: $(<"${fake}/out/calls")"

# A module-cache GOROOT whose copy cannot run (no bin/go): refuse, nothing fuzzed.
synthetic_goroot "${fake}/modcache/toolchain-nobin" "${unfixed_line}"
run_fake "${fake}/modcache/toolchain-nobin" FAKE_GOMODCACHE="${fake}/modcache"
expect_refusal "module-cache GOROOT without bin/go" 'under GOMODCACHE'

# Neither, duplicated, both, or a near miss: refuse before any target runs.
synthetic_goroot "${fake}/neither" 'if err == nil {'
run_fake "${fake}/neither"
expect_refusal "neither line" 'unfixed line 0 time\(s\) and the fixed line 0'
synthetic_goroot "${fake}/duplicate" "${unfixed_line}" "${unfixed_line}"
run_fake "${fake}/duplicate"
expect_refusal "duplicated unfixed line" 'unfixed line 2 time\(s\)'
synthetic_goroot "${fake}/both" "${unfixed_line}" "${fixed_line}"
run_fake "${fake}/both"
expect_refusal "both lines" 'unfixed line 1 time\(s\) and the fixed line 1'
synthetic_goroot "${fake}/comment" "${unfixed_line} // edited"
run_fake "${fake}/comment"
expect_refusal "unfixed line with a trailing comment" 'unfixed line 0 time\(s\)'

# An overlay the go command ignores leaves the BuildID unchanged: refuse.
run_fake "${fake}/unfixed" FAKE_OVERLAY_BUILDID=base-id
expect_refusal "unchanged BuildID" 'did not change the internal/fuzz BuildID'

# A GOROOT path that cannot sit in the JSON verbatim: refuse.
for bad in 'quo"te' 'back\slash' $'new\nline'; do
	synthetic_goroot "${fake}/${bad}" "${unfixed_line}"
	run_fake "${fake}/${bad}"
	expect_refusal "GOROOT path $(printf '%q' "${bad}")" 'cannot be written into the -overlay JSON'
done

# --- golang/go#82362 overlay: the live toolchain -----------------------------
# Predict the branch from the real fuzz.go with rg (not the runner's awk), then
# check the GREEN and RED runs above took it.
live_fuzz_go="$(cd "${green}" && go env GOROOT)/src/internal/fuzz/fuzz.go"
live_unfixed="$(rg -c -x -F -e $'\t\t'"${unfixed_line}" "${live_fuzz_go}" || true)"
live_fixed="$(rg -c -x -F -e $'\t\t'"${fixed_line}" "${live_fuzz_go}" || true)"
if [[ "${live_unfixed}" == "1" && -z "${live_fixed}" ]]; then
	live_branch="unfixed (overlay)"
	rg -q '^run-go-fuzz: toolchain .*fuzz\.go=unfixed overlay=on internal/fuzz BuildID (\S+) -> (\S+) ' "${work}/green.log" ||
		fail "live toolchain is unfixed but the GREEN run did not overlay it"
	rg -q '^::group::fuzz \./pkg FuzzCrashes \(golang/go#82362 overlay\)$' "${work}/red.log" ||
		fail "live toolchain is unfixed but the RED crasher was not captured through the overlay"
elif [[ "${live_fixed}" == "1" && -z "${live_unfixed}" ]]; then
	live_branch="fixed (no overlay)"
	rg -q '^run-go-fuzz: toolchain .*fuzz\.go=fixed overlay=none ' "${work}/green.log" ||
		fail "live toolchain is fixed but the GREEN run did not say so"
	! rg -q 'golang/go#82362 overlay\)$' "${work}/red.log" || fail "live toolchain is fixed but the RED run used the overlay"
else
	fail "cannot classify the live ${live_fuzz_go} (unfixed=${live_unfixed:-0} fixed=${live_fixed:-0})"
fi
printf 'test-run-go-fuzz: live toolchain %s took the %s branch\n' "$(cd "${green}" && go env GOVERSION)" "${live_branch}"

printf 'test-run-go-fuzz: PASS (discovery, GREEN, RED crasher capture, empty fail-closed, changed-set selection, accepted names, fuzz_time guard, event-scoped concurrency, %s repo targets, go#82362 overlay: live toolchain took the %s branch)\n' \
	"$(printf '%s\n' "${discovered}" | wc -l | tr -d ' ')" "${live_branch}"

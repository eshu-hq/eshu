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
#      either side, and no shared regex with the runner).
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

mkdir -p "${repo}/.github/workflows"
printf 'name: Go Quality\n' >"${repo}/.github/workflows/go-quality.yml"
git -C "${repo}" add .github/workflows/go-quality.yml
commit workflow
out="$(ESHU_FUZZ_ROOT="${repo}" ESHU_FUZZ_CHANGED_FROM=HEAD~1 bash "${runner}" --list)"
[[ "${out}" == *" FuzzHolds" ]] || fail "a go-quality.yml change did not select every target: ${out}"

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
workflow="${repo_root}/.github/workflows/go-quality.yml"
scope="${work}/scope.sh"
awk '
	/^      - name: Choose fuzz scope$/ { step = 1; next }
	step && /^      - name: / { exit }
	step && /^        run: \|$/ { body = 1; next }
	body { sub(/^          /, ""); print }
' "${workflow}" >"${scope}"
[[ -s "${scope}" ]] || fail "could not extract the Choose fuzz scope step from go-quality.yml"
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
rg -qxF '  group: ci-leaf-go-quality-${{ github.event_name }}-${{ github.ref }}' "${workflow}" ||
	fail "go-quality.yml concurrency group does not separate events, so a push cancels the nightly run"

# --- real repository: discovery equals an independent Go AST census --------
# Run scripts/tests/testdata/run-go-fuzz-ast-census.go (stdlib go/parser + go/ast,
# zero external modules) from a throwaway module dir so discovery's awk parser
# is checked against Go's own AST parser on both the fixture and the real tree.
ast_mod="${work}/astmod"
mkdir -p "${ast_mod}"
printf 'module astcensus\n\ngo 1.22\n' >"${ast_mod}/go.mod"
ast_census() {
	(cd "${ast_mod}" && go run "${repo_root}/scripts/tests/testdata/run-go-fuzz-ast-census.go" "$1") | LC_ALL=C sort -u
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

printf 'test-run-go-fuzz: PASS (discovery, GREEN, RED crasher capture, empty fail-closed, changed-set selection, accepted names, fuzz_time guard, event-scoped concurrency, %s repo targets)\n' \
	"$(printf '%s\n' "${discovered}" | wc -l | tr -d ' ')"

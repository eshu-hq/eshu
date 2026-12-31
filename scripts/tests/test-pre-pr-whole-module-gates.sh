#!/usr/bin/env bash
# Regression tests for pre-PR scheduling and the fast local test runner.
set -euo pipefail

# The fixtures run the real driver; keep their runs out of the developer's own
# timing store (scripts/lib/common/gate-timing.sh).
export ESHU_GATE_TIMING=0

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="${repo_root}/scripts/dev/pre-pr.sh"
makefile="${repo_root}/Makefile"
precommit_script="${repo_root}/scripts/dev/precommit-go.sh"
fast_runner="${repo_root}/tests/run_tests.sh"
canonical_parser_test_docs=(
	"${repo_root}/AGENTS.md"
	"${repo_root}/CONTRIBUTING.md"
	"${repo_root}/docs/public/contributing-language-support.md"
	"${repo_root}/docs/public/guides/fixture-ecosystems.md"
	"${repo_root}/docs/internal/testing/quick-verification-matrix.md"
	"${repo_root}/docs/internal/testing/verification-gates.md"
	"${repo_root}/specs/product-claims.v1.yaml"
)

fail() {
	printf 'test-pre-pr-whole-module-gates: %s\n' "$*" >&2
	exit 1
}

require() {
	local label="$1" needle="$2"
	rg --fixed-strings --quiet -- "${needle}" "${script}" || \
		fail "missing ${label}: ${needle}"
}

require_precommit() {
	local label="$1" needle="$2"
	rg --fixed-strings --quiet -- "${needle}" "${precommit_script}" || \
		fail "missing ${label}: ${needle}"
}

require_block() {
	local label="$1" needle="$2"
	rg --multiline --fixed-strings --quiet -- "${needle}" "${script}" || \
		fail "missing ${label}: ${needle}
(this needle is matched whitespace-exact: a reformat -- tabs-to-spaces, a trailing-whitespace cleanup, CRLF line endings -- trips this the same as a real deletion. Before assuming the code is gone, diff ${script} for a reformat first.)"
}

reject() {
	local label="$1" needle="$2"
	if rg --fixed-strings --quiet -- "${needle}" "${script}"; then
		fail "unexpected ${label}: ${needle}"
	fi
}

reject_precommit() {
	local label="$1" needle="$2"
	if rg --fixed-strings --quiet -- "${needle}" "${precommit_script}"; then
		fail "unexpected ${label}: ${needle}"
	fi
}

[[ -f "${script}" ]] || fail "missing ${script}"
bash -n "${script}" || fail "pre-pr.sh has a syntax error"
[[ -f "${precommit_script}" ]] || fail "missing ${precommit_script}"
bash -n "${precommit_script}" || fail "precommit-go.sh has a syntax error"
[[ -f "${fast_runner}" ]] || fail "missing ${fast_runner}"
bash -n "${fast_runner}" || fail "tests/run_tests.sh has a syntax error"

cache_paths="$("${precommit_script}" cache-paths)" ||
	fail "precommit-go.sh cache-paths failed"
tool_cache_dir="$(printf '%s\n' "${cache_paths}" | rg '^tool_cache_dir=' | cut -d= -f2-)"
worktree_cache_dir="$(printf '%s\n' "${cache_paths}" | rg '^worktree_cache_dir=' | cut -d= -f2-)"
golangci_cache_dir="$(printf '%s\n' "${cache_paths}" | rg '^golangci_cache_dir=' | cut -d= -f2-)"
expected_git_common="$(git -C "${repo_root}" rev-parse --git-common-dir)"
case "${expected_git_common}" in
	/*) ;;
	*) expected_git_common="${repo_root}/${expected_git_common}" ;;
esac
expected_git_dir="$(git -C "${repo_root}" rev-parse --git-dir)"
case "${expected_git_dir}" in
	/*) ;;
	*) expected_git_dir="${repo_root}/${expected_git_dir}" ;;
esac
expected_tool_cache="${expected_git_common}/eshu-precommit"
expected_worktree_cache="${expected_git_dir}/eshu-precommit-state"

[[ "${tool_cache_dir}" == "${expected_tool_cache}" ]] ||
	fail "tool cache = ${tool_cache_dir}, want ${expected_tool_cache}"
[[ "${worktree_cache_dir}" == "${expected_worktree_cache}" ]] ||
	fail "worktree cache = ${worktree_cache_dir}, want ${expected_worktree_cache}"
[[ "${golangci_cache_dir}" == "${worktree_cache_dir}/golangci-lint" ]] ||
	fail "golangci cache = ${golangci_cache_dir}, want ${worktree_cache_dir}/golangci-lint"

temp_root="$(mktemp -d)"
# #8673: keep fixture repos out of the host git-ai daemon's Trace2 tracking.
# The daemon keys on its Trace2 socket env; any git process that emits to it
# teaches the daemon the fixture path (fixtures and their gate runs inherit
# this env). GIT_TRACE2_EVENT=0 disables the event stream (same convention as
# test-verify-moved-file-refs.sh); PERF likewise. Teardown retries stay as
# belt-and-braces.
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -rf "${temp_root}"' EXIT
mini_repo="${temp_root}/repo"
linked_worktree="${temp_root}/linked"
git init -q "${mini_repo}"
canonical_mini_repo="$(git -C "${mini_repo}" rev-parse --show-toplevel)"
mkdir -p "${mini_repo}/scripts/dev" "${mini_repo}/scripts/lib/common" "${mini_repo}/.github/workflows"
cp "${precommit_script}" "${mini_repo}/scripts/dev/precommit-go.sh"
cp "${repo_root}/scripts/lib/common/precommit-go-filecap.sh" "${repo_root}/scripts/lib/common/go-toolchain.sh" "${repo_root}/scripts/lib/common/cgo-cflags.sh" "${repo_root}/scripts/lib/common/precommit-go-plugins.sh" "${mini_repo}/scripts/lib/common/"
printf '%s\n' 'run: scripts/ci/go-install-retry.sh github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.13.0' > "${mini_repo}/.github/workflows/test.yml"
printf '%s\n' 'run: scripts/ci/go-install-retry.sh github.com/securego/gosec/v2/cmd/gosec@v2.27.1' > "${mini_repo}/.github/workflows/security-scan.yml"
git -C "${mini_repo}" add scripts .github
git -C "${mini_repo}" -c user.name=cache-test -c user.email=cache-test@example.invalid commit -qm init
git -C "${mini_repo}" worktree add --detach -q "${linked_worktree}" HEAD

main_paths="$(cd "${mini_repo}" && scripts/dev/precommit-go.sh cache-paths)"
linked_paths="$(cd "${linked_worktree}" && scripts/dev/precommit-go.sh cache-paths)"
main_tool_cache="$(printf '%s\n' "${main_paths}" | rg '^tool_cache_dir=' | cut -d= -f2-)"
linked_tool_cache="$(printf '%s\n' "${linked_paths}" | rg '^tool_cache_dir=' | cut -d= -f2-)"
main_worktree_cache="$(printf '%s\n' "${main_paths}" | rg '^worktree_cache_dir=' | cut -d= -f2-)"
linked_worktree_cache="$(printf '%s\n' "${linked_paths}" | rg '^worktree_cache_dir=' | cut -d= -f2-)"

[[ "${main_tool_cache}" == "${linked_tool_cache}" ]] ||
	fail "linked worktrees did not share the tool cache"
[[ "${main_tool_cache}" == "${canonical_mini_repo}/.git/eshu-precommit" ]] ||
	fail "normal-checkout tool cache = ${main_tool_cache}, want ${canonical_mini_repo}/.git/eshu-precommit"
[[ "${main_worktree_cache}" == "${canonical_mini_repo}/.git/eshu-precommit-state" ]] ||
	fail "normal-checkout mutable cache = ${main_worktree_cache}, want ${canonical_mini_repo}/.git/eshu-precommit-state"
[[ "${main_tool_cache}" != "${main_worktree_cache}" ]] ||
	fail "normal checkout unexpectedly mixed tool binaries and mutable state"
[[ "${main_worktree_cache}" != "${linked_worktree_cache}" ]] ||
	fail "linked worktrees unexpectedly shared mutable precommit state"

# Keep the production consumers tied to the isolated paths. Calculating the
# right directories is insufficient if a linter or report still writes to the
# shared tool cache.
# shellcheck disable=SC2016 # The needles must stay literal shell source.
require_precommit "worktree-local stripped config" 'local out="${worktree_cache_dir}/golangci-nocustom.yml"'
# shellcheck disable=SC2016
require_precommit "worktree-local golangci cache" 'GOLANGCI_LINT_CACHE="${cache}" "$@"'
# shellcheck disable=SC2016
require_precommit "plugin-keyed golangci cache (#12384)" 'cache="${golangci_cache_dir}-${plugin_key}"'
# shellcheck disable=SC2016
reject_precommit "ambient golangci cache override" 'GOLANGCI_LINT_CACHE:-'
# shellcheck disable=SC2016
require_precommit "disabled ambient golangci cache program" 'GOLANGCI_LINT_CACHEPROG='
# shellcheck disable=SC2016
parallel_run_count="$(rg --fixed-strings -c -- '--allow-parallel-runners --config "${cfg}"' "${precommit_script}")"
[[ "${parallel_run_count}" == "2" ]] ||
	fail "parallel-runner flag count = ${parallel_run_count}, want 2 lint entrypoints"
# The gosec arms live in scripts/lib/common/precommit-go-gosec.sh (#8335): one run_gosec
# writes every arm's result under the worktree-local cache, never the shared one.
gosec_lib="${repo_root}/scripts/lib/common/precommit-go-gosec.sh"
# shellcheck disable=SC2016
rg --fixed-strings --quiet -- 'out="${worktree_cache_dir}/gosec-${label}.json"' "${gosec_lib}" ||
	fail "missing worktree-local gosec result path in ${gosec_lib}"
# shellcheck disable=SC2016
if rg --fixed-strings --quiet -- 'out="${tool_cache_dir}/gosec' "${precommit_script}" "${gosec_lib}"; then
	fail "mutable gosec result in shared tool cache"
fi

require "registry-owned whole-module prelude" '--pre-pr-whole-module'
reject "raw whole-module fmt" 'step_fmt()'
reject "raw whole-module lint" 'step_lint()'
reject "raw whole-module build" 'step_build()'
reject "raw whole-module vet" 'step_vet()'
reject "raw fmt command" '"${precommit}" fmt-all'
reject "raw lint command" '"${precommit}" lint-all'
reject "raw build command" '( cd "${go_dir}" && go build ./... )'
reject "raw vet command" '( cd "${go_dir}" && go vet ./... )'
reject "duplicate package-doc step" 'step_docs()'
reject "duplicate package-doc invocation" 'run_step "package docs"'
reject "raw package-doc command" '"${repo_root}/scripts/verify/package-docs.sh"'
require "changed verifier self-tests" '--self-tests changed'
require "structured gate report" '--report-file "${pre_pr_gate_report}"'
require "default blocking promotion path" 'exactness_args+=(--blocking-only)'
rg --fixed-strings --quiet -- 'ESHU_PRE_PR_INCLUDE_ADVISORY=1' "${makefile}" ||
	fail "make pre-pr-full must include advisory gates"

reject "shared parallel launcher state" "starts=()"
reject "wait-time duration accounting" 'SECONDS - starts[i]'

# ─── #5721 documentation fast-path wiring ────────────────────────────────────
# The lane decision itself lives in scripts/lib/common/pre-pr-lane.sh and has its own
# executable suites, which drive pre_pr_decide_lane directly. What those suites
# cannot reach is the WIRING in this file: which function supplies the changed
# paths, and which lane value gates the Go lanes. Each is a one-line edit, none
# of them shows up in a green run, and together they decide whether a push was
# verified at all. Pin them here, where the blocking ci-gate-registry gate --
# which triggers on scripts/dev/pre-pr.sh -- already runs.

# The lane decision is the ONLY consumer of untracked paths: the FULL lane's
# `go build ./...` compiles a file nobody ran `git add` on, and the FAST lane
# skips that build. Drop either collector and a forgotten `git add` takes a
# green docs-only run on a tree that does not compile.
# shellcheck disable=SC2016 # The needles must stay literal shell source.
require_block "untracked paths in the lane input" 'lane_input_paths() {
	{
		collect_changed_paths
		git_untracked_names
	} | sort -u
}'
# shellcheck disable=SC2016
require "lane decision delegated to the tested function" \
	'pre_pr_decide_lane "${repo_root}" "${base}" "${PRE_PR_FASTPATH_BASE_STATUS}" lane_input_paths'
# A literal verdict skips every gate on every run, forever, and no test of the
# decision function can see it because the decision function is never called.
reject "hardcoded lane verdict" 'PRE_PR_FASTPATH_LANE=fast'

# A self-check that failed has to fail the RUN, not just print a FAIL line:
# the run's exit status is the only signal `make pre-push` (the fast local
# floor run before every push) and CI have that this run was clean.
# shellcheck disable=SC2016
require_block "a red self-check fails the run" \
	'	results+=("FAIL  docs fast-path classifier self-check (${PRE_PR_LANE_SELFCHECK_SECONDS}s)")
	overall=1'

# All Go-lane checks ask whether the lane is NOT "fast". Asking whether it IS
# "full" instead means any third value would skip the Go lanes while the banner
# said FULL and the run still exited 0. Inverting either one swaps the lanes
# outright -- FULL skipping the gates, FAST running them.
# shellcheck disable=SC2016
require_block "module gates gated on a non-fast lane" \
	'if [[ "${PRE_PR_FASTPATH_LANE}" != "fast" ]]; then
	pre_pr_whole_module_args=(--pre-pr-whole-module)
else'
# shellcheck disable=SC2016
require_block "race lane gated on a non-fast lane" \
	'if [[ "${PRE_PR_FASTPATH_LANE}" != "fast" ]]; then
	run_step "race lane (Go changes)" step_race'
# shellcheck disable=SC2016
lane_gate_count="$(rg --fixed-strings -c -- 'if [[ "${PRE_PR_FASTPATH_LANE}" != "fast" ]]; then' "${script}")"
[[ "${lane_gate_count}" == "2" ]] ||
	fail "lane gate count = ${lane_gate_count}, want 2 (whole-module mode + race lane)"
# shellcheck disable=SC2016
reject "lane gate asking whether the lane IS fast" '"${PRE_PR_FASTPATH_LANE}" == "fast"'
# shellcheck disable=SC2016
reject "lane gate asking whether the lane IS full" '"${PRE_PR_FASTPATH_LANE}" == "full"'

# eshu-hq/eshu#5935 review: `go test (changed packages)` must be reached on
# BOTH lanes, unconditionally -- its own scope (changed-Go-package dirs plus
# fixture_consumer_dirs) is what still runs TestRepositoryDocumentationStandards-
# AreEnforced for a root AGENTS.md/CLAUDE.md-only diff. A future edit that
# re-wraps the `run_step "go test (changed packages)" step_test` line back
# inside the whole-module-gates if/fi block -- restoring the shape just above,
# where it used to sit right after run_whole_module_gates_parallel -- would
# silently reopen that bug: the classifier still says FAST, but step_test (and
# the fixture_consumer_dirs mapping inside it) would only run on FULL again.
# Neither scripts/tests/test-pre-pr-lane.sh nor scripts/lib/test-pre-pr-docs-
# fastpath.sh can catch this: neither execs pre-pr.sh or step_test, both only
# drive the classifier and pre_pr_decide_lane in isolation. This is a purely
# static, line-position check -- it locates the first fast/full `if` (the
# whole-module-gates one), its matching top-level `fi`, and the one `run_step
# "go test (changed packages)" step_test` call, and asserts the call's line is
# outside the `[if, fi]` span. It cannot see whether step_test is *reachable*
# at runtime (that would need to execute pre-pr.sh, which this suite
# deliberately does not do), only whether it is textually gated by this
# specific if/fi -- which is exactly the shape the regression takes.
awk '
	/if \[\[ "\$\{PRE_PR_FASTPATH_LANE\}" != "fast" \]\]; then/ && !if_line { if_line = NR }
	if_line && !fi_line && /^fi$/ { fi_line = NR }
	/run_step "go test \(changed packages\)" step_test/ { test_count++; test_line = NR }
	END {
		if (!if_line) {
			print "could not find the whole-module-gates fast/full if" > "/dev/stderr"
			exit 1
		}
		if (!fi_line) {
			print "could not find that if'"'"'s matching fi" > "/dev/stderr"
			exit 1
		}
		if (test_count != 1) {
			print "found " test_count " `go test (changed packages)` run_step call(s), want exactly 1" > "/dev/stderr"
			exit 1
		}
		if (test_line > if_line && test_line < fi_line) {
			print "go test (changed packages) is gated INSIDE the whole-module-gates if/fi (line " test_line ", block " if_line "-" fi_line "); it must run unconditionally on both lanes" > "/dev/stderr"
			exit 1
		}
	}
' "${script}" || fail "go test (changed packages) is not reached on both lanes"

# ─── fixture_consumer_dirs branch coverage (#5721 follow-up) ────────────────
# fixture_consumer_dirs maps three non-Go fixture changes to the Go package
# whose tests actually load them: the B-12 golden snapshot to
# ./cmd/golden-corpus-gate, a root CLAUDE.md/AGENTS.md edit to
# ./internal/runtime (TestRepositoryDocumentationStandardsAreEnforced), and a
# factschema schema/ edit to ./internal/conformance/extension
# (TestCanonicalSchemaDirMatchesFixturePack).
# Registry and workflow self-tests now run through ci-gate-registry's
# local.test_command (#5944), so they deliberately have no duplicate focused
# package mapping here.
# This used to be two require_block text pins against pre-pr.sh here, plus a
# third mechanism #5939 added directly in this file: an awk extraction of
# fixture_consumer_dirs's source with a stubbed changed_all_files. Both were
# replaced by the single behavioural suite below when fixture_consumer_dirs
# moved into its own sourced file (eshu-hq/eshu#5938 review) -- a text match or
# an awk-extracted stub can only prove the mapping's source is present, not
# that it is reachable: an early `return` (or any wrapper) placed above the
# branches left the old pins green while fixture_consumer_dirs emitted nothing
# for every input, the same failure mode #5935 shipped to close, reopened one
# call deeper. The awk-extraction mechanism has the same blind spot and an
# extra footgun: it re-derives the function body from this file at test time,
# so it silently stops testing anything the moment the function is defined
# elsewhere (as it now is, in scripts/lib/common/pre-pr-fixture-consumers.sh).
#
# fixture_consumer_dirs now lives in its own sourced-only file,
# scripts/lib/common/pre-pr-fixture-consumers.sh, so
# scripts/tests/test-pre-pr-fixture-consumers.sh can call it directly against a
# throwaway repository and assert what it actually emits for all three mappings,
# plus the absence of the retired #5939 registry/workflow workaround. That
# behavioural check is strictly stronger than the text pins and the awk
# extraction it replaces -- it fails on the exact early-return mutation that
# left both green -- so keeping either alongside it would only be a second
# thing to maintain for coverage the behavioural check already provides. The
# one thing worth still pinning here is the WIRING: that pre-pr.sh actually
# sources the file the behavioural check exercises, so a deleted `source` line
# fails loudly here rather than only at the next real `make pre-pr` run.
# shellcheck disable=SC2016 # The needle must stay literal shell source.
require "fixture-consumer mapping sourced from its own file" \
	'source "${repo_root}/scripts/lib/common/pre-pr-fixture-consumers.sh"'
# shellcheck disable=SC2016 # The needle must stay literal shell source.
require "focused test selector sourced from its own file" \
	'source "${repo_root}/scripts/lib/common/pre-pr-test-selection.sh"'
require "focused test step applies the behavioural selector" \
	'done < <({ changed_go_dirs; fixture_consumer_dirs; } | pre_pr_select_test_dirs)'

fixture_consumers_suite="${repo_root}/scripts/tests/test-pre-pr-fixture-consumers.sh"
[[ -f "${fixture_consumers_suite}" ]] || fail "missing ${fixture_consumers_suite}"
bash "${fixture_consumers_suite}" || fail "fixture_consumer_dirs behavioural suite failed -- see its output above"

test_selection_suite="${repo_root}/scripts/tests/test-pre-pr-test-selection.sh"
[[ -f "${test_selection_suite}" ]] || fail "missing ${test_selection_suite}"
bash "${test_selection_suite}" || fail "focused Go test selection behavioural suite failed -- see its output above"

assert_canonical_parser_commands_recursive() {
	local files=("$@") file matches rg_status failure_message
	for file in "${files[@]}"; do
		[[ -f "${file}" ]] || fail "missing canonical parser test guidance: ${file}"
	done
	if matches="$(
		rg --line-number --multiline --pcre2 \
			'(?s)go test(?:(?!\n[[:space:]]*\n).){0,500}?\./internal/parser(?=[[:space:]"`]|$)' \
			"${files[@]}"
	)"; then
		:
	else
		rg_status=$?
		[[ ${rg_status} -eq 1 ]] || fail "canonical parser command audit failed with rg exit ${rg_status}"
	fi
	if [[ -n "${matches}" ]]; then
		printf -v failure_message \
			'canonical parser test commands must select ./internal/parser/...:\n%s' "${matches}"
		fail "${failure_message}"
	fi
}

if (assert_canonical_parser_commands_recursive "${temp_root}/missing-parser-guidance.md") 2>/dev/null; then
	fail "canonical parser command audit accepted a missing input"
fi
# Seeded pair: the audit must reject a planted non-recursive command and accept
# the recursive form. Without it the audit can go vacuous when a canonical block
# moves to a doc that is not on the list, as the verification-details move did.
seeded_nonrecursive="${temp_root}/seeded-nonrecursive-parser.md"
printf 'cd go && go test ./internal/parser ./internal/collector -count=1\n' >"${seeded_nonrecursive}"
if (assert_canonical_parser_commands_recursive "${seeded_nonrecursive}") 2>/dev/null; then
	fail "canonical parser command audit accepted a non-recursive ./internal/parser command"
fi
seeded_recursive="${temp_root}/seeded-recursive-parser.md"
printf 'cd go && go test ./internal/parser/... ./internal/collector -count=1\n' >"${seeded_recursive}"
assert_canonical_parser_commands_recursive "${seeded_recursive}"
assert_canonical_parser_commands_recursive "${canonical_parser_test_docs[@]}"

fake_go_dir="${temp_root}/run-tests-bin"
mkdir -p "${fake_go_dir}"
cat > "${fake_go_dir}/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
: "${RUN_TESTS_GO_ARGS_LOG:?}"
printf '%s\n' "$@" >> "${RUN_TESTS_GO_ARGS_LOG}"
EOF
chmod +x "${fake_go_dir}/go"

assert_fast_runner_parser_tree() {
	local mode="$1" log_file parser_tree_count
	log_file="${temp_root}/run-tests-${mode}.args"
	RUN_TESTS_GO_ARGS_LOG="${log_file}" PATH="${fake_go_dir}:${PATH}" \
		bash "${fast_runner}" "${mode}" >/dev/null ||
		fail "tests/run_tests.sh ${mode} failed with the fake Go command"
	parser_tree_count="$(rg --fixed-strings --line-regexp -c -- './internal/parser/...' "${log_file}" || printf '0\n')"
	[[ "${parser_tree_count}" == "1" ]] ||
		fail "tests/run_tests.sh ${mode} selected ./internal/parser/... ${parser_tree_count} time(s), want 1"
	if rg --fixed-strings --line-regexp --quiet -- './internal/parser' "${log_file}"; then
		fail "tests/run_tests.sh ${mode} still selects only the parent parser package"
	fi
}

assert_fast_runner_parser_tree unit
assert_fast_runner_parser_tree fast

# Execute the unchanged driver, with only external gate work replaced, so
# Bash 3.2 nounset failures and driver reachability cannot hide behind text pins.
assert_driver_lane() {
	local shell_path="$1" lane="$2" gate_status="$3" fixture log status=0 stamp_dir head
	fixture="${temp_root}/driver-${lane}-${gate_status}-${shell_path##*/}"
	rm -rf "${fixture}"
	mkdir -p "${fixture}/scripts/dev" "${fixture}/scripts/lib/common" "${fixture}/go" "${fixture}/bin"
	cp "${script}" "${fixture}/scripts/dev/pre-pr.sh"
	cp "${repo_root}"/scripts/lib/common/pre-pr-*.sh "${fixture}/scripts/lib/common/"
	cp "${repo_root}/scripts/lib/common/cgo-cflags.sh" "${fixture}/scripts/lib/common/"
	cp "${repo_root}/scripts/lib/common/gate-timing.sh" "${fixture}/scripts/lib/common/"
	cp "${repo_root}/scripts/dev/gate-timing.py" "${fixture}/scripts/dev/"
	mkdir -p "${fixture}/scripts/tests"
	cp "${repo_root}"/scripts/tests/test-pre-pr-*.sh "${fixture}/scripts/tests/"
	printf '#!/bin/sh\nexit 0\n' > "${fixture}/bin/go"
	ln -s "${shell_path}" "${fixture}/bin/bash"
	cat > "${fixture}/scripts/dev/run-selected-gates.sh" <<'GATE'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$@" >> "${DRIVER_ARGS_LOG}"
while (( $# )); do
	if [[ "$1" == --report-file ]]; then
		printf '{}\n' > "$2"
		shift
	fi
	shift
done
exit "${DRIVER_GATE_STATUS}"
GATE
	chmod +x "${fixture}/bin/go"
	printf 'baseline\n' | tee "${fixture}/README.md" > "${fixture}/unknown.cfg"
	git -C "${fixture}" init -q
	git -C "${fixture}" -c core.hooksPath=/dev/null add .
	git -C "${fixture}" -c core.hooksPath=/dev/null -c user.name=Test -c user.email=test@example.invalid commit -qm baseline
	head="$(git -C "${fixture}" rev-parse HEAD)"
	git -C "${fixture}" update-ref refs/remotes/origin/main "${head}"
	if [[ "${lane}" == fast ]]; then
		printf 'changed\n' >> "${fixture}/README.md"
	else
		printf 'changed\n' >> "${fixture}/unknown.cfg"
	fi
	log="${fixture}.log"
	: > "${fixture}.args"
	DRIVER_ARGS_LOG="${fixture}.args" DRIVER_GATE_STATUS="${gate_status}" \
		PATH="${fixture}/bin:${PATH}" "${shell_path}" "${fixture}/scripts/dev/pre-pr.sh" > "${log}" 2>&1 || status=$?
	stamp_dir="${fixture}/.git/eshu-prepr-stamp"
	if ! rg -q -- '--self-tests' "${fixture}.args"; then
		cat "${log}" >&2
		fail "${shell_path} ${lane}: driver never reached selected exactness gates"
	fi
	if [[ "${lane}" == fast ]]; then
		if rg -q -- '--pre-pr-whole-module' "${fixture}.args"; then
			fail "${shell_path}: fast lane requested whole-module work"
		fi
	else
		rg -q -- '--pre-pr-whole-module' "${fixture}.args" || fail "${shell_path}: full lane omitted core work"
	fi
	# No per-SHA push stamp is written any more (removed: make pre-push is the
	# fast local floor now, and CI's required-gates-complete aggregate is the
	# non-bypassable authority) -- assert the exit status alone, and that the
	# removed stamp directory is never recreated on either outcome.
	if [[ "${gate_status}" == 0 ]]; then
		[[ "${status}" == 0 ]] || {
			cat "${log}" >&2
			fail "${shell_path} ${lane}: successful driver exited non-zero"
		}
	else
		[[ "${status}" != 0 ]] || fail "${shell_path}: failed gates reported success"
	fi
	[[ ! -e "${stamp_dir}" ]] || fail "${shell_path} ${lane}: pre-pr.sh must never write a push stamp"
	printf 'PASS: actual pre-pr driver %s lane, gate exit %s, shell %s\n' "${lane}" "${gate_status}" "${shell_path}"
}

for driver_shell in /bin/bash "${BASH}"; do
	assert_driver_lane "${driver_shell}" fast 0
	assert_driver_lane "${driver_shell}" fast 23
	assert_driver_lane "${driver_shell}" full 0
	assert_driver_lane "${driver_shell}" full 23
done

# shellcheck source=scripts/tests/test-pre-pr-timing-cases.sh
source "${repo_root}/scripts/tests/test-pre-pr-timing-cases.sh"

# #10309: editing the B-7 Neo4j workflow must trigger the replay-tier selector.
python3 - "${repo_root}" <<'EOF'
from pathlib import Path
import sys
root = Path(sys.argv[1])
sys.path.insert(0, str(root / "scripts/lib"))
from replay_tier_routes import _prepr_selector
sel = _prepr_selector((root / "scripts/dev/pre-pr.sh").read_text())
assert sel.match(".github/workflows/golden-corpus-gate.yml")
assert not sel.match("go/internal/query/foo.go")  # #13261: retired
EOF
rg -q 'go/go\\\.\(mod\|sum\)\$' "${script}" || fail "golden-corpus selector missing go/go.(mod|sum)"
! rg -q 'sdk/go/factschema/' "${script}" || fail "golden-corpus selector still matches retired sdk/go/factschema/"
! rg -q 'answerguardrail|answernarration' "${script}" || fail "golden-corpus selector still matches retired answerguardrail/answernarration"
rg -q 'run_step "800-line Go file cap" step_filecap' "${script}" || fail "pre-pr.sh must label step_filecap as 800-line Go file cap"

printf 'PASS: pre-pr scheduling and fast local parser selection are pinned\n'

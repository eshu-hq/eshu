#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Hermetic self-test for scripts/dev/prepush-go-test.sh using throwaway mktemp repos
# and a fake `go` shim (no network, no real Go compilation required).
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
helper="${ESHU_TEST_VERIFIER:-${repo_root}/scripts/dev/prepush-go-test.sh}"

if [[ ! -f "${helper}" ]]; then
	echo "test-prepush-go-test: missing helper at ${helper}" >&2
	exit 1
fi

tmp_root="$(mktemp -d)"
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -rf "${tmp_root}"' EXIT

git_in() {
	local repo_dir="$1"; shift
	env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_COMMON_DIR git -C "${repo_dir}" "$@"
}

setup_repo() {
	local repo_dir="$1"
	mkdir -p "${repo_dir}/scripts/dev" "${repo_dir}/scripts/lib/common" "${repo_dir}/go/internal/sample" "${repo_dir}/go/nested/pkg"
	cp "${helper}" "${repo_dir}/scripts/dev/prepush-go-test.sh"
	chmod +x "${repo_dir}/scripts/dev/prepush-go-test.sh"
	for lib in cgo-cflags.sh go-toolchain.sh pre-pr-lane.sh pre-pr-fixture-consumers.sh pre-pr-test-selection.sh pre-pr-go-paths.sh; do
		cp "${repo_root}/scripts/lib/common/${lib}" "${repo_dir}/scripts/lib/common/${lib}"
	done
	printf 'module example.invalid/test\n\ngo 1.24.0\n' >"${repo_dir}/go/go.mod"
	printf 'package sample\nfunc Val() int { return 1 }\n' >"${repo_dir}/go/internal/sample/sample.go"
	printf 'module example.invalid/nested\n\ngo 1.24.0\n' >"${repo_dir}/go/nested/go.mod"
	printf 'package pkg\nfunc N() int { return 1 }\n' >"${repo_dir}/go/nested/pkg/pkg.go"
	printf '# readme\n' >"${repo_dir}/README.md"
	git_in "${repo_dir}" init -q -b main
	git_in "${repo_dir}" config user.email "test@example.invalid"
	git_in "${repo_dir}" config user.name "Eshu Test"
	git_in "${repo_dir}" config core.hooksPath /dev/null
	git_in "${repo_dir}" add .
	git_in "${repo_dir}" commit -q -m "initial"
	git_in "${repo_dir}" update-ref refs/remotes/origin/main HEAD
	git_in "${repo_dir}" switch -q -c feature
}

make_fake_go() {
	local bin_dir="$1" log_file="$2" fail_cmd="$3"
	mkdir -p "${bin_dir}"
	cat >"${bin_dir}/go" <<EOF
#!/usr/bin/env bash
set -euo pipefail
if [[ "\${1:-}" == "env" ]]; then
	printf '%s\n' ""
	exit 0
fi
printf '%s|%s\n' "\$(basename "\$PWD")" "\$*" >>"${log_file}"
if [[ -n "${fail_cmd}" && "\${1:-}" == "${fail_cmd}" ]]; then
	printf 'FAIL %s\n' "\$*" >&2
	exit 1
fi
exit 0
EOF
	chmod +x "${bin_dir}/go"
}

run_helper() {
	local repo_dir="$1" bin_dir="$2" out_file="$3"
	shift 3
	local extra_env=() helper_args=() sep=0 a
	for a in "$@"; do
		if [[ "${a}" == "--" ]]; then
			sep=1; continue
		fi
		if [[ ${sep} -eq 0 ]]; then
			extra_env+=("${a}")
		else
			helper_args+=("${a}")
		fi
	done
	(
		cd "${repo_dir}"
		env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_COMMON_DIR -u ESHU_PRE_PUSH_BASE \
			PATH="${bin_dir}:${PATH}" ${extra_env[@]+"${extra_env[@]}"} \
			bash scripts/dev/prepush-go-test.sh ${helper_args[@]+"${helper_args[@]}"}
	) >"${out_file}" 2>&1
}

# 1. Non-Go change skips without invoking go.
r1="${tmp_root}/r1"
setup_repo "${r1}"
make_fake_go "${tmp_root}/bin1" "${tmp_root}/log1" ""
printf 'docs change\n' >>"${r1}/README.md"
git_in "${r1}" add README.md
git_in "${r1}" commit -q -m "docs"
run_helper "${r1}" "${tmp_root}/bin1" "${tmp_root}/out1"
[[ ! -s "${tmp_root}/log1" ]] || { echo "expected zero go calls on docs-only change"; exit 1; }
rg -q --fixed-strings "no changed Go packages" "${tmp_root}/out1"

# 2. Main + nested Go module changes run vet + test from each module root and stamp clean HEAD.
r2="${tmp_root}/r2"
setup_repo "${r2}"
make_fake_go "${tmp_root}/bin2" "${tmp_root}/log2" ""
printf 'package sample\nfunc Val() int { return 2 }\n' >"${r2}/go/internal/sample/sample.go"
printf 'package pkg\nfunc N() int { return 2 }\n' >"${r2}/go/nested/pkg/pkg.go"
git_in "${r2}" add go/internal/sample/sample.go go/nested/pkg/pkg.go
git_in "${r2}" commit -q -m "change main and nested"
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out2"
rg -q --fixed-strings "go|vet ./internal/sample" "${tmp_root}/log2"
rg -q --fixed-strings "go|test -count=1 ./internal/sample" "${tmp_root}/log2"
rg -q --fixed-strings "nested|vet ./pkg" "${tmp_root}/log2"
rg -q --fixed-strings "nested|test -count=1 ./pkg" "${tmp_root}/log2"

# 3. Re-running on unchanged clean HEAD tree hits the stamp and skips duplicate go runs.
: >"${tmp_root}/log2"
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out2b"
[[ ! -s "${tmp_root}/log2" ]] || { echo "expected stamp hit to skip go calls"; exit 1; }
rg -q --fixed-strings "already passed changed-package tests" "${tmp_root}/out2b"

# 4. Dirty working tree bypasses stamp and refuses to write stamp (with clear message).
printf '// dirty\n' >>"${r2}/go/internal/sample/sample.go"
: >"${tmp_root}/log2"
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out2_dirty"
rg -q --fixed-strings "go|test -count=1 ./internal/sample" "${tmp_root}/log2"
rg -q --fixed-strings "result not stamped" "${tmp_root}/out2_dirty"
# --stamp-only also refuses to stamp on dirty tree
rm -f "${r2}/.git/eshu-precommit-state/go-test-stamp"
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out2_so_dirty" -- --stamp-only
[[ ! -f "${r2}/.git/eshu-precommit-state/go-test-stamp" ]]
git_in "${r2}" checkout -- go/internal/sample/sample.go

# 5. --stamp-only writes stamp on clean tree; moving base ref invalidates it.
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out2_so_clean" -- --stamp-only
[[ -f "${r2}/.git/eshu-precommit-state/go-test-stamp" ]]
git_in "${r2}" checkout -q main
printf 'upstream\n' >>"${r2}/README.md"
git_in "${r2}" add README.md && git_in "${r2}" commit -q -m "upstream move"
git_in "${r2}" update-ref refs/remotes/origin/main HEAD
git_in "${r2}" checkout -q feature
: >"${tmp_root}/log2"
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out2_basemove"
rg -q --fixed-strings "go|test -count=1 ./internal/sample" "${tmp_root}/log2"

# 6. --with-fmt fails closed when precommit-go.sh is missing, and invokes it when present.
rm -f "${r2}/.git/eshu-precommit-state/go-test-stamp" "${r2}/scripts/dev/precommit-go.sh"
if run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out2_fmt_missing" -- --with-fmt; then
	echo "expected --with-fmt to fail closed when precommit-go.sh is missing" >&2; exit 1
fi
rg -q --fixed-strings "requires executable" "${tmp_root}/out2_fmt_missing"
[[ ! -f "${r2}/.git/eshu-precommit-state/go-test-stamp" ]]
fmt_log="${tmp_root}/fmt.log"
cat >"${r2}/scripts/dev/precommit-go.sh" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >>"${fmt_log}"
EOF
chmod +x "${r2}/scripts/dev/precommit-go.sh"
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out2_fmt" -- --with-fmt
rg -q --fixed-strings "fmt go/internal/sample/sample.go go/nested/pkg/pkg.go" "${fmt_log}"
rm -f "${r2}/scripts/dev/precommit-go.sh"
[[ -z "$(git_in "${r2}" status --porcelain)" ]] || { echo "expected clean tree after case 6"; exit 1; }

# 7. go vet failure on a clean tree exits 1, never runs go test, and writes no stamp.
rm -f "${r2}/.git/eshu-precommit-state/go-test-stamp"
make_fake_go "${tmp_root}/bin_vetfail" "${tmp_root}/log_vetfail" "vet"
if run_helper "${r2}" "${tmp_root}/bin_vetfail" "${tmp_root}/out_vetfail"; then
	echo "expected go vet failure to exit non-zero" >&2; exit 1
fi
rg -q --fixed-strings "go|vet ./internal/sample" "${tmp_root}/log_vetfail"
! rg -q --fixed-strings "test -count=1" "${tmp_root}/log_vetfail"
[[ ! -f "${r2}/.git/eshu-precommit-state/go-test-stamp" ]]

# 8. Committed post-pass edit invalidates an active clean HEAD stamp and fails closed on test failure.
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out_stamp8" -- --stamp-only
: >"${tmp_root}/log2"
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out_hit8"
[[ ! -s "${tmp_root}/log2" ]] || { echo "expected stamp hit before post-pass edit"; exit 1; }
rg -q --fixed-strings "already passed changed-package tests" "${tmp_root}/out_hit8"
make_fake_go "${tmp_root}/bin_testfail" "${tmp_root}/log_testfail" "test"
printf 'package sample\nfunc Val() int { return 3 }\n' >"${r2}/go/internal/sample/sample.go"
git_in "${r2}" add go/internal/sample/sample.go
git_in "${r2}" commit -q -m "post-pass edit"
if run_helper "${r2}" "${tmp_root}/bin_testfail" "${tmp_root}/out_testfail"; then
	echo "expected failing go test after post-pass edit to exit non-zero" >&2; exit 1
fi
rg -q --fixed-strings "go|test -count=1 ./internal/sample" "${tmp_root}/log_testfail"
[[ "$(cat "${r2}/.git/eshu-precommit-state/go-test-stamp")" != "$(git_in "${r2}" rev-parse 'HEAD^{tree}') $(git_in "${r2}" rev-parse 'origin/main^{commit}')" ]]

# 9. Unresolvable base exits 2; unrelated orphan base (no merge-base) fails closed (exit 1).
rc=0
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out_badbase" ESHU_PRE_PUSH_BASE=refs/heads/does-not-exist || rc=$?
[[ "${rc}" -eq 2 ]] || { echo "expected exit 2 on unresolvable base, got ${rc}" >&2; exit 1; }
rg -q --fixed-strings "does not resolve to a commit" "${tmp_root}/out_badbase"
git_in "${r2}" checkout -q --orphan orphan_base
git_in "${r2}" rm -rf -q . && printf 'x\n' >"${r2}/x" && git_in "${r2}" add x && git_in "${r2}" commit -q -m "orphan"
git_in "${r2}" checkout -q feature
rc=0
run_helper "${r2}" "${tmp_root}/bin2" "${tmp_root}/out_orphan" ESHU_PRE_PUSH_BASE=orphan_base || rc=$?
[[ "${rc}" -eq 1 ]] || { echo "expected exit 1 on broken diff state, got ${rc}" >&2; exit 1; }
rg -q --fixed-strings "failing closed" "${tmp_root}/out_orphan"

# 10. Explicit logged bypass works when ESHU_SKIP_PREPUSH_GO_TEST=1 is set.
run_helper "${r2}" "${tmp_root}/bin_testfail" "${tmp_root}/out_skip" ESHU_SKIP_PREPUSH_GO_TEST=1
rg -q --fixed-strings "bypassed via ESHU_SKIP_PREPUSH_GO_TEST=1" "${tmp_root}/out_skip"

# 11. Deleting all .go files in a parent package dir while a subpackage remains
# does not select the now-empty parent dir for go vet/test.
r3="${tmp_root}/r3"
setup_repo "${r3}"
mkdir -p "${r3}/go/internal/parent/child"
printf 'package parent\nfunc Old() int { return 1 }\n' >"${r3}/go/internal/parent/parent.go"
printf 'package child\nfunc Keep() int { return 2 }\n' >"${r3}/go/internal/parent/child/child.go"
git_in "${r3}" checkout -q main
git_in "${r3}" add go/internal/parent
git_in "${r3}" commit -q -m "add parent and child"
git_in "${r3}" update-ref refs/remotes/origin/main HEAD
git_in "${r3}" checkout -q -B feature
git_in "${r3}" rm -q go/internal/parent/parent.go
printf 'package child\nfunc Keep() int { return 3 }\n' >"${r3}/go/internal/parent/child/child.go"
git_in "${r3}" add go/internal/parent/child/child.go
git_in "${r3}" commit -q -m "delete parent package keep child"
make_fake_go "${tmp_root}/bin3" "${tmp_root}/log3" ""
run_helper "${r3}" "${tmp_root}/bin3" "${tmp_root}/out3"
rg -q --fixed-strings "go|vet ./internal/parent/child" "${tmp_root}/log3"
! rg -q --fixed-strings "./internal/parent " "${tmp_root}/log3"
! rg -q -e '\./internal/parent$' "${tmp_root}/log3"

echo "PASS test-prepush-go-test: 11 checks green"

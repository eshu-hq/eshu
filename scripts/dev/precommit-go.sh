#!/usr/bin/env bash
# Local pre-commit helper for Eshu Go checks. Mirrors the CI gates that have
# repeatedly blocked PRs (golangci-lint, gofumpt, gosec G304, file-cap, and the
# capability surface-inventory drift) so they are caught at commit time instead
# of on GitHub.
#
# Usage: scripts/dev/precommit-go.sh <fmt|lint|lint-all|fmt-all|filecap|filecap-all|dirgate|dirgate-all|gosec|gosec-all|gosec-changed|govulncheck|surface|telemetry|cache-paths|golangci-bin> [files...]
#   lint-all / fmt-all run over the whole module (./...); the pre-pr gate
#   (scripts/dev/pre-pr.sh) uses them to mirror CI before the first push.
#
# Design notes:
#   - Tools are installed with the LOCAL `go` toolchain (which go.mod pins to
#     >= 1.26.4) via `go install`, at the versions CI uses. Do NOT rely on a
#     brew/system golangci-lint: a Go plugin must be built with the exact Go
#     build of the host binary, and a mismatched toolchain fails plugin.Open.
#   - golangci-lint lint arms run the FULL config (custom filelength + eshu
#     plugins included) against plugin .so files built and cached by
#     scripts/lib/precommit-go-plugins.sh (#12384), so local and CI run the
#     same analyzers. Only the fmt arms still use the plugin-stripped config:
#     formatting output does not depend on analyzers. The 500-line cap also
#     stays enforced separately by `filecap` for staged files outside go/.
#   - Versioned tool binaries are shared across worktrees. Generated configs,
#     analyzer caches, and SARIF results are isolated to the current worktree.
set -euo pipefail

script_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
repo_root="$(git rev-parse --show-toplevel 2>/dev/null || printf '%s\n' "${script_root}")"
go_dir="${repo_root}/go"
# #9098: pin GOTOOLCHAIN to go/go.mod and clear GOROOT before any lint, gosec or
# tool install; see scripts/lib/go-toolchain.sh.
# shellcheck source=../lib/go-toolchain.sh
source "${script_root}/scripts/lib/go-toolchain.sh"
eshu_export_go_toolchain "${repo_root}"
# #9066: cgo needs -std=gnu17 on GCC 15 + glibc 2.43; see scripts/lib/cgo-cflags.sh.
# Exported once here so every arm (lint, lint-all, fmt, gosec, surface) hands
# the same dialect to the C compiler; CI sets the identical value globally in
# test.yml. Kept next to the toolchain pin, which the flag derivation follows.
# shellcheck source=../lib/cgo-cflags.sh
source "${script_root}/scripts/lib/cgo-cflags.sh"
eshu_export_cgo_cflags
# Share immutable tool binaries through the git common dir, but keep mutable
# config and analyzer results under the current worktree's git dir. Sharing the
# latter lets one worktree reuse findings or overwrite config for another.
git_common="$(git -C "${repo_root}" rev-parse --git-common-dir 2>/dev/null || echo "${repo_root}/.git")"
case "${git_common}" in /*) ;; *) git_common="${repo_root}/${git_common}" ;; esac
git_dir="$(git -C "${repo_root}" rev-parse --git-dir 2>/dev/null || echo "${repo_root}/.git")"
case "${git_dir}" in /*) ;; *) git_dir="${repo_root}/${git_dir}" ;; esac
tool_cache_dir="${git_common}/eshu-precommit"
worktree_cache_dir="${git_dir}/eshu-precommit-state"
golangci_cache_dir="${worktree_cache_dir}/golangci-lint"
mkdir -p "${tool_cache_dir}" "${worktree_cache_dir}" "${golangci_cache_dir}"

# Tool versions — keep in lockstep with the CI install steps.
golangci_version="$(rg -o 'golangci-lint@v[0-9.]+' "${repo_root}/.github/workflows/test.yml" 2>/dev/null | head -1 | sed 's/.*@//')"
# The gosec pin was a pseudo-version (<tag>-0.<date>-<sha>, #11241), now the
# plain tag v2.31.0 (#11243); the extractor reads the whole token either way.
gosec_version="$(rg -o 'gosec@v[0-9][0-9A-Za-z._+-]*' "${repo_root}/.github/workflows/security-scan.yml" 2>/dev/null | head -1 | sed 's/.*@//')"
golangci_version="${golangci_version:-v2.13.0}"
gosec_version="${gosec_version:-v2.31.0}"

note() { printf 'precommit-go: %s\n' "$*" >&2; }
die() { printf 'precommit-go: %s\n' "$*" >&2; exit 1; }

# go_dirs prints the unique package dirs (as ./path) for the staged Go files
# passed as args, so package-level tools run only on what changed. go/ files
# map to go/-relative dirs served from go/; tools/codemod and
# tools/go-mutate files map to repo-relative dirs served from those modules'
# own roots (separate Go modules the parent go/ tooling cannot resolve).
# Other tools/ modules stay out: tools/golangci-lint-filelength is covered
# by the go-file-cap parity test, not linted.
go_dirs() {
	local f rel d dirs=()
	for f in "$@"; do
		case "${f}" in
			go/*.go|go/**/*.go)
				rel="${f#go/}"
				dirs+=("./$(dirname "${rel}")")
				;;
			tools/codemod/*.go|tools/codemod/**/*.go)
				rel="${f#tools/codemod/}"
				d="$(dirname "${rel}")"
				if [[ "${d}" == "." ]]; then
					dirs+=("./tools/codemod")
				else
					dirs+=("./tools/codemod/${d}")
				fi
				;;
			tools/go-mutate/*.go|tools/go-mutate/**/*.go)
				rel="${f#tools/go-mutate/}"
				d="$(dirname "${rel}")"
				if [[ "${d}" == "." ]]; then
					dirs+=("./tools/go-mutate")
				else
					dirs+=("./tools/go-mutate/${d}")
				fi
				;;
			*) continue ;;
		esac
	done
	printf '%s\n' "${dirs[@]:-}" | awk 'NF' | sort -u
}

# collect_dirs fills the global `dirs` array from go_dirs. Avoids `mapfile`
# (bash >= 4 only) so the hook runs on the macOS system bash 3.2.
collect_dirs() {
	dirs=()
	local d
	while IFS= read -r d; do
		[[ -n "${d}" ]] && dirs+=("${d}")
	done < <(go_dirs "$@")
}

# nested_module_roots prints the repo-relative roots of nested Go modules under
# go/ (every directory holding a go.mod except go/ itself), plus the managed
# out-of-go modules tools/codemod and tools/go-mutate. Modules at or under a
# testdata/ component are intentionally-uncompilable fixtures and keep
# today's main-module behavior (the parent tool cannot resolve nested
# packages anyway, so routing fixtures into their own module would newly
# lint them).
# tools/golangci-lint-filelength is deliberately absent: that plugin module is
# covered by the go-file-cap skip-parity test, not linted (established
# pattern); routing it here would newly lint and gosec-scan it.
nested_module_roots() {
	local mod d
	while IFS= read -r mod; do
		d="${mod%/go.mod}"
		d="${d#./}"
		case "${d}" in
			""|".") continue ;;
			testdata|testdata/*|*/testdata|*/testdata/*) continue ;;
		esac
		printf 'go/%s\n' "${d}"
	done < <(cd "${go_dir}" && find . -path '*/testdata/*' -prune -o -name go.mod -print | sort)
	if [[ -f "${repo_root}/tools/codemod/go.mod" ]]; then
		printf 'tools/codemod\n'
	fi
	if [[ -f "${repo_root}/tools/go-mutate/go.mod" ]]; then
		printf 'tools/go-mutate\n'
	fi
}

# ensure_nested_roots fills the global nested_roots array once per process. It
# is also the shared source for the gosec arms in
# scripts/lib/precommit-go-gosec.sh (see that file's caller-provides list).
ensure_nested_roots() {
	if [[ -n "${nested_roots_init:-}" ]]; then
		return 0
	fi
	nested_roots=()
	local r
	while IFS= read -r r; do
		[[ -n "${r}" ]] && nested_roots+=("${r}")
	done < <(nested_module_roots)
	nested_roots_init=1
}

# run_lint_packages runs one golangci-lint `run` over main_dirs from go/ and
# each nested_runs entry from its own root. Both lint entrypoints share it, so
# the runner flags stay in one place (count pinned by
# scripts/test-pre-pr-whole-module-gates.sh). Non-zero when any run fails.
run_lint_packages() {
	local spec status=0
	if [[ ${#main_dirs[@]} -gt 0 ]]; then
		( cd "${go_dir}" && run_golangci "${bin}" run --allow-parallel-runners --config "${cfg}" "${main_dirs[@]}" ) || status=1
	fi
	for spec in ${nested_runs[@]+"${nested_runs[@]}"}; do
		( cd "${repo_root}/${spec%%|*}" && run_golangci "${bin}" run --allow-parallel-runners --config "${cfg}" "${spec#*|}" ) || status=1
	done
	return "${status}"
}

# partition_dirs splits collect_dirs' `dirs` into main_dirs (served from go/ as
# before) and nested_runs ("<modroot>|<subpkg>" per nested-module package;
# subpkg "." when the changed package IS the module root). The parent tool
# cannot resolve nested packages — golangci typechecks them as missing yet
# exits 0, and `go list` resolves them to zero files — so each nested entry
# runs as ( cd <modroot> && <tool> <subpkg> ). Longest-prefix match wins;
# entries dedupe so two files in one package lint it once.
partition_dirs() {
	ensure_nested_roots
	main_dirs=()
	nested_runs=()
	local d gorel r rest root sub entry e seen
	for d in ${dirs[@]+"${dirs[@]}"}; do
		gorel="${d#./}"
		root=""
		for r in ${nested_roots[@]+"${nested_roots[@]}"}; do
			rest="${r#go/}"
			if [[ "${gorel}" == "${rest}" || "${gorel}" == "${rest}/"* ]]; then
				if [[ "${#r}" -gt "${#root}" ]]; then
					root="${r}"
				fi
			fi
		done
		if [[ -z "${root}" ]]; then
			main_dirs+=("${d}")
			continue
		fi
		sub="${gorel#"${root#go/}"}"
		sub="${sub#/}"
		if [[ -z "${sub}" ]]; then
			sub="."
		else
			sub="./${sub}"
		fi
		entry="${root}|${sub}"
		seen=0
		for e in ${nested_runs[@]+"${nested_runs[@]}"}; do
			if [[ "${e}" == "${entry}" ]]; then
				seen=1
				break
			fi
		done
		if [[ "${seen}" -eq 0 ]]; then
			nested_runs+=("${entry}")
		fi
	done
}

# go_install_tool installs one pinned tool binary into the shared tool cache.
#
# The `env -u GOROOT` is load-bearing, not defensive noise. When go.mod's `go`
# directive is newer than the host `go` binary (go.mod pins 1.26.6 since #6112;
# a developer host may still be on 1.26.5), GOTOOLCHAIN=auto re-execs the
# downloaded newer toolchain, and that switched process exports GOROOT to every
# child it spawns — including the ci-gates runner, which shells each gate
# command out through /bin/sh with the environment it inherited.
#
# These installs deliberately run from the CALLER's working directory, which for
# every gate path is the repo root. There is no go.mod there, so the host `go`
# never sees the 1.26.6 directive and never switches toolchains: it builds with
# the 1.26.5 driver against the inherited 1.26.6 GOROOT, and every package fails
# with `compile: version "go1.26.6" does not match go tool version "go1.26.5"`.
# The gate then dies on the INSTALL, before the scanner ever runs.
#
# Clearing GOROOT restores the self-consistent host toolchain the design note
# above already intends. The `go` calls that run inside go/
# (capability-inventory) need no such treatment: they see the directive,
# switch to 1.26.6, and their driver and GOROOT agree.
#
# scripts/test-precommit-go-toolchain-isolation.sh is the regression guard;
# removing `env -u GOROOT` from any call site turns it red.
go_install_tool() {
	GOBIN="${tool_cache_dir}" GOFLAGS=-mod=mod env -u GOROOT go install "$@"
}

# The 500-line file cap (filecap_skip, filecap_count_lines, filecap_nolint_directive,
# filecap_check_file) lives in a sourced helper; its design notes are there.
# shellcheck source=../lib/precommit-go-filecap.sh
source "${script_root}/scripts/lib/precommit-go-filecap.sh"

# Custom plugin build+cache (custom_config, ensure_plugins); its design
# notes are in the helper. Sourced after ensure_golangci's inputs exist.
# shellcheck source=../lib/precommit-go-plugins.sh
source "${script_root}/scripts/lib/precommit-go-plugins.sh"

ensure_golangci() {
	local bin="${tool_cache_dir}/golangci-lint-${golangci_version}"
	if [[ ! -x "${bin}" ]]; then
		note "installing golangci-lint ${golangci_version} (one-time, local toolchain)"
		go_install_tool \
			"github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${golangci_version}" \
			|| die "failed to install golangci-lint ${golangci_version}"
		mv "${tool_cache_dir}/golangci-lint" "${bin}"
	fi
	printf '%s' "${bin}"
}

ensure_gosec() {
	local bin="${tool_cache_dir}/gosec-${gosec_version}"
	if [[ ! -x "${bin}" ]]; then
		note "installing gosec ${gosec_version} (one-time, local toolchain)"
		go_install_tool \
			"github.com/securego/gosec/v2/cmd/gosec@${gosec_version}" \
			|| die "failed to install gosec ${gosec_version}"
		mv "${tool_cache_dir}/gosec" "${bin}"
	fi
	printf '%s' "${bin}"
}

ensure_govulncheck() {
	local bin="${tool_cache_dir}/govulncheck"
	# CI installs @latest on every run. Always reinstall @latest here too rather
	# than freezing the first-resolved binary in the cache — go's module/build
	# cache makes a no-change reinstall fast, and this keeps the local advisory
	# database tooling in lockstep with CI instead of silently drifting stale.
	note "installing govulncheck@latest (local toolchain)"
	go_install_tool \
		"golang.org/x/vuln/cmd/govulncheck@latest" \
		|| die "failed to install govulncheck"
	printf '%s' "${bin}"
}

# stripped_config writes a golangci config copy without the custom plugins
# and prints its path. Only the fmt arms use it (formatting does not depend
# on analyzers); lint arms use custom_config with the cached plugins.
stripped_config() {
	local out="${worktree_cache_dir}/golangci-nocustom.yml"
	awk '
		$0 ~ /^[[:space:]]*- (filelength|eshuclock|eshunolint|eshuexhaustive)[[:space:]]*$/ { next }
		/^    custom:/ { skip = 1; next }
		skip == 1 { if ($0 ~ /^    [A-Za-z]/) { skip = 0 } else { next } }
		{ print }
	' "${go_dir}/.golangci.yml" > "${out}"
	printf '%s' "${out}"
}

run_golangci() {
	# Key the analyzer cache by plugin build: golangci-lint's cache does
	# not observe .so contents, so a rebuilt plugin under the old cache
	# dir would replay stale diagnostics (#12384).
	local cache="${golangci_cache_dir}"
	[[ -n "${plugin_key:-}" ]] && cache="${golangci_cache_dir}-${plugin_key}"
	GOLANGCI_LINT_CACHEPROG= GOLANGCI_LINT_CACHE="${cache}" "$@"
}

cmd="${1:-}"
shift || true

case "${cmd}" in
	cache-paths)
		printf 'tool_cache_dir=%s\n' "${tool_cache_dir}"
		printf 'worktree_cache_dir=%s\n' "${worktree_cache_dir}"
		printf 'golangci_cache_dir=%s\n' "${golangci_cache_dir}"
		;;
	golangci-bin) resolve_golangci_bin ;;
	fmt)
		collect_dirs "$@"
		[[ ${#dirs[@]} -gt 0 ]] || exit 0
		bin="$(ensure_golangci)"
		cfg="$(stripped_config)"
		partition_dirs
		if [[ ${#main_dirs[@]} -gt 0 ]]; then
			( cd "${go_dir}" && run_golangci "${bin}" fmt --diff --config "${cfg}" "${main_dirs[@]}" ) \
				|| die "gofumpt formatting differences — run: cd go && golangci-lint fmt"
		fi
		for spec in ${nested_runs[@]+"${nested_runs[@]}"}; do
			( cd "${repo_root}/${spec%%|*}" && run_golangci "${bin}" fmt --diff --config "${cfg}" "${spec#*|}" ) \
				|| die "gofumpt formatting differences — run: cd ${spec%%|*} && golangci-lint fmt"
		done
		;;
	lint)
		# Report how many packages were linted before doing it. `lint` with no
		# arguments, or with arguments that map to no Go package, exits 0
		# having run golangci-lint zero times -- which reads identically to a
		# clean lint of the whole tree. Printing the count is what separates
		# them, since this command's exit code alone cannot.
		collect_dirs "$@"
		printf 'lint: %d package(s) from %d path(s)\n' "${#dirs[@]}" "$#"
		[[ ${#dirs[@]} -gt 0 ]] || exit 0
		bin="$(ensure_golangci)"
		ensure_plugins "${bin}"
		cfg="$(custom_config)"
		partition_dirs
		run_lint_packages
		;;
	filecap)
		# 500-line cap (the filelength plugin's job), changed-files variant: the
		# pre-commit hook (.pre-commit-config.yaml go-file-cap) and
		# scripts/dev/pre-pr.sh's step_filecap both pass a file list here. Same
		# verdict as filecap-all on any given file — both go through
		# filecap_check_file above — but NOT the same set of files: this arm
		# sees every .go path the hook stages, including paths outside go/ that
		# filecap-all and the CI plugin never look at. The header block above
		# has the direction and the margin. Self-tested by
		# scripts/test-precommit-go-filecap.sh.
		status=0
		for f in "$@"; do
			filecap_check_file "${f}" || status=1
		done
		exit "${status}"
		;;
	dirgate)
		# Directory-size and naming gate (issue #6054), pre-commit variant:
		# judges the directories of the staged files against the merge base.
		# The commit message does not exist yet, so a growth trailer is only a
		# note here; pre-push and CI enforce it. See go/tools/internal/devcmd/dirgate/README.md.
		bash "${repo_root}/scripts/verify-dirgate.sh" --pre-commit "$@"
		exit "$?"
		;;
	dirgate-all)
		# Whole-tree gate. The ci-gates runner invokes this no-arg variant (see
		# the go-dir-gate row in specs/ci-gates.d/gates-01.yaml). It compares
		# origin/main merged with HEAD against origin/main, and under GitHub
		# Actions the merge ref against its first parent.
		bash "${repo_root}/scripts/verify-dirgate.sh" --all
		exit "$?"
		;;
	gosec)
		# shellcheck source=../lib/precommit-go-gosec.sh
		source "${script_root}/scripts/lib/precommit-go-gosec.sh"
		gosec_arm_files "$@"
		;;
	gosec-changed)
		# shellcheck source=../lib/precommit-go-gosec.sh
		source "${script_root}/scripts/lib/precommit-go-gosec.sh"
		gosec_arm_changed
		;;
	surface)
		# verify/report/generate need the satellite's served OpenAPI document
		# plus an admin bearer (Refs eshu-hq/eshu#9669, row 7), which a
		# commit-time hook does not have. The harness points both at the
		# offline double — the in-tree assembly behind the RequireAuth-shaped
		# gate — and passes a live ESHU_API_BASE_URL through untouched, so
		# the fetch path is identical either way. Regeneration still needs
		# the same inputs (see the failure hint).
		( cd "${go_dir}/tools" && bash "${script_root}/scripts/lib/capability-stub-satellite.sh" \
			go run ./cmd/capability-inventory -mode verify >/dev/null ) \
			|| die "capability surface inventory is stale — run: cd go/tools && ../../scripts/lib/capability-stub-satellite.sh go run ./cmd/capability-inventory -mode generate"
		;;
	telemetry)
		# The telemetry-coverage gate (static-contract-gates.yml): a new metric
		# or pipeline stage must be reflected in the X1 coverage doc. Pin to
		# origin/main so the whole branch diffs.
		git -C "${repo_root}" fetch --no-tags origin main >/dev/null 2>&1 || true
		base="origin/main"
		git -C "${repo_root}" rev-parse --verify "${base}" >/dev/null 2>&1 || base="HEAD~1"
		( cd "${go_dir}/tools" && ESHU_TELEMETRY_COVERAGE_BASE="${base}" go run ./internal/devcmd/ci-gates telemetry-coverage --repo-root "${repo_root}" )
		;;
	lint-all)
		# Whole-module golangci-lint (./...), not just changed packages (catches
		# cross-package consequences a changed-package run misses). Each nested
		# module root gets its own ./... pass from inside that root: the parent
		# ./... cannot see nested modules.
		bin="$(ensure_golangci)"
		ensure_plugins "${bin}"
		cfg="$(custom_config)"
		main_dirs=("./...")
		nested_runs=()
		ensure_nested_roots
		for nroot in ${nested_roots[@]+"${nested_roots[@]}"}; do
			nested_runs+=("${nroot}|./...")
		done
		run_lint_packages
		;;
	fmt-all)
		bin="$(ensure_golangci)"
		cfg="$(stripped_config)"
		fmt_all_status=0
		( cd "${go_dir}" && run_golangci "${bin}" fmt --diff --config "${cfg}" ./... ) || fmt_all_status=1
		ensure_nested_roots
		for nroot in ${nested_roots[@]+"${nested_roots[@]}"}; do
			( cd "${repo_root}/${nroot}" && run_golangci "${bin}" fmt --diff --config "${cfg}" ./... ) || fmt_all_status=1
		done
		if [[ "${fmt_all_status}" -ne 0 ]]; then
			die "gofumpt formatting differences — run: cd go && golangci-lint fmt (nested modules: cd <modroot> && golangci-lint fmt)"
		fi
		;;
	filecap-skip)
		# Answers one question and nothing else: does the bash side skip this
		# path? Exit 0 means skipped, 1 means it would be checked against the
		# cap. It exists so the authoritative Go plugin's own test can call the
		# bash implementation and compare, in
		# tools/golangci-lint-filelength/skip_parity_test.go. Without it the
		# two sides could only be compared by reading them, which is what let
		# them drift in the first place (#6104).
		[[ $# -eq 1 ]] || die "filecap-skip needs exactly one path"
		filecap_skip "$1"
		exit "$?"
		;;
	filecap-all)
		# Whole-tree 500-line cap over every tracked Go file. This no-arg variant
		# is what the ci-gates runner invokes (it passes no file list). Shares
		# filecap_check_file with the `filecap` arm above, which is what mirrors
		# the authoritative CI plugin's skip()
		# (tools/golangci-lint-filelength/filelength.go).
		status=0
		while IFS= read -r f; do
			filecap_check_file "${f}" || status=1
		done < <(git -C "${repo_root}" ls-files 'go/*.go')
		exit "${status}"
		;;
	gosec-all)
		# Whole-module gosec (./...), the same scope as security-scan.yml's
		# authoritative scan. Kept as a manual command; the registry row runs gosec-changed.
		# Each nested module root gets its own ./... pass from inside that root.
		# shellcheck source=../lib/precommit-go-gosec.sh
		source "${script_root}/scripts/lib/precommit-go-gosec.sh"
		ensure_nested_roots
		run_gosec_all gosec-all
		;;
	govulncheck)
		# Whole-module govulncheck against the Go vulnerability database,
		# mirroring security-scan.yml. `-scan package` (not the default symbol
		# mode) avoids the x/tools SSA panic on Go 1.26 generics. Needs network
		# to fetch the vuln database.
		bin="$(ensure_govulncheck)"
		( cd "${go_dir}" && "${bin}" -scan package ./... ) \
			|| die "govulncheck: vulnerabilities found (see output above)"
		# Nested modules under go/ (go/tools) are invisible to the scan
		# above; scan each from its own root, mirroring security-scan.yml.
		ensure_nested_roots
		for root in ${nested_roots[@]+"${nested_roots[@]}"}; do
			case "${root}" in
				go/*)
					( cd "${repo_root}/${root}" && "${bin}" -scan package ./... ) \
						|| die "govulncheck: vulnerabilities found in ${root} (see output above)"
					;;
			esac
		done
		# A go.mod replace hides its module from the scan above (govulncheck
		# looks advisories up by the replacement path); mirror the CI re-check
		# (#10212). It finds govulncheck on PATH.
		PATH="$(dirname "${bin}"):${PATH}" bash "${script_root}/scripts/ci/govulncheck-replace-recheck.sh" "${go_dir}" \
			|| die "govulncheck: replaced-module re-check failed (see output above)"
		for root in ${nested_roots[@]+"${nested_roots[@]}"}; do
			case "${root}" in
				go/*)
					PATH="$(dirname "${bin}"):${PATH}" bash "${script_root}/scripts/ci/govulncheck-replace-recheck.sh" "${repo_root}/${root}" \
						|| die "govulncheck: replaced-module re-check failed for ${root} (see output above)"
					;;
			esac
		done
		;;
	*)
		die "unknown subcommand '${cmd}' (want fmt|lint|lint-all|fmt-all|filecap|filecap-all|dirgate|dirgate-all|gosec|gosec-all|gosec-changed|govulncheck|surface|telemetry|cache-paths|golangci-bin)"
		;;
esac

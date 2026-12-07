#!/usr/bin/env bash
# run-go-fuzz.sh - discover every Go fuzz target and run each in fuzz mode on
# a bounded budget (#12040). Plain `go test` runs only a fuzz target's seed
# corpus; this script runs the mutator.
#
# Discovery is dynamic: a target is a top-level `func FuzzXxx(<name>
# *<testing>.F)` in a *_test.go file under the search root (resolving any
# `"testing"` import alias or dot import, ignoring `//` and `/* */` comments,
# and handling multiline gofmt parameter lists with trailing commas), where
# Xxx is empty or starts with an ASCII capital, digit or underscore (Fuzz,
# FuzzX, Fuzz1, Fuzz_X; Go rejects a lowercase continuation, so
# FuzzySymbolSupport is not a target). Nothing is hardcoded, so a new target
# is fuzzed the day it lands. Discovery that finds zero targets fails: an
# empty run must not pass.
#
# Each target runs alone, anchored (`-run '^$' -fuzz '^Name$'`), from its own
# module root: `go test -fuzz` refuses a pattern that matches more than one
# target in a package. When a target fails, the input files the fuzzer wrote
# under <pkg>/testdata/fuzz/<Name>/ that git does not track (the new crashers,
# never the committed seed corpus) are copied, with the run log, to the
# failures directory for upload as a workflow artifact.
#
# Toolchain guard (golang/go#82362, the go1.26 backport of go#75804): in
# go1.26.11 the fuzz coordinator can report "context deadline exceeded" as a
# failure when -fuzztime ends normally, a race between the budget deadline and
# the cancel of its child context. Upstream c51f95634bfc fixes the one
# suppression line in $GOROOT/src/internal/fuzz/fuzz.go (milestoned for
# go1.26.12, unreleased as of #12040). Before any target runs, for each module
# root the runner resolves `go env GOROOT` there and classifies that fuzz.go by
# whole-line match (leading indentation ignored):
#   unfixed  the old line once, the fixed line never: write a copy with only
#            that line replaced and pass `-overlay` with it to every
#            `go test -fuzz` call;
#   fixed    the fixed line once, the old line never: no overlay;
#   other    exit 1, nothing fuzzed.
# It exits 1 if `go list -export -f '{{.BuildID}}' internal/fuzz` is the same
# with and without the overlay (the go command ignored it), and prints one
# line naming GOVERSION, the classification and the BuildIDs. There is no
# fallback: no log matching, retry or exit-code tolerance. Delete this guard
# when go/go.mod moves past go 1.26.11; scripts/ci/test-run-go-fuzz.sh fails
# until it is.
#
# Local runs: a `go` older than 1.26.11 with GOTOOLCHAIN switching (auto, or
# the #9098 gate pin GOTOOLCHAIN=go1.26.11) runs go1.26.11 from GOMODCACHE,
# and the go command refuses -overlay for files there. When the resolved
# GOROOT sits under GOMODCACHE and needs the overlay, the runner copies that
# GOROOT into its temp dir (hardlinks where possible, a full copy otherwise),
# keys the overlay on the copy, and runs the copy's bin/go with
# GOTOOLCHAIN=local, so the exact resolved toolchain still builds every
# target. If the copy cannot be made runnable, it exits 1 before any target.
#
# Hangs: Go reports a hang only when one input runs past the fuzzer's 10s
# per-input timer (60s from go1.27) before the -fuzztime budget ends, so the
# 10s pull-request and push lane never reports one. Only the nightly run can.
#
# Environment:
#   ESHU_FUZZ_ROOT          search root (default: <repo>/go)
#   ESHU_FUZZ_TIME          -fuzztime per target (default: 15s)
#   ESHU_FUZZ_FAILURES_DIR  where failing logs and inputs go
#                           (default: <repo>/fuzz-failures)
#   ESHU_FUZZ_CHANGED_FROM  a git revision; when set, fuzz only the targets
#                           whose package directory (or its testdata) holds
#                           a file changed between it and HEAD, so a pull
#                           request fuzzes what it touched. A change to this
#                           runner, its workflow, or a go.mod/go.sum under
#                           the search root selects every target. Touching
#                           no target is a pass with nothing to fuzz; the
#                           nightly run, which leaves this unset, fuzzes all.
#
# Usage:
#   scripts/ci/run-go-fuzz.sh          # discover and fuzz every target
#   scripts/ci/run-go-fuzz.sh --list   # print "<package dir> <Name>" lines only
#
# Exit codes: 0 every target passed; 1 a target failed, none were found, or
# the toolchain guard refused; 2 usage error.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
search_root="${ESHU_FUZZ_ROOT:-${repo_root}/go}"
fuzz_time="${ESHU_FUZZ_TIME:-15s}"
failures_dir="${ESHU_FUZZ_FAILURES_DIR:-${repo_root}/fuzz-failures}"

mode="run"
case "${1:-}" in
	"") ;;
	--list) mode="list" ;;
	*)
		printf 'run-go-fuzz: unknown argument %s\n' "$1" >&2
		exit 2
		;;
esac

# discover_file prints each fuzz target name declared in a Go *_test.go file,
# resolving `"testing"` import aliases (including dot imports) and stripping
# Go comments (`//` and `/* */`) before matching signatures (POSIX awk / mawk).
discover_file() {
	awk '
		function strip_line(s,    out, i, n, c, nx) {
			out = ""; n = length(s); i = 1
			while (i <= n) {
				c = substr(s, i, 1); nx = (i < n) ? substr(s, i + 1, 1) : ""
				if (in_block) {
					if (c == "*" && nx == "/") { in_block = 0; out = out " "; i += 2 } else { i++ }
				} else if (in_raw) {
					out = out c; if (c == "`") in_raw = 0; i++
				} else if (c == "\"" ) {
					out = out c; i++
					while (i <= n) {
						c = substr(s, i, 1); out = out c; i++
						if (c == "\\" && i <= n) { out = out substr(s, i, 1); i++ }
						else if (c == "\"") break
					}
				} else if (c == "`") {
					in_raw = 1; out = out c; i++
				} else if (c == "/" && nx == "/") {
					break
				} else if (c == "/" && nx == "*") {
					in_block = 1; out = out " "; i += 2
				} else {
					out = out c; i++
				}
			}
			return out
		}
		function record_import(spec,    n, parts, i, item, pre) {
			n = split(spec, parts, ";")
			for (i = 1; i <= n; i++) {
				item = parts[i]; gsub(/^[ \t]+|[ \t]+$/, "", item)
				if (item ~ /(^|[ \t])("testing"|`testing`)$/) {
					pre = item; sub(/("testing"|`testing`)$/, "", pre); gsub(/^[ \t]+|[ \t]+$/, "", pre)
					if (pre == "") aliases["testing"] = 1
					else if (pre == ".") dot_import = 1
					else if (pre != "_") aliases[pre] = 1
				}
			}
		}
		function check_sig(sig,    fname, lp, rp, params, rest, pkg) {
			if (sig !~ /^func[ \t]+Fuzz([A-Z0-9_][A-Za-z0-9_]*)?[ \t]*\(/) return
			fname = sig; sub(/^func[ \t]+/, "", fname); sub(/[ \t]*\(.*/, "", fname)
			lp = index(sig, "("); rp = index(sig, ")")
			if (lp == 0 || rp <= lp) return
			params = substr(sig, lp + 1, rp - lp - 1)
			rest = substr(sig, rp + 1); sub(/\{.*/, "", rest); gsub(/[ \t]+/, "", rest)
			if (rest != "") return
			gsub(/^[ \t]+|[ \t]+$/, "", params); sub(/,[ \t]*$/, "", params); gsub(/[ \t]+$/, "", params)
			if (index(params, ",") > 0) return
			sub(/^[A-Za-z_][A-Za-z0-9_]*[ \t]+/, "", params)
			gsub(/[ \t]+/, "", params)
			if (params == "*F" && dot_import) { print fname; return }
			if (params ~ /^\*[A-Za-z_][A-Za-z0-9_]*\.F$/) {
				pkg = params; sub(/^\*/, "", pkg); sub(/\.F$/, "", pkg)
				if (pkg in aliases) print fname
			}
		}
		{
			line = strip_line($0)
			if (in_import) {
				if (index(line, ")") > 0) {
					pre = line; sub(/\).*/, "", pre); record_import(pre); in_import = 0
				} else {
					record_import(line)
				}
				next
			}
			if (line ~ /^[ \t]*import[ \t]*\(/) {
				body = line; sub(/^[ \t]*import[ \t]*\(/, "", body)
				if (index(body, ")") > 0) { sub(/\).*/, "", body); record_import(body) }
				else { record_import(body); in_import = 1 }
				next
			}
			if (line ~ /^[ \t]*import[ \t]+/) {
				body = line; sub(/^[ \t]*import[ \t]+/, "", body); record_import(body); next
			}
			if (collecting) {
				sig = sig " " line
				if (index(sig, ")") > 0) { check_sig(sig); collecting = 0; sig = "" }
				next
			}
			if (line ~ /^func[ \t]+Fuzz([A-Z0-9_][A-Za-z0-9_]*)?[ \t]*\(/) {
				sig = line
				if (index(sig, ")") > 0) { check_sig(sig); sig = "" }
				else { collecting = 1 }
			}
		}
	' "$1"
}

# discover prints one "<absolute package dir> <FuzzName>" line per target,
# sorted, so runs are reproducible.
discover() {
	local file pkg_dir name
	while IFS= read -r file; do
		[[ -n "${file}" ]] || continue
		pkg_dir="$(cd "$(dirname "${file}")" && pwd -P)"
		while IFS= read -r name; do
			[[ -n "${name}" ]] || continue
			printf '%s %s\n' "${pkg_dir}" "${name}"
		done < <(discover_file "${file}")
	done < <(rg --files-with-matches --glob '*_test.go' '^func[[:space:]]+Fuzz' "${search_root}" || true) |
		LC_ALL=C sort -u
}

# module_root walks up from a package dir to the nearest go.mod.
module_root() {
	local dir="$1"
	while [[ "${dir}" != "/" ]]; do
		if [[ -f "${dir}/go.mod" ]]; then
			printf '%s\n' "${dir}"
			return 0
		fi
		dir="$(dirname "${dir}")"
	done
	return 1
}

# untracked_inputs prints the corpus files under dir that git does not track.
# Outside a git work tree every file counts as untracked.
untracked_inputs() {
	local dir="$1"
	[[ -d "${dir}" ]] || return 0
	if git -C "${dir}" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
		git -C "${dir}" ls-files --others --exclude-standard -- . |
			while read -r rel; do printf '%s/%s\n' "${dir}" "${rel}"; done
	else
		rg --files "${dir}"
	fi
}

targets="$(discover || true)"
if [[ -z "${targets}" ]]; then
	printf 'run-go-fuzz: no fuzz targets found under %s; refusing to pass an empty run\n' "${search_root}" >&2
	exit 1
fi

# select_changed keeps the targets a diff touches (see ESHU_FUZZ_CHANGED_FROM).
select_changed() {
	local base="$1" top changed
	top="$(git -C "${search_root}" rev-parse --show-toplevel)" || return 1
	changed="$(git -C "${top}" diff --name-only "${base}" HEAD)" || return 1
	# Here-strings, not pipes: an early-exiting reader would SIGPIPE the
	# writer and pipefail would turn a match into a miss.
	if rg -q '(^|/)go\.(mod|sum)$|^scripts/ci/run-go-fuzz\.sh$|^\.github/workflows/go-fuzz\.yml$' <<<"${changed}"; then
		printf '%s\n' "${targets}"
		return 0
	fi
	while read -r pkg_dir name; do
		rel="${pkg_dir#"${top}"/}"
		if awk -v p="${rel}/" '
			index($0, p) == 1 {
				rest = substr($0, length(p) + 1)
				if (rest !~ /\// || index(rest, "testdata/") == 1) { hit = 1; exit }
			}
			END { exit hit ? 0 : 1 }' <<<"${changed}"; then
			printf '%s %s\n' "${pkg_dir}" "${name}"
		fi
	done <<<"${targets}"
}

if [[ -n "${ESHU_FUZZ_CHANGED_FROM:-}" ]]; then
	targets="$(select_changed "${ESHU_FUZZ_CHANGED_FROM}")" || {
		printf 'run-go-fuzz: cannot diff %s..HEAD; refusing to guess the changed set\n' "${ESHU_FUZZ_CHANGED_FROM}" >&2
		exit 1
	}
	if [[ -z "${targets}" ]]; then
		printf 'run-go-fuzz: no fuzz target package changed since %s; nothing to fuzz\n' "${ESHU_FUZZ_CHANGED_FROM}"
		exit 0
	fi
fi

if [[ "${mode}" == "list" ]]; then
	printf '%s\n' "${targets}"
	exit 0
fi

count="$(printf '%s\n' "${targets}" | wc -l | tr -d ' ')"
printf 'run-go-fuzz: %s target(s), -fuzztime %s each\n' "${count}" "${fuzz_time}"

# --- toolchain guard (golang/go#82362); see the header ----------------------
work_dir="$(mktemp -d)"
work_dir="$(cd "${work_dir}" && pwd)"
cleanup() {
	local status=$?
	trap - EXIT
	if ! rm -rf "${work_dir}"; then
		printf 'run-go-fuzz: warning: could not remove temp dir %s\n' "${work_dir}" >&2
		exit 1
	fi
	exit "${status}"
}
trap cleanup EXIT
: >"${work_dir}/overlays"

unfixed_line='if err == fuzzCtx.Err() || isInterruptError(err) {'
fixed_line='if err == ctx.Err() || err == fuzzCtx.Err() || isInterruptError(err) {'

guard_fail() {
	printf 'run-go-fuzz: %s; refusing to fuzz (golang/go#82362 guard)\n' "$*" >&2
	exit 1
}

# count_line prints how many lines of file equal want once leading blanks
# are stripped (POSIX awk: the CI runner's awk is mawk).
count_line() {
	awk -v want="$2" '{ s = $0; sub(/^[ \t]+/, "", s); if (s == want) n++ } END { print n + 0 }' "$1"
}

# json_safe rejects a path that cannot sit verbatim in a JSON string.
json_safe() {
	[[ "$1" != *'"'* && "$1" != *\\* && ! "$1" =~ [[:cntrl:]] ]]
}

# make_dirs_writable adds owner-write to the directories of $1 only, never to
# files: in a hardlinked GOROOT copy the files share inodes with the module
# cache, whose modes must not change. A module-cache toolchain tree is
# read-only, so without this the EXIT trap could not remove the copy.
# Portable (no bash-4 globstar): without -L/-follow, find never descends
# into symlinked dirs and -type d skips the links themselves, so chmod
# stays off symlinks and their targets.
make_dirs_writable() {
	chmod u+w "$1" || return 1
	find "$1" -type d -exec chmod u+w {} +
}

# toolchain_go runs a prepared toolchain's go: the plain `go` for "-", or a
# copied GOROOT's bin/go pinned with GOTOOLCHAIN=local and its own GOROOT so
# it cannot switch back into GOMODCACHE. Arguments: go-bin, then go arguments.
toolchain_go() {
	local go_bin="$1"
	shift
	if [[ "${go_bin}" == "-" ]]; then
		go "$@"
	else
		GOTOOLCHAIN=local GOROOT="${go_bin%/bin/go}" "${go_bin}" "$@"
	fi
}

# prepare_toolchain classifies the fuzz.go of the toolchain `go` resolves in
# mod_dir and records "<mod_dir><TAB><overlay json or -><TAB><go bin or ->"
# for the run loop. The go bin is set only when a GOROOT under GOMODCACHE was
# copied out (see the header): the run loop must use that copy's bin/go.
prepared=0
prepare_toolchain() {
	local mod_dir="$1" goroot goversion fuzz_go n_unfixed n_fixed base_id over_id patched overlay
	local gomodcache go_bin eff_goroot eff_fuzz_go copy
	goroot="$(cd "${mod_dir}" && go env GOROOT)" || guard_fail "go env GOROOT failed in ${mod_dir}"
	goversion="$(cd "${mod_dir}" && go env GOVERSION)" || guard_fail "go env GOVERSION failed in ${mod_dir}"
	fuzz_go="${goroot}/src/internal/fuzz/fuzz.go"
	[[ -n "${goroot}" && -f "${fuzz_go}" ]] || guard_fail "no internal/fuzz/fuzz.go under GOROOT '${goroot}' (${mod_dir})"
	n_unfixed="$(count_line "${fuzz_go}" "${unfixed_line}")"
	n_fixed="$(count_line "${fuzz_go}" "${fixed_line}")"
	[[ "${n_unfixed}:${n_fixed}" == "1:0" || "${n_unfixed}:${n_fixed}" == "0:1" ]] ||
		guard_fail "${fuzz_go} (${goversion}) has the unfixed line ${n_unfixed} time(s) and the fixed line ${n_fixed} time(s); want exactly one of them, once"
	if [[ "${n_fixed}" == "1" ]]; then
		base_id="$(cd "${mod_dir}" && go list -export -f '{{.BuildID}}' internal/fuzz)" ||
			guard_fail "go list -export internal/fuzz failed in ${mod_dir}"
		[[ -n "${base_id}" ]] || guard_fail "go list printed no internal/fuzz BuildID in ${mod_dir}"
		printf 'run-go-fuzz: toolchain module=%s GOVERSION=%s GOROOT=%s fuzz.go=fixed overlay=none internal/fuzz BuildID %s (upstream c51f95634bfc / golang/go#82362)\n' \
			"${mod_dir}" "${goversion}" "${goroot}" "${base_id}"
		printf '%s\t-\t-\n' "${mod_dir}" >>"${work_dir}/overlays"
		return 0
	fi

	prepared=$((prepared + 1))
	go_bin="-"
	eff_goroot="${goroot}"
	eff_fuzz_go="${fuzz_go}"
	gomodcache="$(cd "${mod_dir}" && go env GOMODCACHE)" || guard_fail "go env GOMODCACHE failed in ${mod_dir}"
	gomodcache="${gomodcache%/}"
	if [[ -n "${gomodcache}" && ( "${goroot}" == "${gomodcache}" || "${goroot}" == "${gomodcache}/"* ) ]]; then
		copy="${work_dir}/goroot-${prepared}"
		if ! cp -al "${goroot}" "${copy}" 2>/dev/null; then
			if [[ -e "${copy}" ]]; then
				make_dirs_writable "${copy}" >/dev/null 2>&1 || true
				rm -rf "${copy}" || guard_fail "GOROOT '${goroot}' is under GOMODCACHE '${gomodcache}', where the go command refuses -overlay, and a partial copy at '${copy}' could not be removed"
			fi
			cp -a "${goroot}" "${copy}" || guard_fail "GOROOT '${goroot}' is under GOMODCACHE '${gomodcache}', where the go command refuses -overlay, and copying it to '${copy}' failed"
		fi
		make_dirs_writable "${copy}" || guard_fail "GOROOT '${goroot}' is under GOMODCACHE '${gomodcache}', where the go command refuses -overlay, and the copy at '${copy}' could not be made removable"
		[[ -x "${copy}/bin/go" ]] || guard_fail "GOROOT '${goroot}' is under GOMODCACHE '${gomodcache}', where the go command refuses -overlay, and the copy at '${copy}' has no runnable bin/go"
		eff_fuzz_go="${copy}/src/internal/fuzz/fuzz.go"
		[[ -f "${eff_fuzz_go}" && "$(count_line "${eff_fuzz_go}" "${unfixed_line}")" == "1" && "$(count_line "${eff_fuzz_go}" "${fixed_line}")" == "0" ]] ||
			guard_fail "GOROOT '${goroot}' is under GOMODCACHE '${gomodcache}', where the go command refuses -overlay, and the copy at '${copy}' does not hold the unfixed fuzz.go line exactly once"
		printf 'run-go-fuzz: toolchain GOROOT=%s is under GOMODCACHE %s, where the go command refuses -overlay; using a copy at %s\n' \
			"${goroot}" "${gomodcache}" "${copy}"
		eff_goroot="${copy}"
		go_bin="${copy}/bin/go"
	fi
	base_id="$(cd "${mod_dir}" && toolchain_go "${go_bin}" list -export -f '{{.BuildID}}' internal/fuzz)" ||
		guard_fail "go list -export internal/fuzz failed in ${mod_dir}"
	[[ -n "${base_id}" ]] || guard_fail "go list printed no internal/fuzz BuildID in ${mod_dir}"

	patched="${work_dir}/fuzz-${prepared}/fuzz.go"
	overlay="${work_dir}/overlay-${prepared}.json"
	json_safe "${eff_fuzz_go}" || guard_fail "GOROOT path '${eff_goroot}' holds a quote, backslash or control character, so it cannot be written into the -overlay JSON"
	json_safe "${patched}" || guard_fail "temp path '${patched}' holds a quote, backslash or control character, so it cannot be written into the -overlay JSON"
	mkdir -p "$(dirname "${patched}")"
	awk -v old="${unfixed_line}" -v new="${fixed_line}" '{
		s = $0; sub(/^[ \t]+/, "", s)
		if (s == old) { match($0, /^[ \t]*/); print substr($0, 1, RLENGTH) new } else print
	}' "${eff_fuzz_go}" >"${patched}"
	[[ "$(count_line "${patched}" "${fixed_line}")" == "1" && "$(count_line "${patched}" "${unfixed_line}")" == "0" ]] ||
		guard_fail "patched copy of ${eff_fuzz_go} does not hold the fixed line exactly once"
	[[ "$(wc -l <"${patched}" | tr -d ' ')" == "$(wc -l <"${eff_fuzz_go}" | tr -d ' ')" ]] ||
		guard_fail "patched copy of ${eff_fuzz_go} changed the line count"
	[[ "$(awk 'NR == FNR { a[FNR] = $0; next } a[FNR] != $0 { d++ } END { print d + 0 }' "${eff_fuzz_go}" "${patched}")" == "1" ]] ||
		guard_fail "patched copy of ${eff_fuzz_go} differs in more than one line"
	printf '{"Replace":{"%s":"%s"}}\n' "${eff_fuzz_go}" "${patched}" >"${overlay}"
	over_id="$(cd "${mod_dir}" && toolchain_go "${go_bin}" list -overlay "${overlay}" -export -f '{{.BuildID}}' internal/fuzz)" ||
		guard_fail "go list -overlay -export internal/fuzz failed in ${mod_dir}"
	[[ -n "${over_id}" && "${over_id}" != "${base_id}" ]] ||
		guard_fail "-overlay did not change the internal/fuzz BuildID (${base_id}) in ${mod_dir}, so the go command does not build ${eff_fuzz_go}"
	printf 'run-go-fuzz: toolchain module=%s GOVERSION=%s GOROOT=%s fuzz.go=unfixed overlay=on internal/fuzz BuildID %s -> %s (upstream c51f95634bfc / golang/go#82362)\n' \
		"${mod_dir}" "${goversion}" "${eff_goroot}" "${base_id}" "${over_id}"
	printf '%s\t%s\t%s\n' "${mod_dir}" "${overlay}" "${go_bin}" >>"${work_dir}/overlays"
}

# overlay_for prints the recorded overlay (or -) for a module root.
overlay_for() {
	local dir ov gb
	while IFS=$'\t' read -r dir ov gb; do
		if [[ "${dir}" == "$1" ]]; then
			printf '%s\n' "${ov}"
			return 0
		fi
	done <"${work_dir}/overlays"
	return 1
}

# gobin_for prints the recorded go bin (or -) for a module root.
gobin_for() {
	local dir ov gb
	while IFS=$'\t' read -r dir ov gb; do
		if [[ "${dir}" == "$1" ]]; then
			printf '%s\n' "${gb:--}"
			return 0
		fi
	done <"${work_dir}/overlays"
	return 1
}

# Every module root is classified before the first target runs.
while read -r pkg_dir _; do
	mod_dir="$(module_root "${pkg_dir}")" || continue
	overlay_for "${mod_dir}" >/dev/null || prepare_toolchain "${mod_dir}"
done <<<"${targets}"

failed=0
while read -r pkg_dir name; do
	mod_dir="$(module_root "${pkg_dir}")" || {
		printf 'run-go-fuzz: no go.mod above %s\n' "${pkg_dir}" >&2
		failed=$((failed + 1))
		continue
	}
	rel_pkg="./${pkg_dir#"${mod_dir}"/}"
	[[ "${pkg_dir}" == "${mod_dir}" ]] && rel_pkg="."
	fuzz_args=(-run '^$' -fuzz "^${name}\$" -fuzztime "${fuzz_time}")
	overlay="$(overlay_for "${mod_dir}")" || guard_fail "no toolchain classification for ${mod_dir}"
	go_bin="$(gobin_for "${mod_dir}")" || guard_fail "no toolchain classification for ${mod_dir}"
	overlay_note=""
	if [[ "${overlay}" != "-" ]]; then
		fuzz_args+=(-overlay "${overlay}")
		overlay_note=" (golang/go#82362 overlay)"
	fi
	printf '::group::fuzz %s %s%s\n' "${rel_pkg}" "${name}" "${overlay_note}"
	log="$(mktemp)"
	status=0
	(cd "${mod_dir}" && toolchain_go "${go_bin}" test "${fuzz_args[@]}" "${rel_pkg}") >"${log}" 2>&1 || status=$?
	cat "${log}"
	printf '::endgroup::\n'
	if [[ "${status}" -ne 0 ]]; then
		failed=$((failed + 1))
		dest="${failures_dir}/${rel_pkg#./}/${name}"
		mkdir -p "${dest}"
		cp "${log}" "${dest}/fuzz.log"
		copied=0
		while read -r input; do
			[[ -n "${input}" ]] || continue
			cp "${input}" "${dest}/"
			copied=$((copied + 1))
		done < <(untracked_inputs "${pkg_dir}/testdata/fuzz/${name}")
		printf 'run-go-fuzz: FAIL %s %s (exit %s, %s new corpus input(s) saved to %s)\n' \
			"${rel_pkg}" "${name}" "${status}" "${copied}" "${dest}" >&2
	else
		printf 'run-go-fuzz: PASS %s %s\n' "${rel_pkg}" "${name}"
	fi
	rm -f "${log}"
done <<<"${targets}"

if [[ "${failed}" -gt 0 ]]; then
	printf 'run-go-fuzz: %s of %s target(s) failed; inputs under %s\n' "${failed}" "${count}" "${failures_dir}" >&2
	exit 1
fi
printf 'run-go-fuzz: all %s target(s) passed\n' "${count}"

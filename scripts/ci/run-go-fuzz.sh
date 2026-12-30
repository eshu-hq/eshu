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
# Exit codes: 0 every target passed; 1 a target failed or none were found;
# 2 usage error.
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
	if rg -q '(^|/)go\.(mod|sum)$|^scripts/ci/run-go-fuzz\.sh$|^\.github/workflows/go-quality\.yml$' <<<"${changed}"; then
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
	printf '::group::fuzz %s %s\n' "${rel_pkg}" "${name}"
	log="$(mktemp)"
	status=0
	(cd "${mod_dir}" && go test "${fuzz_args[@]}" "${rel_pkg}") >"${log}" 2>&1 || status=$?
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

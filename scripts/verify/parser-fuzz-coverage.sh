#!/usr/bin/env bash
# verify-parser-fuzz-coverage.sh -- ratchet: every NEW go/internal/parser
# package ships at least one fuzz target (issue #12385).
#
# Eshu's pipeline depends on deterministic parsing, so the go-fuzz lane
# discovers every `func Fuzz` target at run time. Discovery cannot see a
# package that holds no target at all, and a new parser package without one
# would merge unfuzzed. This gate grandfathers the packages that lack a
# target today (scripts/baselines/parser-fuzz-baseline.txt, generated from the tree)
# and fails on any parser package outside that set with no
# `func Fuzz...(*testing.F)` in a *_test.go file -- the same per-file
# definition scripts/ci/run-go-fuzz.sh discovers with: a top-level
# `func FuzzXxx(<name> *<testing>.F)` where Xxx is empty or starts with an
# ASCII capital, digit or underscore, with exactly one parameter of type
# *testing.F (resolving any "testing" import alias or dot import).
#
# Usage:
#   scripts/verify/parser-fuzz-coverage.sh
#   scripts/verify/parser-fuzz-coverage.sh --regenerate-baseline <path>
#
# Environment overrides (used by scripts/tests/test-verify-parser-fuzz-coverage.sh
# for hermetic fixtures):
#   ESHU_PARSER_FUZZ_REPO_ROOT -- repo root (default: script's parent's parent)
#   ESHU_PARSER_FUZZ_BASELINE  -- baseline path (default: <root>/scripts/baselines/parser-fuzz-baseline.txt)
#
# Exit codes:
#   0 -- every parser package has a Fuzz target or is grandfathered.
#   1 -- at least one new parser package lacks a Fuzz target.
#   2 -- rg is missing, the tree or baseline is unreadable.
set -euo pipefail
export LC_ALL=C

repo_root="${ESHU_PARSER_FUZZ_REPO_ROOT:-$(cd "$(dirname "$0")/../.." && pwd)}"
baseline="${ESHU_PARSER_FUZZ_BASELINE:-${repo_root}/scripts/baselines/parser-fuzz-baseline.txt}"
parser_root="${repo_root}/go/internal/parser"

command -v rg >/dev/null 2>&1 || {
	printf 'verify-parser-fuzz-coverage: rg not found on PATH\n' >&2
	exit 2
}

# fuzz_targets_in_file prints each fuzz target name declared in one Go
# *_test.go file. This mirrors scripts/ci/run-go-fuzz.sh discover_file
# exactly (POSIX awk / mawk): strip Go comments, resolve "testing" import
# aliases and dot imports, then accept only a top-level func whose name
# continuation is empty or starts with [A-Z0-9_] and whose single parameter
# is *<testing-alias>.F with no return values. Keep the two copies in sync;
# scripts/tests/test-verify-parser-fuzz-coverage.sh locks the semantics with
# wrong-signature, lowercase-continuation, and method fixtures.
fuzz_targets_in_file() {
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

# dir_has_fuzz_target succeeds when any *_test.go file directly in dir
# declares a fuzz target the runner would discover.
dir_has_fuzz_target() {
	local dir="$1" test_file names
	for test_file in "$dir"/*_test.go; do
		[ -f "$test_file" ] || continue
		names="$(fuzz_targets_in_file "$test_file")"
		[ -n "$names" ] && return 0
	done
	return 1
}

# lacking_packages prints every parser package dir (a dir under
# go/internal/parser holding at least one .go file, outside testdata) with no
# fuzz target the runner would discover, one repo-root-relative path per
# line, sorted. When go/internal/parser does not exist (retired to eshu-parser
# in #13355), zero in-tree parser packages lack fuzz targets.
lacking_packages() {
	[ -d "$parser_root" ] || return 0
	rg --files --glob '*.go' "$parser_root" | rg -v '/testdata/' | while IFS= read -r file; do
		dirname "$file"
	done | sort -u | while IFS= read -r dir; do
		if ! dir_has_fuzz_target "$dir"; then
			printf '%s\n' "${dir#"${repo_root}"/}"
		fi
	done
}

if [ "${1:-}" = "--regenerate-baseline" ]; then
	out="${2:?usage: verify-parser-fuzz-coverage.sh --regenerate-baseline <path>}"
	lacking_packages >"$out"
	printf 'verify-parser-fuzz-coverage: wrote %s\n' "$out"
	exit 0
fi

[ -f "$baseline" ] || {
	printf 'verify-parser-fuzz-coverage: baseline %s not found\n' "$baseline" >&2
	exit 2
}

grandfathered="$(mktemp "${TMPDIR:-/tmp}/parser-fuzz-baseline.XXXXXX")"
trap 'rm -f "$grandfathered"' EXIT
# An empty (header/comment-only) baseline is a valid state: it is the
# end-goal of zero grandfathered packages. rg -v exits 1 when it selects
# no lines, so guard the strip -- under set -euo pipefail an unguarded
# strip aborts silently with exit 1 on exactly the success state.
rg -v '^[[:space:]]*(#|$)' "$baseline" | sort -u >"$grandfathered" || true

new_without_fuzz="$(mktemp "${TMPDIR:-/tmp}/parser-fuzz-new.XXXXXX")"
trap 'rm -f "$grandfathered" "$new_without_fuzz"' EXIT
lacking_packages | rg -v -x -f "$grandfathered" >"$new_without_fuzz" || true

if [ -s "$new_without_fuzz" ]; then
	while IFS= read -r pkg; do
		printf 'verify-parser-fuzz-coverage: %s has no func Fuzz target\n' "$pkg" >&2
		printf 'FIX: add a `func Fuzz...(f *testing.F)` target in a *_test.go file under %s (example: go/internal/parser/<pkg>/parser_fuzz_test.go)\n' "$pkg" >&2
	done <"$new_without_fuzz"
	exit 1
fi
printf 'verify-parser-fuzz-coverage: every parser package has a Fuzz target or is grandfathered\n'

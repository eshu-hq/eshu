#!/usr/bin/env bash
# verify-parser-fuzz-coverage.sh -- ratchet: every NEW go/internal/parser
# package ships at least one fuzz target (issue #12385).
#
# Eshu's pipeline depends on deterministic parsing, so the go-fuzz lane
# discovers every `func Fuzz` target at run time. Discovery cannot see a
# package that holds no target at all, and a new parser package without one
# would merge unfuzzed. This gate grandfathers the packages that lack a
# target today (scripts/parser-fuzz-baseline.txt, generated from the tree)
# and fails on any parser package outside that set with no
# `func Fuzz...(*testing.F)` in a *_test.go file -- the same per-file
# definition scripts/ci/run-go-fuzz.sh discovers with.
#
# Usage:
#   scripts/verify-parser-fuzz-coverage.sh
#   scripts/verify-parser-fuzz-coverage.sh --regenerate-baseline <path>
#
# Environment overrides (used by scripts/test-verify-parser-fuzz-coverage.sh
# for hermetic fixtures):
#   ESHU_PARSER_FUZZ_REPO_ROOT -- repo root (default: script's parent's parent)
#   ESHU_PARSER_FUZZ_BASELINE  -- baseline path (default: <root>/scripts/parser-fuzz-baseline.txt)
#
# Exit codes:
#   0 -- every parser package has a Fuzz target or is grandfathered.
#   1 -- at least one new parser package lacks a Fuzz target.
#   2 -- rg is missing, the tree or baseline is unreadable.
set -euo pipefail
export LC_ALL=C

repo_root="${ESHU_PARSER_FUZZ_REPO_ROOT:-$(cd "$(dirname "$0")/.." && pwd)}"
baseline="${ESHU_PARSER_FUZZ_BASELINE:-${repo_root}/scripts/parser-fuzz-baseline.txt}"
parser_root="${repo_root}/go/internal/parser"

command -v rg >/dev/null 2>&1 || {
	printf 'verify-parser-fuzz-coverage: rg not found on PATH\n' >&2
	exit 2
}
[ -d "$parser_root" ] || {
	printf 'verify-parser-fuzz-coverage: parser tree %s not found\n' "$parser_root" >&2
	exit 2
}

# lacking_packages prints every parser package dir (a dir under
# go/internal/parser holding at least one .go file, outside testdata) with no
# per-dir Fuzz match, one repo-root-relative path per line, sorted. The
# definition matches the runner: a top-level `func Fuzz` line in a *_test.go
# file directly in the package dir.
lacking_packages() {
	rg --files --glob '*.go' "$parser_root" | rg -v '/testdata/' | while IFS= read -r file; do
		dirname "$file"
	done | sort -u | while IFS= read -r dir; do
		if ! rg --max-depth 1 -l --glob '*_test.go' '^func[[:space:]]+Fuzz' "$dir" >/dev/null 2>&1; then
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
rg -v '^[[:space:]]*(#|$)' "$baseline" | sort -u >"$grandfathered"

new_without_fuzz="$(mktemp "${TMPDIR:-/tmp}/parser-fuzz-new.XXXXXX")"
trap 'rm -f "$grandfathered" "$new_without_fuzz"' EXIT
lacking_packages | rg -v -x -f "$grandfathered" >"$new_without_fuzz" || true

if [ -s "$new_without_fuzz" ]; then
	while IFS= read -r pkg; do
		printf 'verify-parser-fuzz-coverage: %s has no func Fuzz target\n' "$pkg" >&2
		printf 'FIX: add a `func Fuzz...(f *testing.F)` target in a *_test.go file under %s (example: go/internal/parser/npmrc/parser_fuzz_test.go)\n' "$pkg" >&2
	done <"$new_without_fuzz"
	exit 1
fi
printf 'verify-parser-fuzz-coverage: every parser package has a Fuzz target or is grandfathered\n'

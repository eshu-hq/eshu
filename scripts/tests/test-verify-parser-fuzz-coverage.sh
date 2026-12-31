#!/usr/bin/env bash
# test-verify-parser-fuzz-coverage.sh - hermetic RED/GREEN mirror for
# scripts/verify/parser-fuzz-coverage.sh (issue #12385). Builds throwaway
# parser trees in a temp dir and asserts:
#
#   1. RED: a parser package absent from the baseline and without a Fuzz
#      target fails the verifier, names the package, and prints a FIX: line;
#   2. GREEN: adding a `func FuzzXxx(f *testing.F)` target to that package
#      passes the verifier;
#   2b. RED decoys: Fuzz-named non-targets the runner never discovers --
#      a wrong-signature `func FuzzX(t *testing.T)`, a lowercase
#      continuation `func Fuzzx(f *testing.F)`, and a method
#      `func (s *suite) FuzzM(f *testing.F)` -- must NOT satisfy the
#      verifier; adding a valid target to each passes;
#   3. a baseline-listed package without a Fuzz target stays GREEN
#      (grandfathered);
#   4. the committed baseline matches the real tree exactly (no unlisted
#      lacking package, no stale entry for a package that now has a target);
#   5. a missing baseline file fails closed with exit 2;
#   7. an empty (header/comment-only or zero-byte) baseline is a valid
#      state: a fully-fuzzed tree passes with exit 0.
set -euo pipefail
export LC_ALL=C

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
verifier="${repo_root}/scripts/verify/parser-fuzz-coverage.sh"

failures=0
fail() {
	printf 'FAIL: %s\n' "$1" >&2
	failures=$((failures + 1))
}

# new_fixture_tree prints the path of a fresh temp tree shaped like
# go/internal/parser: one fuzzed package and one unfuzzed package.
new_fixture_tree() {
	dir="$(mktemp -d "${TMPDIR:-/tmp}/parser-fuzz-test.XXXXXX")"
	mkdir -p "${dir}/go/internal/parser/hasfuzz" "${dir}/go/internal/parser/nofuzz"
	printf 'package hasfuzz\n' >"${dir}/go/internal/parser/hasfuzz/parse.go"
	printf 'package hasfuzz\n\nimport "testing"\n\nfunc FuzzParse(f *testing.F) {}\n' >"${dir}/go/internal/parser/hasfuzz/parse_fuzz_test.go"
	printf 'package nofuzz\n' >"${dir}/go/internal/parser/nofuzz/parse.go"
	printf 'package nofuzz\n\nimport "testing"\n\nfunc TestParse(t *testing.T) {}\n' >"${dir}/go/internal/parser/nofuzz/parse_test.go"
	printf 'go/internal/parser/hasfuzz\n' >"${dir}/baseline.txt"
	printf '%s' "$dir"
}

# new_decoy_tree prints the path of a fresh temp tree with one validly
# fuzzed package plus three Fuzz-named non-targets the fuzz runner never
# discovers: a wrong-signature func, a lowercase continuation, and a method.
new_decoy_tree() {
	dir="$(mktemp -d "${TMPDIR:-/tmp}/parser-fuzz-decoy.XXXXXX")"
	mkdir -p "${dir}/go/internal/parser/hasfuzz" \
		"${dir}/go/internal/parser/badsig" \
		"${dir}/go/internal/parser/lower" \
		"${dir}/go/internal/parser/method"
	printf 'package hasfuzz\n' >"${dir}/go/internal/parser/hasfuzz/parse.go"
	printf 'package hasfuzz\n\nimport "testing"\n\nfunc FuzzParse(f *testing.F) {}\n' >"${dir}/go/internal/parser/hasfuzz/parse_fuzz_test.go"
	printf 'package badsig\n' >"${dir}/go/internal/parser/badsig/parse.go"
	printf 'package badsig\n\nimport "testing"\n\nfunc FuzzBad(t *testing.T) {}\n' >"${dir}/go/internal/parser/badsig/parse_test.go"
	printf 'package lower\n' >"${dir}/go/internal/parser/lower/parse.go"
	printf 'package lower\n\nimport "testing"\n\nfunc Fuzzlower(f *testing.F) {}\n' >"${dir}/go/internal/parser/lower/parse_test.go"
	printf 'package method\n' >"${dir}/go/internal/parser/method/parse.go"
	printf 'package method\n\nimport "testing"\n\ntype xSuite struct{}\n\nfunc (s *xSuite) FuzzMethod(f *testing.F) {}\n' >"${dir}/go/internal/parser/method/parse_test.go"
	printf 'go/internal/parser/hasfuzz\n' >"${dir}/baseline.txt"
	printf '%s' "$dir"
}

# 1. RED: unlisted package without a Fuzz target fails and names it.
tree="$(new_fixture_tree)"
if ESHU_PARSER_FUZZ_REPO_ROOT="$tree" ESHU_PARSER_FUZZ_BASELINE="${tree}/baseline.txt" bash "$verifier" >"${tree}/out.txt" 2>&1; then
	fail "RED case exited 0 for a new package without a Fuzz target"
else
	status=$?
	if [ "$status" -ne 1 ]; then
		fail "RED case exited ${status}; want 1"
	fi
	rg -q "go/internal/parser/nofuzz" "${tree}/out.txt" || fail "RED case did not name go/internal/parser/nofuzz"
	rg -q "^FIX:" "${tree}/out.txt" || fail "RED case printed no FIX: line"
fi

# 2. GREEN: adding a Fuzz target passes.
printf 'package nofuzz\n\nimport "testing"\n\nfunc FuzzParseNoFuzz(f *testing.F) {}\n' >"${tree}/go/internal/parser/nofuzz/parse_fuzz_test.go"
if ! ESHU_PARSER_FUZZ_REPO_ROOT="$tree" ESHU_PARSER_FUZZ_BASELINE="${tree}/baseline.txt" bash "$verifier" >"${tree}/out2.txt" 2>&1; then
	fail "GREEN case failed after adding a Fuzz target: $(cat "${tree}/out2.txt")"
fi

# 2b. RED decoys: wrong-signature, lowercase-continuation, and method
# Fuzz-named funcs must NOT satisfy the verifier.
decoys="$(new_decoy_tree)"
if ESHU_PARSER_FUZZ_REPO_ROOT="$decoys" ESHU_PARSER_FUZZ_BASELINE="${decoys}/baseline.txt" bash "$verifier" >"${decoys}/out-decoy.txt" 2>&1; then
	fail "decoy case exited 0 for Fuzz-named non-targets the runner never discovers"
else
	status=$?
	if [ "$status" -ne 1 ]; then
		fail "decoy case exited ${status}; want 1"
	fi
	rg -q "go/internal/parser/badsig" "${decoys}/out-decoy.txt" || fail "decoy case did not name go/internal/parser/badsig (wrong signature)"
	rg -q "go/internal/parser/lower" "${decoys}/out-decoy.txt" || fail "decoy case did not name go/internal/parser/lower (lowercase continuation)"
	rg -q "go/internal/parser/method" "${decoys}/out-decoy.txt" || fail "decoy case did not name go/internal/parser/method (method, not a target)"
fi

# 2c. GREEN decoys: each decoy package passes once it gains a valid target.
for pkg in badsig lower method; do
	printf 'package %s\n\nimport "testing"\n\nfunc FuzzParse%s(f *testing.F) {}\n' "$pkg" "$pkg" >"${decoys}/go/internal/parser/${pkg}/parse_fuzz_test.go"
done
if ! ESHU_PARSER_FUZZ_REPO_ROOT="$decoys" ESHU_PARSER_FUZZ_BASELINE="${decoys}/baseline.txt" bash "$verifier" >"${decoys}/out-decoy-green.txt" 2>&1; then
	fail "decoy GREEN case failed after adding valid targets: $(cat "${decoys}/out-decoy-green.txt")"
fi

# 3. Grandfathered: baseline-listed lacking package stays GREEN.
tree3="$(new_fixture_tree)"
printf 'go/internal/parser/hasfuzz\ngo/internal/parser/nofuzz\n' >"${tree3}/baseline.txt"
if ! ESHU_PARSER_FUZZ_REPO_ROOT="$tree3" ESHU_PARSER_FUZZ_BASELINE="${tree3}/baseline.txt" bash "$verifier" >"${tree3}/out3.txt" 2>&1; then
	fail "grandfather case failed for a baseline-listed package: $(cat "${tree3}/out3.txt")"
fi

# 4. The committed baseline matches the real tree exactly.
if ! bash "$verifier" >"${tree3}/out4.txt" 2>&1; then
	fail "committed baseline does not match the real tree: $(cat "${tree3}/out4.txt")"
fi

# 5. Missing baseline fails closed.
if ESHU_PARSER_FUZZ_REPO_ROOT="$tree3" ESHU_PARSER_FUZZ_BASELINE="${tree3}/does-not-exist.txt" bash "$verifier" >"${tree3}/out5.txt" 2>&1; then
	fail "missing baseline exited 0; want fail-closed non-zero"
else
	status=$?
	if [ "$status" -ne 2 ]; then
		fail "missing baseline exited ${status}; want 2"
	fi
fi

# 6. Regeneration is byte-for-byte idempotent on the real tree.
bash "$verifier" --regenerate-baseline "${tree3}/regen-a.txt" >/dev/null
bash "$verifier" --regenerate-baseline "${tree3}/regen-b.txt" >/dev/null
if ! cmp -s "${tree3}/regen-a.txt" "${tree3}/regen-b.txt"; then
	fail "regeneration is not byte-for-byte idempotent"
fi
committed="$(mktemp "${TMPDIR:-/tmp}/parser-fuzz-committed.XXXXXX")"
rg -v '^[[:space:]]*(#|$)' "${repo_root}/scripts/baselines/parser-fuzz-baseline.txt" | sort -u >"$committed" || true
if ! cmp -s "$committed" "${tree3}/regen-a.txt"; then
	fail "regenerated baseline drifts from the committed baseline"
fi
rm -f "$committed"

# 7. Empty baseline is a valid terminal state: a fully-fuzzed tree passes
# with a header/comment-only baseline and with a zero-byte baseline.
emptytree="$(new_fixture_tree)"
printf 'package nofuzz\n\nimport "testing"\n\nfunc FuzzParseNoFuzz(f *testing.F) {}\n' >"${emptytree}/go/internal/parser/nofuzz/parse_fuzz_test.go"
printf '# parser-fuzz-baseline.txt -- zero grandfathered packages remain.\n# Generated from the tree; this header carries no entries.\n' >"${emptytree}/baseline-header-only.txt"
if ! ESHU_PARSER_FUZZ_REPO_ROOT="$emptytree" ESHU_PARSER_FUZZ_BASELINE="${emptytree}/baseline-header-only.txt" bash "$verifier" >"${emptytree}/out7a.txt" 2>&1; then
	fail "empty (header-only) baseline failed on a fully-fuzzed tree: $(cat "${emptytree}/out7a.txt")"
fi
: >"${emptytree}/baseline-zero-byte.txt"
if ! ESHU_PARSER_FUZZ_REPO_ROOT="$emptytree" ESHU_PARSER_FUZZ_BASELINE="${emptytree}/baseline-zero-byte.txt" bash "$verifier" >"${emptytree}/out7b.txt" 2>&1; then
	fail "empty (zero-byte) baseline failed on a fully-fuzzed tree: $(cat "${emptytree}/out7b.txt")"
fi

# 8. Absent go/internal/parser tree (post-#13355 extraction) passes with an empty baseline.
notree="$(mktemp -d "${TMPDIR:-/tmp}/parser-fuzz-absent.XXXXXX")"
: >"${notree}/baseline.txt"
if ! ESHU_PARSER_FUZZ_REPO_ROOT="$notree" ESHU_PARSER_FUZZ_BASELINE="${notree}/baseline.txt" bash "$verifier" >"${notree}/out8.txt" 2>&1; then
	fail "absent go/internal/parser tree failed with empty baseline: $(cat "${notree}/out8.txt")"
fi

rm -rf "$tree" "$tree3" "$decoys" "$emptytree" "$notree"
if [ "$failures" -ne 0 ]; then
	printf 'test-verify-parser-fuzz-coverage: %d failure(s)\n' "$failures" >&2
	exit 1
fi
printf 'test-verify-parser-fuzz-coverage: RED/GREEN hermetic fixtures pass\n'

#!/usr/bin/env bash
#
# test-verify-tagged-builds.sh - the test mirror and BITES proof for
# scripts/verify/tagged-builds.sh.
#
# It builds throwaway Go modules under a temp root, points the gate at each one
# through TAGGED_BUILDS_REPO_ROOT, and asserts the exit code. The fixtures are
# chosen so the gate cannot pass by accident:
#
#   - a clean package with a single-tag file AND a compound-constraint file,
#     which must pass;
#   - a break behind a single-tag constraint, which must fail (the defect that
#     motivated the gate: a helper deleted elsewhere, a tagged file left
#     uncompilable, nothing reporting it);
#   - a break behind a `&&` constraint, which must also fail. This is the one
#     that separates this gate from the hand-written loop it replaced: that
#     loop took only the first token of a constraint, so it would have run
#     `go vet -tags a` against a `a && b` file, excluded it, and reported
#     success while the file did not compile;
#   - a negated constraint, whose tag must NOT be enabled -- passing it would
#     exclude the very file the gate is trying to compile.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
verifier="${repo_root}/scripts/verify/tagged-builds.sh"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT

# Keep the throwaway builds out of the caller's cache, but honour an explicit
# one: parallel agents in this repo set a per-worktree GOCACHE and sharing it
# across concurrent go commands is what corrupts incremental builds.
export GOCACHE="${GOCACHE:-${tmp_root}/gocache}"

failures=0

note() { printf 'test-verify-tagged-builds: %s\n' "$*"; }

fail() {
	printf 'FAIL: %s\n' "$*" >&2
	failures=$((failures + 1))
}

# init_module writes a module whose internal/query package holds one untagged
# file plus the tagged files named by the caller. Each tagged file is given as
# "<name>@@<constraint>@@<body>" -- `@@` rather than a single character, because
# a constraint can contain `|`, `&` and `!`.
init_module() {
	local name="$1"
	shift
	local dir="${tmp_root}/${name}"
	local pkg="${dir}/go/internal/query"
	mkdir -p "${pkg}"
	cat >"${dir}/go/go.mod" <<-EOF
		module example.invalid/tagged

		go 1.22
	EOF
	cat >"${pkg}/plain.go" <<-EOF
		package query

		// Helper is the symbol the tagged files reach for.
		func Helper() int { return 1 }
	EOF
	local spec file constraint body rest
	for spec in "$@"; do
		file="${spec%%@@*}"
		rest="${spec#*@@}"
		constraint="${rest%%@@*}"
		body="${rest#*@@}"
		cat >"${pkg}/${file}" <<-EOF
			//go:build ${constraint}

			package query

			${body}
		EOF
	done
	printf '%s\n' "${dir}"
}

run_gate() {
	local dir="$1"
	TAGGED_BUILDS_REPO_ROOT="${dir}" bash "${verifier}" \
		>"${tmp_root}/gate.out" 2>"${tmp_root}/gate.err"
}

expect_pass() {
	local dir="$1" what="$2"
	if run_gate "${dir}"; then
		note "PASS ${what}"
		return 0
	fi
	fail "${what}: expected exit 0"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
	sed -n '1,40p' "${tmp_root}/gate.err" >&2
}

expect_fail() {
	local dir="$1" what="$2" needle="$3"
	if run_gate "${dir}"; then
		fail "${what}: expected a non-zero exit"
		sed -n '1,40p' "${tmp_root}/gate.out" >&2
		return 0
	fi
	if ! rg -q -- "${needle}" "${tmp_root}/gate.out"; then
		fail "${what}: expected the report to name ${needle}"
		sed -n '1,40p' "${tmp_root}/gate.out" >&2
		return 0
	fi
	note "PASS ${what}"
}

clean="$(init_module clean \
	"single_tagged_test.go@@tag_one@@func UsesHelperOne() int { return Helper() }" \
	"compound_tagged_test.go@@tag_one && tag_two@@func UsesHelperTwo() int { return Helper() }" \
	"negated_test.go@@!tag_one@@func UsesHelperThree() int { return Helper() }")"
expect_pass "${clean}" "a package whose tagged files all compile"

# The gate has to report what it compiled AND what it did not, or a run that
# compiled nothing reads exactly like a clean one.
if ! rg -q 'vetted 2 build configuration\(s\), skipped 1' "${tmp_root}/gate.out"; then
	fail "expected the clean run to report two vetted configurations and one skip"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi
# A negated constraint must not have its own tag enabled -- turning it on would
# exclude the file. The default build already compiles it, so it is a skip.
if ! rg -q 'SKIP.*\[!tag_one\].*no selectable tags' "${tmp_root}/gate.out"; then
	fail "expected !tag_one to be skipped rather than enabled"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi

broken_single="$(init_module broken_single \
	"single_tagged_test.go@@tag_one@@func UsesHelperOne() int { return MissingHelper() }" \
	"compound_tagged_test.go@@tag_one && tag_two@@func UsesHelperTwo() int { return Helper() }")"
expect_fail "${broken_single}" "a break behind a single-tag constraint" 'FAIL'

broken_compound="$(init_module broken_compound \
	"single_tagged_test.go@@tag_one@@func UsesHelperOne() int { return Helper() }" \
	"compound_tagged_test.go@@tag_one && tag_two@@func UsesHelperTwo() int { return MissingHelper() }")"
expect_fail "${broken_compound}" "a break behind a compound && constraint" 'tag_one,tag_two'

# An `||` alternation gets one run per alternative. Enabling every alternative
# at once is not what the constraint means, and where the alternatives each
# define the same symbol -- the shape cmd/reducer's perf5854 files have -- it
# does not compile, so the gate would report a break of its own making.
alternation="$(init_module alternation \
	"head_test.go@@variant_head@@func Variant() string { return \"head\" }" \
	"main_test.go@@variant_main@@func Variant() string { return \"main\" }" \
	"either_test.go@@variant_head || variant_main@@func UsesVariant() string { return Variant() }")"
expect_pass "${alternation}" "an || alternation vetted one alternative at a time"
if ! rg -q 'tags=variant_head$' "${tmp_root}/gate.out" ||
	! rg -q 'tags=variant_main$' "${tmp_root}/gate.out"; then
	fail "expected the alternation to be vetted once per alternative"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi
if rg -q 'tags=variant_head,variant_main' "${tmp_root}/gate.out"; then
	fail "the alternation was vetted with both alternatives enabled at once"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi

# Three alternatives, so a split that collapses cannot hide behind "two happens
# to be right". This is the F8d-3 guard: the split was `sed 's/||/\n/g'`, whose
# `\n` is a GNU extension -- on a sed that inserts a literal `n`, the whole
# alternation becomes one token that still passes the identifier check, vets
# trivially, and reports PASS having compiled nothing.
triple="$(init_module triple \
	"one_test.go@@variant_one@@func Pick() int { return 1 }" \
	"two_test.go@@variant_two@@func Pick() int { return 2 }" \
	"three_test.go@@variant_three@@func Pick() int { return 3 }" \
	"any_test.go@@variant_one || variant_two || variant_three@@func UsesPick() int { return Pick() }")"
expect_pass "${triple}" "a three-way alternation vetted once per alternative"
for want in variant_one variant_two variant_three; do
	if ! rg -q "tags=${want}\$" "${tmp_root}/gate.out"; then
		fail "expected the three-way alternation to be vetted with tags=${want}"
		sed -n '1,40p' "${tmp_root}/gate.out" >&2
	fi
done
if rg -q 'tags=variant_onenvariant_two' "${tmp_root}/gate.out"; then
	fail "the alternation collapsed into one token -- the split is not splitting"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi

# A constraint the gate cannot parse is a FAIL, never a SKIP and never a PASS.
# `tag_one ||` has a dangling alternative: the split yields one non-empty
# alternative where the `||` promises at least two.
malformed="$(init_module malformed \
	"dangling_test.go@@tag_one ||@@func Dangling() int { return Helper() }")"
expect_fail "${malformed}" "a constraint that does not parse" 'ERROR'
if ! rg -q 'alternation split produced 1 alternative' "${tmp_root}/gate.out"; then
	fail "expected the dangling alternation to be named as a parse failure"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi

# A GOOS term cannot be selected with -tags: forcing one pulls two copies of the
# standard library's platform files into the same build and fails inside
# internal/goos, which would read as a break in the package under test.
platform="$(init_module platform \
	"windows_test.go@@windows@@func WindowsOnly() int { return Helper() }")"
expect_pass "${platform}" "a GOOS-gated constraint is skipped, not forced"
if ! rg -q 'SKIP.*\[windows\].*platform-gated' "${tmp_root}/gate.out"; then
	fail "expected the windows constraint to be reported as platform-gated"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi

# A negated GROUP is not a negated tag. `!(tag_a || tag_b)` builds the file when
# BOTH tags are off, and the gate used to flatten the parentheses to spaces
# first, turning it into `! tag_a || tag_b`: the `!` bound to the first term
# only, so it dropped `!tag_a` as a negation, ran `-tags tag_b`, and answered
# SKIP plus PASS. Neither run compiled the file. The break in the fixture is
# what makes the assertion honest -- a gate that reported PASS here would be
# reporting it over a package that does not build.
negated_group="$(init_module negated_group \
	"neg_group_test.go@@!(tag_a || tag_b)@@func Broken() int { return MissingHelper() }")"
expect_fail "${negated_group}" "a negated parenthesised group" 'parenthesised group'
if rg -q '^PASS' "${tmp_root}/gate.out"; then
	fail "a negated group produced a PASS; nothing compiled that file"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi

# A mixed constraint used to be a SKIP with an honest reason. On a blocking gate
# a SKIP is still a green run over a file nothing compiled, so it is an ERROR.
mixed_group="$(init_module mixed_group \
	"mixed_test.go@@tag_a && (tag_b || tag_c)@@func Broken() int { return MissingHelper() }")"
expect_fail "${mixed_group}" "a mixed && / || constraint with a group" 'parenthesised group'

# The same mixture without parentheses takes the other arm.
mixed_flat="$(init_module mixed_flat \
	"mixed_flat_test.go@@tag_a && tag_b || tag_c@@func Broken() int { return MissingHelper() }")"
expect_fail "${mixed_flat}" "a mixed && / || constraint without a group" 'mixes && and ||'

# A bare GOARCH is platform-gated too, and `386` is the one that is not a legal
# Go identifier -- so it only reaches the platform arm if that arm is consulted
# first. It used to be reported as an unrecognized term and fail the run.
arch="$(init_module arch \
	"i386_test.go@@386@@func ThirtyTwoBitOnly() int { return Helper() }")"
expect_pass "${arch}" "a bare GOARCH is skipped, not called unrecognized"
if ! rg -q 'SKIP.*\[386\].*platform-gated' "${tmp_root}/gate.out"; then
	fail "expected 386 to be reported as platform-gated"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi

# A project tag that merely LOOKS like a GOARCH must be vetted, not skipped. The
# platform list carried `mips*` once, so `mipsmock` matched it, was reported
# platform-gated, and its file was never compiled -- "vetted 0", exit 0, over a
# package that does not build. The break in the fixture is what makes this
# assertion honest.
archlookalike="$(init_module archlookalike \
	"mipsmock_test.go@@mipsmock@@func Broken() int { return MissingHelper() }")"
expect_fail "${archlookalike}" "a tag that only looks like a GOARCH" 'tags=mipsmock'
if rg -q 'SKIP.*platform-gated' "${tmp_root}/gate.out"; then
	fail "mipsmock was classified platform-gated; the arch list is matching a prefix"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi

# The real GOARCH the lookalike shadows still skips, so the fix narrowed the
# match rather than removing it.
archreal="$(init_module archreal \
	"mips64le_test.go@@mips64le@@func MipsOnly() int { return Helper() }")"
expect_pass "${archreal}" "a real GOARCH still skips"
if ! rg -q 'SKIP.*\[mips64le\].*platform-gated' "${tmp_root}/gate.out"; then
	fail "expected mips64le to be reported as platform-gated"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi

# A package with no tagged files at all is not a failure, but it must say so
# rather than exiting 0 silently.
empty="$(init_module empty)"
expect_pass "${empty}" "a package with no build constraints"
if ! rg -q 'has no //go:build constraints' "${tmp_root}/gate.out"; then
	fail "expected the empty run to say it found no constraints"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi

# A package path that does not exist is an operator error, not a pass.
missing="$(init_module missing)"
if TAGGED_BUILDS_REPO_ROOT="${missing}" bash "${verifier}" ./internal/nope \
	>"${tmp_root}/gate.out" 2>"${tmp_root}/gate.err"; then
	fail "expected a nonexistent package path to fail"
else
	note "PASS a nonexistent package path is refused"
fi

# Seeded RED/GREEN proofs for tagged-vet-cache and multi-package batching:
# 1. A go vet analyzer diagnostic (not a compile error) in a tagged file still
#    FAILS -- proves VetxOnly == false target packages are never skipped.
vet_diag="$(init_module vet_diag \
	"printf_bad_test.go@@tag_vet_diag@@import \"fmt\"
func BadPrintf() { fmt.Printf(\"%d\", \"not-an-int\") }")"
expect_fail "${vet_diag}" "a go vet printf diagnostic in a tagged file still fails" 'tags=tag_vet_diag'
if ! rg -q 'Printf format %d has arg' "${tmp_root}/gate.err"; then
	fail "expected go vet printf diagnostic on stderr"
	sed -n '1,40p' "${tmp_root}/gate.err" >&2
fi

# 2. A dependency whose tagged file adds a printf wrapper invalidates the
#    cached .vetx when switching tags -- proves transitive .vetx caching never
#    causes false greens when a tag changes a dependency's exported facts.
cross_dir="${tmp_root}/cross_vetx"
mkdir -p "${cross_dir}/go/internal/dep" "${cross_dir}/go/internal/query"
printf 'module example.invalid/tagged\n\ngo 1.22\n' >"${cross_dir}/go/go.mod"
printf 'package dep\n\nfunc Plain() int { return 1 }\n' >"${cross_dir}/go/internal/dep/dep.go"
printf '//go:build tag_printf\n\npackage dep\n\nimport "fmt"\n\nfunc Wrapf(format string, args ...any) { fmt.Printf(format, args...) }\n' \
	>"${cross_dir}/go/internal/dep/dep_printf.go"
printf 'package query\n\nimport "example.invalid/tagged/internal/dep"\n\nfunc Base() int { return dep.Plain() }\n' \
	>"${cross_dir}/go/internal/query/plain.go"
printf '//go:build tag_other\n\npackage query\n\nimport "example.invalid/tagged/internal/dep"\n\nfunc Other() int { return dep.Plain() }\n' \
	>"${cross_dir}/go/internal/query/other_test.go"
printf '//go:build tag_printf\n\npackage query\n\nimport "example.invalid/tagged/internal/dep"\n\nfunc BadWrap() { dep.Wrapf("%%d", "not-an-int") }\n' \
	>"${cross_dir}/go/internal/query/printf_test.go"
expect_fail "${cross_dir}" "a cross-package tagged printf-wrapper diagnostic invalidates .vetx cache" 'FAIL  ./internal/query  \[tag_printf\]  tags=tag_printf'
if ! rg -q 'PASS  \./internal/query  \[tag_other\]  tags=tag_other' "${tmp_root}/gate.out"; then
	fail "expected tag_other to pass before tag_printf failed"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
fi
if ! rg -q 'Wrapf format %d has arg' "${tmp_root}/gate.err"; then
	fail "expected cross-package Wrapf printf diagnostic on stderr"
	sed -n '1,40p' "${tmp_root}/gate.err" >&2
fi

# 3. Multi-package batching with a shared tag: when one package passes and one
#    fails, fallback reports PASS for the clean package, FAIL for the broken
#    package, preserves exact counts, and exits non-zero.
batch_dir="${tmp_root}/shared_batch"
mkdir -p "${batch_dir}/go/internal/alpha" "${batch_dir}/go/internal/beta"
printf 'module example.invalid/tagged\n\ngo 1.22\n' >"${batch_dir}/go/go.mod"
printf 'package alpha\n\nfunc OK() int { return 1 }\n' >"${batch_dir}/go/internal/alpha/plain.go"
printf '//go:build shared_tag\n\npackage alpha\n\nfunc UseOK() int { return OK() }\n' \
	>"${batch_dir}/go/internal/alpha/tagged_test.go"
printf 'package beta\n\nfunc OK() int { return 1 }\n' >"${batch_dir}/go/internal/beta/plain.go"
printf '//go:build shared_tag\n\npackage beta\n\nfunc UseBroken() int { return MissingHelper() }\n' \
	>"${batch_dir}/go/internal/beta/tagged_test.go"
if TAGGED_BUILDS_REPO_ROOT="${batch_dir}" bash "${verifier}" ./internal/alpha ./internal/beta \
	>"${tmp_root}/gate.out" 2>"${tmp_root}/gate.err"; then
	fail "shared-tag batch with one broken package: expected non-zero exit"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
else
	if ! rg -q '^PASS  \./internal/alpha  \[shared_tag\]  tags=shared_tag$' "${tmp_root}/gate.out" ||
		! rg -q '^FAIL  \./internal/beta  \[shared_tag\]  tags=shared_tag$' "${tmp_root}/gate.out" ||
		! rg -q 'vetted 2 build configuration\(s\), skipped 0, across 2 package path\(s\)' "${tmp_root}/gate.out"; then
		fail "shared-tag batch fallback did not preserve exact per-package PASS/FAIL and counts"
		sed -n '1,40p' "${tmp_root}/gate.out" >&2
	else
		note "PASS shared-tag multi-package batch fallback reports per-package PASS and FAIL"
	fi
fi

# Clean multi-package batch with a shared tag passes in one batched go vet call.
printf '//go:build shared_tag\n\npackage beta\n\nfunc UseFixed() int { return OK() }\n' \
	>"${batch_dir}/go/internal/beta/tagged_test.go"
if TAGGED_BUILDS_REPO_ROOT="${batch_dir}" bash "${verifier}" ./internal/alpha ./internal/beta \
	>"${tmp_root}/gate.out" 2>"${tmp_root}/gate.err"; then
	if ! rg -q '^PASS  \./internal/alpha  \[shared_tag\]  tags=shared_tag$' "${tmp_root}/gate.out" ||
		! rg -q '^PASS  \./internal/beta  \[shared_tag\]  tags=shared_tag$' "${tmp_root}/gate.out" ||
		! rg -q 'vetted 2 build configuration\(s\), skipped 0, across 2 package path\(s\)' "${tmp_root}/gate.out"; then
		fail "clean shared-tag batch did not preserve exact PASS lines and counts"
		sed -n '1,40p' "${tmp_root}/gate.out" >&2
	else
		note "PASS clean shared-tag multi-package batch passes both packages"
	fi
else
	fail "clean shared-tag multi-package batch: expected exit 0"
	sed -n '1,40p' "${tmp_root}/gate.out" >&2
	sed -n '1,40p' "${tmp_root}/gate.err" >&2
fi

if [[ ${failures} -ne 0 ]]; then
	printf 'test-verify-tagged-builds: %d assertion(s) failed\n' "${failures}" >&2
	exit 1
fi
printf 'test-verify-tagged-builds: OK\n'

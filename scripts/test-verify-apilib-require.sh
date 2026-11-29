#!/usr/bin/env bash
#
# test-verify-apilib-require.sh - seeded RED/GREEN proof for
# scripts/verify-apilib-require.sh (#11744).
#
# Each case builds a scratch git repository with a go/go.mod, a parent source
# file that references apilibadmin.DeltaUnion* names, and go/apilib tags. The
# clean case passes; each planted drift must fail with its own message, so a
# validator that always passes or never checks a rule is caught:
#
#   stale require          v0.1.0 required, v0.4.0 is the latest tag
#   unpublished require    require is ahead of every tag
#   missing names          require equals the latest tag but its tree lacks
#                          the DeltaUnion names the parent references
#   pseudo-version         not a release tag
#   no tags                a clone without the go/apilib/* tags
#   no / duplicate require zero or two apilib requires
#   version ordering       v0.10.0 beats v0.9.0 (numeric, not lexical)
#   pre-release tag        ignored when picking the latest
#
# Run against the real tree, the validator must pass.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
validator="${repo_root}/scripts/verify-apilib-require.sh"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}"' EXIT

PASS=0
FAIL=0
record_pass() { PASS=$((PASS + 1)); printf 'ok - %s\n' "$1"; }
record_fail() { FAIL=$((FAIL + 1)); printf 'not ok - %s\n' "$1" >&2; }

[[ -f "${validator}" ]] || { printf 'not ok - missing %s\n' "${validator}" >&2; exit 1; }
bash -n "${validator}" || { printf 'not ok - syntax error in validator\n' >&2; exit 1; }

git_q() { git -C "$1" -c user.name=t -c user.email=t@example.invalid -c commit.gpgsign=false -c tag.gpgsign=false "${@:2}"; }

# new_repo <name> <require-line-body> prints the scratch repo path. The parent
# source references one DeltaUnion name.
new_repo() {
	local dir="${tmp_root}/$1"
	mkdir -p "${dir}/go/internal/q" "${dir}/go/apilib/admin"
	git init -q "${dir}"
	printf 'module github.com/eshu-hq/eshu/go\n\ngo 1.26\n\nrequire (\n%s\n)\n\nreplace github.com/eshu-hq/eshu/go/apilib => ./apilib\n' "$2" >"${dir}/go/go.mod"
	printf 'package q\n\nimport apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"\n\nvar _ apilibadmin.DeltaUnionExpectation\n' >"${dir}/go/internal/q/q.go"
	printf '%s' "${dir}"
}

# tag_apilib <repo> <version> <with-names:yes|no> commits an apilib tree and
# tags it go/apilib/<version>.
tag_apilib() {
	local dir="$1" version="$2" names="$3"
	if [[ "${names}" == yes ]]; then
		printf 'package admin\n\n// DeltaUnionExpectation is one expected repo.\ntype DeltaUnionExpectation struct{}\n// %s\n' "${version}" >"${dir}/go/apilib/admin/deltaunion.go"
	else
		printf 'package admin\n\n// %s\n' "${version}" >"${dir}/go/apilib/admin/deltaunion.go"
	fi
	git_q "${dir}" add -A
	git_q "${dir}" commit -q -m "apilib ${version}"
	git_q "${dir}" tag "go/apilib/${version}"
}

# expect <label> <want-exit> <needle-or-empty> <repo>
expect() {
	local label="$1" want="$2" needle="$3" dir="$4" out rc=0
	out="$(bash "${validator}" --repo-root "${dir}" 2>&1)" || rc=$?
	if [[ "${rc}" -ne "${want}" ]]; then
		record_fail "${label}: exit ${rc}, want ${want} (output: ${out})"
	elif [[ -n "${needle}" && "${out}" != *"${needle}"* ]]; then
		record_fail "${label}: output missing '${needle}' (output: ${out})"
	else
		record_pass "${label}"
	fi
}

mod=$'\tgithub.com/eshu-hq/eshu/go/apilib '

# clean
d="$(new_repo clean "${mod}v0.4.0")"
tag_apilib "${d}" v0.1.0 no
tag_apilib "${d}" v0.4.0 yes
expect "clean: require equals latest tag" 0 "ok" "${d}"

# stale require (the #11744 break)
d="$(new_repo stale "${mod}v0.1.0")"
tag_apilib "${d}" v0.1.0 no
tag_apilib "${d}" v0.4.0 yes
expect "stale require fails naming the latest tag" 1 "latest published tag is go/apilib/v0.4.0" "${d}"

# require ahead of every tag
d="$(new_repo ahead "${mod}v0.5.0")"
tag_apilib "${d}" v0.4.0 yes
expect "unpublished require fails" 1 "latest published tag is go/apilib/v0.4.0" "${d}"

# latest tag lacks the names the parent uses
d="$(new_repo nonames "${mod}v0.2.0")"
tag_apilib "${d}" v0.1.0 no
tag_apilib "${d}" v0.2.0 no
expect "tag without DeltaUnion names fails" 1 "does not define DeltaUnionExpectation" "${d}"

# pseudo-version
d="$(new_repo pseudo "${mod}v0.4.1-0.20261128000000-abcdef123456")"
tag_apilib "${d}" v0.4.0 yes
expect "pseudo-version fails" 1 "not a pseudo-version" "${d}"

# no tags in the clone
d="$(new_repo notags "${mod}v0.4.0")"
git_q "${d}" add -A
git_q "${d}" commit -q -m init
expect "missing tags fails with a fetch hint" 1 "fetch them first" "${d}"

# no require at all
d="$(new_repo norequire "")"
tag_apilib "${d}" v0.4.0 yes
expect "no apilib require fails" 1 "exactly one require" "${d}"

# duplicate require
d="$(new_repo dup "${mod}v0.4.0"$'\n'"${mod}v0.3.0")"
tag_apilib "${d}" v0.4.0 yes
expect "duplicate require fails" 1 "exactly one require" "${d}"

# numeric version ordering and pre-release tags
d="$(new_repo order "${mod}v0.10.0")"
tag_apilib "${d}" v0.9.0 yes
tag_apilib "${d}" v0.10.0 yes
tag_apilib "${d}" v0.11.0-rc.1 yes
expect "v0.10.0 beats v0.9.0 and a pre-release tag is ignored" 0 "ok" "${d}"

# vacuous name check
d="$(new_repo vacuous "${mod}v0.4.0")"
printf 'package q\n' >"${d}/go/internal/q/q.go"
tag_apilib "${d}" v0.4.0 yes
expect "parent without DeltaUnion references fails closed" 1 "vacuous" "${d}"

# real tree
rc=0
out="$(bash "${validator}" 2>&1)" || rc=$?
if [[ "${rc}" -eq 0 ]]; then
	record_pass "real tree passes"
else
	record_fail "real tree: exit ${rc} (output: ${out})"
fi

printf '%d passed, %d failed\n' "${PASS}" "${FAIL}"
[[ "${FAIL}" -eq 0 ]]

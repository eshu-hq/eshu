#!/usr/bin/env bash
#
# verify-apilib-require.sh - fail when the parent module's go/apilib require
# has drifted from the published apilib tags (#11744).
#
# go/go.mod requires github.com/eshu-hq/eshu/go/apilib and points it at
# ./apilib with a replace. A replace only applies inside its own module, so
# every module that imports the parent (go/coreserve, and eshu-api through it)
# resolves the REAL required version. A stale require therefore builds fine in
# the monorepo and breaks every downstream module (`undefined:
# apilibadmin.DeltaUnionExpectation` while go/go.mod still said v0.1.0).
#
# Three rules, all offline (the caller must have the go/apilib/* tags locally;
# CI fetches them in a step before this one):
#
#   1. go/go.mod carries exactly one apilib require, and it is a release tag
#      (vMAJOR.MINOR.PATCH), not a pseudo-version.
#   2. That version equals the highest published go/apilib/vX.Y.Z tag, so a
#      newer tag with the require left behind fails here.
#   3. The tagged tree defines every apilibadmin.DeltaUnion* name the parent
#      source (go/internal, go/cmd) references, so a require that matches the
#      latest tag but predates the names the parent uses still fails.
#
# Usage: verify-apilib-require.sh [--repo-root DIR]
# Exit 0 when consistent, 1 when any rule fails (one line per failure on
# stderr), 2 on a usage error.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/.." && pwd)"

usage() { printf 'usage: verify-apilib-require.sh [--repo-root DIR]\n' >&2; exit 2; }
case "${1:-}" in
	"") ;;
	--repo-root)
		[[ $# -eq 2 ]] || usage
		repo_root="$(cd "$2" && pwd)"
		;;
	*) usage ;;
esac

module="github.com/eshu-hq/eshu/go/apilib"
tag_prefix="go/apilib/"
gomod="${repo_root}/go/go.mod"
fail() { printf 'verify-apilib-require: %s\n' "$*" >&2; exit 1; }

[[ -f "${gomod}" ]] || fail "missing ${gomod}"

# Rule 1: exactly one apilib require, as a release tag. Comments and replace
# lines are not requires; a require is `<module> <version>` with an optional
# `require ` prefix.
requires="$(awk -v mod="${module}" '
	{ sub(/[[:space:]]*\/\/.*$/, "") }
	$1 == "replace" || $1 == "exclude" || $1 == "retract" { next }
	$1 == "require" && $2 == mod { print $3; next }
	$1 == mod && NF == 2 { print $2 }
' "${gomod}")"
require_count=0
[[ -z "${requires}" ]] || require_count="$(printf '%s\n' "${requires}" | wc -l | tr -d ' ')"
[[ "${require_count}" -eq 1 ]] \
	|| fail "go/go.mod must carry exactly one require of ${module}, found ${require_count}"
required="${requires}"
[[ "${required}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] \
	|| fail "go/go.mod requires ${module} ${required}: want a release tag vMAJOR.MINOR.PATCH, not a pseudo-version or pre-release"

# Rule 2: the highest published release tag. Pre-release tags are ignored.
latest="$(git -C "${repo_root}" tag --list "${tag_prefix}v*" \
	| sed "s#^${tag_prefix}##" \
	| { rg '^v[0-9]+\.[0-9]+\.[0-9]+$' || true; } \
	| sort -V | tail -n 1)"
[[ -n "${latest}" ]] \
	|| fail "no ${tag_prefix}vX.Y.Z tags in this clone; fetch them first (git fetch origin '+refs/tags/${tag_prefix}*:refs/tags/${tag_prefix}*')"
[[ "${required}" == "${latest}" ]] \
	|| fail "go/go.mod requires ${module} ${required} but the latest published tag is ${tag_prefix}${latest}; bump the require (dependents resolve the real version, the replace only helps this module)"

# Rule 3: every DeltaUnion name the parent references is defined at the tag.
source_dirs=()
for d in go/internal go/cmd; do
	[[ -d "${repo_root}/${d}" ]] && source_dirs+=("${repo_root}/${d}")
done
names=""
if [[ ${#source_dirs[@]} -gt 0 ]]; then
	names="$({ rg --no-filename --only-matching --glob '*.go' \
		'apilibadmin\.DeltaUnion[A-Za-z0-9_]*' "${source_dirs[@]}" || true; } \
		| sed 's/^apilibadmin\.//' | sort -u)"
fi
[[ -n "${names}" ]] \
	|| fail "found no apilibadmin.DeltaUnion* references under go/internal or go/cmd; the name check would be vacuous"

ref="${tag_prefix}${latest}"
missing=0
while IFS= read -r name; do
	if ! git -C "${repo_root}" grep -q -E \
		"^(type|func|var|const)[[:space:]]+${name}([^A-Za-z0-9_]|\$)|^[[:space:]]+${name}[[:space:]]+[=A-Za-z*\\[]" \
		"${ref}" -- "${tag_prefix}*.go" ':(exclude)*_test.go'; then
		printf 'verify-apilib-require: %s does not define %s, which the parent module references\n' "${ref}" "${name}" >&2
		missing=1
	fi
done <<<"${names}"
[[ "${missing}" -eq 0 ]] || exit 1

printf 'verify-apilib-require: ok (go/go.mod requires %s %s, the latest tag)\n' "${module}" "${required}"

#!/usr/bin/env bash
# Contract tests for scripts/ci/verify-go-race-weights.py: the dead-entry guard
# for specs/baselines/go-race-shard-weights.tsv and the exact-partition proof for
# the matrix resolve-go-race-scope.sh emits. Hermetic: no `go` binary, so it can
# run in test.yml's `changes` job before setup-go.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
verifier="${repo_root}/scripts/ci/verify-go-race-weights.py"
resolver="${repo_root}/scripts/ci/resolve-go-race-scope.sh"
real_weights="${repo_root}/specs/baselines/go-race-shard-weights.tsv"

pass=0
fail=0
ok() {
	printf 'ok - %s\n' "$1"
	pass=$((pass + 1))
}
bad() {
	printf 'NOT OK - %s\n' "$1" >&2
	fail=$((fail + 1))
}

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

full_json="$(bash "${resolver}" --event push | sed -n 's/^shards=//p')"

# expect_verdict <name> <want: pass|fail> <stderr-fragment-or-empty> <args...>
expect_verdict() {
	local name="$1" want="$2" fragment="$3"
	shift 3
	local rc=0 err
	err="$(python3 "${verifier}" "$@" 2>&1 >/dev/null)" || rc=$?
	if [[ "${want}" == pass && "${rc}" -eq 0 ]]; then
		ok "${name}"
	elif [[ "${want}" == fail && "${rc}" -ne 0 && "${err}" == *"${fragment}"* ]]; then
		ok "${name}"
	else
		bad "${name}: rc=${rc} want=${want} fragment='${fragment}' stderr=${err}"
	fi
}

# GREEN: the committed weights and the resolver's real full-mode matrix cover
# every live package under go/ and go/tools/ exactly once, and name no dead one.
expect_verdict "committed weights and full-mode matrix partition the live tree exactly" pass "" \
	--repo-root "${repo_root}" --shards-json "${full_json}"

# The topology is 6 main + 2 go/tools, each with its own explicit total.
if python3 - "${full_json}" <<'PY'; then
import json, sys
cells = json.loads(sys.argv[1])
by = {}
for c in cells:
    by.setdefault(c["module"], []).append(c)
assert {m: {c["total"] for c in v} for m, v in by.items()} == {"main": {6}, "tools": {2}}, by
assert [c["cell"] for c in cells] == list(range(1, 9)), cells
PY
	ok "resolver full mode is 6 main shards (total 6) + 2 tools shards (total 2), cells 1..8"
else
	bad "resolver full mode topology is not 6 main + 2 tools with explicit totals"
fi

# Seeded RED: a planted dead entry must fail closed and be named.
seeded="${tmp}/seeded.tsv"
cp "${real_weights}" "${seeded}"
printf 'github.com/eshu-hq/eshu/go/internal/deleted/long/gone\t99.00\n' >>"${seeded}"
expect_verdict "seeded dead main-module entry fails closed and is named" fail \
	"dead weight entry (no such package): github.com/eshu-hq/eshu/go/internal/deleted/long/gone" \
	--repo-root "${repo_root}" --weights "${seeded}" --shards-json "${full_json}"

cp "${real_weights}" "${seeded}"
printf 'github.com/eshu-hq/eshu/go/tools/internal/deleted/gone\t99.00\n' >>"${seeded}"
expect_verdict "seeded dead go/tools entry fails closed and is named" fail \
	"dead weight entry (no such package): github.com/eshu-hq/eshu/go/tools/internal/deleted/gone" \
	--repo-root "${repo_root}" --weights "${seeded}" --shards-json "${full_json}"

# A directory that exists but holds no .go files is not a package either.
mkdir -p "${tmp}/tree/go/internal/alpha" "${tmp}/tree/go/internal/docsonly" \
	"${tmp}/tree/go/tools/internal/beta" "${tmp}/tree/go/internal/alpha/testdata/x"
printf 'package alpha\n' >"${tmp}/tree/go/internal/alpha/a.go"
printf 'package x\n' >"${tmp}/tree/go/internal/alpha/testdata/x/x.go"
printf '# notes\n' >"${tmp}/tree/go/internal/docsonly/README.md"
printf 'package beta\n' >"${tmp}/tree/go/tools/internal/beta/b.go"
printf 'package gamma\n' >"${tmp}/tree/go/tools/internal/beta/gamma_test.go"
small_json='[{"cell":1,"module":"main","shard":1,"total":1},{"cell":2,"module":"tools","shard":1,"total":1}]'
printf 'github.com/eshu-hq/eshu/go/internal/alpha\t5.00\n' >"${tmp}/live.tsv"
expect_verdict "small tree with only live entries passes" pass "" \
	--repo-root "${tmp}/tree" --weights "${tmp}/live.tsv" --shards-json "${small_json}"
printf 'github.com/eshu-hq/eshu/go/internal/docsonly\t5.00\n' >"${tmp}/nopkg.tsv"
expect_verdict "entry for a directory with no .go files fails closed" fail \
	"dead weight entry (no such package): github.com/eshu-hq/eshu/go/internal/docsonly" \
	--repo-root "${tmp}/tree" --weights "${tmp}/nopkg.tsv" --shards-json "${small_json}"
printf 'github.com/eshu-hq/eshu/go/internal/alpha/testdata/x\t5.00\n' >"${tmp}/testdata.tsv"
expect_verdict "entry for a testdata directory fails closed" fail \
	"dead weight entry (no such package): github.com/eshu-hq/eshu/go/internal/alpha/testdata/x" \
	--repo-root "${tmp}/tree" --weights "${tmp}/testdata.tsv" --shards-json "${small_json}"

# Seeded RED: more shards than packages leaves an empty shard.
too_many='[{"cell":1,"module":"main","shard":1,"total":2},{"cell":2,"module":"main","shard":2,"total":2},{"cell":3,"module":"tools","shard":1,"total":1}]'
expect_verdict "a shard with no packages fails closed" fail "go shard 2/2 is empty" \
	--repo-root "${tmp}/tree" --weights "${tmp}/live.tsv" --shards-json "${too_many}"

# Seeded RED: malformed matrices.
expect_verdict "matrix with a tools shard missing fails closed" fail "matrix has no tools cells" \
	--repo-root "${tmp}/tree" --weights "${tmp}/live.tsv" \
	--shards-json '[{"cell":1,"module":"main","shard":1,"total":1}]'
expect_verdict "matrix whose total disagrees with its cell count fails closed" fail \
	"main cells must carry shard 1..1 and total=1" \
	--repo-root "${tmp}/tree" --weights "${tmp}/live.tsv" \
	--shards-json '[{"cell":1,"module":"main","shard":1,"total":8},{"cell":2,"module":"tools","shard":1,"total":1}]'
expect_verdict "matrix with duplicate cell numbers fails closed" fail "cell numbers must be unique" \
	--repo-root "${tmp}/tree" --weights "${tmp}/live.tsv" \
	--shards-json '[{"cell":1,"module":"main","shard":1,"total":1},{"cell":1,"module":"tools","shard":1,"total":1}]'
expect_verdict "matrix with an unknown module fails closed" fail "want main or tools" \
	--repo-root "${tmp}/tree" --weights "${tmp}/live.tsv" \
	--shards-json '[{"cell":1,"module":"changed","shard":1,"total":1}]'
expect_verdict "matrix with boolean shard fields fails closed" fail "must be integers" \
	--repo-root "${tmp}/tree" --weights "${tmp}/live.tsv" \
	--shards-json '[{"cell":true,"module":"main","shard":true,"total":true},{"cell":2,"module":"tools","shard":true,"total":true}]'
expect_verdict "matrix with string cell fails closed without TypeError" fail "must be integers" \
	--repo-root "${tmp}/tree" --weights "${tmp}/live.tsv" \
	--shards-json '[{"cell":"1","module":"main","shard":1,"total":1},{"cell":2,"module":"tools","shard":1,"total":1}]'
expect_verdict "matrix with missing shard fails closed without TypeError" fail "must be integers" \
	--repo-root "${tmp}/tree" --weights "${tmp}/live.tsv" \
	--shards-json '[{"cell":1,"module":"main","total":1},{"cell":2,"module":"tools","shard":1,"total":1}]'

printf '\n%d passed, %d failed\n' "${pass}" "${fail}"
[[ "${fail}" -eq 0 ]]

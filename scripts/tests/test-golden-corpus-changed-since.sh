#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source=scripts/lib/golden/corpus-changed-since.sh
source "${repo_root}/scripts/lib/golden/corpus-changed-since.sh"

fail() { printf 'test-golden-corpus-changed-since: %s\n' "$*" >&2; exit 1; }
die() { fail "$@"; }

case_root="$(mktemp -d -t golden-changed-since.XXXXXX)"
trap 'rm -rf "${case_root}"' EXIT
case_dir="${case_root}/hostile path [fixture]"
corpus_dir="${case_dir}/corpus"
fixture_dir="${corpus_dir}/supply-chain-demo-db/config"
mkdir -p "${fixture_dir}"
cp "${repo_root}/tests/fixtures/ecosystems/supply-chain-demo-db/config/freshness.cfg" \
	"${fixture_dir}/freshness.cfg"

mock_active_generation="generation:prior-1"
sql_log="${case_dir}/sql.log"
pg() {
	local sql="$1"
	printf '%s\n-- statement boundary --\n' "${sql}" >>"${sql_log}"
	if [[ "${sql}" == *"prior_keys AS"* ]]; then
		printf '2|1|1|superseded|1|0|13|4|0|0\n'
		return
	fi
	if [[ "${sql}" == *"SELECT active_generation_id"* ]]; then
		printf '%s\n' "${mock_active_generation}"
		return
	fi
	fail "unexpected SQL: ${sql}"
}

golden_changed_since_capture_prior
[[ "${golden_changed_since_prior_generation}" == "generation:prior-1" ]] ||
	fail "prior generation was not captured"
golden_changed_since_mutate_fixture
rg -q '^release_marker = "current"$' "${fixture_dir}/freshness.cfg" ||
	fail "staged fixture mutation is missing"

mock_active_generation="generation:current-2"
golden_changed_since_validate_current
if rg -qi 'md5\(' "${sql_log}"; then
    fail "golden changed-since SQL still invokes FIPS-incompatible MD5"
fi
hash_call_count="$(rg -o 'sha256\(' "${sql_log}" | wc -l | tr -d ' ')"
[[ "${hash_call_count}" == "2" ]] || fail "golden changed-since SQL hashes each generation more than once (${hash_call_count} calls)"
# The oracle must classify with the same digest input and reducer-kind
# exclusion as the get_changed_since statement (#7127). Those fragments are
# generated from the Go constants, so assert the SQL the oracle sent carries
# them, read from the generated file rather than typed here.
(
	# shellcheck source=scripts/lib/golden/corpus-changed-since-sql-fragments.sh
	. "${repo_root}/scripts/lib/golden/corpus-changed-since-sql-fragments.sh"
	[[ -n "${golden_changed_since_digest_input}" && -n "${golden_changed_since_exclude_reducer_kinds}" ]] ||
		fail "generated SQL fragments file defines no fragments"
	digest_uses="$(rg -Fo -- "sha256(convert_to((${golden_changed_since_digest_input})::text, 'UTF8'))" "${sql_log}" | wc -l | tr -d ' ')"
	[[ "${digest_uses}" == "2" ]] ||
		fail "oracle digest does not use the shared payload digest input in both generations (${digest_uses} of 2)"
	exclusion_uses="$(rg -Fo -- "AND ${golden_changed_since_exclude_reducer_kinds}" "${sql_log}" | wc -l | tr -d ' ')"
	[[ "${exclusion_uses}" == "3" ]] ||
		fail "oracle does not exclude reducer-derived kinds on prior, current and tombstone scans (${exclusion_uses} of 3)"
	[[ "$(rg -c 'FROM fact_records' "${sql_log}")" == "3" ]] ||
		fail "oracle scans fact_records a different number of times than the exclusion covers"
)
[[ "${golden_changed_since_current_generation}" == "generation:current-2" ]] ||
	fail "current generation was not captured"
[[ "${golden_changed_since_facts_added_count:-}" == "0" ]] || fail "facts added count was not captured"
[[ "${golden_changed_since_facts_updated_count:-}" == "13" ]] || fail "facts updated count was not captured"
[[ "${golden_changed_since_facts_unchanged_count:-}" == "4" ]] || fail "facts unchanged count was not captured"
[[ "${golden_changed_since_facts_retired_count:-}" == "0" ]] || fail "facts retired count was not captured"
[[ "${golden_changed_since_facts_superseded_count:-}" == "0" ]] || fail "facts superseded count was not captured"

input_snapshot="${case_dir}/prior transform.json"
output_snapshot="${case_dir}/changed since.json"
second_output="${case_dir}/changed since second.json"
jq '
  .composition_marker = "preserved"
  | .query_shapes.mcp.get_changed_since = {
      arguments: {
        scope_id: "git-repository-scope:repository:r_b11b6e25",
        since_generation_id: "__runtime_changed_since_prior_generation__",
        sample_limit: 10
      },
      required_json_values: {
        since_generation_id: "__runtime_changed_since_prior_generation__",
        current_active_generation_id: "__runtime_changed_since_current_generation__"
      },
      required_json_object_matches: {
        "categories[]": [{
          category: "facts",
          counts: {
            added: "__runtime_changed_since_facts_added_count__",
            updated: "__runtime_changed_since_facts_updated_count__",
            unchanged: "__runtime_changed_since_facts_unchanged_count__",
            retired: "__runtime_changed_since_facts_retired_count__",
            superseded: "__runtime_changed_since_facts_superseded_count__"
          }
        }]
      }
    }
' "${repo_root}/testdata/golden/e2e-20repo-snapshot.json" >"${input_snapshot}"
golden_changed_since_compose_snapshot "${input_snapshot}" "${output_snapshot}"
golden_changed_since_compose_snapshot "${input_snapshot}" "${second_output}"
cmp -s "${output_snapshot}" "${second_output}" || fail "runtime composition is not deterministic"
jq -e '
  .composition_marker == "preserved"
  and .query_shapes.mcp.get_changed_since.arguments.since_generation_id == "generation:prior-1"
  and .query_shapes.mcp.get_changed_since.required_json_values.since_generation_id == "generation:prior-1"
  and .query_shapes.mcp.get_changed_since.required_json_values.current_active_generation_id == "generation:current-2"
  and .query_shapes.mcp.get_changed_since.required_json_object_matches["categories[]"][0].counts == {
    added: 0,
    updated: 13,
    unchanged: 4,
    retired: 0,
    superseded: 0
  }
' "${output_snapshot}" >/dev/null || fail "runtime composition lost a prior transform or generation ID"

if rg -ni '\b(insert|update|delete|merge|truncate|create|alter|drop)\b' "${sql_log}" >/dev/null; then
	fail "leaf helper issued mutating SQL"
fi

hostile_multi_row_prior() {
	pg() { printf 'generation:a\ngeneration:b\n'; }
	golden_changed_since_capture_prior
}

hostile_unsafe_generation_id() {
	pg() { printf '%s\n' "generation:'unsafe"; }
	golden_changed_since_capture_prior
}

hostile_repeat_mutation() {
	golden_changed_since_mutate_fixture
}

hostile_missing_sentinel() {
	local missing_snapshot="${case_dir}/missing.json"
	golden_changed_since_prior_generation="prior"
	golden_changed_since_current_generation="current"
	jq 'del(.query_shapes.mcp.get_changed_since.arguments.since_generation_id)' \
		"${input_snapshot}" >"${missing_snapshot}"
	golden_changed_since_compose_snapshot "${missing_snapshot}" "${case_dir}/unused.json"
}

hostile_non_numeric_counts() {
	golden_changed_since_prior_generation="generation:prior"
	pg() {
		if [[ "$1" == *"prior_keys AS"* ]]; then
			printf '2|1|1|superseded|1|0|not-a-count|4|0|0\n'
		else
			printf 'generation:current\n'
		fi
	}
	golden_changed_since_validate_current
}

hostile_updated_sample_overflow() {
	golden_changed_since_prior_generation="generation:prior"
	pg() {
		if [[ "$1" == *"prior_keys AS"* ]]; then
			printf '2|1|1|superseded|1|0|201|4|0|0\n'
		else
			printf 'generation:current\n'
		fi
	}
	golden_changed_since_validate_current
}

assert_subprocess_fails() {
	local name="$1" case_function="$2"
	if ("${case_function}"); then
		fail "hostile case unexpectedly passed: ${name}"
	fi
}

assert_subprocess_fails "multi-row prior" hostile_multi_row_prior
assert_subprocess_fails "unsafe generation id" hostile_unsafe_generation_id
assert_subprocess_fails "repeat mutation" hostile_repeat_mutation
assert_subprocess_fails "missing sentinel" hostile_missing_sentinel
assert_subprocess_fails_with_message() {
	local name="$1" case_function="$2" expected="$3" output
	if output="$("${case_function}" 2>&1)"; then
		fail "hostile case unexpectedly passed: ${name}"
	fi
	if ! rg -Fq -- "${expected}" <<<"${output}"; then
		fail "hostile case failed for the wrong reason: ${name}: ${output}"
	fi
}

assert_subprocess_fails_with_message "non-numeric facts count" hostile_non_numeric_counts \
	"repository facts updated count must be one non-negative integer"
assert_subprocess_fails_with_message "updated sample overflow" hostile_updated_sample_overflow \
	"repository facts updated count must fit the bounded sample"

lib_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/../lib" && pwd)"
bash -n "${lib_dir}/golden/corpus-readiness.sh"
if rg -q 'graph_service.*nornicdb' "${lib_dir}/golden/corpus-readiness.sh"; then
	fail "golden-corpus-readiness.sh still branches on retired nornicdb service"
fi
bash -n "${lib_dir}/common/graph-rebuild-runtime.sh"
if ! rg -q '/db/neo4j/tx/commit' "${lib_dir}/common/graph-rebuild-runtime.sh"; then
	fail "graph_rebuild_runtime.sh must query Neo4j /db/neo4j/tx/commit"
fi
bash -n "${lib_dir}/golden/corpus-changed-since-sql-fragments.sh"
if ! rg -Fq 'go/internal/storage/postgres/status/store/changed_since_sql.go' "${lib_dir}/golden/corpus-changed-since-sql-fragments.sh"; then
	fail "golden-corpus-changed-since-sql-fragments.sh must cite go/internal/storage/postgres/status/store/changed_since_sql.go"
fi

printf 'PASS: golden repository changed-since leaf helper\n'

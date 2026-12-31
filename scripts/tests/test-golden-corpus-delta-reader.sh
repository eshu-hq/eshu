#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# test-golden-corpus-delta-reader.sh — static contract for the #10022
# delta-reader leg, sourced by scripts/tests/test-verify-golden-corpus-gate.sh.
# Requires: repo_root, script (the orchestrator path), snapshot, and fail().
# shellcheck disable=SC2154,SC2016

delta_reader_lib="${repo_root}/scripts/lib/golden/corpus-delta-reader.sh"
[[ -f "${delta_reader_lib}" ]] || fail "missing delta-reader lib: ${delta_reader_lib}"
bash -n "${delta_reader_lib}" || fail "golden-corpus-delta-reader.sh has a syntax error"

# The leg is wired at all three points; dropping any one makes the
# delta-readers phase fail its stage check or never run.
for delta_reader_call in golden_delta_reader_collect_full golden_delta_reader_run_delta_leg \
	"build_bin ingester" "delta-union,delta-readers"; do
	rg --fixed-strings --quiet -- "${delta_reader_call}" "${script}" \
		|| fail "orchestrator must call ${delta_reader_call} (#10022 delta-reader leg)"
done
# The full is collected after the first drain and before the maintenance
# passes: a new repository changes the repository catalog, so only a
# corpus-wide maintenance pass publishes its backward evidence, and a full
# collected earlier wedges the first drain (catalog_changed).
delta_reader_first_drain_line="$(rg --line-number --fixed-strings -- 'die "first drain pass failed"' "${script}" | cut -d: -f1)"
delta_reader_collect_line="$(rg --line-number '^golden_delta_reader_collect_full' "${script}" | cut -d: -f1)"
delta_reader_maintenance_line="$(rg --line-number '^run_maintenance_drain_cycles' "${script}" | cut -d: -f1)"
[[ -n "${delta_reader_first_drain_line}" && -n "${delta_reader_collect_line}" && -n "${delta_reader_maintenance_line}" &&
	"${delta_reader_collect_line}" -gt "${delta_reader_first_drain_line}" &&
	"${delta_reader_collect_line}" -lt "${delta_reader_maintenance_line}" ]] \
	|| fail "golden_delta_reader_collect_full must run after the first drain and before run_maintenance_drain_cycles"
# The delta leg runs after the graph_query window opens and brackets itself
# out of it, so its syncs and drain are never billed to api/mcp startup.
delta_reader_window_line="$(rg --line-number --fixed-strings -- 'phase_graph_query_start="${pipeline_end}"' "${script}" | cut -d: -f1)"
delta_reader_leg_line="$(rg --line-number '^golden_delta_reader_run_delta_leg' "${script}" | cut -d: -f1)"
[[ -n "${delta_reader_window_line}" && -n "${delta_reader_leg_line}" && "${delta_reader_leg_line}" -gt "${delta_reader_window_line}" ]] \
	|| fail "golden_delta_reader_run_delta_leg must run after phase_graph_query_start is set"
for delta_reader_stamp in 'phase_graph_query_excluded_starts+=("$(date +%s)")' 'phase_graph_query_excluded_ends+=("$(date +%s)")'; do
	[[ "$(rg --count --fixed-strings -- "${delta_reader_stamp}" "${delta_reader_lib}")" == "1" ]] \
		|| fail "golden_delta_reader_run_delta_leg must carry exactly one ${delta_reader_stamp}"
done

# The lib's scope id, the snapshot's scope and repository ids, and the id
# CanonicalRepositoryID derives from the synthesized remote must agree, or the
# phase reads an empty scope and fails as vacuous.
delta_reader_slug="$(rg --only-matching --replace '$1' '^golden_delta_reader_slug="([^"]+)"' "${delta_reader_lib}")"
delta_reader_lib_scope="$(rg --only-matching --replace '$1' '^golden_delta_reader_scope_id="([^"]+)"' "${delta_reader_lib}")"
delta_reader_hash="$(printf '%s' "https://github.com/${delta_reader_slug}" | shasum -a 1 | cut -c1-8)"
delta_reader_repo_id="repository:r_${delta_reader_hash}"
[[ "${delta_reader_lib_scope}" == "git-repository-scope:${delta_reader_repo_id}" ]] \
	|| fail "delta-reader lib scope ${delta_reader_lib_scope} does not match the ${delta_reader_slug} remote id ${delta_reader_repo_id}"
[[ "$(jq -er '.graph.delta_reader_assertions.scope_id' "${snapshot}")" == "${delta_reader_lib_scope}" ]] \
	|| fail "B-12 delta_reader_assertions.scope_id must equal the lib's ${delta_reader_lib_scope}"
[[ "$(jq -er '.graph.delta_reader_assertions.repository_id' "${snapshot}")" == "${delta_reader_repo_id}" ]] \
	|| fail "B-12 delta_reader_assertions.repository_id must equal ${delta_reader_repo_id}"

# The delta must stay a small change under the cumulative-delta growth
# valve (touched < 0.5 of the base's tracked files), or the second sync takes
# a full snapshot and the delta stage fails.
delta_reader_base_files="$(rg --files --hidden "${repo_root}/tests/fixtures/golden_delta_union/base" | wc -l)"
delta_reader_delta_files="$(rg --files --hidden "${repo_root}/tests/fixtures/golden_delta_union/delta" | wc -l)"
(( delta_reader_delta_files * 2 < delta_reader_base_files )) \
	|| fail "delta-reader delta/ touches ${delta_reader_delta_files} of ${delta_reader_base_files} base files; it must stay under half"

# The leg must assert stage full on the converged base BEFORE it commits and
# syncs the delta: a later or missing full-stage check lets an expected_failure
# marker pass an edge no generation produced. Line numbers are read inside the
# leg's own function body so a call elsewhere in the lib cannot satisfy it.
delta_reader_leg_body="$(awk '/^golden_delta_reader_run_delta_leg\(\) \{/{p=1} p{print NR": "$0} p&&/^\}/{exit}' "${delta_reader_lib}")"
# No match prints nothing (not an error), so the caller's check names the
# missing call instead of set -e exiting on rg's status.
delta_reader_body_line() {
	{ rg --fixed-strings -- "$1" < <(printf '%s\n' "${delta_reader_leg_body}") || true; } | cut -d: -f1
}
delta_reader_full_line="$(delta_reader_body_line $'\tgolden_delta_reader_assert_stage full')"
delta_reader_commit_line="$(delta_reader_body_line 'golden_delta_reader_commit "${dir}/checkout" "delta"')"
delta_reader_sync_line="$(delta_reader_body_line 'golden_delta_reader_sync true delta')"
[[ "${delta_reader_full_line}" =~ ^[0-9]+$ && "${delta_reader_commit_line}" =~ ^[0-9]+$ && "${delta_reader_sync_line}" =~ ^[0-9]+$ ]] \
	|| fail "golden_delta_reader_run_delta_leg must call each of 'golden_delta_reader_assert_stage full', the delta commit, and 'golden_delta_reader_sync true delta' exactly once"
(( delta_reader_full_line < delta_reader_commit_line && delta_reader_commit_line < delta_reader_sync_line )) \
	|| fail "golden_delta_reader_run_delta_leg must assert stage full before it commits and syncs the delta"
# The stage names are exactly the evaluator's: the lib's only stage call is
# full, the final invocation names delta, and the Go constants spell both.
[[ "$(rg --only-matching --replace '$1' '^\s*golden_delta_reader_assert_stage (\S+)$' "${delta_reader_lib}")" == "full" ]] \
	|| fail "the delta-reader lib's only stage assertion must be 'golden_delta_reader_assert_stage full'"
rg --quiet --fixed-strings -- '-delta-reader-stage="${stage}"' "${delta_reader_lib}" \
	|| fail "golden_delta_reader_assert_stage must pass its stage as -delta-reader-stage"
rg --quiet --fixed-strings -- '-phase=graph,query,timing,demo-answers,delta-union,delta-readers -delta-reader-stage=delta ' "${script}" \
	|| fail "the final gate invocation must run delta-readers with -delta-reader-stage=delta"
for delta_reader_const in 'DeltaReaderStageFull DeltaReaderStage = "full"' 'DeltaReaderStageDelta DeltaReaderStage = "delta"'; do
	rg --quiet --fixed-strings -- "${delta_reader_const}" "${repo_root}/go/tools/internal/goldengate/delta_readers.go" \
		|| fail "go/tools/internal/goldengate/delta_readers.go must declare ${delta_reader_const}"
done

# The collector's clone dir lands in every captured graph-write param and
# read row that names a file path, and the differential job compares two
# backend runs by those fingerprints and digests. It must derive from
# ESHU_REPOS_DIR, which the differential job pins to one runner.temp path,
# never from the mktemp work dir, or the two legs never pair.
rg --quiet --fixed-strings -- 'golden_delta_reader_repos_dir() { printf '"'"'%s-delta-reader\n'"'"' "${ESHU_REPOS_DIR:?ESHU_REPOS_DIR is required}"; }' "${delta_reader_lib}" \
	|| fail "the delta-reader clone dir must derive from ESHU_REPOS_DIR (golden_delta_reader_repos_dir)"
rg --quiet --fixed-strings -- 'ESHU_REPOS_DIR="$(golden_delta_reader_repos_dir)"' "${delta_reader_lib}" \
	|| fail "the delta-reader collector must clone into golden_delta_reader_repos_dir"
if rg --quiet --fixed-strings -- 'ESHU_REPOS_DIR="${dir}' "${delta_reader_lib}"; then
	fail "the delta-reader collector must not clone under the mktemp work dir"
fi

# #10270 owner-dead harness cleanup (seeded pair, not grep pins). After
# kill+wait proves the leg's own collector dead, the sync removes the fixture
# clone's .git/shallow.lock: a depth fetch takes that lock before reading the
# pack, and the harness kill after the generation commits lands mid-fetch, so
# the lock outlives its holder and the next leg's collector fails every fetch
# until the collector-side 5m stale age -- past the 90s settle deadline.
# kill+wait on our own child is stronger proof of owner death than lock
# mtime, so even a FRESH lock (one the 5m stale age would keep) is removed.
# A lock whose holder may still be alive is left alone: a young lock can
# belong to a live fetch, and deleting it risks shallow-state corruption.
# Both cases seed just-created locks and differ only in holder liveness. The
# subshell keeps the stubbed log/die and the probe ESHU_REPOS_DIR from
# leaking into the rest of this mirror.
delta_reader_cleanup_probe="$(mktemp -d)"
(
	export ESHU_REPOS_DIR="${delta_reader_cleanup_probe}/repos"
	log() { printf 'delta-reader-probe: %s\n' "$*" >>"${delta_reader_cleanup_probe}/log"; }
	die() { printf 'delta-reader-probe-die: %s\n' "$*" >>"${delta_reader_cleanup_probe}/log"; return 1; }
	# shellcheck source=scripts/lib/golden/corpus-delta-reader.sh
	. "${delta_reader_lib}"
	command -v golden_delta_reader_drop_dead_shallow_lock >/dev/null 2>&1 \
		|| fail "golden_delta_reader_sync must clean the dead collector's shallow.lock (#10270)"
	delta_reader_probe_git="$(golden_delta_reader_repos_dir)/${golden_delta_reader_slug}/.git"
	mkdir -p "${delta_reader_probe_git}/refs/heads"
	# Case 1: fresh locks + proven-dead collector -> the leg proceeds (both
	# locks are gone so the next sync's fetch and checkout can take them).
	# The refs lock covers the SIGKILLed checkout -B that wedged pair 2 of
	# run 43994260222: fetch succeeded every cycle while checkout failed on
	# a stale refs/heads/main.lock for the whole 90s settle window.
	: >"${delta_reader_probe_git}/shallow.lock"
	: >"${delta_reader_probe_git}/refs/heads/main.lock"
	sleep 1 & delta_reader_dead_collector=$!
	wait "${delta_reader_dead_collector}" 2>/dev/null || true
	golden_delta_reader_drop_dead_shallow_lock "${delta_reader_dead_collector}"
	[[ ! -e "${delta_reader_probe_git}/shallow.lock" && ! -e "${delta_reader_probe_git}/refs/heads/main.lock" ]] \
		|| fail "fresh shallow.lock and refs/heads/main.lock must be removed once kill+wait proves the collector dead (#10270)"
	# Case 2: fresh locks + live holder -> the locks are left alone. The
	# sleeper is stopped before any assertion so no live holder outlives
	# this block on either outcome.
	: >"${delta_reader_probe_git}/shallow.lock"
	: >"${delta_reader_probe_git}/refs/heads/main.lock"
	sleep 30 & delta_reader_live_collector=$!
	golden_delta_reader_drop_dead_shallow_lock "${delta_reader_live_collector}"
	kill "${delta_reader_live_collector}" >/dev/null 2>&1 || true
	wait "${delta_reader_live_collector}" 2>/dev/null || true
	[[ -e "${delta_reader_probe_git}/shallow.lock" && -e "${delta_reader_probe_git}/refs/heads/main.lock" ]] \
		|| fail "shallow.lock and refs/heads/main.lock must be left alone while their holder may still be alive (#10270)"
)
rm -rf "${delta_reader_cleanup_probe}"
# The success path of the sync (kill, wait, generation committed) must run
# the cleanup; the deadline path dies, so nothing there may remove a lock
# whose owner was never proven dead.
rg --quiet --fixed-strings -- 'golden_delta_reader_drop_dead_shallow_lock "${collector_pid}"' "${delta_reader_lib}" \
	|| fail "golden_delta_reader_sync must call golden_delta_reader_drop_dead_shallow_lock on its collector pid"

bash "${repo_root}/scripts/tests/test-golden-corpus-ask-source.sh" || fail "Ask provider source helper tests failed"
bash "${repo_root}/scripts/tests/test-golden-corpus-changed-since.sh" || fail "repository changed-since helper tests failed"

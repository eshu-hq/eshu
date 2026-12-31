#!/usr/bin/env bash
# Exercises the merge-queue checkout shape: GITHUB_BASE_REF is absent, HEAD is
# a shallow synthetic queue position, and origin/main is present but initially
# has no visible common ancestor with that position. Positions two and three
# therefore need a bounded deepen before the migration immutability verifier
# can safely inspect the full queued range.
#
# #7859: GitHub deletes the gh-readonly-queue/... branch as soon as a group is
# dequeued or superseded, but the group's in-flight verify-contracts run keeps
# going. The verifier reaches this gate minutes into the job, so its HEAD can no
# longer be deepened through the (now deleted) remote branch. The dequeued-*
# scenarios below delete the queue branch from the remote after the shallow
# checkout, exactly as GitHub does, and require the verifier to deepen HEAD by
# its own commit instead.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
verifier="${repo_root}/scripts/verify-migration-immutability.sh"
migrations_dir="go/internal/storage/postgres/migrations"

tmp_root="$(mktemp -d)"
# #8673: keep fixture repos out of the host git-ai daemon's Trace2 tracking.
# The daemon keys on its Trace2 socket env; any git process that emits to it
# teaches the daemon the fixture path (fixtures and their gate runs inherit
# this env). GIT_TRACE2_EVENT=0 disables the event stream (same convention as
# test-verify-moved-file-refs.sh); PERF likewise. Teardown retries stay as
# belt-and-braces.
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT
out_file="${tmp_root}/verifier.out"
err_file="${tmp_root}/verifier.err"

init_queue_remote() {
  local name="$1"
  local mutate_position_two="${2:-false}"
  local remote="${tmp_root}/${name}.git"
  local writer="${tmp_root}/${name}-writer"

  git init -q --bare "${remote}"
  # GitHub serves a commit that no branch advertises any more (it served this
  # very class of dequeued group commit after the branch was deleted), so the
  # bare fixture remote must accept want-by-SHA the same way.
  git -C "${remote}" config uploadpack.allowAnySHA1InWant true
  git init -q "${writer}"
  git -C "${writer}" config user.email "test@example.invalid"
  git -C "${writer}" config user.name "Eshu Test"
  git -C "${writer}" branch -M main
  git -C "${writer}" remote add origin "${remote}"
  mkdir -p "${writer}/${migrations_dir}" "${writer}/queue"
  printf -- '-- 001 shipped migration\nCREATE TABLE widgets (id INT);\n' \
    >"${writer}/${migrations_dir}/001_widgets.sql"
  printf 'package queue\n' >"${writer}/queue/source.go"
  git -C "${writer}" add .
  git -C "${writer}" commit -q -m 'main: shipped migration'
  git -C "${writer}" push -q origin main
  git -C "${remote}" symbolic-ref HEAD refs/heads/main

  git -C "${writer}" checkout -q -b queue/p1
  printf 'package queue\n\n// queue position one\n' >"${writer}/queue/source.go"
  git -C "${writer}" add queue/source.go
  git -C "${writer}" commit -q -m 'queue: position one'
  git -C "${writer}" push -q origin queue/p1

  git -C "${writer}" checkout -q -b queue/p2
  if [ "${mutate_position_two}" = "true" ]; then
    printf -- '-- forbidden mutation in queue position two\n' \
      >>"${writer}/${migrations_dir}/001_widgets.sql"
    git -C "${writer}" add "${migrations_dir}/001_widgets.sql"
    git -C "${writer}" commit -q -m 'queue: position two edits shipped migration'
  else
    printf 'package queue\n\n// queue position two\n' >"${writer}/queue/source.go"
    git -C "${writer}" add queue/source.go
    git -C "${writer}" commit -q -m 'queue: position two'
  fi
  git -C "${writer}" push -q origin queue/p2

  git -C "${writer}" checkout -q -b queue/p3
  printf 'package queue\n\n// queue position three\n' >"${writer}/queue/source.go"
  git -C "${writer}" add queue/source.go
  git -C "${writer}" commit -q -m 'queue: position three'
  git -C "${writer}" push -q origin queue/p3
  printf '%s\n' "${remote}"
}

# advance_main moves remote main ahead by $2 empty commits, as other merges do
# while a queue group sits waiting. The queue branches stay based on the old
# tip.
advance_main() {
  local remote="$1"
  local count="$2"
  local i
  # fast-import writes the empty commits without running a commit hook per
  # commit, which keeps the 250-commit scenario in seconds.
  {
    for ((i = 1; i <= count; i++)); do
      printf 'commit refs/heads/main\n'
      printf 'committer Eshu Test <test@example.invalid> %d +0000\n' "$((1700000000 + i))"
      printf 'data <<EOM\nmain: later merge %d\nEOM\n' "${i}"
      printf 'from refs/heads/main^0\n\n'
    done
  } | git -C "${remote}" fast-import --quiet
}

# dequeue_queue deletes EVERY queue branch from the remote, the way GitHub does
# once a group and the groups ahead of it are dequeued or merged, while
# checkouts already made from them keep running. Deleting only one position
# would leave the others advertised, and a bare `git fetch --deepen` would still
# deepen HEAD through them, so the scenario could not catch a regression.
dequeue_queue() {
  local remote="$1"
  local ref
  while read -r ref; do
    git -C "${remote}" update-ref -d "${ref}"
  done < <(git -C "${remote}" for-each-ref --format='%(refname)' refs/heads/queue/)
  if [ -n "$(git -C "${remote}" for-each-ref refs/heads/queue/)" ]; then
    printf 'expected every queue branch to be gone from %s\n' "${remote}" >&2
    exit 1
  fi
}

shallow_queue_checkout() {
  local remote="$1"
  local position="$2"
  local checkout_name="${3:-${position}}"
  local checkout="${tmp_root}/checkout-${checkout_name}-$(basename "${remote}" .git)"

  git clone -q --depth 2 --branch "queue/${position}" "file://${remote}" "${checkout}"
  # A shallow clone implies --single-branch, but actions/checkout configures
  # the default all-heads refspec. A no-argument fetch then still succeeds
  # after GitHub deletes the queue branch, deepening nothing, instead of
  # erroring.
  git -C "${checkout}" config remote.origin.fetch '+refs/heads/*:refs/remotes/origin/*'
  # This is the base ref that actions/checkout makes available to the verifier.
  # The separate depth-1 fetch deliberately leaves the actual merge base outside
  # the queue position's shallow history for positions two and three.
  git -C "${checkout}" fetch -q --depth 1 origin main:refs/remotes/origin/main
  if [ "$(git -C "${checkout}" rev-parse --is-shallow-repository)" != "true" ]; then
    printf 'expected shallow merge-group fixture for %s\n' "${position}" >&2
    exit 1
  fi
  if git -C "${checkout}" merge-base origin/main HEAD >/dev/null 2>&1; then
    if [ "${position}" != "p1" ]; then
      printf 'expected depth-2 fixture for %s to hide the merge base\n' "${position}" >&2
      exit 1
    fi
  elif [ "${position}" = "p1" ]; then
    printf 'expected queue position one to retain its merge base\n' >&2
    exit 1
  fi
  printf '%s\n' "${checkout}"
}

expect_pass() {
  local checkout="$1"
  if ! env -u ESHU_MIGRATION_IMMUTABILITY_BASE -u GITHUB_BASE_REF \
    ESHU_MIGRATION_IMMUTABILITY_REPO_ROOT="${checkout}" \
    "${verifier}" >"${out_file}" 2>"${err_file}"; then
    printf 'expected verifier to pass for shallow queue checkout %s, got:\n' "${checkout}" >&2
    sed -n '1,120p' "${err_file}" >&2
    exit 1
  fi
}

expect_fail() {
  local checkout="$1"
  local want="$2"
  if env -u ESHU_MIGRATION_IMMUTABILITY_BASE -u GITHUB_BASE_REF \
    ESHU_MIGRATION_IMMUTABILITY_REPO_ROOT="${checkout}" \
    "${verifier}" >"${out_file}" 2>"${err_file}"; then
    printf 'expected verifier to fail for shallow queue checkout %s\n' "${checkout}" >&2
    exit 1
  fi
  if ! rg -q --fixed-strings -- "${want}" "${err_file}"; then
    printf 'expected verifier stderr to contain %q, got:\n' "${want}" >&2
    sed -n '1,120p' "${err_file}" >&2
    exit 1
  fi
}

make_explicit_base_fetch_failure_wrapper() {
  local wrapper_dir="$1"
  mkdir -p "${wrapper_dir}"
  printf '%s\n' \
    '#!/usr/bin/env bash' \
    'set -euo pipefail' \
    'has_fetch=false' \
    'has_origin=false' \
    'has_main_refspec=false' \
    'for arg in "$@"; do' \
    '  [ "${arg}" = "fetch" ] && has_fetch=true' \
    '  [ "${arg}" = "origin" ] && has_origin=true' \
    '  [ "${arg}" = "main:refs/remotes/origin/main" ] && has_main_refspec=true' \
    'done' \
    'if [ "${has_fetch}" = true ] && [ "${has_origin}" = true ] && [ "${has_main_refspec}" = true ]; then' \
    '  printf "blocked explicit main fetch: %s\\n" "$*" >>"${ESHU_GIT_WRAPPER_LOG}"' \
    '  exit 1' \
    'fi' \
    'exec "${ESHU_REAL_GIT}" "$@"' >"${wrapper_dir}/git"
  chmod +x "${wrapper_dir}/git"
}

make_masked_fetch_verifier() {
  local destination="$1"

  # Transform the production source instead of carrying a copied legacy
  # verifier. The matcher consumes precisely the explicit-base-fetch
  # fail-closed branch and reuses its two actual fetch-command lines, changing
  # only `if !`/`; then ... return 1` to `|| true`. One match is required.
  if ! awk '
    BEGIN { mutations = 0; skipping = 0 }
    /^    if ! git -C "\$repo_root" fetch --no-tags --update-shallow --deepen="\$depth" "\$remote" \\$/ {
      if (mutations != 0) {
        exit 2
      }
      first = $0
      if ((getline second) <= 0 || second !~ /^      "\$\{branch\}:refs\/remotes\/\$\{remote\}\/\$\{branch\}" >\/dev\/null 2>&1; then$/) {
        exit 3
      }
      sub(/^    if ! /, "", first)
      sub(/; then$/, " || true", second)
      print first
      print second
      mutations = 1
      skipping = 1
      next
    }
    skipping {
      if ($0 == "    fi") {
        skipping = 0
      }
      next
    }
    { print }
    END {
      if (mutations != 1 || skipping != 0) {
        exit 4
      }
    }
  ' "${verifier}" >"${destination}"; then
    printf 'expected exactly one explicit-base-fetch branch to mutate\n' >&2
    exit 1
  fi
  if [ "$(rg -c --fixed-strings -- '"${branch}:refs/remotes/${remote}/${branch}" >/dev/null 2>&1 || true' "${destination}")" -ne 1 ]; then
    printf 'expected exactly one masked explicit-base-fetch command\n' >&2
    exit 1
  fi
  chmod +x "${destination}"
}

clean_remote="$(init_queue_remote clean-queue)"
for position in p1 p2 p3; do
  expect_pass "$(shallow_queue_checkout "${clean_remote}" "${position}")"
done

# The mutation is in position two, but the verifier is run at position three:
# the regression must inspect the entire queued range rather than only HEAD~1.
violating_remote="$(init_queue_remote violating-queue true)"
expect_fail "$(shallow_queue_checkout "${violating_remote}" p2)" "001_widgets.sql was modified"
expect_fail "$(shallow_queue_checkout "${violating_remote}" p3)" "001_widgets.sql was modified"

# #7859 RED/GREEN: the group branch is deleted from the remote after the
# shallow checkout. The clean groups must still pass, deepening HEAD by SHA.
dequeued_remote="$(init_queue_remote dequeued-queue)"
dequeued_p2="$(shallow_queue_checkout "${dequeued_remote}" p2)"
dequeued_p3="$(shallow_queue_checkout "${dequeued_remote}" p3)"
dequeue_queue "${dequeued_remote}"
expect_pass "${dequeued_p2}"
expect_pass "${dequeued_p3}"

# The gate must not go blind when the group is dequeued: an edit in position two
# is still rejected from the dequeued position-three checkout.
dequeued_bad_remote="$(init_queue_remote dequeued-violating-queue true)"
dequeued_bad_p3="$(shallow_queue_checkout "${dequeued_bad_remote}" p3)"
dequeue_queue "${dequeued_bad_remote}"
expect_fail "${dequeued_bad_p3}" "001_widgets.sql was modified"

# Remote main is 250 commits past the group base (more than the first
# 100-commit deepen) when the job's depth-1 origin/main is fetched, and the
# group branch is gone: the bounded loop must still reach the group base by
# deepening both sides.
moved_remote="$(init_queue_remote moved-main-dequeued)"
advance_main "${moved_remote}" 250
moved_p3="$(shallow_queue_checkout "${moved_remote}" p3)"
dequeue_queue "${moved_remote}"
expect_pass "${moved_p3}"

printf 'merge-group fixture: dequeued group branch resolves by HEAD sha\n'

# The base is reachable in the stale local checkout but no longer represents
# remote main. The PATH wrapper fails only the explicit base fetch; anonymous
# deepening still succeeds and reaches the stale base. A controlled one-branch
# mutation of the production source must therefore false-pass, while the
# unmodified verifier must fail with its precise failed-deepen diagnostic.
moving_remote="$(init_queue_remote moving-main)"
moving_current_checkout="$(shallow_queue_checkout "${moving_remote}" p3)"
moving_masked_checkout="$(shallow_queue_checkout "${moving_remote}" p3 p3-masked)"
stale_main="$(git -C "${moving_current_checkout}" rev-parse origin/main)"
moving_writer="${tmp_root}/moving-main-rewriter"
git clone -q "file://${moving_remote}" "${moving_writer}"
git -C "${moving_writer}" config user.email "test@example.invalid"
git -C "${moving_writer}" config user.name "Eshu Test"
git -C "${moving_writer}" checkout -q --orphan replacement-main
printf 'replacement main with unrelated history\n' >"${moving_writer}/replacement.txt"
git -C "${moving_writer}" add replacement.txt
git -C "${moving_writer}" commit -q -m 'replacement main'
git -C "${moving_writer}" push -q --force origin HEAD:main
remote_main="$(git -C "${moving_remote}" rev-parse refs/heads/main)"
if [ "${stale_main}" = "${remote_main}" ]; then
  printf 'expected remote main to move away from the stale reachable base\n' >&2
  exit 1
fi

wrapper_dir="${tmp_root}/fail-explicit-base-fetch"
wrapper_log="${tmp_root}/fail-explicit-base-fetch.log"
real_git="$(command -v git)"
make_explicit_base_fetch_failure_wrapper "${wrapper_dir}"
if env -u ESHU_MIGRATION_IMMUTABILITY_BASE -u GITHUB_BASE_REF \
  PATH="${wrapper_dir}:${PATH}" \
  ESHU_GIT_WRAPPER_LOG="${wrapper_log}" \
  ESHU_MIGRATION_IMMUTABILITY_REPO_ROOT="${moving_current_checkout}" \
  ESHU_REAL_GIT="${real_git}" \
  "${verifier}" >"${out_file}" 2>"${err_file}"; then
  printf 'expected verifier to fail when the explicit main fetch fails\n' >&2
  exit 1
fi
if ! rg -q --fixed-strings -- "failed to deepen origin/main" "${err_file}"; then
  printf 'expected failed explicit base fetch diagnostic, got:\n' >&2
  sed -n '1,120p' "${err_file}" >&2
  exit 1
fi

masked_verifier="${tmp_root}/masked-verify-migration-immutability.sh"
make_masked_fetch_verifier "${masked_verifier}"
if ! env -u ESHU_MIGRATION_IMMUTABILITY_BASE -u GITHUB_BASE_REF \
  PATH="${wrapper_dir}:${PATH}" \
  ESHU_GIT_WRAPPER_LOG="${wrapper_log}" \
  ESHU_MIGRATION_IMMUTABILITY_REPO_ROOT="${moving_masked_checkout}" \
  ESHU_REAL_GIT="${real_git}" \
  "${masked_verifier}" >"${out_file}" 2>"${err_file}"; then
  printf 'expected controlled masked-fetch verifier to false-pass, got:\n' >&2
  sed -n '1,120p' "${err_file}" >&2
  exit 1
fi
if ! rg -q --fixed-strings -- "no shipped migration was modified" "${out_file}"; then
  printf 'expected controlled masked verifier to report its false pass, got:\n' >&2
  sed -n '1,120p' "${out_file}" >&2
  exit 1
fi
printf 'merge-group fixture: controlled masked-fetch false pass confirmed\n'

if ! rg -q --fixed-strings -- "blocked explicit main fetch" "${wrapper_log}"; then
  printf 'expected wrapper to block only the explicit base fetch\n' >&2
  exit 1
fi

printf 'test-verify-migration-immutability-merge-group: all scenarios passed\n'

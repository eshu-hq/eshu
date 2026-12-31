#!/usr/bin/env bash
#
# verify-moved-file-refs.sh - fail a branch that moves or deletes a Go file or
# a Markdown file and leaves a reference pointing at the path it vacated
# (#6525 for Go; #11532 for Markdown-to-Markdown links).
#
# Why this exists: the #6061 reducer subpackage split moved family after family
# out of the flat `go/internal/reducer/` root. Each move left behind pointers to
# the paths it vacated -- in design docs, evidence notes, scoped AGENTS.md
# files, package READMEs, SQL migration comments and Go doc comments -- and no
# gate objected. The former line-citation checker only tracked citations
# carrying a `:NNN` line suffix; a BARE path reference carries no line number,
# so it was never tracked at all. Path-only references survive line drift, and
# the cost was precisely this class: 53 dead reducer paths accumulated across
# docs/, scripts/, specs/ and go/ before anyone counted them.
#
# Markdown files get the same attribution with a basename sweep. A link to a
# vacated .md file is usually a same-directory basename ([text](sibling.md)),
# which a full-path grep never matches -- that is the #11532 shape, where a
# batch deletion left a dead same-dir link inside docs/internal/evidence/.
# For a vacated .md path the gate therefore sweeps the full path across the
# tree plus the basename across .md referrers, and reports a basename hit only
# from a .md file in the same directory (where the relative link resolves to
# the vacated file) or a line naming the full path. A same-basename link from
# another directory resolves to its own sibling and is not reported, and
# cross-directory relative links (../dir/file.md) are out of scope. When the
# vacated path is a rename (not a deletion), a hit line whose link target
# resolves to the rename target is skipped, so a correct relative repoint is
# not reported as dangling.
#
# What it checks, and why it is scoped to the branch:
#
# The check is NOT "no dead path references exist anywhere". That would fire on
# inherited debt and on a long tail of DELIBERATE negative fixtures -- paths
# that are supposed not to exist, embedded in tests asserting that a checker
# rejects a missing file (`does_not_exist.go`, `no_such_handler_file.go`, the
# telemetry-coverage ghost rows, the cigates selector's synthetic `r.go`).
# Failing on those would be wrong and would make the gate unfixable.
#
# It is "this branch removed a path that something still points at". The
# attribution is what makes it precise: a path is reported only when it existed
# at the diff base and does not exist at HEAD. A deliberate fixture
# never existed at the base, so it can never trip this gate; inherited debt did
# not change, so it cannot either. Only a pointer the branch itself broke is
# reported -- exactly the failure the #6061 moves kept shipping.
#
# Working from the branch's deleted/renamed set (rather than scanning every
# reference in the tree and testing each for existence) is also what keeps this
# cheap: a branch that moves nothing greps for nothing and exits immediately.
# For a rename, git's own rename detection supplies the new path, so the failure
# message names the repoint target instead of leaving the author to find it.
#
# Intentional exceptions go in scripts/baselines/moved-file-refs-allowlist.txt -- a
# historical command transcript or a dated evidence note may legitimately record
# a path as it stood at the time, where repointing would falsify the record.
# Entries are pruned once the vacating change merges (#13612), so the file
# normally holds none. A fixed set of historical or data-only referrers
# (CHANGELOG.md files, top-level testdata/, data-only fixture trees under
# tests/fixtures/, examples/**/fixtures/, and
# go/tools/internal/replay/parserfixture/testdata/fixtures/, the agents
# invariant audit, applied Postgres migrations, and proof-of-value evidence)
# is excluded by default below; active code, scripts, and docs (including
# go/internal/storage/postgres/fixtures/ and scripts/**/fixtures/) are never
# excluded.
#
# Exit 0 when clean, 1 listing each dangling reference, 2 on a usage or
# operational error (so a scan that could not run is never a silent pass).
#
# Runs under macOS's stock /bin/bash 3.2 as well as Homebrew bash >= 5.1: no
# `declare -A`, and no here-string carrying a body of consequence.
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"

# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "${script_dir}/../lib/common/gate-fix-hint.sh"

repo_root="${ESHU_MOVED_FILE_REFS_REPO_ROOT:-$(cd "${script_dir}/../.." && pwd)}"
allowlist_path="${ESHU_MOVED_FILE_REFS_ALLOWLIST:-${repo_root}/scripts/baselines/moved-file-refs-allowlist.txt}"

usage() {
  printf 'usage: %s [--base <ref>] [--help]\n' "${0##*/}"
  printf '  Fails when this branch moved or deleted a Go file under go/ or a\n'
  printf '  Markdown file and a reference to the vacated path is still present.\n'
  printf '  --base <ref>  diff base to attribute against (default: merge-base\n'
  printf '                with origin/main; see scripts/lib/common/gate-diff-base.sh)\n'
}

base_override="${ESHU_MOVED_FILE_REFS_BASE:-}"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --help | -h)
      usage
      exit 0
      ;;
    --base)
      shift
      [ "$#" -gt 0 ] || {
        printf 'verify-moved-file-refs: --base requires a ref\n' >&2
        exit 2
      }
      base_override="$1"
      ;;
    *)
      usage >&2
      exit 2
      ;;
  esac
  shift
done

command -v git >/dev/null 2>&1 || {
  printf 'verify-moved-file-refs: missing required tool: git\n' >&2
  exit 2
}
cd "${repo_root}"

# shellcheck source=scripts/lib/common/gate-diff-base.sh
. "${script_dir}/../lib/common/gate-diff-base.sh"
# On a pull_request run the checkout is GitHub's merge ref. Its first parent is
# the base branch as it was combined with the PR and does not move, while
# origin/$GITHUB_BASE_REF fetched now also holds commits that landed after the
# ref was built, which read as this branch's own deletions (#10222). An explicit
# override (--base or ESHU_MOVED_FILE_REFS_BASE) still wins.
base_override="${base_override:-$(eshu_gate_merge_ref_parent "${repo_root}")}"
eshu_gate_resolve_diff_base "verify-moved-file-refs" "${repo_root}" "${base_override}"
base="${eshu_gate_diff_base}"
if [ -z "${base}" ]; then
  # The helper already printed the operator-facing skip line.
  exit 0
fi

tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT
tab="$(printf '\t')"

# Old path -> new path for every Go file under go/ the branch renamed, and old
# path -> "" for every one it deleted outright -- plus the same pair for every
# Markdown file it renamed or deleted outright (#11532). -M turns a move into
# a single R record carrying both sides, which is what lets a failure name its target.
if ! git diff --name-status -M --diff-filter=DR "${base}" HEAD \
  >"${tmp_dir}/changed.txt" 2>"${tmp_dir}/diff-err.txt"; then
  printf 'verify-moved-file-refs: git diff against %s failed; the scan did not run\n' "${base}" >&2
  cat "${tmp_dir}/diff-err.txt" >&2
  exit 2
fi

: >"${tmp_dir}/vacated.txt"
while IFS="${tab}" read -r status old new; do
  [ -n "${old:-}" ] || continue
  case "${old}" in
    go/*.go) kind="go" ;;
    *.md) kind="md" ;;
    *) continue ;;
  esac
  case "${status}" in
    R*) ;;
    D) new="" ;;
    *) continue ;;
  esac
  # kind leads: an empty ${new} between tabs would collapse under IFS
  # whitespace splitting and shift kind into new, so the never-empty kind
  # goes first and the possibly-empty new stays last.
  printf '%s\t%s\t%s\n' "${kind}" "${old}" "${new:-}" >>"${tmp_dir}/vacated.txt"
done <"${tmp_dir}/changed.txt"

vacated_n="$(awk 'NF' "${tmp_dir}/vacated.txt" | wc -l | tr -d ' ')"
if [ "${vacated_n}" -eq 0 ]; then
  printf 'verify-moved-file-refs: branch vacates no tracked go/md path (base %s); nothing to check\n' "${base}"
  exit 0
fi

# The gate and its own self-test necessarily contain the paths they demonstrate,
# and the allowlist necessarily names the paths it exempts. The remaining
# entries are the default referrer exclusions (#13612): dated or fixture
# records that name the tree as it stood, where repointing would falsify the
# record. Applied to every sweep (Go, Markdown full-path, Markdown basename).
# Deliberately NOT excluded: specs/baselines/go-deadcode-baseline.v1.txt, nested
# go/**/testdata/**, active Go helper packages such as
# go/internal/storage/postgres/fixtures/**, script stubs under
# scripts/**/fixtures/**, docs/internal/design/**, specs/ci/live-tests.d/**,
# and all active code, scripts, and docs.
exclusions=(
  ':(exclude)scripts/verify/moved-file-refs.sh'
  ':(exclude)scripts/tests/test-verify-moved-file-refs.sh'
  ':(exclude)scripts/tests/test-verify-moved-file-refs-md.sh'
  ':(exclude)scripts/tests/test-verify-moved-file-refs-harness.sh'
  ':(exclude)scripts/baselines/moved-file-refs-allowlist.txt'
  ':(glob,exclude)**/CHANGELOG.md'
  ':(glob,exclude)testdata/**'
  ':(glob,exclude)tests/fixtures/**'
  ':(glob,exclude)examples/**/fixtures/**'
  ':(glob,exclude)go/tools/internal/replay/parserfixture/testdata/fixtures/**'
  ':(glob,exclude)specs/agents-invariant-audit/**'
  ':(glob,exclude)go/internal/storage/postgres/migrations/*.sql'
  ':(glob,exclude)docs/internal/gates/proofofvalue-evidence/**'
)

# md_resolve_path joins a link target to its referring directory and
# normalizes ./ and dir/../ segments lexically (no filesystem access, so it
# works when either side is vacated). A root-absolute target is treated as
# repo-root-relative. Leading ../ that escapes the root cannot resolve and
# never matches, which fails closed.
md_resolve_path() {
  local dir="$1" link="$2" p prev
  case "${link}" in
    /*) p="${link#/}" ;;
    *) p="${dir}/${link}" ;;
  esac
  case "${p}" in
    ./*) p="${p#./}" ;;
  esac
  prev=""
  while [ "${p}" != "${prev}" ]; do
    prev="${p}"
    p="$(printf '%s' "${p}" | sed -e 's|/\./|/|g' -e ':norm' -e 's|/[^/][^/]*/\.\./|/|' -e 'tnorm')"
  done
  printf '%s' "${p}"
}

# md_link_repoints reports whether a grep hit line already points at the
# rename target without also carrying a dangling link to the vacated path:
# it first resolves every (...) link target naming the vacated basename
# (recognizing repo GitHub blob URLs for docs moved outside MkDocs docs_dir)
# and fails closed (returns 1) if any link still resolves to old. Only when no
# link on the line dangles does a valid repoint (a resolved link matching
# target, or a backticked exact repo-root target path) skip the hit.
# Fragment suffixes are ignored; other remote URLs are skipped.
md_link_repoints() {
  local line="$1" dir="$2" target="$3" base="$4" old="${5:-}"
  local groups_file="${tmp_dir}/linkgroups.txt"
  local group cand norm matched=0
  if printf '%s\n' "${line}" | grep -oE '\([^()]*\)' >"${groups_file}" 2>/dev/null; then
    while IFS= read -r group; do
      cand="${group#(}"
      cand="${cand%)}"
      cand="${cand%%#*}"
      case "${cand}" in
        https://github.com/eshu-hq/eshu/blob/main/*)
          cand="/${cand#https://github.com/eshu-hq/eshu/blob/main/}"
          ;;
        http://*|https://*|mailto:*|"") continue ;;
      esac
      case "${cand}" in
        *"${base}") ;;
        *) continue ;;
      esac
      norm="$(md_resolve_path "${dir}" "${cand}")"
      if [ -n "${old}" ] && [ "${norm}" = "${old}" ]; then
        return 1
      fi
      if [ "${norm}" = "${target}" ]; then
        matched=1
      fi
    done <"${groups_file}"
  fi
  if [ "${matched}" -eq 1 ]; then
    return 0
  fi
  case "${line}" in
    *"\`${target}\`"*|*"\`${target}#"*) return 0 ;;
  esac
  return 1
}

# allowed reports whether "<referencing-file>:<vacated-path>" is exempted
# by the single allowlist file. An explicit ESHU_MOVED_FILE_REFS_ALLOWLIST
# override names that file (the self-test mirror uses this).
allowed() {
  local want_key="$1"
  [ -f "${allowlist_path}" ] || return 1
  awk -v want="${want_key}" '
    /^[[:space:]]*#/ { next }
    { gsub(/^[[:space:]]+|[[:space:]]+$/, "") }
    NF && $0 == want { found = 1; exit }
    END { exit(found ? 0 : 1) }
  ' "${allowlist_path}"
}

violations=0
while IFS="${tab}" read -r kind old new; do
  [ -n "${old}" ] || continue
  # git grep exits 0 with matches, 1 with none, and >1 when the search itself
  # could not run. Only 1 means clean -- treating every non-zero status as
  # "clean" would turn an operational failure into a silent pass.
  : >"${tmp_dir}/hits.txt"
  if [ "${kind:-go}" = "md" ]; then
    # A Markdown link to a vacated .md file is usually a same-directory
    # basename, which the full-path needle below never matches (#11532), so
    # sweep the full path across the tree plus the basename across .md
    # referrers. A basename hit counts only from a .md file in the same
    # directory, where the relative link resolves to the vacated file; a
    # full-path hit counts anywhere, exactly like the Go needle.
    md_base="${old##*/}"
    case "${old}" in
      */*) md_dir="${old%/*}" ;;
      *) md_dir="." ;;
    esac
    set +e
    git grep -n -F -- "${old}" -- . "${exclusions[@]}" \
      >"${tmp_dir}/hits-full.txt" 2>"${tmp_dir}/grep-err.txt"
    full_status=$?
    git grep -n -F -- "${md_base}" -- '*.md' "${exclusions[@]}" \
      >"${tmp_dir}/hits-base.txt" 2>>"${tmp_dir}/grep-err.txt"
    base_status=$?
    set -e
    case "${full_status}" in
      0|1) ;;
      *)
        printf 'verify-moved-file-refs: git grep for %s failed (exit %s); the scan did not run\n' \
          "${old}" "${full_status}" >&2
        cat "${tmp_dir}/grep-err.txt" >&2
        exit 2
        ;;
    esac
    case "${base_status}" in
      0|1) ;;
      *)
        printf 'verify-moved-file-refs: git grep for %s failed (exit %s); the scan did not run\n' \
          "${md_base}" "${base_status}" >&2
        cat "${tmp_dir}/grep-err.txt" >&2
        exit 2
        ;;
    esac
    cat "${tmp_dir}/hits-full.txt" >>"${tmp_dir}/hits.txt"
    while IFS= read -r base_hit; do
      [ -n "${base_hit}" ] || continue
      base_file="${base_hit%%:*}"
      case "${base_file}" in
        */*) base_hit_dir="${base_file%/*}" ;;
        *) base_hit_dir="." ;;
      esac
      if [ "${base_hit_dir}" = "${md_dir}" ]; then
        # A rename that keeps the basename plus a correct repoint names the
        # vacated basename but resolves to the live target: skip lines whose
        # link target already resolves to the rename target, so a fixed
        # relative link (../b/foo.md) is not reported as dangling (#11532 P2).
        # Pure deletions carry no rename target and are unaffected.
        if [ -n "${new}" ] && md_link_repoints "${base_hit}" "${base_hit_dir}" "${new}" "${md_base}" "${old}"; then
          continue
        fi
        printf '%s\n' "${base_hit}" >>"${tmp_dir}/hits.txt"
      fi
    done <"${tmp_dir}/hits-base.txt"
    # A line naming the full path arrives from both sweeps; report it once.
    LC_ALL=C sort -u -o "${tmp_dir}/hits.txt" "${tmp_dir}/hits.txt"
    [ -s "${tmp_dir}/hits.txt" ] || continue
  else
    # Search the path WITHOUT its leading "go/". Citations in this repo are
    # commonly written in Go-import style ("internal/projector/canonical.go"),
    # and the repo-root-relative form git diff reports ("go/internal/...") does
    # not match those, so grepping the prefixed form alone silently passed a
    # branch that left ~20 dangling bare-style citations (#6781 Part B). The
    # unprefixed needle is a substring of the prefixed one, so it still catches
    # every "go/"-prefixed citation. The violation key below keeps using ${old},
    # so existing allowlist entries are unaffected.
    #
    # Anchor the left edge to a path-segment boundary so a vacated prefix like
    # "cmd/ci-gates/await.go" does not match a repointed path whose directory
    # name merely ends in that segment ("go/tools/internal/devcmd/ci-gates/await.go").
    needle="${old#go/}"
    escaped_needle="$(printf '%s' "${needle}" | sed -e 's/[][\.^$*+?(){}|]/\\&/g')"
    set +e
    hits="$(git grep -n -E -- "(^|[^A-Za-z0-9_-])${escaped_needle}" -- . "${exclusions[@]}" 2>"${tmp_dir}/grep-err.txt")"
    grep_status=$?
    set -e
    case "${grep_status}" in
      0) ;;
      1) continue ;;
      *)
        printf 'verify-moved-file-refs: git grep for %s failed (exit %s); the scan did not run\n' \
          "${old}" "${grep_status}" >&2
        cat "${tmp_dir}/grep-err.txt" >&2
        exit 2
        ;;
    esac
    printf '%s\n' "${hits}" >"${tmp_dir}/hits.txt"
  fi
  while IFS= read -r hit; do
    [ -n "${hit}" ] || continue
    hit_file="${hit%%:*}"
    # A correctly repointed reference to the rename target can still
    # contain the vacated needle as a suffix: moving go/cmd/x to
    # go/tools/cmd/x leaves "cmd/x" inside the new path, and the
    # left-edge anchor (a slash) matches it. Strip every occurrence of
    # the rename target from the line and skip the hit when no needle
    # remains outside the target. Only strip when the target actually
    # embeds "/${needle}" as a path-segment suffix: on an upward move
    # (go/tools/cmd/x -> go/cmd/x) the target does not, and stripping
    # its bare form from a dangling go/tools/... reference would erase
    # the needle and pass a genuinely stale citation.
    if [ "${kind:-go}" != "md" ] && [ -n "${new}" ]; then
      case "/${new}" in
        *"/${needle}")
          stripped="${hit//${new}/}"
          # Hoisted out of the substitution below: bash 3.2 misparses the
          # slash inside a nested ${new#go/} pattern ("bad substitution").
          new_bare="${new#go/}"
          stripped="${stripped//${new_bare}/}"
          if ! printf '%s' "${stripped}" | grep -q -E -- "(^|[^A-Za-z0-9_-])${escaped_needle}"; then
            continue
          fi
          ;;
      esac
    fi
    if allowed "${hit_file}:${old}"; then
      continue
    fi
    if [ "${violations}" -eq 0 ]; then
      printf 'verify-moved-file-refs: this branch vacated these paths but left references to them:\n\n' >&2
    fi
    printf '  %s\n' "${hit}" >&2
    if [ -n "${new}" ]; then
      printf '      -> repoint to %s\n' "${new}" >&2
    else
      printf '      -> %s was deleted by this branch; drop or rewrite the reference\n' "${old}" >&2
      printf '         (no rename was paired for it at git'"'"'s default -M similarity,\n' >&2
      printf '          so if this was a move plus a heavy rewrite, the repoint target\n' >&2
      printf '          is among the files this branch ADDED -- check those first)\n' >&2
    fi
    violations=$((violations + 1))
  done <"${tmp_dir}/hits.txt"
done <"${tmp_dir}/vacated.txt"

if [ "${violations}" -gt 0 ]; then
  # One printf per fragment, NOT a heredoc. This body is 713 bytes, and
  # references/shell-portability.md records that bash >= 5.1 writes an entire
  # heredoc body to its reader before that reader runs, so a body strictly
  # between the 512-byte pipe buffer and 64 KB DEADLOCKS. macOS bash 3.2 never
  # had that writer change, which is why this survived local runs. A hang here
  # would strike exactly when the gate found a violation and tried to explain
  # it. printf is a builtin: no pipe, no fork, no deadlock. internal/devcmd/heredoc-budget
  # is the blocking gate that enforces this. Wording below is split, not
  # trimmed.
  printf '\n' >&2
  printf 'Each reference above names a file this branch moved or deleted, so it now\n' >&2
  printf 'resolves to nothing. Repoint it to the path shown, or drop it.\n' >&2
  printf '\n' >&2
  printf 'Write the repoint WITHOUT a `:NNN` line suffix; a path-only reference\n' >&2
  printf 'survives later line drift without going stale.\n' >&2
  gate_print_fix "repoint each listed reference to the path shown (no :NNN line suffix) or drop it, then re-run bash scripts/verify/moved-file-refs.sh"
  printf '\n' >&2
  printf 'If a reference is deliberately historical -- a command transcript or a dated\n' >&2
  printf 'evidence note recording the path as it stood at the time, where repointing would\n' >&2
  printf 'falsify the record -- add a "<referencing-file>:<vacated-path>" line to\n' >&2
  printf 'scripts/baselines/moved-file-refs-allowlist.txt with a comment saying why.\n' >&2
  exit 1
fi

printf 'verify-moved-file-refs: %s vacated path(s) against base %s, no dangling references\n' \
  "${vacated_n}" "${base}"

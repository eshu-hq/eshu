#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=scripts/lib/common/gate-diff-base.sh
. "$(cd "$(dirname "$0")" && pwd)/../lib/common/gate-diff-base.sh"

# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "$(cd "$(dirname "$0")" && pwd)/../lib/common/gate-fix-hint.sh"

repo_root="${ESHU_PACKAGE_DOCS_REPO_ROOT:-}"
if [ -z "$repo_root" ]; then
  # Derive the repo root from the script's own location, NOT
  # `git rev-parse --show-toplevel`. Git hooks (pre-commit/pre-push) export
  # GIT_DIR, and with GIT_DIR set `git -C scripts rev-parse --show-toplevel`
  # returns the -C directory (<repo>/scripts) instead of the repo root, so the
  # `$repo_root/<path>` checks fail. The script always lives at <repo>/scripts/,
  # so dirname/.. is the repo root and is both worktree- and hook-safe.
  repo_root="$(cd "$(dirname "$0")/../.." && pwd)"
fi

base="${ESHU_PACKAGE_DOCS_BASE:-}"
if [ -z "$base" ] && [ -n "${GITHUB_BASE_REF:-}" ]; then
  # Never change the depth of a complete checkout to resolve the base: every
  # worktree shares one .git/shallow, so a --depth fetch here shallows all of
  # them and fails unrelated lanes' methodology identity check (#8048). When
  # the ref already resolves locally there is nothing to fetch at all.
  if ! git -C "$repo_root" rev-parse --verify "origin/$GITHUB_BASE_REF" >/dev/null 2>&1; then
    # The explicit destination refspec is required: `git fetch origin
    # <branch>` with no `:<dst>` only ever updates FETCH_HEAD, never
    # refs/remotes/origin/<branch> (eshu-hq/eshu#5542). The fetch itself stays
    # behind the shared eshu_gate_fetch_base helper, which fetches full
    # history in a complete clone and keeps the bounded --depth=1 fetch only
    # in an already-shallow checkout (#8078).
    eshu_gate_fetch_base "$repo_root" \
      "$GITHUB_BASE_REF:refs/remotes/origin/$GITHUB_BASE_REF" || true
  fi
  if git -C "$repo_root" rev-parse --verify "origin/$GITHUB_BASE_REF" >/dev/null 2>&1; then
    base="origin/$GITHUB_BASE_REF"
  fi
fi
if [ -z "$base" ]; then
  # Local (non-CI) runs: diff against the branch's divergence point from
  # origin/main, not HEAD~1. On a branch based on a squash-merge commit, HEAD~1
  # is the pre-merge commit, so HEAD~1...HEAD diffs the MERGE's files (packages
  # the developer never touched) and false-positives — which pushes developers to
  # `commit --no-verify` and thereby skips the other gates (hot-path evidence,
  # telemetry) too. The merge-base with origin/main yields only the branch's own
  # changes. CI keeps using GITHUB_BASE_REF above.
  #
  # Use the origin/main ref the clone already has rather than fetching: this runs
  # at the pre-commit stage on every go/ commit, and a network round-trip (or a
  # slow-network hang) per commit is not worth it. A slightly stale base only
  # widens the changed-file set conservatively.
  if git -C "$repo_root" rev-parse --verify origin/main >/dev/null 2>&1; then
    base="$(git -C "$repo_root" merge-base origin/main HEAD 2>/dev/null || echo origin/main)"
  elif git -C "$repo_root" rev-parse --verify HEAD~1 >/dev/null 2>&1; then
    base="HEAD~1"
  else
    printf 'verify-package-docs: no base commit available, skipping\n'
    exit 0
  fi
fi

changed_files=()
if git -C "$repo_root" diff --name-status "$base"...HEAD >/tmp/eshu-package-doc-files 2>/dev/null; then
  :
else
  git -C "$repo_root" diff --name-status "$base" HEAD >/tmp/eshu-package-doc-files
fi
while IFS=$'\t' read -r status first second; do
  case "$status" in
    D*) continue ;;
    R*|C*) file="$second" ;;
    *) file="$first" ;;
  esac
  [ -n "$file" ] && changed_files+=("$file")
done </tmp/eshu-package-doc-files
rm -f /tmp/eshu-package-doc-files

is_package_source() {
  local path="$1"
  case "$path" in
    *.go) ;;
    *) return 1 ;;
  esac
  case "$path" in
    *_test.go|*_bench_test.go|*/testdata/*|*/vendor/*|*/doc.go) return 1 ;;
  esac
  case "$path" in
    go/internal/*|go/cmd/*|go/tools/internal/*|go/tools/cmd/*) return 0 ;;
    *) return 1 ;;
  esac
}

package_dirs=()
package_dir_keys=" "
if [ "${#changed_files[@]}" -ne 0 ]; then
  for file in "${changed_files[@]}"; do
    is_package_source "$file" || continue
    dir="${file%/*}"
    case "$package_dir_keys" in
      *" ${dir} "*) ;;
      *)
        package_dirs+=("$dir")
        package_dir_keys="${package_dir_keys}${dir} "
        ;;
    esac
  done
fi

if [ "${#package_dirs[@]}" -eq 0 ]; then
  printf 'verify-package-docs: no changed Go package source files\n'
  exit 0
fi

# Staged-rename follow: the package-dir list is derived from the committed
# base...HEAD diff while the doc check reads the live worktree, so a commit
# that completes `git mv old new` derives `old` (added by an earlier branch
# commit) after the worktree already holds `new`. When a derived dir lacks
# docs, resolve it through the STAGED rename map -- the index is the commit
# under review. If every tracked changed file under the dir is staged as
# renamed out of it into one destination inside the governed tree
# (go/internal, go/cmd, go/tools/internal, go/tools/cmd), print that destination and return 0. Partial renames,
# unstaged moves, deletions, and out-of-tree destinations keep the original
# verdict: fall through with a nonzero return.
staged_rename_dest() {
  local dir="$1" dest="" s old new g d
  local -a dir_files=()
  for g in "${changed_files[@]}"; do
    case "$g" in
      "${dir}/"*)
        # Direct children only: a subpackage's own files match this same
        # prefix (dir/sub/x.go), but a recursive tree move (dir and its
        # subpackages all git-mv'd in one commit) legitimately sends them to
        # a DIFFERENT destination than dir's own direct children. Sweeping
        # them in here makes every multi-destination tree move fail the
        # single-destination check below even when each destination has its
        # own full doc pair; the subpackage's own package_dirs entry follows
        # its own rename independently.
        case "${g#"${dir}"/}" in
          */*) ;;
          *) dir_files+=("$g") ;;
        esac
        ;;
    esac
  done
  [[ "${#dir_files[@]}" -gt 0 ]] || return 1
  # No pathspec: limiting the diff to the old dir excludes the new-side files
  # rename detection needs to pair them with, collapsing every row to a plain
  # deletion. Old-side filtering happens row by row below instead.
  local rename_rows
  rename_rows="$(git -C "$repo_root" diff --cached --name-status --find-renames 2>/dev/null || true)"
  [[ -n "$rename_rows" ]] || return 1
  for g in "${dir_files[@]}"; do
    d=""
    while IFS=$'\t' read -r s old new; do
      case "$s" in R*) ;; *) continue ;; esac
      [[ "$old" == "$g" ]] || continue
      d="${new%/*}"
      break
    done <<<"$rename_rows"
    [[ -n "$d" ]] || return 1
    case "$d" in
      go/internal/*|go/cmd/*|go/tools/internal/*|go/tools/cmd/*) ;;
      *) return 1 ;;
    esac
    if [[ -z "$dest" ]]; then
      dest="$d"
    elif [[ "$d" != "$dest" ]]; then
      return 1
    fi
  done
  printf '%s\n' "$dest"
}

# staged_dir_deleted reports whether every staged change under dir is a
# deletion (no renames, modifications, or additions reference it). Used to
# tell a whole-package removal apart from a partial move that drops files.
staged_dir_deleted() {
  local dir="$1" s old new
  local rows found=0
  rows="$(git -C "$repo_root" diff --cached --name-status 2>/dev/null || true)"
  [[ -n "$rows" ]] || return 1
  while IFS=$'\t' read -r s old _new; do
    case "$old" in
      "${dir}/"*) ;;
      *) continue ;;
    esac
    case "$s" in
      D*) ;;
      *) return 1 ;;
    esac
    found=1
  done <<<"$rows"
  [[ "$found" -eq 1 ]]
}

missing=0
for dir in "${package_dirs[@]}"; do
  check_dir="$dir"
  if [ ! -f "$repo_root/$dir/doc.go" ] && dest="$(staged_rename_dest "$dir")"; then
    check_dir="$dest"
  fi
  # Staged package deletion: the dir list derives from the committed
  # base...HEAD diff while the doc check reads the live worktree, so a
  # commit that removes a whole package still names its added files after
  # the worktree already lost them. Skip only when BOTH hold: the worktree
  # dir holds no Go sources anymore, AND every staged row under the
  # committed dir is a deletion. The second condition keeps partial moves
  # honest: a staged rename that drops a doc file at the destination still
  # fails below, as does a surviving package that merely lost a doc file.
  has_go=0
  for _g in "$repo_root/$check_dir"/*.go; do
    if [ -e "$_g" ]; then
      has_go=1
      break
    fi
  done
  if [ "$has_go" -eq 0 ] && staged_dir_deleted "$dir"; then
    continue
  fi
  for required in doc.go README.md; do
    if [ ! -f "$repo_root/$check_dir/$required" ]; then
      printf 'verify-package-docs: %s is missing %s\n' "$check_dir" "$required" >&2
      missing=1
    fi
  done
done

if [ "$missing" -ne 0 ]; then
  {
    printf '\nEvery changed Go package under go/internal, go/cmd, go/tools/internal, or go/tools/cmd must carry:\n'
    printf '  - doc.go for go doc users\n'
    printf '  - README.md for human architecture and operations context\n'
    printf '\nThis keeps new collectors and runtime packages from bypassing the concrete\n'
    printf 'package guidance that reviewers and AI agents rely on.\n'
  } >&2
  gate_fail_with_fix "changed Go package(s) missing doc.go and/or README.md" \
    "add doc.go and README.md to each listed package, then re-run bash scripts/verify/package-docs.sh"
  exit 1
fi

printf 'verify-package-docs: changed Go package docs present\n'

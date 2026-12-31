#!/usr/bin/env bash
#
# verify-docs-refs.sh - fail a docs page that cites a scripts/*.sh|*.py|*.awk
# path that does not exist in this repo (#5125 workstream 3, deliverable A).
#
# Scope (v1, deliberately narrow): script-PATH existence only. No flag or
# env-var checking inside the cited script — precision first, since false
# positives are how a gate gets muted/ignored instead of trusted.
#
# Discovery regex: [A-Za-z0-9_./-]*scripts/[A-Za-z0-9_./-]+\.(sh|py|awk)\b,
# run against every docs/public/**/*.md and docs/internal/**/*.md file
# (internal pages reported with an internal/ prefix), matched over the raw
# line text so it finds a citation whether it sits inside inline code
# (`scripts/foo.sh`) or plain prose. The leading path class captures the FULL
# cited path (`examples/demo/scripts/foo.sh`), never just the `scripts/`
# suffix — truncating to the suffix and checking at repo root wrongly flags
# live nested scripts (#5125 review finding). A fenced code block that is
# clearly EXAMPLE OUTPUT rather than an instruction still counts — a cited
# path is a cited path regardless of which markdown construct it sits in, so
# this script does NOT special-case ``` fences.
#
# Resolution rules, in order:
#   1. The full cited path, joined to the repo root, exists -> resolvable.
#   2. Otherwise a BARE citation (path starts with `scripts/`, no parent
#      prefix) falls back to tree-wide resolution: if any `**/<path>` exists
#      in the repo it is resolvable. This accepts the implied-cd convention
#      the extension docs use ("From the package directory: bash
#      scripts/foo.sh"). Deliberate leniency: a blocking gate that cries wolf
#      gets baselined around instead of trusted. The cost is that a dead BARE
#      citation is masked whenever ANY directory in the tree carries a
#      scripts/ file with the same relative path — generic basenames like
#      scripts/run.sh or scripts/test.sh in unrelated packages collide, so
#      the fallback can resolve a citation to a script the author never
#      meant. Precision over recall, on purpose; full-path citations do not
#      have this ambiguity and are the recommended form.
#   3. A citation that resolves nowhere is DEAD — with one conditional
#      second chance: a citation under `ESHU_DEPLOY_CHECKOUT/` (scripts that
#      moved to the eshu-deploy checkout under #8871) is checked against
#      `$ESHU_DEPLOY_CHECKOUT` when that variable is set (#9497). A target
#      present in the checkout resolves; a missing one fails the gate even
#      though it sits in the baseline. Without a checkout the baseline stays
#      the advisory fallback and the citation passes.
#
# Exclusions:
#   - a candidate containing <, >, *, or the ellipsis character (…) is
#     documentation shorthand (`scripts/<name>.sh`, `scripts/*.sh`), not a
#     citation. The regex class already excludes those characters; the guard
#     is kept explicit so the rule survives if the regex is ever loosened.
#   - a candidate containing `..` is skipped: the existence check joins the
#     path to the repo root, and a parent-escape must never read outside it.
#   - a candidate starting with `/` is an absolute path (or the tail of a
#     URL like https://host/scripts/x.sh, whose match begins at the `//`),
#     not a repo-relative citation.
#
# Burn-down baseline: scripts/baselines/docs-refs-baseline.txt lists known dead
# references as "<doc-relpath> <missing-script-path>" pairs (mirroring the
# <path> <count> shape of scripts/baselines/heredoc-budget-baseline.txt /
# go/tools/internal/devcmd/heredoc-budget). A dead reference NOT in the baseline fails the
# gate; one already in the baseline passes; a baselined pair whose script
# gets created is simply not dead anymore (shrinking is progress, never a
# failure). Regenerate with `bash scripts/verify/docs-refs.sh -update`.
#
# Runs under both macOS's stock /bin/bash 3.2 and Homebrew bash >= 5.1: no
# `declare -A` (bash 4+), no bash arrays for the baseline diff (comm(1) does
# the set difference instead), and no heredoc or `<<<` here-string carries
# any body — every multi-line body here is either a small fixed printf
# sequence or a process-substituted `rg`/`comm` pipeline, so the bash 5.1+
# heredoc-pipe deadlock (#5019/#5074) and the `<<<`-into-while-read hang
# (#4718) cannot occur.
set -euo pipefail

# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "$(cd "$(dirname "$0")" && pwd)/../lib/common/gate-fix-hint.sh"

repo_root="${ESHU_DOCS_REFS_REPO_ROOT:-$(cd "$(dirname "$0")/../.." && pwd)}"
docs_root="${repo_root}/docs/public"
internal_docs_root="${repo_root}/docs/internal"
baseline_path="${ESHU_DOCS_REFS_BASELINE_PATH:-${repo_root}/scripts/baselines/docs-refs-baseline.txt}"

# One process-wide scratch dir, cleaned up on EXIT. A function-local
# `trap ... RETURN` is NOT used for this: bash traps are process-global, not
# function-scoped, so a RETURN trap set inside cmd_check would keep firing
# on every later function return (including main's own), reading a now
# out-of-scope `local` variable and aborting under `set -u`.
tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT

log() {
  printf 'verify-docs-refs: %s\n' "$*" >&2
}

usage() {
  printf 'usage: %s [-update]\n' "${0##*/}"
  printf '  (no args)  check docs/public and docs/internal script citations against %s\n' "${baseline_path}"
  printf '  -update    regenerate the baseline from the current tree\n'
}

command -v rg >/dev/null 2>&1 || {
  log "missing required tool: rg"
  exit 1
}
[[ -d "${docs_root}" ]] || {
  log "docs root not found: ${docs_root}"
  exit 1
}

scan_citations_in_root() {
  local root="$1"
  local prefix="$2"
  (cd "${root}" && rg --no-heading --no-line-number -o -g '*.md' \
    '[A-Za-z0-9_./-]*scripts/[A-Za-z0-9_./-]+\.(sh|py|awk)\b' . 2>/dev/null || true) \
    | LC_ALL=C awk -v prefix="${prefix}" '{
        idx = index($0, ":"); if (idx == 0) next
        rel = substr($0, 1, idx - 1); m = substr($0, idx + 1)
        sub(/^\.\//, "", rel)
        if (m == "" || rel == "") next
        if (m ~ /\.\./) next
        if (m ~ /^\//) next
        if (index(m, "<") || index(m, ">") || index(m, "*") || index(m, "\xe2\x80\xa6")) next
        print prefix rel " " m
      }'
}

# scan_citations emits one "<doc-relpath> <full-cited-path>" line per unique
# citation found across docs/public/**/*.md and (when present)
# docs/internal/**/*.md (prefixed with internal/), sorted for determinism.
scan_citations() {
  {
    scan_citations_in_root "${docs_root}" ""
    if [[ -d "${internal_docs_root}" ]]; then
      scan_citations_in_root "${internal_docs_root}" "internal/"
    fi
  } | LC_ALL=C sort -u
}

# dead_citations filters a citations file down to pairs that resolve nowhere:
# not at the full cited path from the repo root, and — for bare scripts/NAME
# citations only — not at any **/scripts/NAME in the tree (the implied-cd
# fallback documented in the header). Fed from a regular file, not a pipe.
dead_citations() {
  local citations_file="$1"
  local rel path
  while IFS=' ' read -r rel path; do
    [ -z "${rel}" ] && continue
    [[ -f "${repo_root}/${path}" ]] && continue
    case "${path}" in
      scripts/*)
        if [ -n "$(cd "${repo_root}" && rg --files -g "**/${path}" 2>/dev/null | head -1)" ]; then
          continue
        fi
        ;;
    esac
    printf '%s %s\n' "${rel}" "${path}"
  done <"${citations_file}"
}

# validate_baseline fails closed: a baseline that exists but cannot be read,
# or that contains a non-comment/non-blank line that is not exactly
# "<doc-relpath> <script-path>", is a registry bug, not an empty baseline.
validate_baseline() {
  local path="$1"
  [[ -e "${path}" ]] || return 0
  if [[ ! -r "${path}" ]]; then
    log "baseline not readable: ${path}"
    return 1
  fi
  local lineno=0
  local line
  local nf
  while IFS= read -r line || [[ -n "${line}" ]]; do
    lineno=$((lineno + 1))
    [[ -z "${line}" ]] && continue
    case "${line}" in
      '#'*) continue ;;
    esac
    nf="$(printf '%s\n' "${line}" | awk '{ print NF }')"
    if [[ "${nf}" -ne 2 ]]; then
      log "baseline malformed at line ${lineno}: expected \"<doc-relpath> <script-path>\", got: ${line}"
      return 1
    fi
  done <"${path}"
  return 0
}

# baseline_pairs emits the baseline's data lines (comments/blanks stripped),
# sorted for a deterministic comm(1) diff. Assumes validate_baseline already
# passed.
baseline_pairs() {
  local path="$1"
  [[ -f "${path}" ]] || return 0
  rg -v '^[[:space:]]*(#.*)?$' "${path}" 2>/dev/null | LC_ALL=C sort -u || true
}

baseline_header() {
  printf '%s\n' '# scripts/baselines/docs-refs-baseline.txt'
  printf '%s\n' '#'
  printf '%s\n' '# Burn-down baseline for scripts/verify/docs-refs.sh (#5125 workstream 3).'
  printf '%s\n' '# Every docs/public/**/*.md and docs/internal/**/*.md page is scanned for'
  printf '%s\n' '# a cited scripts/*.sh, *.py, or *.awk path; a citation whose path does'
  printf '%s\n' '# not exist in the repo is a dead reference. The gate fails a dead'
  printf '%s\n' '# reference that is NOT listed below, passes one that is, and treats a'
  printf '%s\n' '# baselined pair whose script later gets created as burn-down progress'
  printf '%s\n' '# (shrinking the file is fine; growing it past the current dead-reference'
  printf '%s\n' '# count for an existing pair is not possible — a pair is either dead or'
  printf '%s\n' '# it is removed).'
  printf '%s\n' '#'
  printf '%s\n' '# Regenerate with:'
  printf '%s\n' '#   bash scripts/verify/docs-refs.sh -update'
  printf '%s\n' '#'
  printf '%s\n' '# <doc-page-relpath> <missing-script-path>'
}

cmd_update() {
  scan_citations >"${tmp_dir}/citations.txt"
  local tmp="${tmp_dir}/new-baseline.txt"
  {
    baseline_header
    dead_citations "${tmp_dir}/citations.txt"
  } >"${tmp}"
  mkdir -p "$(dirname "${baseline_path}")"
  cp "${tmp}" "${baseline_path}"
  local n
  n="$(rg -c '^[^#[:space:]]' "${baseline_path}" 2>/dev/null || printf '0')"
  log "baseline updated: ${n} dead reference(s) at ${baseline_path}"
}

# check_external_refs resolves the DEAD citations that live outside this
# repo (`ESHU_DEPLOY_CHECKOUT/...`, scripts that moved to the eshu-deploy
# checkout under #8871) against the checkout when ESHU_DEPLOY_CHECKOUT is
# set (#9497). A target present in the checkout is fine; a missing one fails
# the gate even though the baseline exempts it. Without a checkout the
# baseline stays the advisory fallback (pass). A set-but-absent checkout
# fails closed, matching the twin-pin helpers
# (scripts/verify/hosted-governance-proof.sh). Reads dead.txt, which
# cmd_check already populated; the `..` and leading-`/` guards from the
# scan still apply because only scanned citations reach that file.
check_external_refs() {
  [ -n "${ESHU_DEPLOY_CHECKOUT:-}" ] || return 0
  if [[ ! -d "${ESHU_DEPLOY_CHECKOUT}" ]]; then
    log "ESHU_DEPLOY_CHECKOUT is set but not a directory: ${ESHU_DEPLOY_CHECKOUT}"
    return 1
  fi
  local missing_count=0
  local rel path target
  while IFS=' ' read -r rel path; do
    [ -z "${rel}" ] && continue
    case "${path}" in
      ESHU_DEPLOY_CHECKOUT/*) ;;
      *) continue ;;
    esac
    target="${path#ESHU_DEPLOY_CHECKOUT/}"
    if [[ -f "${ESHU_DEPLOY_CHECKOUT}/${target}" ]]; then
      continue
    fi
    log "${rel} cites missing external script ${path} (absent from ESHU_DEPLOY_CHECKOUT=${ESHU_DEPLOY_CHECKOUT})"
    missing_count=$((missing_count + 1))
  done <"${tmp_dir}/dead.txt"
  if [[ "${missing_count}" -gt 0 ]]; then
    log "${missing_count} external script reference(s) missing from the deploy checkout"
    return 1
  fi
  return 0
}

cmd_check() {
  validate_baseline "${baseline_path}" || exit 1

  scan_citations >"${tmp_dir}/citations.txt"
  dead_citations "${tmp_dir}/citations.txt" >"${tmp_dir}/dead.txt"
  baseline_pairs "${baseline_path}" >"${tmp_dir}/baseline.txt"
  comm -23 "${tmp_dir}/dead.txt" "${tmp_dir}/baseline.txt" >"${tmp_dir}/new.txt" || true

  local new_count
  new_count="$(awk 'NF' "${tmp_dir}/new.txt" | wc -l | tr -d ' ')"
  if [[ "${new_count}" -gt 0 ]]; then
    while IFS=' ' read -r rel path; do
      [ -z "${rel}" ] && continue
      log "${rel} cites missing script ${path} (not in ${baseline_path})"
    done <"${tmp_dir}/new.txt"
    log "${new_count} dead script reference(s) not in the baseline"
    return 1
  fi

  check_external_refs || return 1

  local citation_count dead_count external_count
  citation_count="$(awk 'NF' "${tmp_dir}/citations.txt" | wc -l | tr -d ' ')"
  dead_count="$(awk 'NF' "${tmp_dir}/dead.txt" | wc -l | tr -d ' ')"
  external_count="$(awk '$2 ~ /^ESHU_DEPLOY_CHECKOUT\// { c++ } END { print c+0 }' "${tmp_dir}/dead.txt")"
  if [ -n "${ESHU_DEPLOY_CHECKOUT:-}" ]; then
    log "OK: ${citation_count} script citation(s) checked, ${dead_count} baselined dead reference(s), ${external_count} external reference(s) resolved against ESHU_DEPLOY_CHECKOUT"
  else
    log "OK: ${citation_count} script citation(s) checked, ${dead_count} baselined dead reference(s)"
  fi
  return 0
}

main() {
  case "${1:-}" in
    "") cmd_check || gate_fail_with_fix \
      "docs page(s) cite script path(s) that do not exist" \
      "fix the cited path in the listed doc page (or record deliberate debt via bash scripts/verify/docs-refs.sh -update), then re-run bash scripts/verify/docs-refs.sh" ;;
    -update) cmd_update ;;
    -h | --help) usage ;;
    *)
      log "unknown argument: $1"
      usage >&2
      exit 2
      ;;
  esac
}

main "$@"

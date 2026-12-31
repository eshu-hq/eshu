#!/usr/bin/env bash
# verify-public-hygiene.sh — block cryptic internal codes, legacy jargon, and
# raw tracker references across Eshu's public documentation, Grafana dashboards,
# GitHub workflow display names, and CI gate display names.
#
# Scanned surfaces:
#   1. Public docs: README.md, docs/public/**/*.md (excluding
#      docs/public/releases/**, docs/public/decisions/**, and
#      docs/public/reference/generated/**)
#   2. Dashboards: docs/dashboards/*.json and
#      scripts/lib/common/operator-dashboard-*.json.tmpl
#   3. Workflow names: top-level `name:` lines in .github/workflows/*.yml
#   4. CI gate display names: `name:` lines in specs/ci/gates.d/*.yaml and
#      specs/ci-gates.v1.yaml
#
# Blocked tokens:
#   - \bB-[0-9]+\b
#   - \bC-[0-9]+\b
#   - \bPR-[A-Z][0-9]+\b
#   - \bR-[0-9]+\b
#   - \bIf[aá][[:space:]]+P[0-9]+\b (case-insensitive)
#   - \bOd[uù]\b (case-insensitive; allowed once as a single non-heading
#     historical origin note in docs/public/concepts/conformance-and-testing.md)
#   - Raw #[0-9]{3,5}\b tracker references (excluding CSS/JSON hex colors,
#     URL/Markdown/HTML anchors, HTML numeric entities, and Markdown headings)
#
# Usage:
#   verify-public-hygiene.sh [--all] [--gates-only] [--diff] [--files <path...>]
#
# Environment overrides (for deterministic tests):
#   ESHU_PUBLIC_HYGIENE_REPO_ROOT  repository root to scan
#   ESHU_PUBLIC_HYGIENE_BASE       git base commit for --diff / --files mode
#
# Runs under macOS stock bash 3.2 as well as bash 5.x.
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"
repo_root="${ESHU_PUBLIC_HYGIENE_REPO_ROOT:-$(cd "${script_dir}/../.." && pwd)}"

# shellcheck source=scripts/lib/common/gate-diff-base.sh
. "${script_dir}/../lib/common/gate-diff-base.sh"
# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "${script_dir}/../lib/common/gate-fix-hint.sh"

usage() {
  printf 'usage: %s [--all | --gates-only | --diff | --files <path...>] [--help]\n' "${0##*/}"
}

mode="all"
gates_only=0
explicit_files=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --all)
      mode="all"
      shift
      ;;
    --gates-only)
      mode="all"
      gates_only=1
      shift
      ;;
    --diff)
      mode="diff"
      shift
      ;;
    --files)
      mode="files"
      shift
      while [ "$#" -gt 0 ]; do
        explicit_files+=("$1")
        shift
      done
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *)
      printf 'verify-public-hygiene: unknown argument: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/eshu-public-hygiene.XXXXXX")"
trap 'rm -rf "$tmp_dir"' EXIT

cryptic_code_re='\b(B|C|R)-[0-9]+\b|\bPR-[A-Z][0-9]+\b|\bPR#[0-9]+\b|\beshu-hq/[A-Za-z0-9._-]+#[0-9]+\b|(?i)\b(If[aá][[:space:]]+P[0-9]+|Epic[[:space:]]+#?[0-9]+)\b'
odu_re='(?i)\b(Od[uù]|If[aá])\b'
tracker_ref_re='(^|[^[:alnum:]_&/#])#[0-9]{3,5}\b'
odu_allowed_doc='docs/public/concepts/conformance-and-testing.md'

failures=0
checked=0

fail_msg() {
  printf 'verify-public-hygiene: FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}

surface_for_path() {
  local rel="$1"
  case "$rel" in
    specs/ci-gates.v1.yaml)
      printf 'gate-spec'
      return 0
      ;;
    specs/ci/gates.d/*.yaml)
      case "${rel#specs/ci/gates.d/}" in
        */*) ;;
        *)
          printf 'gate-spec'
          return 0
          ;;
      esac
      ;;
  esac

  if [ "$gates_only" -eq 1 ]; then
    return 1
  fi

  case "$rel" in
    README.md)
      printf 'public-doc'
      return 0
      ;;
    docs/public/releases/*|docs/public/decisions/*|docs/public/reference/generated/*)
      return 1
      ;;
    docs/public/*.md)
      printf 'public-doc'
      return 0
      ;;
    docs/dashboards/*.json)
      case "${rel#docs/dashboards/}" in
        */*) return 1 ;;
        *)
          printf 'dashboard'
          return 0
          ;;
      esac
      ;;
    scripts/lib/common/operator-dashboard-*.json.tmpl)
      case "${rel#scripts/lib/common/}" in
        */*) return 1 ;;
        *)
          printf 'dashboard'
          return 0
          ;;
      esac
      ;;
    .github/workflows/*.yml)
      case "${rel#.github/workflows/}" in
        */*) return 1 ;;
        *)
          printf 'workflow'
          return 0
          ;;
      esac
      ;;
  esac
  return 1
}

# Filter a candidate text file down to the lines governed by the given surface.
filter_surface_lines() {
  local surface="$1"
  local in_file="$2"
  local out_file="$3"
  case "$surface" in
    workflow)
      awk '/^name:[[:space:]]*/ { print }' "$in_file" >"$out_file"
      ;;
    gate-spec)
      awk '/^[[:space:]]*name:[[:space:]]*/ { print }' "$in_file" >"$out_file"
      ;;
    *)
      cp "$in_file" "$out_file"
      ;;
  esac
}

# Strip allowed hash contexts (Markdown heading prefixes, URLs with fragments,
# Markdown link anchors, HTML href anchors, HTML numeric character entities,
# and 3-digit pure-numeric CSS/JSON hex colors) before checking #[0-9]{3,5}\b.
sanitize_for_tracker_scan() {
  local in_file="$1"
  local out_file="$2"
  awk '
    {
      line = $0
      sub(/^[[:space:]]*#+[[:space:]]+/, "", line)
      gsub(/https?:\/\/[^[:space:])>"\047]+/, "", line)
      gsub(/\]\([^)]*#[^)]*\)/, "]()", line)
      gsub(/[Hh][Rr][Ee][Ff]=[[:space:]]*"[^"]*#[^"]*"/, "href=\"\"", line)
      gsub(/[Hh][Rr][Ee][Ff]=[[:space:]]*\047[^\047]*#[^\047]*\047/, "href=\047\047", line)
      gsub(/&#[0-9]+;/, "", line)
      gsub(/([Cc][Oo][Ll][Oo][Rr]|[Bb][Aa][Cc][Kk][Gg][Rr][Oo][Uu][Nn][Dd](-[Cc][Oo][Ll][Oo][Rr])?|[Bb][Oo][Rr][Dd][Ee][Rr](-[Cc][Oo][Ll][Oo][Rr])?|[Ff][Ii][Ll][Ll]|[Ss][Tt][Rr][Oo][Kk][Ee])["\047]?[[:space:]]*[:=][[:space:]]*["\047]?#[0-9][0-9][0-9]["\047]?/, "", line)
      print line
    }
  ' "$in_file" >"$out_file"
}

check_odu_exception() {
  local rel="$1"
  local abs="${repo_root}/${rel}"
  local source_file="$2"
  local target_file="$source_file"
  if [ -f "$abs" ]; then
    target_file="$abs"
  fi

  local heading_rc=0
  rg --no-config -q -e '^[[:space:]]*#+[[:space:]].*(?i)\bOd[uù]\b' "$target_file" || heading_rc=$?
  if [ "$heading_rc" -eq 0 ]; then
    fail_msg "${rel}: Odù/Odu is not allowed in headings (at most one 1-sentence historical origin note is permitted)"
    return 0
  elif [ "$heading_rc" -gt 1 ]; then
    printf 'verify-public-hygiene: rg failed checking heading in %s (exit %s)\n' "$rel" "$heading_rc" >&2
    exit 2
  fi

  local count
  count="$(rg --no-config -o -e "$odu_re" "$target_file" 2>/dev/null | wc -l | tr -d '[:space:]')"
  if [ "${count:-0}" -gt 1 ]; then
    fail_msg "${rel}: found ${count} Odù/Odu references; at most one 1-sentence historical origin note is permitted in ${odu_allowed_doc}"
  fi
}

scan_file_content() {
  local rel="$1"
  local surface="$2"
  local raw_file="$3"
  local filtered="${tmp_dir}/filtered.txt"
  local sanitized="${tmp_dir}/sanitized.txt"
  local hits="${tmp_dir}/hits.txt"

  filter_surface_lines "$surface" "$raw_file" "$filtered"
  [ -s "$filtered" ] || return 0
  checked=$((checked + 1))

  local rg_rc=0
  rg --no-config -n -e "$cryptic_code_re" "$filtered" >"$hits" || rg_rc=$?
  if [ "$rg_rc" -eq 0 ]; then
    local sample
    sample="$(head -n 1 "$hits")"
    fail_msg "${rel} (${surface}): banned internal code (${sample})"
  elif [ "$rg_rc" -gt 1 ]; then
    printf 'verify-public-hygiene: rg failed scanning internal codes in %s (exit %s)\n' "$rel" "$rg_rc" >&2
    exit 2
  fi

  if [ "$surface" != "workflow" ]; then
    rg_rc=0
    rg --no-config -n -e "$odu_re" "$filtered" >"$hits" || rg_rc=$?
    if [ "$rg_rc" -eq 0 ]; then
      if [ "$rel" = "$odu_allowed_doc" ]; then
        check_odu_exception "$rel" "$filtered"
      else
        local sample
        sample="$(head -n 1 "$hits")"
        fail_msg "${rel} (${surface}): banned legacy conformance term (${sample}); use plain English ('scenario' / 'Conformance Suite')"
      fi
    elif [ "$rg_rc" -gt 1 ]; then
      printf 'verify-public-hygiene: rg failed scanning legacy conformance terms in %s (exit %s)\n' "$rel" "$rg_rc" >&2
      exit 2
    fi
  else
    rg_rc=0
    rg --no-config -n -e '(?i)\bOd[uù]\b' "$filtered" >"$hits" || rg_rc=$?
    if [ "$rg_rc" -eq 0 ]; then
      local sample
      sample="$(head -n 1 "$hits")"
      fail_msg "${rel} (${surface}): banned Odù/Odu term (${sample}); use plain English ('scenario' / 'Conformance Suite')"
    elif [ "$rg_rc" -gt 1 ]; then
      printf 'verify-public-hygiene: rg failed scanning Odù/Odu in %s (exit %s)\n' "$rel" "$rg_rc" >&2
      exit 2
    fi
  fi

  sanitize_for_tracker_scan "$filtered" "$sanitized"
  rg_rc=0
  rg --no-config -n -e "$tracker_ref_re" "$sanitized" >"$hits" || rg_rc=$?
  if [ "$rg_rc" -eq 0 ]; then
    local sample
    sample="$(head -n 1 "$hits")"
    fail_msg "${rel} (${surface}): banned raw tracker reference (${sample}); describe behavior without citing issue numbers"
  elif [ "$rg_rc" -gt 1 ]; then
    printf 'verify-public-hygiene: rg failed scanning tracker references in %s (exit %s)\n' "$rel" "$rg_rc" >&2
    exit 2
  fi
}

list_repo_candidates() {
  local out_file="$1"
  if git -C "$repo_root" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    if [ "$gates_only" -eq 1 ]; then
      git -C "$repo_root" ls-files --cached --others --exclude-standard -- \
        'specs/ci/gates.d/*.yaml' 'specs/ci-gates.v1.yaml' | LC_ALL=C sort -u >"$out_file"
    else
      git -C "$repo_root" ls-files --cached --others --exclude-standard -- \
        'README.md' \
        'docs/public/*.md' \
        'docs/dashboards/*.json' \
        'scripts/lib/common/operator-dashboard-*.json.tmpl' \
        '.github/workflows/*.yml' \
        'specs/ci/gates.d/*.yaml' \
        'specs/ci-gates.v1.yaml' | LC_ALL=C sort -u >"$out_file"
    fi
    return 0
  fi

  : >"$out_file"
  local candidate
  for candidate in README.md specs/ci-gates.v1.yaml; do
    [ -f "${repo_root}/${candidate}" ] && printf '%s\n' "$candidate" >>"$out_file"
  done
  local dir
  for dir in docs/public docs/dashboards scripts/lib/common .github/workflows specs/ci/gates.d; do
    [ -d "${repo_root}/${dir}" ] || continue
    (cd "$repo_root" && rg --no-config --files "$dir") >>"$out_file"
  done
  LC_ALL=C sort -u "$out_file" -o "$out_file"
}

resolve_base_commit() {
  local base_override=""
  if [ "$mode" = "files" ] && [ -z "${ESHU_PUBLIC_HYGIENE_BASE:-}" ]; then
    if git -C "$repo_root" rev-parse --verify origin/main >/dev/null 2>&1; then
      base_override="$(git -C "$repo_root" merge-base origin/main HEAD 2>/dev/null || true)"
    fi
    if [ -z "$base_override" ] && git -C "$repo_root" rev-parse --verify HEAD >/dev/null 2>&1; then
      base_override="HEAD"
    fi
    resolved_base="$base_override"
    return 0
  fi

  base_override="${ESHU_PUBLIC_HYGIENE_BASE:-$(eshu_gate_merge_ref_parent "$repo_root")}"
  eshu_gate_resolve_diff_base "verify-public-hygiene" "$repo_root" "$base_override"
  resolved_base="$eshu_gate_diff_base"
}

if [ "$mode" = "all" ]; then
  candidates="${tmp_dir}/candidates.txt"
  list_repo_candidates "$candidates"
  while IFS= read -r rel; do
    [ -n "$rel" ] || continue
    [ -f "${repo_root}/${rel}" ] || continue
    surface="$(surface_for_path "$rel" || true)"
    [ -n "$surface" ] || continue
    scan_file_content "$rel" "$surface" "${repo_root}/${rel}"
  done <"$candidates"
elif [ "$mode" = "files" ]; then
  resolved_base=""
  if git -C "$repo_root" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    resolve_base_commit
    if [ -n "$resolved_base" ] && ! git -C "$repo_root" cat-file -e "${resolved_base}^{commit}" 2>/dev/null; then
      printf 'verify-public-hygiene: base commit %s is not present in %s\n' "$resolved_base" "$repo_root" >&2
      exit 2
    fi
  fi
  if [ "${#explicit_files[@]}" -gt 0 ]; then
    for rel in "${explicit_files[@]}"; do
      [ -f "${repo_root}/${rel}" ] || continue
      surface="$(surface_for_path "$rel" || true)"
      [ -n "$surface" ] || continue
      added_file="${tmp_dir}/added.txt"
      if [ -n "$resolved_base" ] && git -C "$repo_root" cat-file -e "${resolved_base}:${rel}" 2>/dev/null; then
        git -C "$repo_root" diff --unified=0 "$resolved_base" -- "$rel" \
          | awk 'substr($0, 1, 1) == "+" && substr($0, 1, 3) != "+++" { print substr($0, 2) }' >"$added_file"
      else
        cp "${repo_root}/${rel}" "$added_file"
      fi
      scan_file_content "$rel" "$surface" "$added_file"
    done
  fi
else
  resolved_base=""
  resolve_base_commit
  if [ -n "$resolved_base" ]; then
    if ! git -C "$repo_root" cat-file -e "${resolved_base}^{commit}" 2>/dev/null; then
      printf 'verify-public-hygiene: base commit %s is not present in %s\n' "$resolved_base" "$repo_root" >&2
      exit 2
    fi
    if git -C "$repo_root" merge-base "$resolved_base" HEAD >/dev/null 2>&1; then
      diff_range="${resolved_base}...HEAD"
    else
      diff_range="${resolved_base}..HEAD"
    fi
    changed_files="${tmp_dir}/changed.txt"
    git -C "$repo_root" diff --no-renames --name-only --diff-filter=AM "$diff_range" >"$changed_files"
    while IFS= read -r rel; do
      [ -n "$rel" ] || continue
      surface="$(surface_for_path "$rel" || true)"
      [ -n "$surface" ] || continue
      added_file="${tmp_dir}/added.txt"
      git -C "$repo_root" diff --no-renames --unified=0 "$diff_range" -- "$rel" \
        | awk 'substr($0, 1, 1) == "+" && substr($0, 1, 3) != "+++" { print substr($0, 2) }' >"$added_file"
      scan_file_content "$rel" "$surface" "$added_file"
    done <"$changed_files"
  fi
fi

if [ "$failures" -gt 0 ]; then
  printf 'verify-public-hygiene: %d violation(s)\n' "$failures" >&2
  gate_print_fix "replace internal codes (B-N/C-N/PR-XN/R-N/Ifa PN/Odù) and raw #NNN tracker refs with plain English, then re-run bash scripts/verify/public-hygiene.sh"
  exit 1
fi

printf 'verify-public-hygiene: PASS (%d surface file(s) clean)\n' "$checked"

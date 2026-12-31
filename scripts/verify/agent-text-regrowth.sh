#!/usr/bin/env bash
# scripts/verify/agent-text-regrowth.sh
#
# Regrowth guard for agent-facing text that the 2026-12 ablation removed.
# The ablation (a pre-registered comparison of the full text set against a
# minimal root) found that scoped AGENTS.md files and the agent-process pages
# under docs/internal did not improve outcomes, so they were deleted. This gate
# keeps them from coming back by accident. It fails when any TRACKED path is:
#
#   (a) any file named AGENTS.md below the repository root, or any AGENTS-*.md
#       file anywhere in the repository (root or nested). The allowlist is
#       empty (#12036);
#   (b) an agent-process page directly under docs/internal: agent-*.md,
#       writing-for-agents.md, claim-evidence-locations.md or
#       updating-docs.md.
#
# The root AGENTS.md is the one agent canon and is deliberately NOT matched.
# Durable package contracts belong in the package's doc.go and README.md.
# The root-size cap is a separate check and is not part of this script.
#
# Usage:
#   scripts/verify/agent-text-regrowth.sh
#
# Environment:
#   ESHU_AGENT_TEXT_REGROWTH_REPO_ROOT  repo to scan (default: this script's repo)
#
# Exit codes: 0 clean, 1 a forbidden path is tracked, 2 usage, git or ripgrep
# failure (rg missing, or exiting with any status other than 0 or 1).
set -euo pipefail

repo_root="${ESHU_AGENT_TEXT_REGROWTH_REPO_ROOT:-}"
if [ -z "$repo_root" ]; then
  # Derive the root from the script's own location, not `git rev-parse
  # --show-toplevel`: git hooks export GIT_DIR, which breaks the latter from a
  # subdirectory. The script always lives at <repo>/scripts/.
  repo_root="$(cd "$(dirname "$0")/../.." && pwd)"
fi

if ! tracked="$(git -C "$repo_root" ls-files)"; then
  printf 'verify-agent-text-regrowth: git ls-files failed in %s\n' "$repo_root" >&2
  exit 2
fi

# git ls-files quotes a path with unusual bytes, hence the optional quotes.
# Rejects any non-root AGENTS.md and any AGENTS-*.md at root or nested, while
# keeping the root AGENTS.md canon and unrelated *AGENTS.md names clean.
nested_pattern='(/AGENTS\.md|(^"?|/)AGENTS-[^/"]*\.md)"?$'
process_pattern='^docs/internal/(agent-[^/]+\.md|writing-for-agents\.md|claim-evidence-locations\.md|updating-docs\.md)$'

# rg exits 1 for "no match" and 2 or 127 when it could not run. Only 1 is a
# clean result: swallowing the rest would let a host without ripgrep pass.
if ! command -v rg >/dev/null 2>&1; then
  printf 'verify-agent-text-regrowth: ripgrep (rg) is required but not on PATH\n' >&2
  exit 2
fi
# find_hits PATTERN: print tracked paths that match, or exit 2 if rg failed.
find_hits() {
  local out rc=0
  out="$(printf '%s\n' "$tracked" | rg -e "$1")" || rc=$?
  if [ "$rc" -gt 1 ]; then
    printf 'verify-agent-text-regrowth: rg failed with status %s\n' "$rc" >&2
    exit 2
  fi
  printf '%s' "$out"
}
nested_hits="$(find_hits "$nested_pattern")" || exit 2
process_hits="$(find_hits "$process_pattern")" || exit 2

status=0
if [ -n "$nested_hits" ]; then
  {
    printf 'verify-agent-text-regrowth: non-root AGENTS.md or AGENTS-*.md is tracked (the allowlist is empty):\n'
    printf '%s\n' "$nested_hits" | sed 's/^/  /'
    printf '  Put durable package contracts in the package doc.go and README.md; the root\n'
    printf '  AGENTS.md is the only agent canon.\n'
  } >&2
  status=1
fi
if [ -n "$process_hits" ]; then
  {
    printf 'verify-agent-text-regrowth: agent-process page is tracked under docs/internal:\n'
    printf '%s\n' "$process_hits" | sed 's/^/  /'
    printf '  These pages were removed after the ablation showed no outcome benefit. Keep\n'
    printf '  the rule in the root AGENTS.md, a gate script, or docs/public/reference.\n'
  } >&2
  status=1
fi

if [ "$status" -eq 0 ]; then
  printf 'verify-agent-text-regrowth: no non-root AGENTS.md, AGENTS-*.md, or agent-process pages are tracked.\n'
fi
exit "$status"

#!/usr/bin/env bash
# Tests for scripts/verify/gate-fix-hints.sh and scripts/lib/common/gate-fix-hint.sh.
#
# Proves RED on a new scripts/verify/*.sh without a FIX: hint and GREEN once
# gate_fail_with_fix or a FIX: line is added. Hermetic: builds fixture trees
# under a temp dir and drives the ratchet through its ESHU_GATE_FIX_HINTS_*
# seams, so no fixture ever lands in the real scripts/ tree.
#
# Usage: bash scripts/tests/test-verify-gate-fix-hints.sh
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ratchet="${repo_root}/scripts/verify/gate-fix-hints.sh"
helper="${repo_root}/scripts/lib/common/gate-fix-hint.sh"

failures=0
report() {
  local status="$1"
  shift
  printf '[%s] %s\n' "$status" "$*"
  if [ "$status" = "FAIL" ]; then
    failures=$((failures + 1))
  fi
}

# 1. The helper exists and gate_fail_with_fix prints FAIL: + FIX: to stderr.
if [ -f "$helper" ]; then
  # shellcheck source=scripts/lib/common/gate-fix-hint.sh
  . "$helper"
  out="$(gate_fail_with_fix "unit reason" "unit fix command" 2>&1 >/dev/null || true)"
  if printf '%s' "$out" | rg -q '^FAIL: unit reason' \
    && printf '%s' "$out" | rg -q '^FIX: unit fix command'; then
    report PASS "gate_fail_with_fix prints FAIL: + FIX: to stderr"
  else
    report FAIL "gate_fail_with_fix output wrong: ${out}"
  fi
  if gate_fail_with_fix "r" "f" >/dev/null 2>&1; then
    report FAIL "gate_fail_with_fix returned 0, want non-zero"
  else
    report PASS "gate_fail_with_fix returns non-zero"
  fi
else
  report FAIL "missing helper ${helper}"
fi

make_fixture() {
  # $1 = fixture root. Lays out scripts/ + a baseline exempting the legacy gate.
  local root="$1"
  mkdir -p "${root}/scripts/verify"
  printf '#!/usr/bin/env bash\nexit 1\n' >"${root}/scripts/verify/legacy.sh"
  printf '%s\n' "legacy.sh" >"${root}/baseline.txt"
}

# 2. RED: a new verify script without a FIX: hint fails the ratchet.
if [ -x "$ratchet" ]; then
  fixture="$(mktemp -d)"
  trap 'rm -rf "${fixture:-}"' EXIT
  make_fixture "$fixture"
  printf '#!/usr/bin/env bash\necho broken >&2\nexit 1\n' >"${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" 2>"${fixture}/red.err"; then
    report FAIL "ratchet passed a new verify script without FIX:, want RED"
  else
    if rg -q '^FIX:' "${fixture}/red.err"; then
      report PASS "ratchet RED on new verify script without FIX:, with its own FIX:"
    else
      report FAIL "ratchet RED but its own stderr lacks FIX:"
    fi
  fi

  # 2b. RED: a comment-only FIX: note is not a hint.
  printf '#!/usr/bin/env bash\n# FIX: run gen.sh\necho broken >&2\nexit 1\n' \
    >"${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" 2>"${fixture}/comment.err"; then
    report FAIL "ratchet passed a comment-only FIX:, want RED"
  else
    report PASS "ratchet RED on a comment-only FIX:"
  fi

  # 2c. RED: a PREFIX: substring merely contains FIX:, it is not a hint.
  printf '#!/usr/bin/env bash\necho "PREFIX: something" >&2\nexit 1\n' \
    >"${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" 2>"${fixture}/prefix.err"; then
    report FAIL "ratchet passed a PREFIX: substring, want RED"
  else
    report PASS "ratchet RED on a PREFIX: substring"
  fi

  # 2d. GREEN: a printf '\nFIX: ...' hint still passes: the escape's `n`
  # preceder is not a longer uppercase word like PREFIX:.
  printf '#!/usr/bin/env bash\nprintf "\\\\nFIX: run gen.sh" >&2\nexit 1\n' \
    >"${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" >/dev/null 2>&1; then
    report PASS "ratchet GREEN on a printf newline-escaped FIX: hint"
  else
    report FAIL "ratchet RED on a printf newline-escaped FIX: hint"
  fi

  # 2e. RED: an inline trailing `# FIX:` comment is prose, not a hint.
  printf '#!/usr/bin/env bash\necho hi # FIX: nope\n' \
    >"${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" 2>"${fixture}/trailing.err"; then
    report FAIL "ratchet passed an inline trailing FIX: comment, want RED"
  else
    report PASS "ratchet RED on an inline trailing FIX: comment"
  fi

  # 2f. GREEN: a `#` inside quotes is code, not a comment, so an emitted
  # printf "# FIX: ..." hint still counts after comment stripping.
  printf '#!/usr/bin/env bash\nprintf "# FIX: real\\n" >&2\nexit 1\n' \
    >"${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" >/dev/null 2>&1; then
    report PASS "ratchet GREEN on a quoted-hash FIX: hint"
  else
    report FAIL "ratchet RED on a quoted-hash FIX: hint"
  fi

  # 2g. GREEN: a trailing comment after a real call site changes nothing.
  printf '#!/usr/bin/env bash\ngate_fail_with_fix "broken" "run gen.sh" # trailing note\n' \
    >"${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" >/dev/null 2>&1; then
    report PASS "ratchet GREEN on a call site with a trailing comment"
  else
    report FAIL "ratchet RED on a call site with a trailing comment"
  fi

  # 3. GREEN: the same script using gate_fail_with_fix passes.
  printf '#!/usr/bin/env bash\nsource lib/gate-fix-hint.sh\ngate_fail_with_fix "broken" "run gen.sh"\n' \
    >"${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" 2>"${fixture}/green.err"; then
    report PASS "ratchet GREEN once gate_fail_with_fix is used"
  else
    report FAIL "ratchet RED after gate_fail_with_fix added: $(cat "${fixture}/green.err")"
  fi

  # 3b. GREEN: a gate using gate_print_fix also passes.
  printf '#!/usr/bin/env bash\nsource lib/gate-fix-hint.sh\necho broken >&2\ngate_print_fix "run gen.sh"\nexit 1\n' \
    >"${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" >/dev/null 2>&1; then
    report PASS "ratchet GREEN once gate_print_fix is used"
  else
    report FAIL "ratchet RED after gate_print_fix added"
  fi

  # 4. GREEN: a literal FIX: line also passes.
  printf '#!/usr/bin/env bash\necho broken >&2\necho "FIX: run gen.sh" >&2\nexit 1\n' \
    >"${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" >/dev/null 2>&1; then
    report PASS "ratchet GREEN on a literal FIX: line"
  else
    report FAIL "ratchet RED on a literal FIX: line"
  fi

  # 5. GREEN: a baselined legacy script without FIX: still passes.
  rm "${fixture}/scripts/verify/new-nohint.sh"
  if ESHU_GATE_FIX_HINTS_REPO_ROOT="$fixture" \
    ESHU_GATE_FIX_HINTS_BASELINE="${fixture}/baseline.txt" \
    bash "$ratchet" >/dev/null 2>&1; then
    report PASS "ratchet GREEN for baselined legacy script without FIX:"
  else
    report FAIL "ratchet RED for baselined legacy script"
  fi
  rm -rf "$fixture"
  trap - EXIT
else
  report FAIL "missing ratchet ${ratchet}"
fi

# 6. The real tree passes its own ratchet (baseline committed and current).
if [ -x "$ratchet" ] && bash "$ratchet" >/dev/null 2>&1; then
  report PASS "ratchet GREEN on the real tree"
else
  report FAIL "ratchet RED on the real tree"
fi

if [ "$failures" -ne 0 ]; then
  printf 'test-verify-gate-fix-hints: %d failure(s)\n' "$failures" >&2
  exit 1
fi
printf 'test-verify-gate-fix-hints: all checks passed\n'

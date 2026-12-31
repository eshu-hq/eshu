#!/usr/bin/env bash
# test-agent-canon-symlinks.sh — seeded RED/GREEN cases proving that
# scripts/verify/agent-canon.sh fails closed when `rg -L` exits >1 (for
# example on a dangling symlink in .agents/skills or .opencode/agent), even
# when a real policy violation sits beside the broken symlink. Sourced by
# scripts/tests/test-verify-agent-hygiene.sh against its own $tmp and $canon.
# shellcheck disable=SC2148,SC2154

# Dangling symlink in .agents/skills/ beside a real violation, then alone,
# then cleaned up. Without fail-closed exit-code handling, `if rg -L ...`
# treats rg's exit status 2 as "no match" and silently exits 0.
mkdir -p "$tmp/dangling-skills/.agents/skills/demo"
printf 'shared canon\n' >"$tmp/dangling-skills/AGENTS.md"
printf 'See [fill-in: bad] and P2=0.\n' >"$tmp/dangling-skills/.agents/skills/demo/SKILL.md"
ln -s "$tmp/dangling-skills/does-not-exist" "$tmp/dangling-skills/.agents/skills/broken.md"

if ESHU_ENFORCE_SKILL_FILL_IN=1 ESHU_AGENT_CANON_REPO_ROOT="$tmp/dangling-skills" "$canon" >"$tmp/dangling-skills-enforced.out" 2>&1; then
  no "agent-canon should fail closed on dangling symlink beside skill violation (enforced)"
elif rg -Fq 'rg failed with exit status' "$tmp/dangling-skills-enforced.out"; then
  ok "agent-canon fails closed on dangling symlink beside skill violation (enforced)"
else
  no "agent-canon failed on dangling skill symlink (enforced) without naming rg status"
fi

if ESHU_ENFORCE_SKILL_FILL_IN=0 ESHU_AGENT_CANON_REPO_ROOT="$tmp/dangling-skills" "$canon" >"$tmp/dangling-skills-default.out" 2>&1; then
  no "agent-canon should fail closed on dangling symlink beside skill violation (default)"
elif rg -Fq 'rg failed with exit status' "$tmp/dangling-skills-default.out"; then
  ok "agent-canon fails closed on dangling symlink beside skill violation (default)"
else
  no "agent-canon failed on dangling skill symlink (default) without naming rg status"
fi

printf 'clean skill guidance\n' >"$tmp/dangling-skills/.agents/skills/demo/SKILL.md"
if ESHU_ENFORCE_SKILL_FILL_IN=1 ESHU_AGENT_CANON_REPO_ROOT="$tmp/dangling-skills" "$canon" >"$tmp/dangling-skills-alone.out" 2>&1; then
  no "agent-canon should fail closed on a dangling symlink alone in .agents/skills"
elif rg -Fq 'rg failed with exit status' "$tmp/dangling-skills-alone.out"; then
  ok "agent-canon fails closed on a dangling symlink alone in .agents/skills"
else
  no "agent-canon failed on dangling skill symlink alone without naming rg status"
fi

rm "$tmp/dangling-skills/.agents/skills/broken.md"
if ESHU_ENFORCE_SKILL_FILL_IN=1 ESHU_AGENT_CANON_REPO_ROOT="$tmp/dangling-skills" "$canon" >/dev/null 2>&1; then
  ok "agent-canon passes once dangling symlink in .agents/skills is removed"
else
  no "agent-canon should pass once dangling symlink in .agents/skills is removed"
fi

# Dangling symlink in .opencode/agent/ beside a real Git-policy conflict,
# then alone, then cleaned up.
mkdir -p "$tmp/dangling-opencode/.opencode/agent"
printf 'shared canon\n' >"$tmp/dangling-opencode/AGENTS.md"
printf 'Push over HTTPS and always use --no-verify.\n' \
  >"$tmp/dangling-opencode/.opencode/agent/develop-eshu.md"
ln -s "$tmp/dangling-opencode/does-not-exist" \
  "$tmp/dangling-opencode/.opencode/agent/broken.md"

if ESHU_AGENT_CANON_REPO_ROOT="$tmp/dangling-opencode" "$canon" >"$tmp/dangling-opencode-both.out" 2>&1; then
  no "agent-canon should fail closed on dangling symlink beside OpenCode conflict"
elif rg -Fq 'rg failed with exit status' "$tmp/dangling-opencode-both.out"; then
  ok "agent-canon fails closed on dangling symlink beside OpenCode conflict"
else
  no "agent-canon failed on dangling OpenCode symlink without naming rg status"
fi

printf 'Use SSH and respect pre-commit hooks.\n' \
  >"$tmp/dangling-opencode/.opencode/agent/develop-eshu.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/dangling-opencode" "$canon" >"$tmp/dangling-opencode-alone.out" 2>&1; then
  no "agent-canon should fail closed on a dangling symlink alone in .opencode/agent"
elif rg -Fq 'rg failed with exit status' "$tmp/dangling-opencode-alone.out"; then
  ok "agent-canon fails closed on a dangling symlink alone in .opencode/agent"
else
  no "agent-canon failed on dangling OpenCode symlink alone without naming rg status"
fi

rm "$tmp/dangling-opencode/.opencode/agent/broken.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/dangling-opencode" "$canon" >/dev/null 2>&1; then
  ok "agent-canon passes once dangling symlink in .opencode/agent is removed"
else
  no "agent-canon should pass once dangling symlink in .opencode/agent is removed"
fi

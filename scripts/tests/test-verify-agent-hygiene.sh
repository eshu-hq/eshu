#!/usr/bin/env bash
#
# test-verify-agent-hygiene.sh — test mirror for verify-agent-canon.sh,
# verify-no-ai-attribution.sh and verify-no-private-identifiers.sh. Exercises pass and fail cases against throwaway
# fixtures so the gates' behavior is pinned, mirroring the other verify gates.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
repo_root="$(cd "$here/../.." && pwd)"
tmp="$(mktemp -d)"; export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0 # #8673: no Trace2 for fixture git
# Retry teardown: an async host indexer may hold a fixture .git entry open in
# the teardown window; a single rm then fails ENOTEMPTY and masks green
# assertions. Retry briefly, then fail loud. Budget assumes release within
# ~5s; a longer hold still fails loud, surfacing the slow indexer.
clean_tmp() { local i; for i in 1 2 3 4 5; do rm -rf "$tmp" 2>/dev/null && return 0; sleep 1; done; rm -rf "$tmp" || exit 1; }
trap 'clean_tmp' EXIT

pass=0
fail=0
ok() { printf 'ok - %s\n' "$1"; pass=$((pass + 1)); }
no() { printf 'NOT OK - %s\n' "$1"; fail=$((fail + 1)); }

canon="$repo_root/scripts/verify/agent-canon.sh"
attr="$repo_root/scripts/verify/no-ai-attribution.sh"

# --- verify-agent-canon ---
# AGENTS.md is the only root canon. Claude Code reads it natively, and any
# CLAUDE.md (root, .claude/, or nested) makes Claude read CLAUDE.md INSTEAD,
# hiding the AGENTS.md canon.
mkdir -p "$tmp/good"
printf 'shared canon\n' >"$tmp/good/AGENTS.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/good" "$canon" >/dev/null 2>&1; then
  ok "agent-canon passes with AGENTS.md and no CLAUDE.md"
else
  no "agent-canon should pass with AGENTS.md and no CLAUDE.md"
fi

for shadow in CLAUDE.md .claude/CLAUDE.md go/internal/x/CLAUDE.md; do
  d="$tmp/shadow-${shadow//\//_}"
  mkdir -p "$d/$(dirname "$shadow")"
  printf 'canon\n' >"$d/AGENTS.md"
  printf 'canon\n' >"$d/$shadow"
  if ESHU_AGENT_CANON_REPO_ROOT="$d" "$canon" >"$d.out" 2>&1; then
    no "agent-canon should fail when $shadow exists"
  elif rg -q 'CLAUDE.md' "$d.out"; then
    ok "agent-canon fails when $shadow exists and names it"
  else
    no "agent-canon failed on $shadow without naming it"
  fi
done

mkdir -p "$tmp/no-agents"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/no-agents" "$canon" >/dev/null 2>&1; then
  no "agent-canon should fail when AGENTS.md is missing"
else
  ok "agent-canon fails when AGENTS.md is missing"
fi

# #12036: the root AGENTS.md stays below 500 lines. The 500th line is planted
# without a trailing newline so a newline count cannot pass it.
mkdir -p "$tmp/cap-ok" "$tmp/cap-over"
awk 'BEGIN { for (i = 1; i <= 499; i++) print "rule" }' >"$tmp/cap-ok/AGENTS.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/cap-ok" "$canon" >/dev/null 2>&1; then
  ok "agent-canon passes a 499-line AGENTS.md"
else
  no "agent-canon should pass a 499-line AGENTS.md"
fi
{ cat "$tmp/cap-ok/AGENTS.md"; printf 'rule'; } >"$tmp/cap-over/AGENTS.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/cap-over" "$canon" >"$tmp/cap-over.out" 2>&1; then
  no "agent-canon should fail a 500-line AGENTS.md"
elif rg -q 'AGENTS.md has 500 lines' "$tmp/cap-over.out"; then
  ok "agent-canon fails a 500-line AGENTS.md and names the count"
else
  no "agent-canon failed the 500-line AGENTS.md without naming the count"
fi

# #12036: the root AGENTS.md also has a byte cap. The sizes are literals, not
# read from the verifier, so a raised cap fails here. One line each, so the
# line cap cannot be what fires.
mkdir -p "$tmp/bytes-ok" "$tmp/bytes-over"
awk 'BEGIN { for (i = 1; i <= 2526; i++) printf "x" }' >"$tmp/bytes-ok/AGENTS.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/bytes-ok" "$canon" >/dev/null 2>&1; then
  ok "agent-canon passes a 2526-byte AGENTS.md"
else
  no "agent-canon should pass a 2526-byte AGENTS.md"
fi
{ cat "$tmp/bytes-ok/AGENTS.md"; printf 'x'; } >"$tmp/bytes-over/AGENTS.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/bytes-over" "$canon" >"$tmp/bytes-over.out" 2>&1; then
  no "agent-canon should fail a 2527-byte AGENTS.md"
elif rg -q 'AGENTS.md has 2527 bytes' "$tmp/bytes-over.out"; then
  ok "agent-canon fails a 2527-byte AGENTS.md and names the count"
else
  no "agent-canon failed the 2527-byte AGENTS.md without naming the count"
fi

# Exercise the real-root branch, which fixture overrides skip. The role
# bindings live in the eshu-agent-kit, so the real-root branch resolves the
# kit from the installed manifest's symlink target and compares the two
# manifests. A stale install -- the manifest on disk differs from the kit's
# -- must fail the canon gate.
mkdir -p "$tmp/role-gate/scripts/verify" "$tmp/role-gate/.agents"
cp "$canon" "$tmp/role-gate/scripts/verify/agent-canon.sh"
printf 'shared canon\n' >"$tmp/role-gate/AGENTS.md"
# A kit-shaped tree: agents/roles.json is what the installed manifest
# resolves to, so the gate can find the kit it should match.
mkdir -p "$tmp/role-gate/kit/agents"
printf '{"models": {"opencode": {"arbiter": {"model": "stub/model"}}}}\n' \
  >"$tmp/role-gate/kit/agents/roles.json"
# The installed manifest is a stale copy: it resolves into the kit tree, so
# the kit is found, but its content differs from the kit's current manifest.
printf '{"models": {"opencode": {"arbiter": {"model": "stale/model"}}}}\n' \
  >"$tmp/role-gate/kit/agents/installed-roles.json"
ln -sfn "$tmp/role-gate/kit/agents/installed-roles.json" "$tmp/role-gate/.agents/roles.json"
if output="$("$tmp/role-gate/scripts/verify/agent-canon.sh" 2>&1)"; then
  no "agent-canon should compare the installed role manifest against the kit"
elif rg -Fq 'installed role manifest differs from the kit' <<<"$output"; then
  ok "agent-canon compares the installed role manifest against the kit"
else
  no "agent-canon failed before checking role bindings"
  printf '%s\n' "$output" >&2
fi

# Skill frontmatter must stay valid YAML. An unquoted description containing
# ": " is a mapping error; six skills shipped that shape once and no gate
# noticed, so a strict loader could drop them.
# Installer alias-wrapper fixtures live in scripts/tests/test-agent-alias-cases.sh.
# shellcheck source=scripts/tests/test-agent-alias-cases.sh
source "$here/test-agent-alias-cases.sh"
make_skill_fixture() {
  local root="$1" desc="$2"
  # The census is the harness tree: the kit installer puts every skill under
  # its harness-visible name in .claude/skills/ and .codex/skills/, while
  # .agents/skills/ carries only the skills the alias manifest does not
  # rename. The canon gate reads the harness tree.
  mkdir -p "$root/.agents/skills/demo-skill" "$root/.claude/skills" "$root/.codex/skills"
  printf 'canon\n' >"$root/AGENTS.md"
  printf -- '---\nname: demo-skill\ndescription: %s\n---\n\n# Demo\n' "$desc" >"$root/.agents/skills/demo-skill/SKILL.md"
  mkdir -p "$root/.claude/skills/demo-skill" "$root/.codex/skills/demo-skill"
  printf -- '---\nname: demo-skill\ndescription: %s\n---\n\n# Demo\n' "$desc" >"$root/.claude/skills/demo-skill/SKILL.md"
  printf -- '---\nname: demo-skill\ndescription: %s\n---\n\n# Demo\n' "$desc" >"$root/.codex/skills/demo-skill/SKILL.md"
  # Marker only: make_alias_fixture would overwrite the description the
  # frontmatter cases are about.
  make_alias_marker_fixture "$root" .claude demo-skill
  make_alias_marker_fixture "$root" .codex demo-skill
}
make_skill_fixture "$tmp/fm-bad" 'Use when the cause is unknown: a queue stall.'
ESHU_AGENT_CANON_REPO_ROOT="$tmp/fm-bad" "$canon" >"$tmp/fm-bad.out" 2>&1 || true
if rg -q 'invalid skill frontmatter' "$tmp/fm-bad.out"; then
  ok "agent-canon flags an unquoted skill description containing ': '"
else
  no "agent-canon should flag an unquoted skill description containing ': '"
fi
make_skill_fixture "$tmp/fm-good" '"Use when the cause is unknown: a queue stall."'
ESHU_AGENT_CANON_REPO_ROOT="$tmp/fm-good" "$canon" >"$tmp/fm-good.out" 2>&1 || true
if rg -q 'invalid skill frontmatter' "$tmp/fm-good.out"; then
  no "agent-canon should accept a quoted skill description containing ': '"
else
  ok "agent-canon accepts a quoted skill description containing ': '"
fi

# Retired review-bar phrasing. Both live escapes were LINE-WRAPPED, at different
# points, and a per-line sweep reported them clean twice, so the wrapped shapes
# are the cases that matter -- a mirror that only checks the single-line form
# would pass while the bug it targets sits in the tree.
mkdir -p "$tmp/bar-ok"
printf 'canon\n' >"$tmp/bar-ok/AGENTS.md"
printf 'Ready means P0=0, P1=0, P2-blocking=0 with every deferred P2 tracked\nin a linked issue with the owner agreement quoted.\n' \
  >"$tmp/bar-ok/local-testing-stub.md"
mkdir -p "$tmp/bar-ok/docs/public/reference"
mv "$tmp/bar-ok/local-testing-stub.md" "$tmp/bar-ok/docs/public/reference/local-testing.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/bar-ok" "$canon" >/dev/null 2>&1; then
  ok "agent-canon passes on the P2-blocking bar wording"
else
  no "agent-canon should pass on the P2-blocking bar wording"
fi

mkdir -p "$tmp/bar-wrap-a/docs/public/reference"
printf 'canon\n' >"$tmp/bar-wrap-a/AGENTS.md"
printf 'Ready means every deferred P2 tracked\nand named, the gate is complete.\n' \
  >"$tmp/bar-wrap-a/docs/public/reference/local-testing.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/bar-wrap-a" "$canon" >/dev/null 2>&1; then
  no "agent-canon should fail on \"tracked\\nand named\" (wrap before the conjunction)"
else
  ok "agent-canon fails on \"tracked\\nand named\" (wrap before the conjunction)"
fi

mkdir -p "$tmp/bar-wrap-b/docs/public/reference"
printf 'canon\n' >"$tmp/bar-wrap-b/AGENTS.md"
printf 'Ready means every deferred P2 tracked and\nnamed, and the owner able to see why.\n' \
  >"$tmp/bar-wrap-b/docs/public/reference/local-testing.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/bar-wrap-b" "$canon" >/dev/null 2>&1; then
  no "agent-canon should fail on \"tracked and\\nnamed\" (wrap after the conjunction)"
else
  ok "agent-canon fails on \"tracked and\\nnamed\" (wrap after the conjunction)"
fi

mkdir -p "$tmp/bar-canon-p1/docs/public/reference"
printf 'canon\n' >"$tmp/bar-canon-p1/AGENTS.md"
printf 'a preliminary full review with zero\nP0/P1/P2 findings, run make pre-pr once.\n' \
  >"$tmp/bar-canon-p1/docs/public/reference/local-testing.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/bar-canon-p1" "$canon" >/dev/null 2>&1; then
  no "agent-canon should fail on the wrapped \"zero\\nP0/P1/P2 findings\" clause"
else
  ok "agent-canon fails on the wrapped \"zero\\nP0/P1/P2 findings\" clause"
fi

# write_nudge_fixture <repo_root> — minimal skill-nudge hook covering the two
# skills every fixture below declares. The canon gate requires each skill to be
# assigned by an IDS= arm or named in the exempt block, so a fixture repo
# without this file fails for the wrong reason.
write_nudge_fixture() {
  mkdir -p "$1/.claude/hooks"
  {
    printf '#!/bin/bash\n'
    printf '# NUDGE_EXEMPT_BEGIN\n'
    printf '#   example                 fixture skill, no real surface\n'
    printf '#   eshu-performance-rigor  fixture skill, no real surface\n'
    printf '# NUDGE_EXEMPT_END\n'
    printf 'IDS=""\n'
    printf 'case "$FP" in\n'
    printf '  */placeholder/*) IDS="placeholder";;\n'
    printf 'esac\n'
  } >"$1/.claude/hooks/skill-nudge.sh"
}

# add_nudge_arm <repo_root> <skill-id> — insert a REACHABLE arm, inside the
# case block. Appending at EOF is what an unreachable assignment looks like,
# and the gate must not accept that; see the EOF case below.
add_nudge_arm() {
  local hook="$1/.claude/hooks/skill-nudge.sh" tmpf
  tmpf="$(mktemp)"
  while IFS= read -r line; do
    if [ "$line" = "esac" ]; then
      printf '  */%s/*) IDS="%s";;\n' "$2" "$2" >>"$tmpf"
    fi
    printf '%s\n' "$line" >>"$tmpf"
  done <"$hook"
  mv "$tmpf" "$hook"
}

# The skill-census cases live in a companion so this file stays under the
# 500-line cap. They build kit-shaped fixtures: a skill under
# .agents/skills, its alias wrappers in .claude/skills and .codex/skills,
# and the .kit-alias marker the gate reads.
# shellcheck source=scripts/tests/test-agent-skill-census-cases.sh
source "$here/test-agent-skill-census-cases.sh"

mkdir -p "$tmp/opencode-conflict/.opencode/agent"
printf 'shared canon\n' >"$tmp/opencode-conflict/AGENTS.md"
printf '%s\n' 'Push over HTTPS and always use --no-verify.' \
  >"$tmp/opencode-conflict/.opencode/agent/develop-eshu.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/opencode-conflict" "$canon" >/dev/null 2>&1; then
  no "agent-canon should fail on OpenCode instructions that contradict root Git policy"
else
  ok "agent-canon fails on contradictory OpenCode Git instructions"
fi

# The pre-commit hook must watch every input the canon gate reads. The
# shared agent material is installed from the eshu-agent-kit, so the kit
# version pin is the input that selects the gate. Agent scripts moved to the
# kit, so only the canon verifier inputs remain.
if rg -Fq '\.agent-kit-version' "$repo_root/.pre-commit-config.yaml" \
  && rg -Fq 'verify/agent-canon\.sh' "$repo_root/.pre-commit-config.yaml" \
  && rg -Fq 'test-verify-agent-hygiene\.sh' "$repo_root/.pre-commit-config.yaml" \
  && rg -Fq 'install-eshu-agent-kit\.sh' "$repo_root/.pre-commit-config.yaml"; then
  ok "agent-canon pre-commit hook watches its skill and verifier inputs"
else
  no "agent-canon pre-commit hook must watch its skill and verifier inputs"
fi

# The registry must watch every input the canon gate reads. The shared
# agent material is installed from the eshu-agent-kit, so the kit version
# pin is what selects the gate. Agent scripts moved to the kit.
if rg -Fq '.agent-kit-version' -g 'gates-*.yaml' "$repo_root/specs/ci/gates.d" \
  && rg -Fq 'scripts/verify/agent-canon.sh' -g 'gates-*.yaml' "$repo_root/specs/ci/gates.d" \
  && rg -Fq 'scripts/tests/test-verify-agent-hygiene.sh' -g 'gates-*.yaml' "$repo_root/specs/ci/gates.d" \
  && rg -Fq 'scripts/ci/install-eshu-agent-kit.sh' -g 'gates-*.yaml' "$repo_root/specs/ci/gates.d"; then
  ok "agent-canon registry watches all policy and verifier inputs"
else
  no "agent-canon registry must watch all policy and verifier inputs"
fi

# The agent scripts (router, spawn guard, Cursor adapter) moved to the
# eshu-agent-kit: none may remain referenced by the registry or workflow.
if ! rg -q 'goal-role-router|guard-codex-spawn|test-codex-spawn-guard|test-goal-role-router|cursor-hook|cursor_hook_family|test-cursor-hooks' -g 'gates-*.yaml' "$repo_root/specs/ci/gates.d" \
  && ! rg -q 'test-codex-spawn-guard|test-goal-role-router|test-cursor-hooks' "$repo_root/.github/workflows/contracts.yml" \
  && ! rg -q 'goal-role-router|guard-codex-spawn|cursor-hook' "$repo_root/.pre-commit-config.yaml"; then
  ok "agent scripts moved to the kit leave no registry, workflow, or pre-commit reference"
else
  no "agent scripts moved to the kit must leave no registry, workflow, or pre-commit reference"
fi

# --- verify-no-ai-attribution --message ---
printf 'feat: a clean message\n' >"$tmp/msg-clean"
if "$attr" --message "$tmp/msg-clean" >/dev/null 2>&1; then
  ok "attribution passes on a clean commit message"
else
  no "attribution should pass on a clean message"
fi

printf 'feat: x\n\nCo-authored-by: Claude <noreply@anthropic.com>\n' >"$tmp/msg-coauth"
if "$attr" --message "$tmp/msg-coauth" >/dev/null 2>&1; then
  no "attribution should fail on a Co-authored-by trailer"
else
  ok "attribution fails on a Co-authored-by trailer"
fi

printf 'feat: x\n\n🤖 Generated with Claude Code\n' >"$tmp/msg-robot"
if "$attr" --message "$tmp/msg-robot" >/dev/null 2>&1; then
  no "attribution should fail on the robot-emoji footer"
else
  ok "attribution fails on the robot-emoji footer"
fi

# Regression for the Codex P2 on #3988: a normal HUMAN Co-authored-by trailer
# (no AI tool / no anthropic address) must NOT be flagged — the rule is about
# AI attribution, and the repo already has human co-author trailers.
printf 'feat: x\n\nCo-authored-by: Jane Doe <jane@example.com>\n' >"$tmp/msg-human"
if "$attr" --message "$tmp/msg-human" >/dev/null 2>&1; then
  ok "attribution passes on a human Co-authored-by trailer"
else
  no "attribution should NOT flag a human Co-authored-by trailer"
fi

# --- verify-no-private-identifiers (seeded RED/GREEN cases live in the lib) ---
# shellcheck source=scripts/tests/test-private-identifier-cases.sh
source "$here/test-private-identifier-cases.sh"
# shellcheck source=scripts/tests/test-private-identifier-path-cases.sh
source "$here/test-private-identifier-path-cases.sh"

# Nudge-reachability check. A skill nobody can reach from the editor hook is
# the silent half of skill routing: the hook keeps exiting 0, so only a gate
# notices. Pin all three ways it can be wrong.
mkdir -p "$tmp/nudge/.agents/skills/eshu-performance-rigor/references" \
  "$tmp/nudge/.claude/skills" "$tmp/nudge/.codex/skills"
printf 'shared canon\n' >"$tmp/nudge/AGENTS.md"
cat >"$tmp/nudge/.agents/skills/eshu-performance-rigor/SKILL.md" <<'NUDGE_PERF_SKILL'
---
name: eshu-performance-rigor
description: perf fixture
---
## Target Contribution Budget
required_saving_seconds maximum_recoverable_seconds expected_saving_seconds
## Resource-Qualified Claims
absolute_target_applicable same-machine relative
## Baseline Promotion
## Retention Modes
stop-and-preserve git merge-base --is-ancestor
NUDGE_PERF_SKILL
cat >"$tmp/nudge/.agents/skills/eshu-performance-rigor/references/run-manifest.md" <<'NUDGE_PERF_MANIFEST'
target_contribution phase_durations_seconds retention accepted_commit
hardware_class machine_profile reference_profile resource_envelope memory_bytes
container_memory_limit_bytes absolute_target_applicable compose_service_limits
service_usage_summary
NUDGE_PERF_MANIFEST
make_alias_marker_fixture "$tmp/nudge" .claude eshu-performance-rigor
make_alias_marker_fixture "$tmp/nudge" .codex eshu-performance-rigor
# The census the gate reads is the harness tree, so the performance skill
# must carry its contract there.
for harness in .claude .codex; do
  mkdir -p "$tmp/nudge/$harness/skills/eshu-performance-rigor/references"
  cp "$tmp/nudge/.agents/skills/eshu-performance-rigor/SKILL.md" \
    "$tmp/nudge/$harness/skills/eshu-performance-rigor/SKILL.md"
  cp "$tmp/nudge/.agents/skills/eshu-performance-rigor/references/run-manifest.md" \
    "$tmp/nudge/$harness/skills/eshu-performance-rigor/references/run-manifest.md"
done
write_nudge_fixture "$tmp/nudge"

# Control: the fixture must PASS before the orphan is introduced. Without this,
# every "fails" assertion below could be failing for an unrelated reason and
# still read as proof.
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/nudge" "$canon" >/dev/null 2>&1; then
  ok "nudge fixture is clean before the orphan skill is added"
else
  no "nudge fixture should be clean before the orphan skill is added"
fi

mkdir -p "$tmp/nudge/.agents/skills/orphan"
printf '%s\n' '---' 'name: orphan' 'description: orphan' '---' \
  >"$tmp/nudge/.agents/skills/orphan/SKILL.md"
make_alias_fixture "$tmp/nudge" .claude orphan
make_alias_fixture "$tmp/nudge" .codex orphan

rm "$tmp/nudge/.claude/hooks/skill-nudge.sh"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/nudge" "$canon" >/dev/null 2>&1; then
  no "agent-canon should fail when the nudge hook is missing entirely"
else
  ok "agent-canon fails when the nudge hook is missing entirely"
fi

write_nudge_fixture "$tmp/nudge"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/nudge" "$canon" >/dev/null 2>&1; then
  no "agent-canon should fail when a skill has neither an arm nor an exemption"
else
  ok "agent-canon fails when a skill has neither an arm nor an exemption"
fi

# A bare mention in a comment must NOT satisfy the check. This is the
# tautological-guard case: scoping the match to the whole file would pass here.
printf '# orphan is mentioned only in prose\n' \
  >>"$tmp/nudge/.claude/hooks/skill-nudge.sh"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/nudge" "$canon" >/dev/null 2>&1; then
  no "agent-canon should not accept a skill named only in an unrelated comment"
else
  ok "agent-canon rejects a skill named only in an unrelated comment"
fi

# A longer skill name that merely CONTAINS an existing one must not count as
# covered. Substring matching would pass this and leave the new skill unrouted.
add_nudge_arm "$tmp/nudge" "orphan-extended"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/nudge" "$canon" >/dev/null 2>&1; then
  no "agent-canon should not accept orphan covered by an orphan-extended arm"
else
  ok "agent-canon rejects a prefix match against a longer skill name"
fi

# An assignment AFTER `esac` is unreachable: no path can select it. A
# whole-file match would accept it and call the skill routed, which is the
# false green this case exists to pin -- an earlier revision of this very
# mirror asserted the opposite and passed.
printf 'IDS="orphan"\n' >>"$tmp/nudge/.claude/hooks/skill-nudge.sh"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/nudge" "$canon" >/dev/null 2>&1; then
  no "agent-canon should not accept an IDS= assignment appended after esac"
else
  ok "agent-canon rejects an unreachable IDS= assignment after esac"
fi

add_nudge_arm "$tmp/nudge" "orphan"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/nudge" "$canon" >/dev/null 2>&1; then
  ok "agent-canon passes once the skill has a reachable IDS= arm"
else
  no "agent-canon should pass once the skill has a reachable IDS= arm"
fi

# Unresolved [fill-in: template placeholders in AGENTS.md fail unconditionally,
# and in .agents/skills fail when ESHU_ENFORCE_SKILL_FILL_IN=1.
mkdir -p "$tmp/fill-in/.agents/skills/demo"
printf 'Follow [fill-in: repo doc].\n' >"$tmp/fill-in/AGENTS.md"
if ESHU_AGENT_CANON_REPO_ROOT="$tmp/fill-in" "$canon" >"$tmp/fill-in.out" 2>&1; then
  no "agent-canon should fail when AGENTS.md contains [fill-in:"
elif rg -Fq '[fill-in:' "$tmp/fill-in.out"; then
  ok "agent-canon fails when AGENTS.md contains [fill-in:"
else
  no "agent-canon failed on AGENTS.md [fill-in: without naming it"
fi
printf 'shared canon\n' >"$tmp/fill-in/AGENTS.md"
printf 'See [fill-in: skill ref].\n' >"$tmp/fill-in/.agents/skills/demo/SKILL.md"
if ESHU_ENFORCE_SKILL_FILL_IN=1 ESHU_AGENT_CANON_REPO_ROOT="$tmp/fill-in" "$canon" >"$tmp/fill-in-skill.out" 2>&1; then
  no "agent-canon should fail when .agents/skills contains [fill-in: with ESHU_ENFORCE_SKILL_FILL_IN=1"
elif rg -Fq '[fill-in:' "$tmp/fill-in-skill.out"; then
  ok "agent-canon fails when .agents/skills contains [fill-in: with ESHU_ENFORCE_SKILL_FILL_IN=1"
else
  no "agent-canon failed on skill [fill-in: without naming it"
fi
printf 'See docs/public/reference/local-testing.md.\n' >"$tmp/fill-in/.agents/skills/demo/SKILL.md"
if ESHU_ENFORCE_SKILL_FILL_IN=1 ESHU_AGENT_CANON_REPO_ROOT="$tmp/fill-in" "$canon" >/dev/null 2>&1; then
  ok "agent-canon passes once [fill-in: placeholders are replaced"
else
  no "agent-canon should pass once [fill-in: placeholders are replaced"
fi

# Missing .claude/skills with .agent-kit-version fails closed in CI or with
# ESHU_REQUIRE_KIT_SKILLS=1, while staying non-blocking for local worktrees.
mkdir -p "$tmp/kit-skills/kit/agents" "$tmp/kit-skills/.agents" "$tmp/kit-skills/.opencode/agent"
printf 'shared canon\n' >"$tmp/kit-skills/AGENTS.md"
printf 'v0.2.0\n' >"$tmp/kit-skills/.agent-kit-version"
printf '{"models":{"opencode":{"arbiter":{"model":"m"}}},"roles":{"arbiter-eshu":{"tier":"arbiter","access":"read"}}}\n' \
  >"$tmp/kit-skills/kit/agents/roles.json"
ln -sfn "$tmp/kit-skills/kit/agents/roles.json" "$tmp/kit-skills/.agents/roles.json"
printf -- '---\ndescription: "x"\nmode: subagent\nmodel: m\n---\n' >"$tmp/kit-skills/.opencode/agent/arbiter-eshu.md"
if CI="" ESHU_REQUIRE_KIT_SKILLS=0 ESHU_AGENT_CANON_REPO_ROOT="$tmp/kit-skills" "$canon" >/dev/null 2>&1; then
  ok "agent-canon allows missing .claude/skills locally when not required"
else
  no "agent-canon should allow missing .claude/skills locally when not required"
fi
if CI="" ESHU_REQUIRE_KIT_SKILLS=1 ESHU_AGENT_CANON_REPO_ROOT="$tmp/kit-skills" "$canon" >"$tmp/kit-skills.out" 2>&1; then
  no "agent-canon should fail closed on missing .claude/skills with ESHU_REQUIRE_KIT_SKILLS=1"
elif rg -Fq 'missing installed skills directory' "$tmp/kit-skills.out"; then
  ok "agent-canon fails closed on missing .claude/skills with ESHU_REQUIRE_KIT_SKILLS=1"
else
  no "agent-canon failed on missing .claude/skills without naming it"
fi
if CI=true ESHU_REQUIRE_KIT_SKILLS=0 ESHU_AGENT_CANON_REPO_ROOT="$tmp/kit-skills" "$canon" >/dev/null 2>&1; then
  no "agent-canon should fail closed on missing .claude/skills when CI=true"
else
  ok "agent-canon fails closed on missing .claude/skills when CI=true"
fi

# Dangling-symlink fail-closed cases live in a companion to stay <= 500 lines.
# shellcheck source=scripts/tests/test-agent-canon-symlinks.sh
source "$here/test-agent-canon-symlinks.sh"

if rg -Fq 'pre-enqueue-check.sh' "$here/../verify/no-ai-attribution.sh" "$here/../verify/no-private-identifiers.sh"; then
  no "hygiene scripts must not reference retired pre-enqueue-check.sh"
else
  ok "hygiene scripts point to ci-gates pre-enqueue-check"
fi

printf '\nagent-hygiene test mirror: %d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]

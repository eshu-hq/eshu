#!/usr/bin/env bash
#
# verify-agent-canon.sh — fail if shared agent guidance drifts or conflicts.
#
# AGENTS.md is the one root canon. Claude Code reads it natively (v2.1.277+),
# as Codex and opencode do. Any CLAUDE.md -- root, .claude/, or nested -- makes
# Claude read CLAUDE.md INSTEAD for that directory and everything below it,
# which hides the canon from Claude. So a CLAUDE.md is refused outright.
# Every harness loads the root file on every turn, so it must stay below 500
# lines and within a byte cap (#12036). Every non-root AGENTS.md is refused by
# scripts/verify-agent-text-regrowth.sh, not here.
# Local pre-commit hooks mirror this; this script is the CI gate.
#
# Exit 0 when the canon is clean; non-zero naming the offending file otherwise.
set -euo pipefail

repo_root="${ESHU_AGENT_CANON_REPO_ROOT:-}"
if [ -z "$repo_root" ]; then
  # Derive the repo root from the script's own location (hook- and worktree-safe);
  # git hooks export GIT_DIR, which breaks `git rev-parse --show-toplevel` from a
  # subdirectory. The script always lives at <repo>/scripts/.
  repo_root="$(cd "$(dirname "$0")/.." && pwd)"
fi

agents="$repo_root/AGENTS.md"
if [ ! -f "$agents" ]; then
  printf 'verify-agent-canon: missing required file %s\n' "$agents" >&2
  exit 1
fi

# awk counts a final line that has no newline; wc -l would not.
readonly max_agents_lines=499
agents_lines="$(awk 'END { print NR }' "$agents")"
if [ "$agents_lines" -gt "$max_agents_lines" ]; then
  printf 'verify-agent-canon: AGENTS.md has %s lines; the cap is %s (below 500).\n' \
    "$agents_lines" "$max_agents_lines" >&2
  printf 'Fix: keep only judgment no check covers; move the rest into a gate or docs/.\n' >&2
  exit 1
fi

# The #12050 scope ruling: the tested setup C minimal root (1,502 B, sha256
# 9950b6dbeb74e40a034d64d00d9b496162b638d69c7d010f1345df3c41dc177d) plus at
# most 1,024 B of judgment additions. The arithmetic expansion drops the
# padding that macOS wc adds.
readonly max_agents_bytes=2526
agents_bytes="$(wc -c <"$agents")"
agents_bytes=$((agents_bytes))
if [ "$agents_bytes" -gt "$max_agents_bytes" ]; then
  printf 'verify-agent-canon: AGENTS.md has %s bytes; the cap is %s.\n' \
    "$agents_bytes" "$max_agents_bytes" >&2
  printf 'Fix: keep only judgment no check covers; move the rest into a gate or docs/.\n' >&2
  exit 1
fi

# --hidden reaches .claude/CLAUDE.md; ignore rules keep local worktrees and
# untracked personal files (CLAUDE.local.md) out of the scan.
shadows="$(cd "$repo_root" && rg --files --hidden -g 'CLAUDE.md' -g '!.git' 2>/dev/null || true)"
if [ -n "$shadows" ]; then
  printf 'verify-agent-canon: CLAUDE.md files found:\n%s\n\n' "$shadows" >&2
  printf 'Claude Code reads AGENTS.md natively; a CLAUDE.md makes it read that file\n' >&2
  printf 'INSTEAD and hides the AGENTS.md canon.\n' >&2
  printf 'Fix: move the content into AGENTS.md and delete the CLAUDE.md.\n' >&2
  exit 1
fi

printf 'verify-agent-canon: AGENTS.md is the only agent canon (no CLAUDE.md).\n'

# rg_must_be_empty <violation_msg> <rg_args...>
# Fail closed on rg exit codes: 0 = violation matched (exit 1),
# 1 = clean/no matches (return 0), >1 = search error such as a broken
# symlink or unreadable path (exit 1 naming the status).
rg_must_be_empty() {
  local msg="$1" rc=0
  shift
  rg "$@" >&2 || rc=$?
  if [ "$rc" -eq 0 ]; then
    printf '%s\n' "$msg" >&2
    exit 1
  elif [ "$rc" -gt 1 ]; then
    printf 'verify-agent-canon: rg failed with exit status %s (broken symlink or unreadable path)\n' "$rc" >&2
    exit 1
  fi
}

# Reject unresolved template placeholders (`[fill-in:...`) in root AGENTS.md.
# Skill directories are also scanned (following symlinks and ignoring .gitignore
# because installed kit trees are gitignored): hard-fail in skills is gated on
# ESHU_ENFORCE_SKILL_FILL_IN=1 while the pinned external eshu-agent-kit v0.2.0
# still ships upstream `[fill-in:` slots in skills/eshu/**.
rg_must_be_empty \
  $'verify-agent-canon: unresolved [fill-in: template placeholder in AGENTS.md.\nFix: replace every [fill-in:...] placeholder with concrete guidance.' \
  -nF '[fill-in:' "$agents"
skill_fill_in_dirs=()
for d in "$repo_root/.claude/skills" "$repo_root/.agents/skills"; do
  [ -d "$d" ] && skill_fill_in_dirs+=("$d")
done
if [ "${#skill_fill_in_dirs[@]}" -gt 0 ]; then
  if [ "${ESHU_ENFORCE_SKILL_FILL_IN:-0}" = "1" ]; then
    rg_must_be_empty \
      $'verify-agent-canon: unresolved [fill-in: template placeholder in installed skills.\nFix: replace every [fill-in:...] placeholder before installing skills.' \
      -L --no-ignore -nF '[fill-in:' "${skill_fill_in_dirs[@]}"
  else
    fill_in_rc=0
    fill_in_hits="$(rg -L --no-ignore -lF '[fill-in:' "${skill_fill_in_dirs[@]}")" || fill_in_rc=$?
    if [ "$fill_in_rc" -gt 1 ]; then
      printf 'verify-agent-canon: rg failed with exit status %s (broken symlink or unreadable path)\n' "$fill_in_rc" >&2
      exit 1
    fi
    if [ -n "$fill_in_hits" ]; then
      fill_in_count="$(awk 'END { print NR }' <<<"$fill_in_hits")"
      printf 'verify-agent-canon: note: %s installed skill file(s) carry upstream [fill-in: slots (set ESHU_ENFORCE_SKILL_FILL_IN=1 to fail).\n' "$fill_in_count"
    fi
  fi
fi
printf 'verify-agent-canon: no unresolved [fill-in: placeholders in AGENTS.md.\n'

# The role bindings live in the eshu-agent-kit, not in this repo. The
# installer materializes them locally as symlinks, so what this repo
# checks is that the installed tree matches the kit it pins -- a stale or
# half-installed tree would otherwise dispatch roles with the wrong model.
#
# The check runs against whatever repo root is in scope, so the fixture
# suites can seed a stale shim and prove the branch fires. The helper
# script is the one next to THIS script, not one inside the tree under
# test, so a fixture does not need to carry it.
shim_checker="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/verify-role-shim-bindings.py"
if [ -f "$repo_root/.agents/roles.json" ]; then
  # The kit root is the directory the installed tree symlinks into. Read it
  # from the installed manifest's own symlink target rather than searching
  # the filesystem, so this check agrees with what the installer produced.
  kit_root="$(cd "$repo_root" && python3 -c '
import pathlib, sys
link = pathlib.Path(".agents/roles.json")
try:
    target = link.resolve()
except OSError:
    sys.exit(1)
root = target.parent.parent
if (root / "agents" / "roles.json").is_file():
    print(root)
else:
    sys.exit(1)
' 2>/dev/null || true)"
  if [ -z "$kit_root" ]; then
    printf 'verify-agent-canon: cannot resolve the eshu-agent-kit root from %s\n' "$repo_root" >&2
    printf 'Fix: run the eshu-agent-kit installer: install.sh --repo --aliases\n' >&2
    exit 1
  fi
  if [ ! -f "$kit_root/agents/roles.json" ]; then
    printf 'verify-agent-canon: kit at %s has no agents/roles.json\n' "$kit_root" >&2
    exit 1
  fi
  if ! diff -q "$kit_root/agents/roles.json" "$repo_root/.agents/roles.json" >/dev/null 2>&1; then
    printf 'verify-agent-canon: installed role manifest differs from the kit at %s\n' "$kit_root" >&2
    printf 'Fix: re-run the eshu-agent-kit installer: install.sh --repo --aliases\n' >&2
    exit 1
  fi
  # The role shims carry the tier model the manifest pins, so a stale
  # installed shim would dispatch a role on a model the kit no longer
  # pins -- even with the manifest itself current. Every role's OpenCode
  # shim is checked against its own tier, not just the arbiter's: one
  # spot-checked role left the other four unguarded.
  python3 "$shim_checker" \
    "$kit_root/agents/roles.json" "$repo_root/.opencode/agent" >&2 || exit 1
elif [ -f "$repo_root/.agent-kit-version" ]; then
  # A real checkout: the pin is tracked in this repo, so a root that carries
  # it is an installed-or-not checkout rather than a scratch fixture, and a
  # missing manifest there is the half-installed state the gate exists to
  # catch. Fixture roots carry neither file and stay on the skip path below.
  printf 'verify-agent-canon: missing installed role manifest at %s/.agents/roles.json\n' \
    "$repo_root" >&2
  printf 'Fix: run the eshu-agent-kit installer: install.sh --repo --aliases\n' >&2
  exit 1
fi

# The shared skills live in the eshu-agent-kit. The installer materializes
# them locally: the harness trees (.claude/skills/, .codex/skills/) carry
# every skill under its harness-visible name, while .agents/skills/ carries
# only the ones the alias manifest does not rename. So the harness tree is
# the census, and each skill there must resolve to an alias wrapper whose
# marker and frontmatter agree with the directory it sits in.
skills_root="$repo_root/.claude/skills"
if [ -d "$skills_root" ]; then
  # Kit source for the body proof: the CI gate step checks eshu-agent-kit out
  # beside the repo. The link-rewrite list mirrors build_alias_link_sed in
  # the kit's scripts/lib/install-aliases.sh: renamed pairs only. Each sed
  # pattern is anchored by a delimiter (/, ), #) after the source name, so no
  # pattern shadows another and manifest order is safe.
  kit_dir="$repo_root/eshu-agent-kit"
  kit_link_sed=""
  kit_cmp_tmp=""
  if [ -d "$kit_dir/skills" ]; then
    kit_link_sed="$(mktemp)"
    kit_cmp_tmp="$(mktemp)"
    while IFS= read -r line || [ -n "$line" ]; do
      case "$line" in '' | '#'*) continue ;; esac
      case "$line" in *$'\t'*) : ;; *) continue ;; esac
      kit_alias="${line%%$'\t'*}"
      kit_src_name="${line#*$'\t'}"
      [ "$kit_alias" = "$kit_src_name" ] && continue
      printf 's|](../%s/|](../%s/|g\ns|](../%s)|](../%s)|g\ns|](../%s#|](../%s#|g\n' \
        "$kit_src_name" "$kit_alias" "$kit_src_name" "$kit_alias" \
        "$kit_src_name" "$kit_alias" >>"$kit_link_sed"
      printf 's|](../../%s/|](../../%s/|g\ns|](../../%s)|](../../%s)|g\ns|](../../%s#|](../../%s#|g\n' \
        "$kit_src_name" "$kit_alias" "$kit_src_name" "$kit_alias" \
        "$kit_src_name" "$kit_alias" >>"$kit_link_sed"
    done <"$kit_dir/templates/repo-overlay/eshu-aliases.tsv"
  fi
  for skill_file in "$skills_root"/*/SKILL.md; do
    [ -f "$skill_file" ] || continue
    skill_name="$(basename "$(dirname "$skill_file")")"
    # Frontmatter must parse as YAML. The common break is an unquoted
    # description containing ": " (a mapping error); quote it instead.
    fm_name="$(awk 'NR==1 && $0!="---"{exit} NR>1 && $0=="---"{exit} /^name: /{sub(/^name: /,""); print}' "$skill_file")"
    fm_desc="$(awk 'NR==1 && $0!="---"{exit} NR>1 && $0=="---"{exit} /^description: /{sub(/^description: /,""); print}' "$skill_file")"
    if [ "$fm_name" != "$skill_name" ] || [ -z "$fm_desc" ]; then
      printf 'verify-agent-canon: invalid skill frontmatter in %s: name must equal the directory and description must be set\n' "$skill_file" >&2
      exit 1
    fi
    case "$fm_desc" in
      \"*\"|\'*\') ;;
      *": "*|*" #"*)
        printf 'verify-agent-canon: invalid skill frontmatter in %s: quote a description that contains ": " or " #"\n' "$skill_file" >&2
        exit 1 ;;
    esac
    for harness in .claude .codex; do
      entry="$repo_root/$harness/skills/$skill_name"
      # Harness trees are regenerated by the eshu-agent-kit installer, never
      # stored: each skill must resolve to an alias wrapper carrying the
      # .kit-alias marker for this skill and a SKILL.md under the same name.
      marker="$entry/.kit-alias"
      wrapper_skill="$entry/SKILL.md"
      if [ ! -f "$marker" ] || [ ! -f "$wrapper_skill" ]; then
        printf 'verify-agent-canon: %s cannot discover shared skill %s; missing installer alias at %s (run install.sh --repo --aliases)\n' \
          "$harness" "$skill_name" "$entry" >&2
        exit 1
      fi
      alias_value="$(sed -n 's/.*alias=\([^ ]*\).*/\1/p' "$marker")"
      source_value="$(sed -n 's/.*source=\([^ ]*\).*/\1/p' "$marker")"
      wrapper_name="$(awk 'NR==1 && $0!="---"{exit} NR>1 && $0=="---"{exit} /^name: /{sub(/^name: /,""); print}' "$wrapper_skill")"
      if [ "$alias_value" != "$skill_name" ] || [ "$wrapper_name" != "$skill_name" ]; then
        printf 'verify-agent-canon: %s alias at %s does not resolve to shared skill %s\n' \
          "$harness" "$entry" "$skill_name" >&2
        exit 1
      fi
    done
    # Cross-tree proof: both harness trees come from one installer run, so
    # the two wrappers for one skill must be byte-identical. A mismatch is a
    # partial regeneration or a hand edit the name check alone cannot see.
    if ! cmp -s "$repo_root/.claude/skills/$skill_name/SKILL.md" \
      "$repo_root/.codex/skills/$skill_name/SKILL.md"; then
      printf 'verify-agent-canon: harness wrappers for %s differ between .claude and .codex\n' \
        "$skill_name" >&2
      exit 1
    fi
    # Body proof against the kit source: every copied .md in a wrapper must
    # equal the kit source its marker names, after the installer's two
    # documented rewrites (frontmatter name, alias cross-links). Names alone
    # leave a hostile same-name body green; cmp closes that gap.
    if [ -n "$kit_link_sed" ]; then
      kit_src="$kit_dir/skills/eshu/$source_value"
      [ -d "$kit_src" ] || kit_src="$kit_dir/skills/core/$source_value"
      if [ ! -d "$kit_src" ]; then
        printf 'verify-agent-canon: marker at %s names unknown kit source %s\n' \
          "$marker" "$source_value" >&2
        exit 1
      fi
      for harness in .claude .codex; do
        entry="$repo_root/$harness/skills/$skill_name"
        # The wrapper carries every kit-source entry plus its own .kit-alias.
        kit_entry_count="$(cd "$kit_src" && find . -mindepth 1 | wc -l | tr -d ' ')"
        entry_count="$(cd "$entry" && find . -mindepth 1 | wc -l | tr -d ' ')"
        if [ "$entry_count" != "$((kit_entry_count + 1))" ]; then
          printf 'verify-agent-canon: %s wrapper for %s holds %s entries, kit source %s holds %s\n' \
            "$harness" "$skill_name" "$entry_count" "$source_value" "$kit_entry_count" >&2
          exit 1
        fi
        while IFS= read -r rel; do
          rel="${rel#./}"
          [ -n "$rel" ] || continue
          if [ "${rel##*.}" = "md" ]; then
            if [ "$rel" = "SKILL.md" ]; then
              sed -e "s/^name: $source_value\$/name: $skill_name/" \
                -f "$kit_link_sed" "$kit_src/$rel" >"$kit_cmp_tmp"
            else
              sed -f "$kit_link_sed" "$kit_src/$rel" >"$kit_cmp_tmp"
            fi
            if ! cmp -s "$kit_cmp_tmp" "$entry/$rel"; then
              printf 'verify-agent-canon: %s wrapper body %s/%s drifted from kit source %s/%s\n' \
                "$harness" "$skill_name" "$rel" "$source_value" "$rel" >&2
              exit 1
            fi
          elif [ ! -e "$entry/$rel" ]; then
            printf 'verify-agent-canon: %s wrapper for %s is missing entry %s\n' \
              "$harness" "$skill_name" "$rel" >&2
            exit 1
          fi
        done < <(cd "$kit_src" && find . -mindepth 1 | LC_ALL=C sort)
      done
    fi
  done
  printf 'verify-agent-canon: shared skill harness aliases are complete.\n'

  # Every project skill must be reachable from the editor-side nudge hook, or be
  # explicitly exempt. The nudge table is an Eshu path->skill map, so it rots
  # silently every time a directory moves or a skill is added: the hook keeps
  # exiting 0 and nobody learns the arm stopped matching. Session-triggered
  # skills (review, release, publish) have no characteristic file path and
  # belong in NUDGE_EXEMPT rather than in an arm.
  nudge_hook="$repo_root/.claude/hooks/skill-nudge.sh"
  if [ ! -f "$nudge_hook" ]; then
    printf 'verify-agent-canon: missing skill nudge hook: %s\n' "$nudge_hook" >&2
    exit 1
  fi
  # Scope the match to the two places that actually route: the IDS= values a
  # case arm assigns, and the explicit exempt block. Matching the whole file
  # would let any passing mention in a comment satisfy the gate, which is the
  # tautological-guard failure this repo keeps relearning. IDS holds the
  # enforced ids and NOTE the human half, deliberately separate, so a word in
  # prose cannot mint a skill id.
  # Only assignments INSIDE the case block count. An `IDS="x"` appended after
  # `esac` is unreachable -- no path can ever select it -- but a whole-file
  # match accepts it and reports the skill routed. Scope to the block first.
  # The arm block is indented in the kit's hook (it lives inside the
  # nudge_ids_for function), so match `case` with optional leading space.
  nudge_case="$(sed -n '/^[[:space:]]*case /,/^[[:space:]]*esac/p' "$nudge_hook")"
  nudge_arms="$(printf '%s' "$nudge_case" | rg -o 'IDS="[^"]*"' || true)"
  nudge_exempt="$(sed -n '/^# NUDGE_EXEMPT_BEGIN/,/^# NUDGE_EXEMPT_END/p' "$nudge_hook")"
  if [ -z "$nudge_exempt" ]; then
    printf 'verify-agent-canon: %s has no NUDGE_EXEMPT_BEGIN/END block\n' \
      "$nudge_hook" >&2
    exit 1
  fi
  missing_arms=()
  for skill_file in "$skills_root"/*/SKILL.md; do
    [ -f "$skill_file" ] || continue
    skill_name="$(basename "$(dirname "$skill_file")")"
    # Whole-name match, not substring: a future `golang-engineering-v2` must not
    # count as covered because the `golang-engineering` arm mentions a prefix of
    # it. Hyphens are word characters here, so \b is not enough.
    skill_pattern="(^|[^A-Za-z0-9-])${skill_name}([^A-Za-z0-9-]|$)"
    if rg -q -- "$skill_pattern" <<<"$nudge_arms"; then
      continue
    fi
    if rg -q -- "$skill_pattern" <<<"$nudge_exempt"; then
      continue
    fi
    missing_arms+=("$skill_name")
  done
  if [ "${#missing_arms[@]}" -gt 0 ]; then
    printf 'verify-agent-canon: skill(s) unreachable from %s:\n' "$nudge_hook" >&2
    for skill_name in "${missing_arms[@]}"; do
      printf '  %s\n' "$skill_name" >&2
    done
    printf 'Fix: add a case arm mapping its surface paths, or add it to NUDGE_EXEMPT\n' >&2
    printf 'with a one-line reason if it has no characteristic file path.\n' >&2
    exit 1
  fi
  printf 'verify-agent-canon: every project skill is reachable from the nudge hook.\n'

  performance_skill="$skills_root/eshu-performance-rigor/SKILL.md"
  performance_manifest="$skills_root/eshu-performance-rigor/references/run-manifest.md"
  if [ ! -f "$performance_skill" ]; then
    printf 'verify-agent-canon: missing mandatory performance skill: %s\n' \
      "$performance_skill" >&2
    exit 1
  fi

    performance_skill_tokens=(
      '## Target Contribution Budget'
      'required_saving_seconds'
      'maximum_recoverable_seconds'
      'expected_saving_seconds'
      '## Resource-Qualified Claims'
      'absolute_target_applicable'
      'same-machine relative'
      '## Baseline Promotion'
      '## Retention Modes'
      'stop-and-preserve'
      'git merge-base --is-ancestor'
    )
    for token in "${performance_skill_tokens[@]}"; do
      if ! rg -Fq "$token" "$performance_skill"; then
        printf 'verify-agent-canon: performance skill missing workflow contract token: %s\n' \
          "$token" >&2
        exit 1
      fi
    done

    if [ ! -f "$performance_manifest" ]; then
      printf 'verify-agent-canon: performance skill missing run manifest reference: %s\n' \
        "$performance_manifest" >&2
      exit 1
    fi
    performance_manifest_tokens=(
      'target_contribution'
      'phase_durations_seconds'
      'retention'
      'accepted_commit'
      'hardware_class'
      'machine_profile'
      'reference_profile'
      'resource_envelope'
      'memory_bytes'
      'container_memory_limit_bytes'
      'absolute_target_applicable'
      'compose_service_limits'
      'service_usage_summary'
    )
    for token in "${performance_manifest_tokens[@]}"; do
      if ! rg -Fq "$token" "$performance_manifest"; then
        printf 'verify-agent-canon: run manifest missing workflow contract token: %s\n' \
          "$token" >&2
        exit 1
      fi
    done
    printf 'verify-agent-canon: performance workflow contract is complete.\n'
elif [ -f "$repo_root/.agent-kit-version" ] && { [ "${ESHU_REQUIRE_KIT_SKILLS:-0}" = "1" ] || [ "${CI:-}" = "true" ]; }; then
  printf 'verify-agent-canon: missing installed skills directory at %s (required in CI or when ESHU_REQUIRE_KIT_SKILLS=1)\n' \
    "$skills_root" >&2
  printf 'Fix: run the eshu-agent-kit installer: install.sh --repo --aliases\n' >&2
  exit 1
fi

# Retired-phrasing guard for the review bar (#6175). These phrasings were all
# removed when the bar became P2-blocking, and each one re-introduced would put
# the canon back into the self-contradiction that survived seven review rounds:
# a document demanding every P2 fixed while its neighbour allows a tracked
# deferral, with an agent free to follow whichever it read last.
#
# -U is load-bearing, not stylistic. Rule text is line-wrapped, and rg matches
# per line, so a single-line pattern cannot see a clause broken across a wrap.
# Both live escapes this guard was built for were wrapped, at DIFFERENT points
# ("tracked\nand named" and "tracked and\nnamed"), and a per-line sweep -- run
# by hand, twice, by two different readers -- reported them clean.
#
# Scope honestly: this catches RE-INTRODUCTION of phrasings already known to be
# wrong. It cannot catch a phrasing nobody has imagined; six such sites were
# found only by reading a deliberately over-broad net, which is still required
# and which must itself be run with -U.
canon_rule_files=(
  "$repo_root/AGENTS.md"
  "$repo_root/docs/public/reference/local-testing.md"
  "$repo_root/docs/internal/testing/run-the-proof-suite.md"
)
retired_bar_pattern='P2=0|P0=0,[[:space:]]*P1=0,[[:space:]]*P2=0|zero[[:space:]]+P0/P1/P2[[:space:]]+findings|tracked[[:space:]]+and[[:space:]]+named|P0=<n>,[[:space:]]*P1=<n>,[[:space:]]*P2=<n>'
canon_rule_targets=()
for f in "${canon_rule_files[@]}"; do
  [ -f "$f" ] && canon_rule_targets+=("$f")
done
# The shared skills live in the eshu-agent-kit. The installer puts every
# one of them in the harness trees under its harness-visible name, and
# .agents/skills carries only the ones the alias manifest does not rename.
# The file that DEFINES the bar is the aliased code-review skill's
# references/merge-bar.md, so scanning only .agents/skills would drop the
# guard's highest-value target: the harness tree is the census.
for d in "$repo_root/.claude/skills" "$repo_root/.agents/skills"; do
  [ -d "$d" ] && canon_rule_targets+=("$d")
done
if [ "${#canon_rule_targets[@]}" -gt 0 ]; then
  rg_must_be_empty \
    $'verify-agent-canon: retired review-bar phrasing re-introduced above.\n  The bar is P0=0, P1=0, P2-blocking=0, with every deferred P2 tracked in a\n  linked issue, the owner agreement quoted in the PR, and its severity-table\n  category named. See .claude/skills/eshu-code-review/references/merge-bar.md' \
    -L --no-ignore -nU "$retired_bar_pattern" "${canon_rule_targets[@]}"
  printf 'verify-agent-canon: no retired review-bar phrasing in the canon or skills.\n'
fi

opencode_agents="$repo_root/.opencode/agent"
if [ -d "$opencode_agents" ]; then
  conflict_pattern='Push over HTTPS|Always .*--no-verify|https://github[.]com/eshu-hq/eshu[.]git'
  rg_must_be_empty \
    'verify-agent-canon: OpenCode role shim contradicts root Git policy.' \
    -L --no-ignore -n "$conflict_pattern" "$opencode_agents"
  printf 'verify-agent-canon: OpenCode role shims do not override root Git policy.\n'
fi

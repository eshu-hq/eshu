#!/usr/bin/env bash
#
# test-verify-docs-only-ci-skip.sh — mutate a scratch copy of the live CI
# wiring to prove that the docs-only guard rejects broken filters and gates.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script_rel="scripts/verify/docs-only-ci-skip.sh"
# shellcheck source=scripts/lib/common/docs-skip-mutations.sh
. "${repo_root}/scripts/lib/common/docs-skip-mutations.sh"

pass=0
fail=0
ok() { printf 'ok - %s\n' "$1"; pass=$((pass + 1)); }
no() { printf 'NOT OK - %s\n' "$1"; fail=$((fail + 1)); }

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

# --- build the scratch tree: only the files verify-docs-only-ci-skip.sh reads. ---
mkdir -p "${tmp}/scripts/verify" "${tmp}/scripts/lib/common" "${tmp}/.github/workflows" "${tmp}/specs"
cp "${repo_root}/${script_rel}" "${tmp}/scripts/verify/docs-only-ci-skip.sh"
cp "${repo_root}/scripts/lib/common/ci-gate-predicate-quantifier.sh" "${tmp}/scripts/lib/common/ci-gate-predicate-quantifier.sh"
cp "${repo_root}/scripts/lib/common/ci-gate-leaf-filter-refs.sh" "${tmp}/scripts/lib/common/ci-gate-leaf-filter-refs.sh"
cp "${repo_root}/scripts/lib/common/ci-gate-docs-planner-checks.sh" "${tmp}/scripts/lib/common/ci-gate-docs-planner-checks.sh"
cp "${repo_root}/scripts/lib/common/ci-gates-resolved-fixtures.sh" "${tmp}/scripts/lib/common/ci-gates-resolved-fixtures.sh"
mkdir -p "${tmp}/scripts/ci" "${tmp}/specs/ci/pr-workflows.d" "${tmp}/specs/baselines"
cp "${repo_root}/scripts/ci/assert-go-complete.sh" "${tmp}/scripts/ci/assert-go-complete.sh"
for frag in bench.yml build.yml e2e-tests.yml live-backend-tests.yml; do cp "${repo_root}/specs/ci/pr-workflows.d/${frag}" "${tmp}/specs/ci/pr-workflows.d/${frag}"; done
cp "${repo_root}/specs/baselines/ci-docs-lockstep-paths.txt" "${tmp}/specs/baselines/ci-docs-lockstep-paths.txt"
mkdir -p "${tmp}/.github"
cp "${repo_root}/.github/leaf-code-filter.yml" "${tmp}/.github/leaf-code-filter.yml"
cp "${repo_root}/.github/leaf-lockstep-filter.yml" "${tmp}/.github/leaf-lockstep-filter.yml"
for wf in build.yml security-scan.yml contracts.yml test.yml; do
	cp "${repo_root}/.github/workflows/${wf}" "${tmp}/.github/workflows/${wf}"
done
. "${repo_root}/scripts/lib/common/ci-gates-resolved-fixtures.sh"
ci_gates_flat_view "${repo_root}/specs/ci-gates.v1.yaml" "${tmp}/specs/ci-gates.v1.yaml" "${repo_root}"
cp "${tmp}/specs/ci-gates.v1.yaml" "${tmp}/ci-gates-flat.original.yaml"
chmod +x "${tmp}/scripts/verify/docs-only-ci-skip.sh"

run_scratch() { (cd "${tmp}" && ESHU_CI_GATES_GO_REPO="${repo_root}" bash scripts/verify/docs-only-ci-skip.sh); }

# --- baseline: the real, unmutated repo state is green. ---
if out="$(run_scratch 2>&1)"; then
	ok "scratch copy of the real repo state passes verify-docs-only-ci-skip.sh"
else
	no "scratch copy of the real repo state should pass; got:"
	printf '%s\n' "${out}" >&2
fi

docs_skip_mutate_disable_planned_build "${tmp}/.github/workflows/test.yml"
if run_scratch >/dev/null 2>&1; then no 'disabled planned build caller must fail'; else ok 'disabled planned build caller fails'; fi
cp "${repo_root}/.github/workflows/test.yml" "${tmp}/.github/workflows/test.yml"

# The trusted build fragment and the selected-full Go assertion are live inputs.
docs_skip_mutate_drop_docs_filter "${tmp}/specs/ci/pr-workflows.d/build.yml"
if run_scratch >/dev/null 2>&1; then no 'missing trusted docs filter must fail'
else ok 'missing trusted docs filter fails'; fi
cp "${repo_root}/specs/ci/pr-workflows.d/build.yml" "${tmp}/specs/ci/pr-workflows.d/build.yml"
docs_skip_mutate_drop_lane_assertion "${tmp}/scripts/ci/assert-go-complete.sh"
if run_scratch >/dev/null 2>&1; then no 'missing selected-full assertion must fail'
else ok 'missing selected-full assertion fails'; fi
cp "${repo_root}/scripts/ci/assert-go-complete.sh" "${tmp}/scripts/ci/assert-go-complete.sh"

docs_skip_mutate_drop_go_umbrella_call "${tmp}/.github/workflows/test.yml"
if run_scratch >/dev/null 2>&1; then no 'missing Go umbrella assertion call must fail'
else ok 'missing Go umbrella assertion call fails'; fi
cp "${repo_root}/.github/workflows/test.yml" "${tmp}/.github/workflows/test.yml"

# --- guard 1 (single source), failing case: repoint ONE workflow's filter
# step at a private inline copy missing the .agents/** negation (the exact
# #5818-shaped drift — a fix applied to one filter copy and not the shared
# source). The consumption guard must fail even though the private bytes are
# almost identical: private copies are the drift, not a drift symptom. ---
python3 - "${tmp}/.github/workflows/contracts.yml" <<'PY'
import sys
path = sys.argv[1]
with open(path) as f:
	content = f.read()
needle = "          filters: .github/leaf-code-filter.yml\n"
assert content.count(needle) == 1, "expected exactly one shared code filter reference"
inline = (
	"          filters: |\n"
	"            code:\n"
	"              - '**'\n"
	"              - '!docs/**'\n"
)
with open(path, "w") as f:
	f.write(content.replace(needle, inline, 1))
PY
if out="$(run_scratch 2>&1)"; then
	no "guard 1 should fail when one workflow regresses to a private code: filter copy"
else
	if rg -F 'does not consume .github/leaf-code-filter.yml' < <(printf '%s\n' "${out}") >/dev/null; then
		ok "guard 1 fails and names the workflow that left the shared code filter"
	else
		no "guard 1 failed for the wrong reason; got:"
		printf '%s\n' "${out}" >&2
	fi
fi
cp "${repo_root}/.github/workflows/contracts.yml" "${tmp}/.github/workflows/contracts.yml"
if run_scratch >/dev/null 2>&1; then
	ok "guard 1 passes again after restoring the shared filter reference"
else
	no "guard 1 should pass again once the shared filter reference is restored"
fi

# --- guard 2 (trigger superset), failing case: give a code-gated job's registry
# gate (go-fmt, ci.job "go-core" in test.yml) a trigger the filter's negations
# would swallow. ---
python3 - "${tmp}/specs/ci-gates.v1.yaml" <<'PY'
import sys
path = sys.argv[1]
with open(path) as f:
	content = f.read()
start = content.find("  - id: go-fmt\n")
end = content.find("\n  - id: ", start + 1)
if end == -1:
	end = len(content)
anchor = '    triggers:\n      - "go/**"\n'
at = content.find(anchor, start)
assert 0 <= start < at < end, "go-fmt triggers anchor not found"
at += len(anchor)
with open(path, "w") as f:
	f.write(content[:at] + '      - ".agents/**"\n' + content[at:])
PY
if out="$(run_scratch 2>&1)"; then
	no "guard 2 should fail when a code-gated gate's trigger is swallowed by the filter's negations"
else
	if rg -F "swallowed by the code filter's own negations" < <(printf '%s\n' "${out}") >/dev/null; then
		ok "guard 2 fails and names the swallowed trigger when go-fmt gains a .agents/** trigger"
	else
		no "guard 2 failed for the wrong reason; got:"
		printf '%s\n' "${out}" >&2
	fi
fi
cp "${tmp}/ci-gates-flat.original.yaml" "${tmp}/specs/ci-gates.v1.yaml"
if run_scratch >/dev/null 2>&1; then
	ok "guard 2 passes again after restoring the mutated registry"
else
	no "guard 2 should pass again once the mutated registry is restored"
fi

# --- guard 2 non-vacuity proof (#5841 P1): a NEW negation the filter does NOT
# carry today - not one of the five hard-coded shapes a prior version of this
# checker enumerated by name (docs/*, mkdocs.yml, .agents/*, .github/*.md,
# *.md) - added once to the shared code filter (single-source consumption
# stays intact, so guard 1 stays green) that happens to swallow an EXISTING
# code-gated gate's trigger whole: '!go/internal/relationships/**' fully covers
# accuracy-golden-gate's "go/internal/relationships/**" trigger (ci.job
# "verify-contracts", code-gated in test.yml). A matcher hard-coded to
# today's five negation cases cannot see this - "go/internal/relationships/**"
# matches none of them and falls through to "not swallowed", the exact false
# "ok" the review flagged. The registry-driven matcher instead parses
# whatever negations the filter actually carries, so it catches this without
# needing a code change for the new negation shape. ---
python3 - "${tmp}/.github/leaf-code-filter.yml" <<'PY'
import sys
path = sys.argv[1]
with open(path) as f:
	content = f.read()
needle = "  - '!.agents/**'\n"
assert content.count(needle) == 1, "expected exactly one !.agents/** negation line"
mutated = needle + "  - '!go/internal/relationships/**'\n"
with open(path, "w") as f:
	f.write(content.replace(needle, mutated, 1))
PY
if out="$(run_scratch 2>&1)"; then
	no "guard 2 should fail when a NEW negation in the shared filter swallows an existing code-gated trigger whole"
else
	if rg -F "trigger 'go/internal/relationships/**' is swallowed by the code filter's own negations" < <(printf '%s\n' "${out}") >/dev/null; then
		ok "guard 2 fails and names the swallowed trigger for a NEW negation not in the old hard-coded case list"
	else
		no "guard 2 failed for the wrong reason; got:"
		printf '%s\n' "${out}" >&2
	fi
fi
cp "${repo_root}/.github/leaf-code-filter.yml" "${tmp}/.github/leaf-code-filter.yml"
if run_scratch >/dev/null 2>&1; then
	ok "guard 2 passes again after restoring the shared filter"
else
	no "guard 2 should pass again once the shared filter is restored"
fi

# --- negation_swallows_trigger LIVE shape proof (#5841 P1): the code: filter
# ALREADY carries a fourth negation shape today — the directory-recursive +
# extension-anchored hybrid '!.github/**/*.md' — that the prior
# negation_swallows_trigger only handled for two shapes ("<dir>/**" and a bare
# "*.md"), neither of which matches "<dir>/**/*.<ext>". Unlike the guard above
# (which injects a brand-new negation to prove the parser is generic), this
# case needs NO filter mutation: it gives an existing code-gated gate
# (go-fmt, ci.job "go-core" in test.yml) a trigger that the LIVE,
# already-committed '!.github/**/*.md' negation swallows whole, so this proves
# today's filter — not a hypothetical one — was silently unchecked. ---
python3 - "${tmp}/specs/ci-gates.v1.yaml" <<'PY'
import io,sys
p=sys.argv[1]
s=io.open(p).read()
i=s.index("  - id: go-fmt\n")
t='      - "go/**"\n'
j=s.index(t,i)+len(t)
io.open(p,"w").write(s[:j]+'      - ".github/workflows/generated-notes.md"\n'+s[j:])
PY
if out="$(run_scratch 2>&1)"; then
	no "guard 2 should fail when a code-gated gate's trigger is swallowed by the LIVE '!.github/**/*.md' negation"
else
	if rg -F "trigger '.github/workflows/generated-notes.md' is swallowed by the code filter's own negations" < <(printf '%s\n' "${out}") >/dev/null; then
		ok "guard 2 fails and names the swallowed trigger for the live '<dir>/**/*.<ext>' hybrid negation shape"
	else
		no "guard 2 failed for the wrong reason; got:"
		printf '%s\n' "${out}" >&2
	fi
fi
cp "${tmp}/ci-gates-flat.original.yaml" "${tmp}/specs/ci-gates.v1.yaml"
if run_scratch >/dev/null 2>&1; then
	ok "guard 2 passes again after restoring the mutated registry"
else
	no "guard 2 should pass again once the mutated registry is restored"
fi

# --- guard 3 (#5896), failing case: drop `predicate-quantifier: 'every'` from
# one workflow. This is the regression that reads as harmless: the five `!`
# negations below it still LOOK like they exclude docs, but dorny@v3 falls back
# to `some`, `**` matches first and short-circuits, and the whole filter becomes
# `code: ['**']`. Deleting this line is how #5818's ~118 wasted runner-minutes
# come back, so it must fail loudly and name the file. ---
python3 - "${tmp}/.github/workflows/security-scan.yml" <<'PY'
import re, sys
path = sys.argv[1]
content = open(path).read()
pat = re.compile(r"^[ \t]*predicate-quantifier:.*\n", re.MULTILINE)
assert len(pat.findall(content)) == 4, "two every plus two some lines expected in security-scan.yml"
open(path, "w").write(pat.sub("", content, count=1))
PY
if out="$(run_scratch 2>&1)"; then
	no "guard 3 should fail when a code: filter loses predicate-quantifier: 'every'"
else
	if rg -F 'predicate-quantifier' < <(printf '%s\n' "${out}") >/dev/null && rg -F 'security-scan.yml' < <(printf '%s\n' "${out}") >/dev/null; then
		ok "guard 3 fails and names the workflow that lost predicate-quantifier: 'every'"
	else
		no "guard 3 failed for the wrong reason; got:"
		printf '%s\n' "${out}" >&2
	fi
fi
cp "${repo_root}/.github/workflows/security-scan.yml" "${tmp}/.github/workflows/security-scan.yml"
if run_scratch >/dev/null 2>&1; then
	ok "guard 3 passes again after restoring predicate-quantifier: 'every'"
else
	no "guard 3 should pass again once predicate-quantifier: 'every' is restored"
fi

# --- guard 3, wrong-value case: dorny validates the input against exactly
# {'every','some'} and silently falls back to `some` for anything else, so a
# plausible-looking typo ('all', which is what the README's prose suggests) is
# indistinguishable from deleting the line. The check must be literal. ---
python3 - "${tmp}/.github/workflows/test.yml" <<'PY'
import re
import sys
path = sys.argv[1]
with open(path) as f:
	content = f.read()
pattern = re.compile(r"^([ \t]*)predicate-quantifier:.*\n", re.MULTILINE)
assert len(pattern.findall(content)) >= 4, "one every plus at least three some lines expected in test.yml"
open(path, "w").write(pattern.sub(lambda m: m.group(1) + "predicate-quantifier: 'all'\n", content, count=1))
PY
if out="$(run_scratch 2>&1)"; then
	no "guard 3 should fail for predicate-quantifier: 'all', which dorny treats as the default"
else
	if rg -F 'predicate-quantifier' < <(printf '%s\n' "${out}") >/dev/null && rg -F 'test.yml' < <(printf '%s\n' "${out}") >/dev/null; then
		ok "guard 3 rejects a wrong quantifier value, not just a missing line"
	else
		no "guard 3 wrong-value case failed for the wrong reason; got:"
		printf '%s\n' "${out}" >&2
	fi
fi
cp "${repo_root}/.github/workflows/test.yml" "${tmp}/.github/workflows/test.yml"
if run_scratch >/dev/null 2>&1; then
	ok "guard 3 passes again after restoring the correct quantifier value"
else
	no "guard 3 should pass again once the correct quantifier value is restored"
fi

# --- guard 3, quoting case (#5956 review): YAML reads every, 'every' and
# "every" identically and dorny accepts all three, so the guard must too.
# Demanding one style would fail a PR whose filter is in fact correct. ---
for style in "every" '"every"'; do
	python3 - "${tmp}/.github/workflows/test.yml" "${style}" <<'PYQ'
import re
import sys
path, style = sys.argv[1], sys.argv[2]
with open(path) as f:
	content = f.read()
pattern = re.compile(r"^([ \t]*)predicate-quantifier:.*\n", re.MULTILINE)
assert len(pattern.findall(content)) >= 4, "one every plus at least three some lines expected in test.yml"
with open(path, "w") as f:
	f.write(pattern.sub(lambda m: m.group(1) + "predicate-quantifier: " + style + "\n", content, count=1))
PYQ
	if run_scratch >/dev/null 2>&1; then
		ok "guard 3 accepts predicate-quantifier: ${style}"
	else
		no "guard 3 must accept the valid quoting style ${style}"
	fi
	cp "${repo_root}/.github/workflows/test.yml" "${tmp}/.github/workflows/test.yml"
done

# --- guard 3, relocation case (#5956 review, codex): a file-wide search would
# still pass if the line were moved out of the paths-filter step, or if a second
# dorny step carried it while the `code` filter reverted to the default. Move it
# to a sibling step in the same job and the guard must still fail. ---
python3 - "${tmp}/.github/workflows/test.yml" <<'PYS'
import re, sys
path = sys.argv[1]
c = open(path).read()
pat = re.compile(r"^[ \t]*predicate-quantifier:.*\n", re.MULTILINE)
assert len(pat.findall(c)) >= 4, "one every plus at least three some lines expected in test.yml"
open(path, "w").write(pat.sub("", c, count=1))
PYS
# Split across two heredocs: one 590-byte body exceeds the 512-byte
# heredoc budget (#5074); the file mutation below is byte-identical.
python3 - "${tmp}/.github/workflows/test.yml" <<'PYS'
import re, sys
path = sys.argv[1]
c = open(path).read()
m = re.search(r"(?m)^  changes:\n(.*?)(?=^  \S)", c, re.DOTALL)
assert m, "changes job missing"
job = m.group(1)
a = '      - name: Checkout repository\n        uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1\n'
assert job.count(a) == 1, "anchor missing"
job = job.replace(a, a + "        # predicate-quantifier: 'every'\n", 1)
open(path, "w").write(c[:m.start(1)] + job + c[m.end(1):])
PYS
if out="$(run_scratch 2>&1)"; then
	no "guard 3 should fail when the quantifier is moved out of the paths-filter step"
else
	if rg -F 'predicate-quantifier' < <(printf '%s\n' "${out}") >/dev/null && rg -F 'test.yml' < <(printf '%s\n' "${out}") >/dev/null; then
		ok "guard 3 is scoped to the filter step, not the file — a relocated line still fails"
	else
		no "guard 3 relocation case failed for the wrong reason; got:"
		printf '%s\n' "${out}" >&2
	fi
fi
cp "${repo_root}/.github/workflows/test.yml" "${tmp}/.github/workflows/test.yml"
if run_scratch >/dev/null 2>&1; then
	ok "guard 3 passes again after restoring the quantifier to the filter step"
else
	no "guard 3 should pass again once the quantifier is back in the filter step"
fi

# Additive dependencies must match whole job names, not a similarly named job.
python3 - "${tmp}/.github/workflows/test.yml" <<'CASE'
import sys
path = sys.argv[1]
with open(path) as source:
    lines = source.readlines()
with open(path, "w") as target:
    target.writelines(line.replace("changes", "changes-shadow")
                      if line.startswith("    needs:") else line for line in lines)
CASE
if run_scratch >/dev/null 2>&1; then
    no "dependency guard must reject changes-shadow instead of changes"
else
    ok "dependency guard rejects a similarly named dependency"
fi
cp "${repo_root}/.github/workflows/test.yml" "${tmp}/.github/workflows/test.yml"

# Flake regression: a producer that is still writing when `rg -q` exits must not
# fail the guard (SIGPIPE under pipefail made job_needs report a missing gate).
docs_skip_install_slow_awk "${tmp}/slow-awk"
if out="$(PATH="${tmp}/slow-awk:${PATH}" run_scratch 2>&1)"; then ok "guard passes when awk is still writing after rg -q exits"
else no "guard must pass with a slow awk producer; got:"; printf '%s\n' "${out}" >&2; fi

printf '\n%d passed, %d failed\n' "${pass}" "${fail}"
[[ "${fail}" -eq 0 ]]

#!/usr/bin/env bash
# Seeded RED/GREEN tests for scripts/verify-agent-text-regrowth.sh.
#
# Each forbidden class gets a planted violation that must fail (RED) and a
# clean control that must pass (GREEN), run against throwaway git repos so the
# result never depends on the state of this checkout.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
verifier="${repo_root}/scripts/verify-agent-text-regrowth.sh"

tmp_root="$(mktemp -d)"
# Keep fixture repos out of the host git-ai daemon's Trace2 tracking (#8673).
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT

failures=0
fail() {
  printf 'FAIL: %s\n' "$*" >&2
  failures=$((failures + 1))
}
pass() {
  printf 'PASS: %s\n' "$*"
}

# new_repo NAME PATH... : a repo whose tracked files are the clean baseline
# plus every PATH given.
new_repo() {
  local name="$1"
  shift
  local dir="${tmp_root}/${name}" rel
  mkdir -p "${dir}"
  git -C "${dir}" init -q
  git -C "${dir}" config user.email "test@example.invalid"
  git -C "${dir}" config user.name "Eshu Test"
  for rel in AGENTS.md go/internal/thing/doc.go go/internal/thing/README.md \
    go/cmd/eshu-admin/README.md docs/internal/naming.md \
    docs/internal/design/agent-notes.md docs/public/guides/agents.md "$@"; do
    mkdir -p "${dir}/$(dirname "${rel}")"
    printf 'fixture\n' >"${dir}/${rel}"
  done
  git -C "${dir}" add -A
  git -C "${dir}" commit -q -m fixture
  printf '%s\n' "${dir}"
}

run() {
  ESHU_AGENT_TEXT_REGROWTH_REPO_ROOT="$1" "${verifier}" \
    >"${tmp_root}/out" 2>"${tmp_root}/err"
}

expect_green() {
  local label="$1" dir="$2"
  if run "${dir}"; then
    pass "GREEN ${label}"
  else
    fail "GREEN ${label}: verifier rejected a clean tree"
    sed -n '1,20p' "${tmp_root}/err" >&2
  fi
}

# expect_red LABEL DIR OFFENDING_PATH
expect_red() {
  local label="$1" dir="$2" offender="$3"
  if run "${dir}"; then
    fail "RED ${label}: verifier accepted a planted ${offender}"
  elif ! rg -qF -- "${offender}" "${tmp_root}/err"; then
    fail "RED ${label}: verifier failed but did not name ${offender}"
    sed -n '1,20p' "${tmp_root}/err" >&2
  else
    pass "RED ${label}"
  fi
}

# GREEN: root AGENTS.md, package doc.go/README.md, kept docs/internal pages
# (including a design page whose name starts with agent-), and a name that
# only ends in AGENTS.md are allowed.
expect_green "clean tree" "$(new_repo clean docs/MYAGENTS.md)"

# Class (a): any AGENTS.md below the root and any AGENTS-*.md anywhere (root or
# nested). The allowlist is empty.
expect_red "go scoped AGENTS.md" "$(new_repo go-scoped go/internal/thing/AGENTS.md)" \
  "go/internal/thing/AGENTS.md"
expect_red "go top-level AGENTS.md" "$(new_repo go-top go/AGENTS.md)" "go/AGENTS.md"
expect_red "sdk scoped AGENTS.md" "$(new_repo sdk-scoped sdk/go/factschema/AGENTS.md)" \
  "sdk/go/factschema/AGENTS.md"
for nested in docs/AGENTS.md scripts/AGENTS.md .claude/AGENTS.md \
  tools/a/b/c/d/AGENTS.md; do
  expect_red "${nested}" "$(new_repo "a-${nested//\//_}" "${nested}")" "${nested}"
done
for topic in AGENTS-foo.md docs/AGENTS-notes.md go/internal/thing/AGENTS-topic-1.md; do
  topic_dir="$(new_repo "topic-${topic//\//_}" "${topic}")"
  expect_red "topic ${topic}" "${topic_dir}" "${topic}"
  # Removing the planted AGENTS-*.md file must return the fixture to GREEN.
  git -C "${topic_dir}" rm -q "${topic}"
  expect_green "topic ${topic} removed" "${topic_dir}"
done
# git ls-files wraps a non-ASCII path in quotes, so the line does not end in
# AGENTS.md. The fixture pins core.quotePath so the host config cannot hide it.
quoted_dir="$(new_repo quoted $'docs/caf\303\251/AGENTS.md')"
git -C "${quoted_dir}" config core.quotePath true
expect_red "quoted non-ASCII path" "${quoted_dir}" 'docs/caf\303\251/AGENTS.md'
quoted_topic_dir="$(new_repo quoted-topic $'docs/caf\303\251/AGENTS-notes.md')"
git -C "${quoted_topic_dir}" config core.quotePath true
expect_red "quoted non-ASCII AGENTS-*.md path" "${quoted_topic_dir}" 'docs/caf\303\251/AGENTS-notes.md'

# Class (b): agent-process pages directly under docs/internal. The directory
# is held in a variable so no deleted page is spelled as a full path literal
# (scripts/verify-moved-file-refs.sh would read that as a stale reference).
internal_dir="docs/internal"
for page in agent-guide.md agent-hooks-muse.md writing-for-agents.md \
  claim-evidence-locations.md updating-docs.md; do
  expect_red "${page}" "$(new_repo "b-${page}" "${internal_dir}/${page}")" \
    "${internal_dir}/${page}"
done

# Only TRACKED paths count: an untracked (never added) scoped file does not
# fail the gate, because the gate guards what lands in the repository.
untracked_dir="$(new_repo untracked)"
mkdir -p "${untracked_dir}/go/internal/thing"
printf 'scratch\n' >"${untracked_dir}/go/internal/thing/AGENTS.md"
expect_green "untracked file is ignored" "${untracked_dir}"

# A staged (index-only) addition must fail, since pre-commit runs before the
# commit exists.
staged_dir="$(new_repo staged)"
mkdir -p "${staged_dir}/go/internal/thing"
printf 'scratch\n' >"${staged_dir}/go/internal/thing/AGENTS.md"
git -C "${staged_dir}" add go/internal/thing/AGENTS.md
expect_red "staged scoped AGENTS.md" "${staged_dir}" "go/internal/thing/AGENTS.md"

# A host without ripgrep must fail closed, not report a clean tree. The PATH
# holds only the tools the verifier needs besides rg.
norg_bin="${tmp_root}/norg-bin"
mkdir -p "${norg_bin}"
for tool in git sed dirname cat; do
  ln -s "$(command -v "${tool}")" "${norg_bin}/${tool}"
done
norg_dir="$(new_repo norg)"
norg_rc=0
norg_err="$(PATH="${norg_bin}" ESHU_AGENT_TEXT_REGROWTH_REPO_ROOT="${norg_dir}" "$(command -v bash)" "${verifier}" 2>&1 >/dev/null)" || norg_rc=$?
if [ "${norg_rc}" -eq 2 ] && [[ "${norg_err}" == *"ripgrep (rg) is required"* ]]; then
  pass "missing ripgrep fails closed (exit 2)"
else
  fail "missing ripgrep exited ${norg_rc}, want 2 with the rg message: ${norg_err}"
fi

# A ripgrep that is present but fails (a broken wrapper, a rejected pattern, an
# I/O error) must also fail closed. The fake rg exits with each status and the
# verifier must exit 2 naming that status; only status 1 means "no match".
for fake_rc in 2 127; do
  fake_bin="${tmp_root}/fakerg-bin-${fake_rc}"
  mkdir -p "${fake_bin}"
  for tool in git sed dirname cat; do
    ln -s "$(command -v "${tool}")" "${fake_bin}/${tool}"
  done
  printf '#!/bin/sh\nexit %s\n' "${fake_rc}" >"${fake_bin}/rg"
  chmod +x "${fake_bin}/rg"
  fake_dir="$(new_repo "fakerg${fake_rc}")"
  fake_got=0
  fake_err="$(PATH="${fake_bin}" ESHU_AGENT_TEXT_REGROWTH_REPO_ROOT="${fake_dir}" "$(command -v bash)" "${verifier}" 2>&1 >/dev/null)" || fake_got=$?
  if [ "${fake_got}" -eq 2 ] && [[ "${fake_err}" == *"rg failed with status ${fake_rc}"* ]]; then
    pass "failing ripgrep (status ${fake_rc}) fails closed (exit 2)"
  else
    fail "failing ripgrep (status ${fake_rc}) exited ${fake_got}, want 2 with the status message: ${fake_err}"
  fi
done

if [ "${failures}" -ne 0 ]; then
  printf 'verify-agent-text-regrowth tests: %d failure(s)\n' "${failures}" >&2
  exit 1
fi
printf 'verify-agent-text-regrowth tests passed\n'

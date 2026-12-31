#!/usr/bin/env bash
#
# test-verify-docs-catalog.sh - hermetic tests for the docs catalog verifier.
set -euo pipefail

repo_root="$(cd "$(dirname "$0")/../.." && pwd)"
verifier="${repo_root}/scripts/verify/docs-catalog.sh"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}"' EXIT

required_pages=(
  "index.md"
  "start-here.md"
  "getting-started/first-successful-run.md"
  "mcp/index.md"
  "tutorials/index.md"
  "tutorials/trace-vulnerable-dependency.md"
  "tutorials/ask-from-assistant.md"
  "tutorials/index-repositories.md"
  "tutorials/debug-stale-answers.md"
  "use/index.md"
  "use/code-questions.md"
  "use/index-repositories.md"
  "use/trace-infrastructure.md"
  "concepts/how-it-works.md"
  "reference/index.md"
  "reference/contracts.md"
  "reference/proof-and-validation.md"
  "operate/index.md"
  "operate/health-checks.md"
  "operate/freshness-convergence.md"
  "operate/troubleshooting.md"
)

assert_contains() {
  local needle="$1"
  local file="$2"
  if ! rg -q --fixed-strings "${needle}" "${file}"; then
    echo "test-docs-catalog: expected ${file} to contain: ${needle}" >&2
    cat "${file}" >&2
    exit 1
  fi
}

write_doc() {
  local root="$1"
  local rel="$2"
  local type="$3"
  local entrypoint="$4"
  local landing="$5"
  local body="${6:-}"
  local file="${root}/docs/public/${rel}"
  mkdir -p "$(dirname "${file}")"
  printf '%s\n' \
    '<!-- docs-catalog' \
    "title: ${rel}" \
    "description: Test metadata for ${rel}." \
    "type: ${type}" \
    "audience: test" \
    "entrypoint: ${entrypoint}" \
    "landing: ${landing}" \
    '-->' \
    '' \
    "# ${rel}" \
    '' \
    "${body}" >"${file}"
}

seed_repo() {
  local root="$1"
  mkdir -p "${root}/docs/public"
  local page
  for page in "${required_pages[@]}"; do
    write_doc "${root}" "${page}" "reference" "true" "false"
  done

  local links=""
  for page in "${required_pages[@]}"; do
    [[ "${page}" == "index.md" ]] && continue
    links+=$'\n'"- [${page}](${page})"
  done
  write_doc "${root}" "index.md" "project" "false" "true" "${links}"
  write_doc "${root}" "tutorials/index.md" "tutorial" "false" "true"
  write_doc "${root}" "use/index.md" "how-to" "false" "true"
  write_doc "${root}" "reference/index.md" "reference" "false" "true"
  write_doc "${root}" "operate/index.md" "operate" "false" "true"

  {
    printf 'site_name: Test Docs\ndocs_dir: public\nnav:\n'
    for page in "${required_pages[@]}"; do
      printf '  - %s: %s\n' "${page}" "${page}"
    done
  } >"${root}/docs/mkdocs.yml"
}

run_verifier() {
  local root="$1"
  local out="$2"
  # Use $BASH (the interpreter actually running this test script), not the
  # bare "bash" token: an unqualified "bash" resolves via PATH, which on
  # macOS finds /bin/bash 3.2 first even when this test itself was invoked
  # with a bash >= 4.4 (e.g. /opt/homebrew/bin/bash). verify-docs-catalog.sh
  # requires bash >= 4.4 for `declare -A`, so a PATH-resolved inner "bash"
  # would spuriously fail every case here with the version guard's error
  # instead of exercising the verifier's actual logic (#5050).
  ESHU_DOCS_CATALOG_REPO_ROOT="${root}" "${BASH:-bash}" "${verifier}" >"${out}" 2>&1
}

test_valid_catalog_passes() {
  local root="${tmp_root}/valid"
  local out="${tmp_root}/valid.out"
  seed_repo "${root}"
  run_verifier "${root}" "${out}"
  assert_contains "metadata check passed" "${out}"
}

test_missing_required_file_fails() {
  local root="${tmp_root}/missing"
  local out="${tmp_root}/missing.out"
  seed_repo "${root}"
  rm "${root}/docs/public/start-here.md"
  if run_verifier "${root}" "${out}"; then
    echo "test-docs-catalog: expected missing file case to fail" >&2
    exit 1
  fi
  assert_contains "missing required docs page start-here.md" "${out}"
}

test_bad_type_fails() {
  local root="${tmp_root}/bad-type"
  local out="${tmp_root}/bad-type.out"
  seed_repo "${root}"
  perl -0pi -e 's/type: project/type: landing-page/' "${root}/docs/public/index.md"
  if run_verifier "${root}" "${out}"; then
    echo "test-docs-catalog: expected bad type case to fail" >&2
    exit 1
  fi
  assert_contains "invalid docs-catalog type landing-page" "${out}"
}

test_unreachable_entrypoint_fails() {
  local root="${tmp_root}/unreachable"
  local out="${tmp_root}/unreachable.out"
  seed_repo "${root}"
  perl -0pi -e 's/\n- \[start-here\.md\]\(start-here\.md\)//' "${root}/docs/public/index.md"
  if run_verifier "${root}" "${out}"; then
    echo "test-docs-catalog: expected unreachable entrypoint case to fail" >&2
    exit 1
  fi
  assert_contains "start-here.md: entrypoint is not reachable" "${out}"
}

test_unterminated_metadata_block_fails() {
  local root="${tmp_root}/unterminated"
  local out="${tmp_root}/unterminated.out"
  seed_repo "${root}"
  perl -0pi -e 's/\n-->\n\n# start-here\.md/\n\n# start-here.md/' "${root}/docs/public/start-here.md"
  if run_verifier "${root}" "${out}"; then
    echo "test-docs-catalog: expected unterminated metadata block case to fail" >&2
    exit 1
  fi
  assert_contains "start-here.md: docs-catalog block is missing closing -->" "${out}"
}

test_orphan_public_page_fails_and_wiring_recovers() {
  local root="${tmp_root}/orphan"
  local out="${tmp_root}/orphan.out"
  seed_repo "${root}"
  write_doc "${root}" "reference/unlinked-page.md" "reference" "false" "false"
  if run_verifier "${root}" "${out}"; then
    echo "test-docs-catalog: expected unlinked public page to fail (RED)" >&2
    exit 1
  fi
  assert_contains "reference/unlinked-page.md: orphaned public page not linked in docs/mkdocs.yml nav" "${out}"

  printf '  - "Unlinked Page": "reference/unlinked-page.md"\n' >>"${root}/docs/mkdocs.yml"
  run_verifier "${root}" "${out}"
  assert_contains "metadata check passed" "${out}"
}

test_missing_mkdocs_yml_fails_closed() {
  local root="${tmp_root}/missing-mkdocs"
  local out="${tmp_root}/missing-mkdocs.out"
  seed_repo "${root}"
  rm "${root}/docs/mkdocs.yml"
  if run_verifier "${root}" "${out}"; then
    echo "test-docs-catalog: expected missing docs/mkdocs.yml to fail closed" >&2
    exit 1
  fi
  assert_contains "missing docs/mkdocs.yml" "${out}"
}

test_commented_nav_entries_do_not_hide_orphan() {
  local root="${tmp_root}/commented-nav"
  local out="${tmp_root}/commented-nav.out"
  seed_repo "${root}"
  write_doc "${root}" "reference/commented-col0.md" "reference" "false" "false"
  write_doc "${root}" "reference/commented-indent.md" "reference" "false" "false"
  printf '# - Col0: reference/commented-col0.md\n' >>"${root}/docs/mkdocs.yml"
  printf '  # - Indent: reference/commented-indent.md\n' >>"${root}/docs/mkdocs.yml"
  if run_verifier "${root}" "${out}"; then
    echo "test-docs-catalog: expected commented nav entries to still fail orphan check (RED)" >&2
    exit 1
  fi
  assert_contains "reference/commented-col0.md: orphaned public page not linked in docs/mkdocs.yml nav" "${out}"
  assert_contains "reference/commented-indent.md: orphaned public page not linked in docs/mkdocs.yml nav" "${out}"

  printf "  - 'Col0': 'reference/commented-col0.md' # active link\n" >>"${root}/docs/mkdocs.yml"
  printf '  - Indent: reference/commented-indent.md # active link\n' >>"${root}/docs/mkdocs.yml"
  run_verifier "${root}" "${out}"
  assert_contains "metadata check passed" "${out}"
}

test_not_in_nav_pages_pass_without_menu_entry() {
  local root="${tmp_root}/not-in-nav"
  local out="${tmp_root}/not-in-nav.out"
  seed_repo "${root}"
  write_doc "${root}" "reference/runbook.md" "reference" "false" "false"
  write_doc "${root}" "reference/runbook/step-one.md" "reference" "false" "false"
  write_doc "${root}" "reference/legacy-backend-tuning.md" "reference" "false" "false"
  write_doc "${root}" "reference/still-orphaned.md" "reference" "false" "false"
  printf '\n- [Runbook](runbook.md)\n- [Step One](runbook/step-one.md)\n- [Legacy](legacy-backend-tuning.md)\n' >>"${root}/docs/public/reference/index.md"
  printf 'not_in_nav: |\n  /reference/runbook.md\n  /reference/runbook/\n  # a comment line\n  /reference/legacy-backend-*.md\n' >>"${root}/docs/mkdocs.yml"
  if run_verifier "${root}" "${out}"; then
    echo "test-docs-catalog: expected a page outside not_in_nav to still fail (RED)" >&2
    exit 1
  fi
  assert_contains "reference/still-orphaned.md: orphaned public page not linked in docs/mkdocs.yml nav" "${out}"
  if rg -q --fixed-strings "reference/runbook/step-one.md: orphaned" "${out}"; then
    echo "test-docs-catalog: expected a not_in_nav directory page to pass" >&2
    cat "${out}" >&2
    exit 1
  fi

  rm "${root}/docs/public/reference/still-orphaned.md"
  run_verifier "${root}" "${out}"
  assert_contains "metadata check passed" "${out}"
  assert_contains "(3 listed under not_in_nav)" "${out}"
}

test_unlinked_not_in_nav_page_fails_and_nav_link_recovers() {
  local root="${tmp_root}/unlinked-not-in-nav"
  local out="${tmp_root}/unlinked-not-in-nav.out"
  seed_repo "${root}"
  write_doc "${root}" "reference/linked-leaf.md" "reference" "false" "false" \
    "- [Unlinked Leaf](unlinked-leaf.md)"
  write_doc "${root}" "reference/unlinked-leaf.md" "reference" "false" "false"
  printf '\n- [Linked Leaf](linked-leaf.md)\n' >>"${root}/docs/public/reference/index.md"
  printf 'not_in_nav: |\n  /reference/linked-leaf.md\n  /reference/unlinked-leaf.md\n' >>"${root}/docs/mkdocs.yml"

  # unlinked-leaf.md is linked ONLY from another not_in_nav page (not from a nav page), so it must fail.
  if run_verifier "${root}" "${out}"; then
    echo "test-docs-catalog: expected unlinked not_in_nav page to fail (RED)" >&2
    exit 1
  fi
  assert_contains "reference/unlinked-leaf.md: not_in_nav page has no inbound link from any docs/mkdocs.yml nav page" "${out}"

  # Adding an inbound link from a nav page makes it pass.
  printf '\n- [Unlinked Leaf](unlinked-leaf.md)\n' >>"${root}/docs/public/reference/index.md"
  run_verifier "${root}" "${out}"
  assert_contains "metadata check passed" "${out}"
  assert_contains "(2 listed under not_in_nav)" "${out}"
}

test_valid_catalog_passes
test_missing_required_file_fails
test_bad_type_fails
test_unreachable_entrypoint_fails
test_unterminated_metadata_block_fails
test_orphan_public_page_fails_and_wiring_recovers
test_missing_mkdocs_yml_fails_closed
test_commented_nav_entries_do_not_hide_orphan
test_not_in_nav_pages_pass_without_menu_entry
test_unlinked_not_in_nav_page_fails_and_nav_link_recovers

echo "test-docs-catalog: all tests passed"

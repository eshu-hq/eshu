#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Sourced by test-verify-golden-corpus-gate.sh after the fixture inventory is
# sourced. Asserts the corpus_fixtures inventory contract statically: the
# inventory is non-empty and duplicate-free, and every staged fixture resolves
# to a non-empty tests/fixtures/ecosystems/ directory with no path escape.
# Without this, a typo'd fixture name (or an emptied fixture directory) passes
# the mirror and only fails the live Docker gate at staging time.
[[ "${#corpus_fixtures[@]}" -gt 0 ]] || fail "corpus_fixtures must stage at least one fixture"
fixture_inventory_dupes="$(printf '%s\n' "${corpus_fixtures[@]}" | sort | uniq -d)"
[[ -z "${fixture_inventory_dupes}" ]] || fail "corpus_fixtures stages duplicate fixtures: ${fixture_inventory_dupes}"
for fixture_inventory_entry in "${corpus_fixtures[@]}"; do
	[[ -n "${fixture_inventory_entry}" ]] || fail "corpus_fixtures must not contain a blank entry"
	case "${fixture_inventory_entry}" in
		*"/"* | *".."*) fail "corpus_fixtures entry '${fixture_inventory_entry}' must be a bare fixture directory name" ;;
	esac
	fixture_inventory_dir="${repo_root}/tests/fixtures/ecosystems/${fixture_inventory_entry}"
	[[ -d "${fixture_inventory_dir}" ]] || fail "corpus_fixtures entry '${fixture_inventory_entry}' has no tests/fixtures/ecosystems/ directory"
	[[ -n "$(ls -A "${fixture_inventory_dir}")" ]] || fail "corpus_fixtures entry '${fixture_inventory_entry}' stages an empty directory"
done
unset fixture_inventory_dupes fixture_inventory_entry fixture_inventory_dir
# golden-corpus-local-backend.sh cites the core BackendLocal locator; keep that
# citation pointing at the file that actually defines it after the #13256 move
# from collector/terraformstate to internal/tfstate.
grep -Fq 'go/internal/tfstate/backend_config_local.go' \
	"${repo_root}/scripts/lib/golden-corpus-local-backend.sh" ||
	fail "golden-corpus-local-backend.sh must cite go/internal/tfstate/backend_config_local.go"
[[ -f "${repo_root}/go/internal/tfstate/backend_config_local.go" ]] ||
	fail "go/internal/tfstate/backend_config_local.go cited by golden-corpus-local-backend.sh does not exist"
workflow_paths_lib="${repo_root}/scripts/lib/golden-corpus-mirror-workflow-paths.sh"
[[ -f "${workflow_paths_lib}" ]] ||
	fail "missing ${workflow_paths_lib}"
if rg --fixed-strings --quiet -- 'specs/backend-divergence-allowlist.v1.yaml' "${workflow_paths_lib}"; then
	fail "golden-corpus-mirror-workflow-paths.sh must not reference retired specs/backend-divergence-allowlist.v1.yaml"
fi
unset workflow_paths_lib

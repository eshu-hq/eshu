#!/usr/bin/env bash
# CI selector and workflow parity cases for #6023. Sourced by the registry test.
# shellcheck disable=SC2154 # registry, workflow, and repo paths are owned by the sourcing test.

check_docs_cli_env_refs_trigger_parity() {
  local gate
  gate="$(sed -n '/^  - id: docs-cli-env-refs$/,/^  - id:/p' "${registry}")"
  [[ -n "${gate}" ]] || fail "missing docs-cli-env-refs registry gate"
  printf '%s\n' "${gate}" |
    rg --multiline 'requirements:\n[[:space:]]+- go' >/dev/null ||
    fail "docs-cli-env-refs registry gate omits its Go requirement"
  printf '%s\n' "${gate}" |
    rg '^    blocking: true$' >/dev/null ||
    fail "docs-cli-env-refs registry gate is not blocking"
  printf '%s\n' "${gate}" |
    rg '^    tier: pre-pr$' >/dev/null ||
    fail "docs-cli-env-refs registry gate is not tier pre-pr"
  printf '%s\n' "${gate}" |
    rg --fixed-strings --line-regexp '      command: "bash scripts/verify/docs-cli-env-refs.sh"' >/dev/null ||
    fail "docs-cli-env-refs local.command does not run the gate script"
  printf '%s\n' "${gate}" |
    rg --fixed-strings --line-regexp '      test_command: "bash scripts/tests/test-verify-docs-cli-env-refs.sh"' >/dev/null ||
    fail "docs-cli-env-refs test_command does not run the companion suite"
  printf '%s\n' "${gate}" |
    rg '^      workflow: static-contract-gates.yml$' >/dev/null ||
    fail "docs-cli-env-refs ci.workflow is not static-contract-gates.yml"
  printf '%s\n' "${gate}" |
    rg --fixed-strings --line-regexp '      job: "Product Contract Gates"' >/dev/null ||
    fail "docs-cli-env-refs ci.job is not the serial Product Contract Gates job"

  # The serial job runs every registered step whenever the workflow is
  # selected, so the registry entry above is only half the runner: the
  # workflow must carry a live step for the same script. `require` ignores
  # commented-out lines, so commenting the step out fails here instead of
  # going dark while the registry still claims a runner.
  require "docs-cli-env-refs CI step" "bash scripts/verify/docs-cli-env-refs.sh" "${static_contract_workflow}"

  # The substring pin above is neuterable: a decoded continue-on-error or
  # if key on this step (or on the gate job) keeps the text present while CI
  # stops enforcing it. That half is NOT asserted here. Two rounds of
  # line-regex guards in this file were bypassed by YAML spellings that
  # decode to the same keys -- unicode-escaped quoted keys
  # ("continue-on-\u0065rror", "\u0069f") and the explicit ? key form --
  # while a real parser accepted the neutering (#12118). The decoded
  # assertion lives in the Go validator instead:
  # checkDocsCLIEnvRefsStep (go/tools/internal/cigates/docsclienvrefs.go, drift
  # check 18) parses the workflow and requires exactly one jobs.gate step
  # running the gate script with no continue-on-error/if/shell/
  # working-directory/env key on the step (it needs none — any
  # working-directory key retargets the step's cwd, so the same run text
  # can execute a stand-in script), no continue-on-error key on the job,
  # the job if equal to the plan selector, jobs.gate defaults.run.shell
  # present and pinned to bash, no defaults.run.working-directory key on
  # the job or at the workflow level (any value is a violation), any
  # workflow-level defaults.run.shell also bash, and no workflow- or
  # job-level env key naming a checker knob (ESHU_DOCS_CLI_ENV_*) or a
  # shell-shaping key (BASH_ENV, ENV, PATH, LD_PRELOAD, LD_LIBRARY_PATH,
  # SHELLOPTS, BASHOPTS). Both this suite's live validate
  # step below and
  # scripts/verify/ci-gates-registry.sh run it via
  # `ci-gates validate --drift`, so both verify paths enforce it. Do not
  # re-add spelling regexes here; extend the decoded check.

  # The inputs are READ OUT OF the registry gate above rather than restated
  # here. A hand-maintained copy only ever proves the pairs someone remembered
  # to add: `go/internal/cli/**` was added to specs/ci-gates.v1.yaml when the
  # #6059 extractions moved the env-reading CLI code out of go/cmd/eshu, never
  # reached the old workflow filter, and this test stayed green because its
  # list did not know about it either. Deriving the list means a trigger added
  # to the spec cannot pass here until the selector proves it.
  local -a triggers=()
  while IFS= read -r trigger; do
    triggers+=("${trigger}")
  done < <(
    printf '%s\n' "${gate}" |
      sed -n '/^[[:space:]]*triggers:$/,/^[[:space:]]*local:$/p' |
      sed -n 's/^      - "\(.*\)"$/\1/p'
  )
  # Derivation cuts both ways: a trigger commented out or reindented in the
  # spec drops out of this list and takes its workflow assertion with it, so a
  # silent under-parse would prove less while still passing.
  #
  # The count floor alone does not close that. It cannot see a trigger that was
  # ADDED in a style the extraction does not match: an eleventh entry written
  # `- 'x'` or bare `- x` leaves ten parsed entries, so the floor is satisfied
  # and the new trigger is never checked against the selector -- exactly the
  # drift this function exists to catch. Every list item in the registry is
  # six-space double-quoted today and require_path_line assumes that style, but
  # nothing enforces it: the Go loader is YAML and does not care, and no lint
  # rejects the other forms, so the author of a deviating line would get no
  # signal at all.
  #
  # So compare the parsed count against the RAW list-item count in the same
  # block. Any item the extraction dropped -- wrong quoting, wrong indentation,
  # a trailing comment -- makes the two disagree and fails loudly, naming the
  # lines that did not survive.
  local raw_trigger_count parsed_trigger_count
  raw_trigger_count="$(
    printf '%s\n' "${gate}" |
      sed -n '/^[[:space:]]*triggers:$/,/^[[:space:]]*local:$/p' |
      rg --count '^[[:space:]]*- ' || true
  )"
  raw_trigger_count="${raw_trigger_count:-0}"
  parsed_trigger_count="${#triggers[@]}"
  if [[ "${raw_trigger_count}" != "${parsed_trigger_count}" ]]; then
    printf '%s\n' "${gate}" |
      sed -n '/^[[:space:]]*triggers:$/,/^[[:space:]]*local:$/p' |
      rg '^[[:space:]]*- ' |
      rg --invert-match '^      - ".*"$' >&2 || true
    fail "docs-cli-env-refs: ${raw_trigger_count} trigger list items in specs/ci-gates.v1.yaml but only ${parsed_trigger_count} parsed; the lines above are not six-space double-quoted, so they were silently skipped and never checked against the selector"
  fi

  # A sanity floor under the derived list, so a block that parsed cleanly but
  # came back near-empty (both counts zero) still fails rather than looping over
  # nothing. Lowering it is fine when a trigger is deliberately removed from the
  # spec -- that is a decision, not a parser bug.
  ((parsed_trigger_count >= 13)) ||
    fail "docs-cli-env-refs registry triggers parsed as ${parsed_trigger_count} entries (expected at least 13); either the trigger-block parser or the registry indentation changed, or a trigger was deliberately removed from the spec -- in which case lower this floor in the same commit"

  # In the serial-job world there is no per-gate workflow filter to reconcile:
  # the parity that matters is that every declared trigger genuinely selects
  # this gate through the real selector, naming that trigger as the reason.
  # Probes are derived from the triggers, not restated: a literal trigger
  # probes itself, a `prefix/**` trigger probes its first tracked file, so a
  # trigger that matches nothing tracked fails here with its own name.
  local input probe selection
  for input in "${triggers[@]}"; do
    # Tautological by construction -- every input was just parsed out of
    # ${gate}. Kept as the executable statement of the expected line form, so
    # that if the extraction above is ever rewritten to accept another style,
    # this assertion is the thing that has to be updated deliberately.
    require_path_line "${gate}" "${input}" "docs-cli-env-refs registry triggers omit ${input}"
    if [[ "${input}" == */\*\* ]]; then
      # #9200 (go/tools/internal/cigates/dorny/docsset.go): a docs-set path (markdown at
      # any depth) only selects through a trigger that can match docs-set
      # paths alone, so a whole-tree catch-all over a code tree never selects
      # for that tree's own READMEs. Probe the tree's code, which is what the
      # trigger scopes; the explicit consumer loop below pins the docs pages.
      probe="$(cd "${repo_root}" && git ls-files "${input%/\*\*}/" | rg --invert-match '\.md$' | head -1)"
      [[ -n "${probe}" ]] ||
        fail "docs-cli-env-refs trigger ${input} matches no non-docs tracked file: it can never select the gate"
    else
      probe="${input}"
    fi
    selection="$(printf '%s\n' "${probe}" | (cd "${repo_root}/go/tools" && go run ./internal/devcmd/ci-gates select --registry "${registry}" --tier pre-pr --paths-from - --explain))"
    printf '%s\n' "${selection}" |
      rg '^SELECTED[[:space:]]+docs-cli-env-refs[[:space:]]' >/dev/null ||
      fail "${probe} does not select docs-cli-env-refs (via trigger ${input})"
    printf '%s\n' "${selection}" |
      rg --fixed-strings -- "matched trigger \"${input}\" on path \"${probe}\"" >/dev/null ||
      fail "docs-cli-env-refs selected for the wrong reason (${probe} via ${input})"
  done

  # The known consumers that motivated the gate: docs pages and the CLI/env
  # code whose references they cite must select it, not merely match a line.
  for input in 'docs/public/reference/cli-reference.md' 'docs/internal/testing/profiling-and-concurrency.md' 'go/cmd/eshu-admin/root.go' 'go/internal/cli/config/config.go' 'go/internal/env/registry/entries.go' 'scripts/tests/test-verify-docs-cli-env-refs.sh' 'scripts/tests/test-verify-docs-cli-env-refs-segment-cases.sh'; do
    selection="$(printf '%s\n' "${input}" | (cd "${repo_root}/go/tools" && go run ./internal/devcmd/ci-gates select --registry "${registry}" --tier pre-pr --paths-from - --explain))"
    printf '%s\n' "${selection}" |
      rg '^SELECTED[[:space:]]+docs-cli-env-refs[[:space:]]' >/dev/null ||
      fail "${input} does not select docs-cli-env-refs"
  done

  for input in 'go/tools/cmd/docs-cli-env-refs/main.go' 'go/internal/conformance/catalog/data/surface-inventory.generated.json'; do
    selection="$(printf '%s\n' "${input}" | (cd "${repo_root}/go/tools" && go run ./internal/devcmd/ci-gates select --registry "${registry}" --tier pre-pr --paths-from - --explain))"
    printf '%s\n' "${selection}" |
      rg '^SELECTED[[:space:]]+capability-surface-inventory[[:space:]]' >/dev/null ||
      fail "${input} does not select capability-surface-inventory"
  done
}

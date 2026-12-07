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
    rg --fixed-strings --line-regexp '      command: "bash scripts/verify-docs-cli-env-refs.sh"' >/dev/null ||
    fail "docs-cli-env-refs local.command does not run the gate script"
  printf '%s\n' "${gate}" |
    rg --fixed-strings --line-regexp '      test_command: "bash scripts/test-verify-docs-cli-env-refs.sh"' >/dev/null ||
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
  require "docs-cli-env-refs CI step" "bash scripts/verify-docs-cli-env-refs.sh" "${static_contract_workflow}"

  # The substring pin above is still neuterable at the step level:
  # `continue-on-error: true` (or an `if:` guard) on this step leaves this
  # suite and verify-ci-gates-registry.sh green while the gate goes
  # effectively optional -- the registry keeps claiming a blocking runner
  # that CI no longer enforces. So the step block itself must be
  # un-neutered: no `continue-on-error`, no `if:` that could skip it.
  # Scoped to this step's block because other steps (cache save,
  # private-identifiers setup) carry legitimate `if:` guards -- a file-wide
  # ban would be wrong. Step entries sit at six-space `- ` indent with their
  # keys at eight spaces, so the next `^      - ` line ends the block; the
  # eight-space key match also keeps commented-out lines from counting,
  # the same live-code rule `require` enforces.
  local step_block
  step_block="$(awk '/^      - name: Verify docs CLI\/env refs gate$/{flag=1; print; next} /^      - /{flag=0} flag' "${static_contract_workflow}")"
  [[ -n "${step_block}" ]] || fail "missing docs-cli-env-refs step block in ${static_contract_workflow}"
  printf '%s\n' "${step_block}" |
    rg '^        run: bash scripts/verify-docs-cli-env-refs\.sh$' >/dev/null ||
    fail "docs-cli-env-refs step block does not run the gate script"
  # YAML keys may be quoted ('if', "continue-on-error") and may carry a
  # space before the colon; GitHub honors all of those spellings, so the
  # guard must match the key loosely and not just the bare `key:` form.
  if printf '%s\n' "${step_block}" | rg --quiet "^        [\"']?continue-on-error[\"']?[[:space:]]*:"; then
    fail "docs-cli-env-refs CI step must not set continue-on-error: a failing gate would stay green while the registry claims a blocking runner"
  fi
  if printf '%s\n' "${step_block}" | rg --quiet "^        [\"']?if[\"']?[[:space:]]*:"; then
    fail "docs-cli-env-refs CI step must not carry an if: guard: a skipped gate would stay green while the registry claims a blocking runner"
  fi

  # The step block is only half the job: a job-level `continue-on-error` or
  # `if:` on the `gate` job neuters the same gate the same dark way, and the
  # step check above (eight-space keys) cannot see four-space job keys. So
  # the gate job block itself must be un-neutered too. Scoped to the `gate`
  # job block because other jobs may carry their own legitimate guards, and
  # the eight-space step `if:` guards inside this job (cache save,
  # private-identifiers setup) sit deeper than the four-space job-key match.
  local gate_job_block job_if_lines job_if_count
  gate_job_block="$(awk '/^  gate:$/{flag=1; print; next} /^  [A-Za-z0-9_-]+:/{flag=0} flag' "${static_contract_workflow}")"
  [[ -n "${gate_job_block}" ]] || fail "missing gate job block in ${static_contract_workflow}"
  if printf '%s\n' "${gate_job_block}" | rg --quiet "^    [\"']?continue-on-error[\"']?[[:space:]]*:"; then
    fail "Product Contract Gates gate job must not set job-level continue-on-error: a failing gate would stay green while the registry claims a blocking runner"
  fi
  # The gate job legitimately carries one job-level `if:` today -- the
  # plan-based selector `if: ${{ github.event_name != 'pull_request' || ... }}`
  # (workflow line 57) -- so the key cannot be banned outright. Pin its exact
  # condition instead: exactly one four-space `if:` key whose whole line is
  # the legitimate selector; a neutered `if: ${{ false }}` (or a deleted or
  # second guard) fails here.
  job_if_lines="$(printf '%s\n' "${gate_job_block}" | rg "^    [\"']?if[\"']?[[:space:]]*:" || true)"
  [[ -n "${job_if_lines}" ]] || fail "Product Contract Gates gate job lost its plan-selector if: guard in ${static_contract_workflow}"
  job_if_count="$(printf '%s\n' "${job_if_lines}" | rg --count "^    [\"']?if[\"']?[[:space:]]*:" || true)"
  (( job_if_count == 1 )) || fail "Product Contract Gates gate job must carry exactly one job-level if: guard (found ${job_if_count})"
  local expected_gate_job_if="    if: \${{ github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'gate') }}"
  printf '%s\n' "${job_if_lines}" |
    rg --fixed-strings --line-regexp -- "${expected_gate_job_if}" >/dev/null ||
    fail "Product Contract Gates gate job if: guard is not the plan selector; a changed guard can skip the gate while the registry claims a blocking runner"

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
      # #9200 (go/internal/cigates/docsset.go): a docs-set path (markdown at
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
    selection="$(printf '%s\n' "${probe}" | (cd "${repo_root}/go" && go run ./cmd/ci-gates select --registry "${registry}" --tier pre-pr --paths-from - --explain))"
    printf '%s\n' "${selection}" |
      rg '^SELECTED[[:space:]]+docs-cli-env-refs[[:space:]]' >/dev/null ||
      fail "${probe} does not select docs-cli-env-refs (via trigger ${input})"
    printf '%s\n' "${selection}" |
      rg --fixed-strings -- "matched trigger \"${input}\" on path \"${probe}\"" >/dev/null ||
      fail "docs-cli-env-refs selected for the wrong reason (${probe} via ${input})"
  done

  # The known consumers that motivated the gate: docs pages and the CLI/env
  # code whose references they cite must select it, not merely match a line.
  for input in 'docs/public/reference/cli-reference.md' 'go/cmd/eshu/docs.go' 'go/internal/cli/firstrun/classify.go' 'go/internal/envregistry/entries.go' 'scripts/test-verify-docs-cli-env-refs.sh' 'scripts/lib/test-verify-docs-cli-env-refs-segment-cases.sh'; do
    selection="$(printf '%s\n' "${input}" | (cd "${repo_root}/go" && go run ./cmd/ci-gates select --registry "${registry}" --tier pre-pr --paths-from - --explain))"
    printf '%s\n' "${selection}" |
      rg '^SELECTED[[:space:]]+docs-cli-env-refs[[:space:]]' >/dev/null ||
      fail "${input} does not select docs-cli-env-refs"
  done

  for input in 'go/cmd/docs-cli-env-refs/main.go' 'go/internal/capabilitycatalog/data/surface-inventory.generated.json'; do
    selection="$(printf '%s\n' "${input}" | (cd "${repo_root}/go" && go run ./cmd/ci-gates select --registry "${registry}" --tier pre-pr --paths-from - --explain))"
    printf '%s\n' "${selection}" |
      rg '^SELECTED[[:space:]]+capability-surface-inventory[[:space:]]' >/dev/null ||
      fail "${input} does not select capability-surface-inventory"
  done
}

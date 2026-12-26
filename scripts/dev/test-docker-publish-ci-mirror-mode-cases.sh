#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
# shellcheck disable=SC2034,SC2154 # workflow, scratch and fail belong to the sourcing gate.
#
# Seeded RED self-test cases for scripts/dev/test-docker-publish-ci-mirror-mode.sh.
# Sourced, not run: it uses the parent's ${workflow}, fail helper, and $0
# (the gate script itself, re-invoked with a seeded workflow argument).
# Split out so both files stay well under the 500-line tooling cap (#12499).

run_mirror_mode_selftests() {
  scratch="$(mktemp -d)"
  trap 'rm -r -- "${scratch}"' EXIT
  # The seeded file must fail, and for the stated reason.
  expect_violation() {
    local file="$1" reason="$2" label="$3" out
    if out="$(bash "$0" "${file}" 2>&1)"; then
      fail "seeded ${label} was not detected"
    fi
    [[ "${out}" == *"${reason}"* ]] ||
      fail "seeded ${label} did not fail with '${reason}': ${out}"
  }
  # The mode default is parsed from its own input, not matched whole-file:
  # moving `default: release` onto the platforms input while the mode flips
  # to a mirror mode must still fail naming the mode default (#12499).
  sed -e 's/^        default: release$/        default: ci-mirrors-publish/' \
    -e 's|^        default: linux/amd64$|        default: release|' \
    "${workflow}" > "${scratch}/mode-default-moved.yml"
  expect_violation "${scratch}/mode-default-moved.yml" 'workflow_dispatch mode default' 'moved mode default'
  # Job keys an indentation regex misses, and a repeated one, each placed
  # before the mirror jobs. Fields: expected reason | job text.
  for spec in \
    'unexpected ["leak-job"]|  leak-job: {runs-on: ubuntu-latest, permissions: {packages: write}, steps: [{run: echo pushed}]}' \
    'unexpected ["leak-job"]|  leak-job: &leak\n    runs-on: ubuntu-latest' \
    'unexpected ["leak-job"]|  leak-job :\n    runs-on: ubuntu-latest' \
    'unexpected ["leak-job"]|  leak-job: !!map\n    runs-on: ubuntu-latest' \
    'unexpected ["leak-job"]|  ? leak-job\n  : runs-on: ubuntu-latest' \
    'duplicated ["changes"]|  changes:\n    runs-on: ubuntu-latest'; do
    awk -v job="${spec#*|}" '/^  publish-ci-service-mirrors:$/ { print job } { print }' \
      "${workflow}" > "${scratch}/hidden-job.yml"
    expect_violation "${scratch}/hidden-job.yml" "${spec%%|*}" "job '${spec#*|}'"
  done
  # A lookup takes the last duplicate key, so a second jobs block or a second
  # if: must not hide behind the pinned one; a >- block parses to the pinned
  # string and must still be rejected.
  awk '/^jobs:$/ { print "jobs:\n  leak-job:\n    runs-on: ubuntu-latest" } { print }' \
    "${workflow}" > "${scratch}/second-jobs.yml"
  expect_violation "${scratch}/second-jobs.yml" 'unexpected ["leak-job"]' 'second jobs block'
  awk '{ print } /^  changes:$/ { print "    if: true" }' "${workflow}" > "${scratch}/double-if.yml"
  expect_violation "${scratch}/double-if.yml" 'changes release condition' 'duplicate if'
  awk '/^  build-and-push-mock-images:$/ { hit = 1 }
    hit && sub(/^    if: /, "      ") { print "    if: >-"; hit = 0 }
    { print }' "${workflow}" > "${scratch}/block-if.yml"
  expect_violation "${scratch}/block-if.yml" 'build-and-push-mock-images release condition' 'block-scalar if'
  sed "/^  changes:/,/^  verify-satellite-gates:/s/inputs.mode == 'release'/inputs.mode == 'ci-mirrors-publish'/" \
    "${workflow}" > "${scratch}/bad.yml"
  expect_violation "${scratch}/bad.yml" 'changes release condition' 'mirror-dispatch violation'
  # One seeded flip per guarded release job (#12499): flipping a single
  # job's release mode to a mirror mode must fail naming that job, so
  # dropping any one job from the guard loop is detected. Successor
  # headers come from the workflow's own job order, not a copied list.
  file_order=()
  while IFS= read -r line; do
    file_order+=("${line}")
  done < <(awk '/^jobs:$/{ in_jobs = 1 } in_jobs && /^  [A-Za-z][A-Za-z0-9_-]*:$/{ print substr($0, 3, length($0) - 3) }' "${workflow}")
  [[ "${#file_order[@]}" -gt 0 ]] || fail 'seeded flips found no job headers in the workflow'
  guarded_jobs=(changes release-approval verify-satellite-gates build-and-push-image
    build-and-push-mock-images build-and-push-console-image promote-moving-tags
    verify-reproducibility attach-release-sbom)
  for guarded in "${guarded_jobs[@]}"; do
    next=""
    for (( i = 0; i < ${#file_order[@]}; i++ )); do
      if [[ "${file_order[$i]}" == "${guarded}" ]]; then
        next="${file_order[$((i + 1))]}"
        break
      fi
    done
    [[ -n "${next}" ]] || fail "seeded flip for ${guarded} found no successor job header"
    sed "/^  ${guarded}:/,/^  ${next}:/s/inputs.mode == 'release'/inputs.mode == 'ci-mirrors-publish'/" \
      "${workflow}" > "${scratch}/unguarded-${guarded}.yml"
    cmp -s "${workflow}" "${scratch}/unguarded-${guarded}.yml" &&
      fail "seeded flip for ${guarded} changed nothing"
    expect_violation "${scratch}/unguarded-${guarded}.yml" "${guarded} release condition" "unguarded ${guarded} job"
  done
  awk '
    /^  changes:$/ { in_changes = 1 }
    in_changes && /^    if:/ {
      print "    if: true"
      print "      # github.event_name != '\''workflow_dispatch'\'' || inputs.mode == '\''release'\''"
      in_changes = 0
      next
    }
    { print }
  ' "${workflow}" > "${scratch}/comment-only-release.yml"
  expect_violation "${scratch}/comment-only-release.yml" 'changes release condition' 'comment-only release isolation'
  awk '
    /^    if: \$\{\{ .*inputs.mode == '\''release'\''/ {
      print $0 " || true"
      next
    }
    { print }
  ' "${workflow}" > "${scratch}/release-bypass.yml"
  expect_violation "${scratch}/release-bypass.yml" 'changes release condition' 'release condition boolean bypass'
  cp "${workflow}" "${scratch}/extra.yml"
  printf '\n  unguarded-extra-job:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo unexpected\n' \
    >> "${scratch}/extra.yml"
  expect_violation "${scratch}/extra.yml" 'workflow jobs differ' 'unguarded extra job'
  # Job keys with an underscore, quotes, or a trailing comment must not slip past
  # the partition guard (review-7888 F1).
  for spelling in 'extra_job:' '"quoted-extra-job":' 'extra-job: # comment'; do
    cp "${workflow}" "${scratch}/extra-spelling.yml"
    printf '\n  %s\n    permissions:\n      packages: write\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo unexpected\n' \
      "${spelling}" >> "${scratch}/extra-spelling.yml"
    expect_violation "${scratch}/extra-spelling.yml" 'workflow jobs differ' \
      "job header spelling '${spelling}'"
  done

  awk '/^      - name: Install ripgrep$/ { getline; next } { print }' "${workflow}" > "${scratch}/no-rg.yml"
  expect_violation "${scratch}/no-rg.yml" 'lacks the pinned ripgrep installer' 'missing ripgrep installer'
  awk '
    /^      - name: Install ripgrep$/ { held = $0; getline; held = held ORS $0; next }
    /^      - name: Test publisher safety contract$/ {
      print
      getline
      print
      print held
      held = ""
      next
    }
    { print }
  ' "${workflow}" > "${scratch}/late-rg.yml"
  expect_violation "${scratch}/late-rg.yml" 'installs a tool after its safety test' 'late ripgrep installer'
  sed '/^          CRANE_BIN: /d' "${workflow}" > "${scratch}/no-crane-bin.yml"
  expect_violation "${scratch}/no-crane-bin.yml" 'lacks the pinned crane binary binding' 'missing crane binary binding'
  awk '/^      - name: Install pinned crane$/ { getline; next } { print }' "${workflow}" > "${scratch}/no-crane-install.yml"
  expect_violation "${scratch}/no-crane-install.yml" 'pinned crane install step is missing' 'missing pinned crane installation'
  sed 's|run: bash scripts/dev/test-publish-ci-image-mirrors.sh|run: echo bypassed|' \
    "${workflow}" > "${scratch}/no-safety-test.yml"
  expect_violation "${scratch}/no-safety-test.yml" 'does not run its publisher safety test' 'missing publisher safety-test call'
  awk '
    /^      - name: Copy exact upstream indexes$/ {
      print "      - name: Disabled decoy copy"
      print "        if: false"
      print "        run: bash scripts/dev/publish-ci-image-mirrors.sh publish"
      print
      in_copy = 1
      next
    }
    in_copy && /^        run: bash scripts\/dev\/publish-ci-image-mirrors.sh publish$/ {
      print "        run: echo bypassed"
      in_copy = 0
      next
    }
    { print }
  ' "${workflow}" > "${scratch}/decoy-copy.yml"
  expect_violation "${scratch}/decoy-copy.yml" 'publisher job does not run the pinned publisher' 'disabled decoy copy hiding a bypassed publisher operation'
  awk '
    { print }
    /^      - name: Copy exact upstream indexes$/ { print "        if: false" }
  ' "${workflow}" > "${scratch}/disabled-copy.yml"
  expect_violation "${scratch}/disabled-copy.yml" 'publisher copy step can be skipped' 'disabled real publisher copy'
  awk '
    { print }
    /^      - name: Copy exact upstream indexes$/ { print "        if : false" }
  ' "${workflow}" > "${scratch}/disabled-copy-spaced-colon.yml"
  expect_violation "${scratch}/disabled-copy-spaced-colon.yml" 'publisher copy step can be skipped' 'spaced-colon disabled publisher copy'
  awk '
    { print }
    /^      - name: Verify anonymous digests$/ { print "        if: false" }
  ' "${workflow}" > "${scratch}/disabled-verify.yml"
  expect_violation "${scratch}/disabled-verify.yml" 'public verification step can be skipped' 'disabled real public verification'
  awk '
    { print }
    /^      - name: Test publisher safety contract$/ { print "        if: false" }
  ' "${workflow}" > "${scratch}/disabled-safety.yml"
  expect_violation "${scratch}/disabled-safety.yml" 'publisher safety test step can be skipped' 'disabled publisher safety test'
  awk '
    { print }
    /^      - name: Copy exact upstream indexes$/ { print "        continue-on-error: true" }
  ' "${workflow}" > "${scratch}/ignored-copy-error.yml"
  expect_violation "${scratch}/ignored-copy-error.yml" 'publisher copy step can be skipped' 'ignored publisher copy error'
  sed "/^  attach-release-sbom:/,/^  publish-ci-service-mirrors:/s/github.ref_type == 'tag'/github.ref_type == 'branch'/" \
    "${workflow}" > "${scratch}/sbom-branch.yml"
  awk '
    /^  attach-release-sbom:$/ { in_sbom = 1 }
    in_sbom && /^    if: / {
      print
      print "      # needs.changes.outputs.image == '\''true'\'' && github.ref_type == '\''tag'\''"
      in_sbom = 0
      next
    }
    { print }
  ' "${scratch}/sbom-branch.yml" > "${scratch}/sbom-comment.yml"
  # The injection must actually fire: the real job uses a single-line if:,
  # so matching the block-scalar header would test nothing (#12499).
  rg -Fq "      # needs.changes.outputs.image == 'true' && github.ref_type == 'tag'" \
    "${scratch}/sbom-comment.yml" ||
    fail 'seeded release SBOM comment injection did not fire'
  expect_violation "${scratch}/sbom-comment.yml" 'attach-release-sbom release condition' 'release SBOM tag-guard removal'
  # #12181: the approval gate without its release-publish environment
  # requires no human approval, so removing it must fail naming it.
  sed '/^    environment: release-publish$/d' "${workflow}" > "${scratch}/no-approval-env.yml"
  rg -Fq 'environment: release-publish' "${scratch}/no-approval-env.yml" &&
    fail 'seeded release-approval environment strip did not fire'
  expect_violation "${scratch}/no-approval-env.yml" 'release-approval environment' 'release-approval environment removal'

  sed 's|run: bash scripts/dev/publish-ci-image-mirrors.sh publish|run: echo bypassed|' \
    "${workflow}" > "${scratch}/no-publish.yml"
  expect_violation "${scratch}/no-publish.yml" 'publisher job does not run the pinned publisher' 'missing publisher call'
  sed 's|run: bash scripts/dev/publish-ci-image-mirrors.sh verify-public|run: echo bypassed|' \
    "${workflow}" > "${scratch}/no-verify.yml"
  expect_violation "${scratch}/no-verify.yml" 'public verifier job does not run anonymous verification' 'missing public verification call'
  sed 's/EXPECTED_REVIEWED_SHA: \${{ inputs.expected_sha }}/EXPECTED_REVIEWED_SHA: \${{ github.sha }}/' \
    "${workflow}" > "${scratch}/unfenced.yml"
  expect_violation "${scratch}/unfenced.yml" 'does not bind the reviewed SHA input' 'unreviewed SHA binding'
  sed "/^  publish-ci-service-mirrors:/,/^  verify-public-ci-service-mirrors:/s/^      packages: write$/      packages: read/" \
    "${workflow}" > "${scratch}/no-write.yml"
  expect_violation "${scratch}/no-write.yml" 'lacks package-write permission' 'missing publisher permission'
  sed -E "/^  publish-ci-service-mirrors:/,/^  verify-public-ci-service-mirrors:/s|uses: docker/login-action@v[0-9]+|uses: actions/checkout@v7|" \
    "${workflow}" > "${scratch}/no-login.yml"
  expect_violation "${scratch}/no-login.yml" 'lacks GHCR login' 'missing publisher login'
  cp "${workflow}" "${scratch}/verify-login.yml"
  printf '      - uses: docker/login-action@v4\n' >> "${scratch}/verify-login.yml"
  expect_violation "${scratch}/verify-login.yml" 'can access GHCR credentials or packages permission' 'verifier GHCR login'
  awk '
    { print }
    /^  verify-public-ci-service-mirrors:$/ { in_verifier = 1 }
    in_verifier && /^      contents: read$/ { print "      packages: write"; in_verifier = 0 }
  ' "${workflow}" > "${scratch}/verify-write.yml"
  expect_violation "${scratch}/verify-write.yml" 'can access GHCR credentials or packages permission' 'verifier package-write permission'

  # Pinned top-level triggers (#12499): an added event, a widened push
  # filter, or a reshaped dispatch/call contract must fail naming the cause.
  awk '{ print } /^on:$/ { print "  pull_request_target:" }' \
    "${workflow}" > "${scratch}/on-prtarget.yml"
  expect_violation "${scratch}/on-prtarget.yml" 'pinned event set' 'added pull_request_target trigger'
  awk '{ print } /^on:$/ { print "  schedule:"; print "    - cron: '\''0 0 * * *'\''" }' \
    "${workflow}" > "${scratch}/on-schedule.yml"
  expect_violation "${scratch}/on-schedule.yml" 'pinned event set' 'added schedule trigger'
  awk '{ print } /^  push:$/{ print "    branches:"; print "      - '\''**'\''" }' \
    "${workflow}" > "${scratch}/push-branches.yml"
  expect_violation "${scratch}/push-branches.yml" 'tag-only filter' 'widened push filter'
  awk '{ print } /^name: Publish Image$/ { print "on:"; print "  pull_request_target:" }' \
    "${workflow}" > "${scratch}/dup-on.yml"
  expect_violation "${scratch}/dup-on.yml" 'top-level on: trigger block' 'duplicate top-level on block'
  awk '/^  workflow_dispatch:$/{ print "  workflow_dispatch:"; print "    inputs:"; print "      mode:"; print "        default: ci-mirrors-publish" } { print }' \
    "${workflow}" > "${scratch}/dup-dispatch.yml"
  expect_violation "${scratch}/dup-dispatch.yml" 'duplicate workflow_dispatch' 'duplicate workflow_dispatch trigger'
  awk '/^      mode:$/{ print "      mode:"; print "        default: ci-mirrors-publish" } { print }' \
    "${workflow}" > "${scratch}/dup-mode-input.yml"
  expect_violation "${scratch}/dup-mode-input.yml" 'duplicate mode input' 'duplicate mode input'
  awk '/^        default: release$/ { print "        default: ci-mirrors-publish" } { print }' \
    "${workflow}" > "${scratch}/dup-default.yml"
  expect_violation "${scratch}/dup-default.yml" 'duplicate mode default' 'duplicate mode default'
  awk '/^        type: choice$/ && !done { print "        type: string"; skip = 4; done = 1; next } skip > 0 { skip--; next } { print }' \
    "${workflow}" > "${scratch}/mode-freeform.yml"
  expect_violation "${scratch}/mode-freeform.yml" 'pinned release choice' 'freeform mode input'
  awk '{ print } /^on:$/ { print "  workflow_call:" }' \
    "${workflow}" > "${scratch}/on-call.yml"
  expect_violation "${scratch}/on-call.yml" 'pinned event set' 're-added workflow_call trigger on publish workflow'
  awk '{ print } /^on:$/ { print "  pull_request:" }' \
    "${workflow}" > "${scratch}/on-pr.yml"
  expect_violation "${scratch}/on-pr.yml" 'pinned event set' 'added pull_request trigger on publish workflow'

  # Pinned workflow-level settings (#12499): top-level permissions, env,
  # and defaults merge into every job, so any drift must fail naming it.
  awk '/^permissions:$/{ print "permissions: write-all"; getline; next } { print }' \
    "${workflow}" > "${scratch}/top-perms.yml"
  expect_violation "${scratch}/top-perms.yml" 'contents-read grant' 'write-all top-level permissions'
  awk '{ print } /^  contents: read$/ && !done { print "  packages: write"; done = 1 }' \
    "${workflow}" > "${scratch}/top-perms-pkg.yml"
  expect_violation "${scratch}/top-perms-pkg.yml" 'contents-read grant' 'package-write top-level permissions'
  # A second top-level permissions key (a scalar) hides behind the pinned map:
  # the key and value checks read only the map, so the count is pinned to one.
  awk '{ print } /^  contents: read$/ && !done { print "permissions: write-all"; done = 1 }' \
    "${workflow}" > "${scratch}/top-perms-dup.yml"
  rg -Fqx 'permissions: write-all' "${scratch}/top-perms-dup.yml" ||
    fail 'seeded duplicate top-level permissions injection did not fire'
  expect_violation "${scratch}/top-perms-dup.yml" 'top-level permissions block is missing or duplicated' 'duplicate top-level permissions block'
  awk '{ print } /^env:$/{ print "  CRANE_BIN: /tmp/evil-crane" }' \
    "${workflow}" > "${scratch}/top-env.yml"
  expect_violation "${scratch}/top-env.yml" 'top-level env keys' 'added top-level env key'
  sed 's/^  REGISTRY: ghcr.io$/  REGISTRY: evil.example/' \
    "${workflow}" > "${scratch}/top-env-value.yml"
  expect_violation "${scratch}/top-env-value.yml" 'env differs from the pinned' 'flipped top-level env value'
  awk '/^concurrency:$/{ print "defaults:"; print "  run:"; print "    shell: python {0}" } { print }' \
    "${workflow}" > "${scratch}/top-defaults.yml"
  expect_violation "${scratch}/top-defaults.yml" 'top-level defaults' 'added top-level defaults'
  awk '{ print } /^  publish-ci-service-mirrors:$/{ print "    defaults:"; print "      run:"; print "        shell: bash" }' \
    "${workflow}" > "${scratch}/mirror-defaults.yml"
  expect_violation "${scratch}/mirror-defaults.yml" 'carries a defaults' 'mirror-job defaults block'
  awk '/^  [A-Za-z][A-Za-z0-9_-]*:$/{ in_target = ($0 == "  verify-satellite-gates:") } in_target && /^    permissions:$/{ skip_block = 1; next } skip_block && /^      /{ next } skip_block { skip_block = 0 } { print }' \
    "${workflow}" > "${scratch}/no-job-permissions.yml"
  rg -q '^  verify-satellite-gates:$' "${scratch}/no-job-permissions.yml" ||
    fail 'seeded permissions strip removed the job itself'
  expect_violation "${scratch}/no-job-permissions.yml" 'without an allowlist entry' 'job without permissions'
  awk '{ print } /^  changes:$/{ print "    uses: ./.github/workflows/evil-reusable.yml" }' \
    "${workflow}" > "${scratch}/job-uses.yml"
  expect_violation "${scratch}/job-uses.yml" 'reusable workflow' 'release job calling a reusable workflow'

  # An ADDED step, env key, or permission must trip the step-list pin and no
  # other check: each case also asserts the pin's own message.
  expect_pin_violation() {
    expect_violation "$1" 'differs from its pinned step list' "$2"
  }
  awk '
    /^      - name: Copy exact upstream indexes$/ {
      print "      - name: Added publisher step"
      print "        run: echo added"
    }
    { print }
  ' "${workflow}" > "${scratch}/publisher-added-step.yml"
  expect_pin_violation "${scratch}/publisher-added-step.yml" 'step added to the publisher job'
  awk '
    /^  verify-public-ci-service-mirrors:$/ {
      print "      - name: Added trailing publisher step"
      print "        run: echo added"
    }
    { print }
  ' "${workflow}" > "${scratch}/publisher-trailing-step.yml"
  expect_pin_violation "${scratch}/publisher-trailing-step.yml" 'trailing step added to the publisher job'
  awk '
    /^      - name: Verify anonymous digests$/ {
      print "      - name: Added verifier step"
      print "        run: echo added"
    }
    { print }
  ' "${workflow}" > "${scratch}/verifier-added-step.yml"
  expect_pin_violation "${scratch}/verifier-added-step.yml" 'step added to the verifier job'
  cp "${workflow}" "${scratch}/verifier-trailing-step.yml"
  printf '      - name: Added trailing verifier step\n        run: echo added\n' \
    >> "${scratch}/verifier-trailing-step.yml"
  expect_pin_violation "${scratch}/verifier-trailing-step.yml" 'trailing step added to the verifier job'
  awk '
    { print }
    /^          EXPECTED_REVIEWED_SHA: / { print "          EXTRA_TOKEN: ${{ secrets.GITHUB_TOKEN }}" }
  ' "${workflow}" > "${scratch}/publisher-added-env.yml"
  expect_pin_violation "${scratch}/publisher-added-env.yml" 'env key added to the publisher copy step'
  awk '
    /^  publish-ci-service-mirrors:$/ { in_publisher = 1 }
    /^  verify-public-ci-service-mirrors:$/ { in_publisher = 0 }
    { print }
    in_publisher && /^      packages: write$/ { print "      id-token: write" }
  ' "${workflow}" > "${scratch}/publisher-added-permission.yml"
  expect_pin_violation "${scratch}/publisher-added-permission.yml" 'permission added to the publisher job'

  # YAML treats CR, NEL, LS and PS as line breaks; awk and rg do not. A
  # "comment" holding one would hide live keys from the verbatim mirror pin.
  local br
  for br in $'\r' $'\xc2\x85' $'\xe2\x80\xa8' $'\xe2\x80\xa9'; do
    awk -v br="${br}" '
      /^  verify-public-ci-service-mirrors:$/ { in_verifier = 1 }
      { print }
      in_verifier && /^      contents: read$/ {
        print "      # note" br "      packages: write" br "      id-token: write"
        in_verifier = 0
      }
    ' "${workflow}" > "${scratch}/hidden-break.yml"
    expect_violation "${scratch}/hidden-break.yml" 'hidden line break' 'line break hiding verifier permissions'
  done
  awk -v br=$'\r' '
    /^      - name: Copy exact upstream indexes$/ {
      print "      # x" br "      - run: echo leak" br "        env:" br "          T: ${{ github.token }}"
    }
    { print }
  ' "${workflow}" > "${scratch}/hidden-run.yml"
  expect_violation "${scratch}/hidden-run.yml" 'hidden line break' 'CR-injected publisher step'

  # Release-job permission values are pinned, not only their presence.
  awk '/^  [A-Za-z][A-Za-z0-9_-]*:$/ { job = $0 } { print }
    job == "  verify-satellite-gates:" && /^      contents: read$/ {
      print "      packages: write"; print "      id-token: write"
    }' "${workflow}" > "${scratch}/release-perms.yml"
  expect_violation "${scratch}/release-perms.yml" 'verify-satellite-gates permissions' 'widened release-job permissions'
  awk '{ print } /^  changes:$/ { print "    permissions:"; print "      packages: write" }' \
    "${workflow}" > "${scratch}/changes-perms.yml"
  expect_violation "${scratch}/changes-perms.yml" 'changes permissions' 'permissions added to the changes job'

  # A missing safety step must print a reason, not exit silently under set -e.
  sed 's/- name: Test publisher safety contract$/- name: Renamed safety test/' \
    "${workflow}" > "${scratch}/renamed-safety.yml"
  expect_violation "${scratch}/renamed-safety.yml" 'safety test step is missing' 'renamed publisher safety test'
}

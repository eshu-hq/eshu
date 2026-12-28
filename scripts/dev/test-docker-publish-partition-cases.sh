#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
# shellcheck disable=SC2034,SC2154 # workflow, pr_workflow, caller_workflow, fail belong to the sourcing gate.
#
# Seeded RED self-test cases for the #12576 permission partition, parsed
# mirror-job pin (decoy block-scalar immunity), and checkout persist-credentials
# enforcement. Sourced by scripts/dev/test-docker-publish-ci-mirror-mode.sh so
# every script stays well under the 500-line tooling cap.

run_partition_selftests() {
  local pscratch
  pscratch="$(mktemp -d)"
  trap 'rm -r -- "${pscratch}"' RETURN

  expect_case_violation() {
    local wf="$1" pr="$2" caller="$3" reason="$4" label="$5" out
    if out="$(bash "$0" "${wf}" "${pr}" "${caller}" 2>&1)"; then
      fail "seeded ${label} was not detected"
    fi
    [[ "${out}" == *"${reason}"* ]] ||
      fail "seeded ${label} did not fail with '${reason}': ${out}"
  }

  # 1. Decoy `name: |` block scalar holding a verbatim mirror job header and
  #    body while the real mirror job carries an extra malicious step (#12576).
  #    A text-slice job_body() reads the decoy and passes; parsed YAML binding
  #    must read the real job and fail.
  {
    printf 'name: |\n  Publish Image\n'
    sed 's/^/  /' "${repo_root}/scripts/dev/fixtures/ci-image-mirror-publish-job.txt"
    printf '  verify-public-ci-service-mirrors:\n    runs-on: ubuntu-24.04\n'
    tail -n +2 "${workflow}" | awk '
      /^  verify-public-ci-service-mirrors:$/ {
        print "      - name: Smuggled step behind name block decoy"
        print "        run: echo smuggled"
      }
      { print }
    '
  } > "${pscratch}/decoy-top-name.yml"
  expect_case_violation "${pscratch}/decoy-top-name.yml" "${pr_workflow}" "${caller_workflow}" \
    'differs from its pinned step list' 'top-level name: | block scalar decoy hiding real mirror mutation'

  # Same decoy attack planted inside an earlier job's `name: |` block scalar.
  {
    awk -v fixture="${repo_root}/scripts/dev/fixtures/ci-image-mirror-publish-job.txt" '
      /^  changes:$/ {
        print
        print "    name: |"
        print "      Detect changes"
        while ((getline line < fixture) > 0) print "    " line
        close(fixture)
        print "      verify-public-ci-service-mirrors:"
        next
      }
      /^  verify-public-ci-service-mirrors:$/ {
        print "      - name: Smuggled step behind job name decoy"
        print "        run: echo smuggled"
      }
      { print }
    ' "${workflow}"
  } > "${pscratch}/decoy-job-name.yml"
  expect_case_violation "${pscratch}/decoy-job-name.yml" "${pr_workflow}" "${caller_workflow}" \
    'differs from its pinned step list' 'job-level name: | block scalar decoy hiding real mirror mutation'

  # 2. Duplicate key inside a mirror job and multi-document YAML must fail.
  awk '
    /^  publish-ci-service-mirrors:$/ { in_pub = 1 }
    in_pub && /^      packages: write$/ { print; print "      packages: write"; in_pub = 0; next }
    { print }
  ' "${workflow}" > "${pscratch}/mirror-dup-key.yml"
  expect_case_violation "${pscratch}/mirror-dup-key.yml" "${pr_workflow}" "${caller_workflow}" \
    'duplicate YAML keys' 'duplicate key inside mirror job'

  { cat "${workflow}"; printf '\n---\nname: Extra\n'; } > "${pscratch}/multi-doc.yml"
  expect_case_violation "${pscratch}/multi-doc.yml" "${pr_workflow}" "${caller_workflow}" \
    'single YAML document' 'multi-document publish workflow'

  # 3. Missing or true persist-credentials on actions/checkout in write-scoped jobs.
  local wjob
  for wjob in build-and-push-image build-and-push-mock-images promote-moving-tags; do
    awk -v target="  ${wjob}:" '
      /^  [A-Za-z][A-Za-z0-9_-]*:$/ { in_target = ($0 == target) }
      in_target && /^          persist-credentials: false$/ { print "          persist-credentials: true"; next }
      { print }
    ' "${workflow}" > "${pscratch}/persist-${wjob}.yml"
    cmp -s "${workflow}" "${pscratch}/persist-${wjob}.yml" &&
      fail "seeded persist-credentials mutation for ${wjob} changed nothing"
    expect_case_violation "${pscratch}/persist-${wjob}.yml" "${pr_workflow}" "${caller_workflow}" \
      'without persist-credentials: false' "persist-credentials: true in ${wjob}"
  done

  # Un-pinned (omitted) persist-credentials on promote-moving-tags must fail too.
  awk '
    /^  [A-Za-z][A-Za-z0-9_-]*:$/ { in_target = ($0 == "  promote-moving-tags:") }
    in_target && /^          persist-credentials: false$/ { next }
    { print }
  ' "${workflow}" > "${pscratch}/unpinned-promote.yml"
  cmp -s "${workflow}" "${pscratch}/unpinned-promote.yml" &&
    fail 'seeded un-pinned checkout mutation for promote-moving-tags changed nothing'
  expect_case_violation "${pscratch}/unpinned-promote.yml" "${pr_workflow}" "${caller_workflow}" \
    'without persist-credentials: false' 'un-pinned checkout in promote-moving-tags'

  awk '
    /^  publish-ci-service-mirrors:$/ { in_pub = 1 }
    /^  verify-public-ci-service-mirrors:$/ { in_pub = 0 }
    in_pub && /^          persist-credentials: false$/ { print "          persist-credentials: true"; next }
    { print }
  ' "${workflow}" > "${pscratch}/persist-mirror.yml"
  expect_case_violation "${pscratch}/persist-mirror.yml" "${pr_workflow}" "${caller_workflow}" \
    'differs from its pinned step list' 'persist-credentials: true in publish-ci-service-mirrors'

  # 4. Write-scoped job whose if: drops the pull_request exclusion must fail.
  awk '
    /^  build-and-push-image:$/ { in_b = 1 }
    in_b && /^    if: / { sub(/github\.event_name != '\''pull_request'\'' && /, ""); in_b = 0 }
    { print }
  ' "${workflow}" > "${pscratch}/pr-reachable-write.yml"
  expect_case_violation "${pscratch}/pr-reachable-write.yml" "${pr_workflow}" "${caller_workflow}" \
    'build-and-push-image release condition' 'write job admitting pull_request'

  # 5. PR workflow (docker-publish-pr.yml) write-scope, trigger, and checkout mutations.
  awk '/^  contents: read$/ && !done { print; print "  packages: write"; done = 1; next } { print }' \
    "${pr_workflow}" > "${pscratch}/pr-top-write.yml"
  expect_case_violation "${workflow}" "${pscratch}/pr-top-write.yml" "${caller_workflow}" \
    'PR workflow top-level permissions must stay read-only' 'PR workflow top-level packages: write'

  local scope
  for scope in 'packages: write' 'id-token: write' 'attestations: write' 'contents: write'; do
    awk -v sc="${scope}" '
      /^  build-image:$/ { in_b = 1 }
      in_b && /^      contents: read$/ { print; print "      " sc; in_b = 0; next }
      { print }
    ' "${pr_workflow}" > "${pscratch}/pr-job-write.yml"
    expect_case_violation "${workflow}" "${pscratch}/pr-job-write.yml" "${caller_workflow}" \
      'PR build-image permissions must stay read-only' "PR build-image with ${scope}"
  done

  awk '{ print } /^on:$/ { print "  push:" }' "${pr_workflow}" > "${pscratch}/pr-extra-on.yml"
  expect_case_violation "${workflow}" "${pscratch}/pr-extra-on.yml" "${caller_workflow}" \
    'PR workflow triggers must be workflow_call only' 'PR workflow push trigger'

  awk '
    /^  build-image:$/ { in_c = 1 }
    in_c && /^          persist-credentials: false$/ { print "          persist-credentials: true"; in_c = 0; next }
    { print }
  ' "${pr_workflow}" > "${pscratch}/pr-persist.yml"
  expect_case_violation "${workflow}" "${pscratch}/pr-persist.yml" "${caller_workflow}" \
    'PR build-image has an actions/checkout step without persist-credentials: false' \
    'PR build-image persist-credentials: true'

  # PR workflow mirror/builder env digest drift must fail.
  sed 's|^  CI_BUILDKIT_IMAGE: .*$|  CI_BUILDKIT_IMAGE: moby/buildkit:latest|' \
    "${pr_workflow}" > "${pscratch}/pr-env-drift.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-env-drift.yml" &&
    fail 'seeded PR CI_BUILDKIT_IMAGE mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-env-drift.yml" "${caller_workflow}" \
    'PR workflow top-level env mirror/image digests or values differ from docker-publish.yml' \
    'PR workflow CI_BUILDKIT_IMAGE mutated to moby/buildkit:latest'

  # 6. Central caller (test.yml) partition, permissions, and secrets mutations (C1-C5).
  sed 's|uses: \./\.github/workflows/docker-publish-pr\.yml|uses: ./.github/workflows/docker-publish.yml|' \
    "${caller_workflow}" > "${pscratch}/caller-publish.yml"
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-publish.yml" \
    'must not call write-scoped docker-publish.yml' 'test.yml calling docker-publish.yml'

  for scope in 'packages: write' 'id-token: write' 'attestations: write' 'contents: write'; do
    sed "/^  call-docker-publish-pr:/s|permissions: {attestations: read, contents: read}|permissions: {attestations: read, contents: read, ${scope}}|" \
      "${caller_workflow}" > "${pscratch}/caller-write.yml"
    cmp -s "${caller_workflow}" "${pscratch}/caller-write.yml" &&
      fail "seeded caller mutation (${scope}) changed nothing"
    expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-write.yml" \
      'must grant no write scope' "test.yml call-docker-publish-pr with ${scope}"
  done

  # C1: second docker-publish-pr.yml caller with write-all must fail.
  cp "${caller_workflow}" "${pscratch}/caller-c1.yml"
  printf '\n  call-docker-publish-pr-copy: {needs: [pr-plan], uses: ./.github/workflows/docker-publish-pr.yml, permissions: write-all}\n' \
    >> "${pscratch}/caller-c1.yml"
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-c1.yml" \
    'must have exactly one docker-publish* caller' 'C1 second docker-publish-pr.yml caller with write-all'

  # C2: new steps job in test.yml with write-all must fail.
  cp "${caller_workflow}" "${pscratch}/caller-c2.yml"
  printf '\n  extra-write-job:\n    runs-on: ubuntu-24.04\n    permissions: write-all\n    steps:\n      - run: echo oops\n' \
    >> "${pscratch}/caller-c2.yml"
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-c2.yml" \
    'non-map permissions "write-all" is forbidden' 'C2 new steps job with write-all'

  # C3: top-level permissions: write-all (and omitted permissions) in test.yml must fail.
  awk '/^permissions:$/ { print "permissions: write-all"; getline; next } { print }' \
    "${caller_workflow}" > "${pscratch}/caller-c3.yml"
  cmp -s "${caller_workflow}" "${pscratch}/caller-c3.yml" &&
    fail 'seeded C3 top-level write-all mutation changed nothing'
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-c3.yml" \
    'caller workflow top-level permissions must stay read-only' 'C3 top-level permissions: write-all'

  awk '/^permissions:$/ { getline; next } { print }' \
    "${caller_workflow}" > "${pscratch}/caller-c3-omit.yml"
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-c3-omit.yml" \
    'caller workflow top-level permissions block is missing or duplicated' 'C3 omitted top-level permissions'

  # C4: secrets: inherit (or any secrets key) on call-docker-publish-pr, and
  # secrets: inherit on an un-allowlisted job, must fail.
  sed '/^  call-docker-publish-pr:/s|}$|, secrets: inherit}|' \
    "${caller_workflow}" > "${pscratch}/caller-c4.yml"
  cmp -s "${caller_workflow}" "${pscratch}/caller-c4.yml" &&
    fail 'seeded C4 secrets: inherit mutation changed nothing'
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-c4.yml" \
    'call-docker-publish-pr must not declare secrets' 'C4 secrets: inherit on call-docker-publish-pr'

  sed '/^  call-build:/s|}$|, secrets: inherit}|' \
    "${caller_workflow}" > "${pscratch}/caller-c4-unallow.yml"
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-c4-unallow.yml" \
    'un-allowlisted secrets: inherit' 'C4 un-allowlisted secrets: inherit on call-build'

  # C5: call-build widened with packages: write / id-token: write must fail.
  for scope in 'packages: write' 'id-token: write'; do
    sed "/^  call-build:/s|permissions: {contents: write}|permissions: {contents: write, ${scope}}|" \
      "${caller_workflow}" > "${pscratch}/caller-c5.yml"
    cmp -s "${caller_workflow}" "${pscratch}/caller-c5.yml" &&
      fail "seeded C5 call-build mutation (${scope}) changed nothing"
    expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-c5.yml" \
      'un-allowlisted write scopes' "C5 call-build widened with ${scope}"
  done

  # 7. PR workflow BuildKit driver-opts and build-args pin mutations (#12576 r2).
  awk '/^          driver-opts: image=\$\{\{ env\.CI_BUILDKIT_IMAGE \}\}$/ && !done {
      print "          driver-opts: image=moby/buildkit:latest"; done = 1; next
    } { print }' "${pr_workflow}" > "${pscratch}/pr-buildkit-literal.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-buildkit-literal.yml" &&
    fail 'seeded PR buildx literal driver-opts mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-buildkit-literal.yml" "${caller_workflow}" \
    'PR buildx driver-opts must pin image=${{ env.CI_BUILDKIT_IMAGE }}' \
    'PR setup-buildx-action driver-opts mutated to image=moby/buildkit:latest'

  awk '/^            ESHU_GO_IMAGE=\$\{\{ env\.ESHU_GO_IMAGE \}\}$/ && !done {
      print "            ESHU_GO_IMAGE=golang:latest"; done = 1; next
    } { print }' "${pr_workflow}" > "${pscratch}/pr-buildargs-literal.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-buildargs-literal.yml" &&
    fail 'seeded PR build-args ESHU_GO_IMAGE mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-buildargs-literal.yml" "${caller_workflow}" \
    'PR build-args ESHU_GO_IMAGE must reference ${{ env.ESHU_GO_IMAGE }}' \
    'PR build-push-action build-args ESHU_GO_IMAGE mutated to golang:latest'

  awk '/^            ESHU_GO_IMAGE=\$\{\{ env\.ESHU_GO_IMAGE \}\}$/ && !done {
      print; print "            GO_IMAGE=golang:latest"; done = 1; next
    } { print }' "${pr_workflow}" > "${pscratch}/pr-buildargs-go-literal.yml"
  expect_case_violation "${workflow}" "${pscratch}/pr-buildargs-go-literal.yml" "${caller_workflow}" \
    'PR build-args GO_IMAGE must reference ${{ env.GO_IMAGE }}' \
    'PR build-push-action build-args GO_IMAGE literal override'

  # 8. PR workflow job/step env & GITHUB_ENV override mutations (#12576 r2).
  awk '
    /^  build-image:$/ { in_b = 1 }
    in_b && /^      LANE_APPLIES: / { print; print "      IMAGE_PLATFORMS: linux/amd64,linux/arm64"; in_b = 0; next }
    { print }
  ' "${pr_workflow}" > "${pscratch}/pr-job-env-platforms.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-job-env-platforms.yml" &&
    fail 'seeded PR job-level IMAGE_PLATFORMS mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-job-env-platforms.yml" "${caller_workflow}" \
    'job-level env must not override IMAGE_PLATFORMS' \
    'PR build-image job-level IMAGE_PLATFORMS override'

  awk '
    /^  build-image:$/ { in_b = 1 }
    in_b && /^      LANE_APPLIES: / { print; print "      CI_BUILDKIT_IMAGE: moby/buildkit:latest"; in_b = 0; next }
    { print }
  ' "${pr_workflow}" > "${pscratch}/pr-job-env-buildkit.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-job-env-buildkit.yml" &&
    fail 'seeded PR job-level CI_BUILDKIT_IMAGE mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-job-env-buildkit.yml" "${caller_workflow}" \
    'job-level env must not override CI_BUILDKIT_IMAGE' \
    'PR build-image job-level CI_BUILDKIT_IMAGE override'

  awk '
    /^      - name: Compute source date epoch$/ && !done {
      print; print "        env:\n          ESHU_GO_IMAGE: golang:latest"; done = 1; next
    } { print }
  ' "${pr_workflow}" > "${pscratch}/pr-step-env-go.yml"
  expect_case_violation "${workflow}" "${pscratch}/pr-step-env-go.yml" "${caller_workflow}" \
    'step-level env must not override ESHU_GO_IMAGE' \
    'PR step-level ESHU_GO_IMAGE override'

  awk '
    /^        run: echo "epoch=\$\(git log -1 --format=%ct\)" >> "\$GITHUB_OUTPUT"$/ && !done {
      print "        run: |"
      print "          echo \"epoch=$(git log -1 --format=%ct)\" >> \"$GITHUB_OUTPUT\""
      print "          echo \"IMAGE_PLATFORMS=linux/amd64,linux/arm64\" >> \"$GITHUB_ENV\""
      done = 1; next
    } { print }
  ' "${pr_workflow}" > "${pscratch}/pr-github-env-platforms.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-github-env-platforms.yml" &&
    fail 'seeded PR GITHUB_ENV IMAGE_PLATFORMS mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-github-env-platforms.yml" "${caller_workflow}" \
    'run step must not write pinned env vars to GITHUB_ENV' \
    'PR run step writing IMAGE_PLATFORMS to GITHUB_ENV'

  # 9. Part 3 callee uses pins and explicit secrets map rejection (#12576 r2).
  sed '/^  call-build:/s|uses: \./\.github/workflows/build\.yml|uses: ./.github/workflows/frontend.yml|' \
    "${caller_workflow}" > "${pscratch}/caller-retarget-build.yml"
  cmp -s "${caller_workflow}" "${pscratch}/caller-retarget-build.yml" &&
    fail 'seeded call-build uses retarget mutation changed nothing'
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-retarget-build.yml" \
    'call-build: allowlisted callee uses must be "./.github/workflows/build.yml"' \
    'test.yml retargeted call-build uses'

  sed '/^  call-security-scan:/s|uses: \./\.github/workflows/security-scan\.yml|uses: ./.github/workflows/frontend.yml|' \
    "${caller_workflow}" > "${pscratch}/caller-retarget-sec.yml"
  cmp -s "${caller_workflow}" "${pscratch}/caller-retarget-sec.yml" &&
    fail 'seeded call-security-scan uses retarget mutation changed nothing'
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-retarget-sec.yml" \
    'call-security-scan: allowlisted callee uses must be "./.github/workflows/security-scan.yml"' \
    'test.yml retargeted call-security-scan uses'

  sed '/^  call-static-contract-gates:/s|uses: \./\.github/workflows/static-contract-gates\.yml|uses: ./.github/workflows/frontend.yml|' \
    "${caller_workflow}" > "${pscratch}/caller-retarget-scg.yml"
  cmp -s "${caller_workflow}" "${pscratch}/caller-retarget-scg.yml" &&
    fail 'seeded call-static-contract-gates uses retarget mutation changed nothing'
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-retarget-scg.yml" \
    'call-static-contract-gates: allowlisted callee uses must be "./.github/workflows/static-contract-gates.yml"' \
    'test.yml retargeted call-static-contract-gates uses'

  sed '/^  call-docker-publish-pr:/s|}$|, secrets: {T: "${{ secrets.GITHUB_TOKEN }}"}}|' \
    "${caller_workflow}" > "${pscratch}/caller-explicit-secrets.yml"
  cmp -s "${caller_workflow}" "${pscratch}/caller-explicit-secrets.yml" &&
    fail 'seeded explicit secrets map mutation changed nothing'
  expect_case_violation "${workflow}" "${pr_workflow}" "${pscratch}/caller-explicit-secrets.yml" \
    'caller workflow call-docker-publish-pr must not declare secrets' \
    'test.yml explicit secrets map on local reusable call'

  # 10. CSV/quoted driver-opts/build-args, append/build-contexts, and run --build-arg (#12576 r3).
  awk '
    /driver-opts: image=\$\{\{ env\.CI_BUILDKIT_IMAGE \}\}/ && !done {
      print "          driver-opts: |"
      print "            image=${{ env.CI_BUILDKIT_IMAGE }}"
      print "            network=host,image=moby/buildkit:latest"
      done = 1; next
    } { print }
  ' "${pr_workflow}" > "${pscratch}/pr-dopts-comma.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-dopts-comma.yml" &&
    fail 'seeded PR buildx comma-joined driver-opts mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-dopts-comma.yml" "${caller_workflow}" \
    'PR buildx driver-opts line must not contain quotes or commas' \
    'PR buildx comma-joined driver-opts override'

  awk '
    /driver-opts: image=\$\{\{ env\.CI_BUILDKIT_IMAGE \}\}/ && !done {
      print "          driver-opts: |"
      print "            image=${{ env.CI_BUILDKIT_IMAGE }}"
      print "            \"image=moby/buildkit:latest\""
      done = 1; next
    } { print }
  ' "${pr_workflow}" > "${pscratch}/pr-dopts-quoted.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-dopts-quoted.yml" &&
    fail 'seeded PR buildx quoted driver-opts mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-dopts-quoted.yml" "${caller_workflow}" \
    'PR buildx driver-opts line must not contain quotes or commas' \
    'PR buildx quoted driver-opts override'

  awk '
    /driver-opts: image=\$\{\{ env\.CI_BUILDKIT_IMAGE \}\}/ && !done {
      print "          driver-opts: |"
      print "            image=${{ env.CI_BUILDKIT_IMAGE }}"
      print "            '\''image=moby/buildkit:latest'\''"
      done = 1; next
    } { print }
  ' "${pr_workflow}" > "${pscratch}/pr-dopts-squoted.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-dopts-squoted.yml" &&
    fail 'seeded PR buildx single-quoted driver-opts mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-dopts-squoted.yml" "${caller_workflow}" \
    'PR buildx driver-opts line must not contain quotes or commas' \
    'PR buildx single-quoted driver-opts override'

  awk '
    /build-args: \|/ && !done { print; print "            \"ESHU_GO_IMAGE=golang:latest\""; done = 1; next }
    { print }
  ' "${pr_workflow}" > "${pscratch}/pr-bargs-quoted.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-bargs-quoted.yml" &&
    fail 'seeded PR build-args quoted mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-bargs-quoted.yml" "${caller_workflow}" \
    'PR build-args line must not contain quotes' \
    'PR build-args quoted image override'

  awk '
    /build-args: \|/ && !done { print; print "            '\''ESHU_GO_IMAGE=golang:latest'\''"; done = 1; next }
    { print }
  ' "${pr_workflow}" > "${pscratch}/pr-bargs-squoted.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-bargs-squoted.yml" &&
    fail 'seeded PR build-args single-quoted mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-bargs-squoted.yml" "${caller_workflow}" \
    'PR build-args line must not contain quotes' \
    'PR build-args single-quoted image override'

  awk '
    /driver-opts: image=\$\{\{ env\.CI_BUILDKIT_IMAGE \}\}/ && !done {
      print "          append: \"- driver-opts: image=moby/buildkit:latest\""
      print; done = 1; next
    } { print }
  ' "${pr_workflow}" > "${pscratch}/pr-buildx-append.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-buildx-append.yml" &&
    fail 'seeded PR buildx append mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-buildx-append.yml" "${caller_workflow}" \
    'PR buildx setup must not declare append' \
    'PR buildx append node override'

  awk '
    /build-args: \|/ && !done { print "          build-contexts: builder=docker-image://golang:latest"; print; done = 1; next }
    { print }
  ' "${pr_workflow}" > "${pscratch}/pr-build-contexts.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-build-contexts.yml" &&
    fail 'seeded PR build-contexts mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-build-contexts.yml" "${caller_workflow}" \
    'PR build must not pass build-contexts' \
    'PR build-push build-contexts override'

  # No PR job carries a raw --build-arg run step any more, so append a
  # synthetic run step to verify-reproducibility (the last PR job) and
  # prove the read-only jq rules still flag each override shape.
  cp "${pr_workflow}" "${pscratch}/pr-run-build-arg.yml"
  printf '      - name: Seeded synthetic build\n        run: docker buildx build --build-arg "ESHU_GO_IMAGE=golang:latest" .\n' \
    >> "${pscratch}/pr-run-build-arg.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-run-build-arg.yml" &&
    fail 'seeded PR run --build-arg mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-run-build-arg.yml" "${caller_workflow}" \
    'run step --build-arg ESHU_GO_IMAGE must reference' \
    'PR verify-reproducibility literal ESHU_GO_IMAGE --build-arg'

  cp "${pr_workflow}" "${pscratch}/pr-run-build-arg-bare.yml"
  printf '      - name: Seeded synthetic build\n        run: docker buildx build --build-arg "ESHU_GO_IMAGE" .\n' \
    >> "${pscratch}/pr-run-build-arg-bare.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-run-build-arg-bare.yml" &&
    fail 'seeded PR run name-only --build-arg mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-run-build-arg-bare.yml" "${caller_workflow}" \
    'run step --build-arg ESHU_GO_IMAGE must not omit' \
    'PR verify-reproducibility name-only ESHU_GO_IMAGE --build-arg'

  cp "${pr_workflow}" "${pscratch}/pr-run-build-context.yml"
  printf '      - name: Seeded synthetic build\n        run: docker buildx build --build-context golang=docker-image://golang:latest --build-arg "ESHU_GO_IMAGE=${{ env.ESHU_GO_IMAGE }}" .\n' \
    >> "${pscratch}/pr-run-build-context.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-run-build-context.yml" &&
    fail 'seeded PR run --build-context mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-run-build-context.yml" "${caller_workflow}" \
    'run step must not pass --build-context' \
    'PR verify-reproducibility --build-context override'

  cp "${pr_workflow}" "${pscratch}/pr-run-build-context-quoted.yml"
  printf '      - name: Seeded synthetic build\n        run: docker buildx build "--build-context=golang=docker-image://golang:latest" --build-arg "ESHU_GO_IMAGE=${{ env.ESHU_GO_IMAGE }}" .\n' \
    >> "${pscratch}/pr-run-build-context-quoted.yml"
  cmp -s "${pr_workflow}" "${pscratch}/pr-run-build-context-quoted.yml" &&
    fail 'seeded PR run quoted --build-context mutation changed nothing'
  expect_case_violation "${workflow}" "${pscratch}/pr-run-build-context-quoted.yml" "${caller_workflow}" \
    'run step must not pass --build-context' \
    'PR verify-reproducibility quoted --build-context override'
}

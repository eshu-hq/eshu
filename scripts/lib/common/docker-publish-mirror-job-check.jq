# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Parsed-YAML semantic checks for the two CI service image mirror jobs in
# .github/workflows/docker-publish.yml, used by
# scripts/tests/test-docker-publish-ci-mirror-mode.sh. Input: exploded .jobs
# object. Output: one error line per violation; empty means all checks pass.
# Bound to the parsed YAML AST (never a text slice), so a decoy header inside
# a `name: |` block scalar cannot mask a mutated mirror job (#12576).

def step_idx($steps; $name):
  [ $steps | to_entries[] | select(.value.name == $name) | .key ][0];

def check_unconditional($step; $label):
  if $step == null then "\($label) step is missing"
  elif ($step | has("if")) or ($step | has("continue-on-error")) then
    "\($label) step can be skipped or its failure ignored"
  else empty end;

def check_common($job; $obj):
  ($obj.steps // []) as $steps
  | step_idx($steps; "Install pinned crane") as $ci
  | step_idx($steps; "Install ripgrep") as $ri
  | step_idx($steps; "Test publisher safety contract") as $ti
  | (if $ci == null then "\($job) pinned crane install step is missing"
     else
       check_unconditional($steps[$ci]; "\($job) pinned crane install"),
       (if $steps[$ci].run != "GOBIN=\"${RUNNER_TEMP}\" scripts/ci/go-install-retry.sh github.com/google/go-containerregistry/cmd/crane@v0.20.6"
        then "\($job) lacks the pinned crane install command" else empty end)
     end),
    (if $ri == null then "\($job) lacks the pinned ripgrep installer"
     else
       check_unconditional($steps[$ri]; "\($job) ripgrep install"),
       (if $steps[$ri].run != "scripts/ci/install-apt-packages.sh ripgrep"
        then "\($job) lacks the pinned ripgrep installer" else empty end)
     end),
    (if $ti == null then "\($job) safety test step is missing"
     else
       check_unconditional($steps[$ti]; "\($job) publisher safety test"),
       (if $steps[$ti].run != "bash scripts/tests/test-publish-ci-image-mirrors.sh"
        then "\($job) does not run its publisher safety test" else empty end),
       (if ($ci != null and $ri != null) and (($ci >= $ti) or ($ri >= $ti))
        then "\($job) installs a tool after its safety test" else empty end)
     end);

def check_publisher($obj):
  ($obj.steps // []) as $steps
  | step_idx($steps; "Test publisher safety contract") as $ti
  | step_idx($steps; "Log in to GHCR") as $li
  | step_idx($steps; "Copy exact upstream indexes") as $cpi
  | check_common("publish-ci-service-mirrors"; $obj),
    check_unconditional(if $li == null then null else $steps[$li] end; "publisher GHCR login"),
    check_unconditional(if $cpi == null then null else $steps[$cpi] end; "publisher copy"),
    (if $cpi != null then
       (if ($steps[$cpi].env.CRANE_BIN // "") != "${{ runner.temp }}/crane"
        then "publisher copy step lacks the pinned crane binary binding" else empty end),
       (if ($steps[$cpi].run // "") != "bash scripts/dev/publish-ci-image-mirrors.sh publish"
        then "publisher job does not run the pinned publisher" else empty end),
       (if ($steps[$cpi].env.EXPECTED_REVIEWED_SHA // "") != "${{ inputs.expected_sha }}"
        then "publisher job does not bind the reviewed SHA input" else empty end)
     else empty end),
    (if $li != null then
       (if (($steps[$li].uses // "") | startswith("docker/login-action@") | not)
        then "publisher job lacks GHCR login" else empty end),
       (if ($steps[$li].with.password // "") != "${{ secrets.GITHUB_TOKEN }}"
        then "publisher login lacks the job-scoped GitHub token" else empty end)
     else empty end),
    (if ($ti == null or $li == null or $cpi == null or ($ti >= $li) or ($li >= $cpi))
     then "publisher safety test and login must precede the copy" else empty end),
    (if ($obj.permissions.packages // "") != "write"
     then "publisher job lacks package-write permission" else empty end);

def check_verifier($obj):
  ($obj.steps // []) as $steps
  | step_idx($steps; "Test publisher safety contract") as $ti
  | step_idx($steps; "Verify anonymous digests") as $vi
  | check_common("verify-public-ci-service-mirrors"; $obj),
    check_unconditional(if $vi == null then null else $steps[$vi] end; "public verification"),
    (if $vi != null then
       (if ($steps[$vi].env.CRANE_BIN // "") != "${{ runner.temp }}/crane"
        then "public verifier step lacks the pinned crane binary binding" else empty end),
       (if ($steps[$vi].run // "") != "bash scripts/dev/publish-ci-image-mirrors.sh verify-public"
        then "public verifier job does not run anonymous verification" else empty end)
     else empty end),
    (if ($ti == null or $vi == null or ($ti >= $vi))
     then "public safety test must precede verification" else empty end),
    (if ($obj.permissions.contents // "") != "read"
     then "public verifier job lacks read-only contents permission" else empty end),
    (if (($obj.permissions // {}) | has("packages"))
        or ($obj | tojson | test("docker/login-action|secrets\\.GITHUB_TOKEN"))
     then "public verifier job can access GHCR credentials or packages permission" else empty end);

check_publisher(.["publish-ci-service-mirrors"] // {}),
check_verifier(.["verify-public-ci-service-mirrors"] // {})

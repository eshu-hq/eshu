# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Read-only build-step check for .github/workflows/docker-publish-pr.yml,
# used by scripts/test-verify-docker-publish-pr-platforms.sh and
# scripts/dev/test-docker-publish-ci-mirror-mode.sh. Input: the
# workflow's exploded .jobs object (jq -s, so the program reads .[]).
# Output: one line per violation; empty output means every PR job stays
# build-only, read-only, and pinned to canonical mirror/builder images.
# Kept in its own file for the 512-byte heredoc budget (go/internal/devcmd/heredoc-budget).
  def action: (.uses // "") | tostring | (split("@")[0] // "") | ascii_downcase;
  def inputs($name): [(.with // {}) | to_entries[] | select(.key | ascii_downcase == $name) | .value];
  ["IMAGE_PLATFORMS", "CI_BUILDKIT_IMAGE", "ESHU_GO_IMAGE", "ESHU_ALPINE_IMAGE", "ESHU_XX_IMAGE"] as $pinned_env
  | ["GO_IMAGE", "ALPINE_IMAGE", "ESHU_GO_IMAGE", "ESHU_ALPINE_IMAGE", "ESHU_XX_IMAGE"] as $image_args
  | [ .[] | to_entries[] ] as $jobs
  | [ $jobs[] | .key as $job | (.value.steps // [])[] | . + {job: $job} ] as $steps
  | [ $steps[] | select(action == "docker/build-push-action") ] as $builds
  | [ $steps[] | select(action == "docker/setup-buildx-action") ] as $buildx
  | (if ($builds | length) < 3 then "expected at least 3 docker/build-push-action steps in PR workflow" else empty end),
    (if ($buildx | length) < 5 then "expected at least 5 docker/setup-buildx-action steps in PR workflow" else empty end),
    ($jobs[]
      | .key as $job
      | (if (.value.container | type == "object" and has("credentials"))
         then "\($job): container.credentials is forbidden in PR workflow" else empty end),
        ((.value.services // {}) | to_entries[]
         | select(.value | type == "object" and has("credentials"))
         | "\($job) / service \(.key): credentials is forbidden in PR workflow"),
        ((.value.env // {}) | if type == "object" then to_entries[] else empty end
         | select((.key | ascii_upcase) | IN($pinned_env[]))
         | "\($job): job-level env must not override \(.key) in PR workflow")),
    ($buildx[]
      | "\(.job) / \(.name // .uses)" as $at
      | (if inputs("append") != []
         then "\($at): PR buildx setup must not declare append" else empty end),
        (inputs("driver-opts") as $dopts
         | if ($dopts | length) != 1 or ($dopts[0] | type != "string") then
             "\($at): PR buildx setup must pin driver-opts image=${{ env.CI_BUILDKIT_IMAGE }}"
           else
             ([$dopts[0] | split("\n")[] | gsub("^\\s+|\\s+$"; "") | select(length > 0)]) as $lines
             | ($lines[]
                | select(test("[\"',]"))
                | "\($at): PR buildx driver-opts line must not contain quotes or commas: \(. | tojson)"),
               ([$lines[] | select(test("^image\\s*="; "i"))]) as $img_opts
               | if $img_opts != ["image=${{ env.CI_BUILDKIT_IMAGE }}"] then
                   "\($at): PR buildx driver-opts must pin image=${{ env.CI_BUILDKIT_IMAGE }}, got \($img_opts | tojson)"
                 else empty end
           end)),
    ($builds[]
      | "\(.job) / \(.name // .uses)" as $at
      | (if inputs("push") != [false]
         then "\($at): PR build push input must be false" else empty end),
        (if inputs("outputs") != []
         then "\($at): PR build outputs input can push" else empty end),
        (if inputs("cache-to") != []
         then "\($at): PR build must not export cache-to" else empty end),
        (if inputs("platforms") != ["${{ env.IMAGE_PLATFORMS }}"]
         then "\($at): PR build must use IMAGE_PLATFORMS" else empty end),
        (["secrets", "secret-files", "secret-envs", "ssh", "build-contexts"][] as $k
         | if inputs($k) != [] then "\($at): PR build must not pass \($k)" else empty end),
        (inputs("build-args") as $bargs
         | if ($bargs | length) != 1 or ($bargs[0] | type != "string") then
             "\($at): PR build must declare a single string build-args input"
           else
             ([$bargs[0] | split("\n")[] | gsub("^\\s+|\\s+$"; "") | select(length > 0)]) as $lines
             | ($lines[]
                | select(test("[\"']"))
                | "\($at): PR build-args line must not contain quotes: \(. | tojson)"),
               ($lines[]
                 | (split("=")[0] | gsub("^\\s+|\\s+$"; "")) as $k
                 | select(($k | ascii_upcase) | IN($image_args[]))
                 | if . != "\($k)=${{ env.\($k) }}" then
                     "\($at): PR build-args \($k) must reference ${{ env.\($k) }}, got \(. | tojson)"
                   else empty end),
               (if ($lines | any(. == "ESHU_GO_IMAGE=${{ env.ESHU_GO_IMAGE }}") | not) then
                  "\($at): PR build-args must pin ESHU_GO_IMAGE=${{ env.ESHU_GO_IMAGE }}"
                else empty end),
               (if inputs("file") == ["./Dockerfile"] then
                  (["ESHU_XX_IMAGE", "ESHU_ALPINE_IMAGE"][] as $req
                   | if ($lines | any(. == "\($req)=${{ env.\($req) }}") | not) then
                       "\($at): PR build-args must pin \($req)=${{ env.\($req) }}"
                     else empty end)
                else empty end)
           end)),
    ($steps[]
      | "\(.job) / \(.name // .uses // .run)" as $at
      | (if .uses != null and (action | IN("actions/checkout", "actions/setup-node",
            "docker/setup-buildx-action", "docker/metadata-action",
            "docker/build-push-action") | not)
         then "\($at): action \(action) is not allowlisted in PR workflow" else empty end),
        ((.env // {}) | if type == "object" then to_entries[] else empty end
         | select((.key | ascii_upcase) | IN($pinned_env[]))
         | "\($at): step-level env must not override \(.key) in PR workflow"),
        (if ((.run // "") | test("\\bGITHUB_ENV\\b")) and
            ((.run // "") | test("\\b(IMAGE_PLATFORMS|CI_BUILDKIT_IMAGE|ESHU_GO_IMAGE|ESHU_ALPINE_IMAGE|ESHU_XX_IMAGE)\\b"; "i"))
         then "\($at): run step must not write pinned env vars to GITHUB_ENV in PR workflow" else empty end),
        ((.run // "") | gsub("\\\\\n"; " ")
         | [match("--build-arg(?:\\s+|=)(?:\"((?:ESHU_)?(?:GO|ALPINE|XX)_IMAGE)=([^\"\\n]*)\"|'((?:ESHU_)?(?:GO|ALPINE|XX)_IMAGE)=([^'\\n]*)'|((?:ESHU_)?(?:GO|ALPINE|XX)_IMAGE)=(?:\"([^\"\\n]*)\"|'([^'\\n]*)'|(\\S*)))"; "gi")]
         | .[]
         | ([.captures[] | select(.string != null) | .string]) as $pair
         | ($pair[0]) as $k | ($pair[1] // "") as $v
         | if $v != "${{ env.\($k) }}" then
             "\($at): run step --build-arg \($k) must reference ${{ env.\($k) }}, got \($v | tojson)"
           else empty end),
        ((.run // "") | gsub("\\\\\n"; " ")
         | [match("--build-arg(?:\\s+|=)[\"']?((?:ESHU_)?(?:GO|ALPINE|XX)_IMAGE)[\"']?(?=\\s|$)"; "gi")]
         | .[]
         | "\($at): run step --build-arg \(.captures[0].string) must not omit =${{ env.\(.captures[0].string) }}"),
        (if ((.run // "") | gsub("\\\\\n"; " ") | test("(^|[^a-zA-Z0-9_-])--build-context([^a-zA-Z0-9_-]|$)"; "i"))
         then "\($at): run step must not pass --build-context in PR workflow" else empty end),
        (if ((.run // "") | gsub("\\\\\n"; " ") | test(
            "docker\\s+([a-z-]+\\s+)?(push|login)\\b|(^|\\s)--push\\b|imagetools\\s+create"
            + "|(--output|--cache-to|\\s-o)(\\s+|=)\\S*(type=registry|push=true)"
            + "|(crane|CRANE_BIN)[\"}]*\\s+(push|copy|cp|tag)\\b"
            + "|cosign\\s+(sign|attest|attach|upload|copy)|oras\\s+(push|attach|cp|copy|tag)\\b"))
         then "\($at): push or sign command is forbidden in PR workflow" else empty end))
